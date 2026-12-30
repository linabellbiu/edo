package systemmetrics

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"edo/internal/monitoringrange"
	"github.com/redis/go-redis/v9"
)

const SampleInterval = 5 * time.Second
const HistoryRetention = monitoringrange.Retention

var ErrInvalidHistoryRange = errors.New("请选择支持的监控时间范围")
var ErrHistoryUnavailable = errors.New("历史监控数据暂不可用，请稍后重试")

type History struct {
	NodeID          string     `json:"node_id"`
	From            time.Time  `json:"from"`
	To              time.Time  `json:"to"`
	IntervalSeconds int        `json:"interval_seconds"`
	Points          []Snapshot `json:"points"`
	Latest          *Snapshot  `json:"latest"`
}

type historyStore struct {
	client    *redis.Client
	key       string
	namespace string
	cleanup   historyCleanup
	nodeID    string
	identity  *os.File
}

func (s *Service) ConfigureHistory(client *redis.Client, prefix, listener string) {
	hostname, err := os.Hostname()
	if err != nil {
		s.logger.Error("初始化监控历史节点失败", "operation", "system_metrics_history_init", "err", err)
		return
	}
	if s.history != nil && s.history.identity != nil {
		_ = s.history.identity.Close()
	}
	nodeID, identity := s.historyIdentity(hostname, listener)
	s.history = &historyStore{
		client: client, key: prefix + ":" + nodeID, namespace: prefix, nodeID: nodeID, identity: identity,
		cleanup: historyCleanup{client: client.WithTimeout(time.Second), registration: prefix + ":" + nodeID + ":registered:" + rand.Text()},
	}
}

// Run 在后台独立采样，浏览器查询只读取缓存，不参与 CPU 差值计算。
func (s *Service) Run(ctx context.Context) error {
	if s.history != nil && s.history.identity != nil {
		defer s.history.identity.Close()
	}
	ticker := time.NewTicker(SampleInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		collectCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		snapshot := s.Snapshot(collectCtx)
		s.latestMu.Lock()
		s.latest = &snapshot
		if s.newSample != nil {
			close(s.newSample)
			s.newSample = nil
		}
		s.latestMu.Unlock()
		if s.history != nil {
			if err := s.history.append(collectCtx, snapshot); err != nil && ctx.Err() == nil {
				s.markUnavailable(&Snapshot{}, "history", "保存监控历史失败", err)
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// WatchSample 直接沿用后台完成的样本。每轮采样只唤醒当前订阅者，不触发额外采集。
func (s *Service) WatchSample() (*Snapshot, <-chan struct{}) {
	s.latestMu.Lock()
	defer s.latestMu.Unlock()
	if s.newSample == nil {
		s.newSample = make(chan struct{})
	}
	return s.latest, s.newSample
}

// Current 只返回已经完成的后台采样；启动后的第一份样本可能尚未就绪。
func (s *Service) Current() *Snapshot {
	s.latestMu.RLock()
	defer s.latestMu.RUnlock()
	latest := s.latest
	if latest == nil {
		return nil
	}
	result := *latest
	return &result
}

func (h *historyStore) append(ctx context.Context, snapshot Snapshot) error {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("编码监控采样失败: %w", err)
	}
	now := snapshot.CollectedAt
	score := float64(now.UnixMilli())
	minute := now.Truncate(time.Minute).UnixMilli()
	var registered *redis.IntCmd
	_, err = h.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		fine, coarse := h.key+":5s", h.key+":60s"
		pipe.ZAdd(ctx, fine, redis.Z{Score: score, Member: data})
		pipe.ZRemRangeByScore(ctx, fine, "-inf", strconv.FormatInt(now.Add(-time.Hour).UnixMilli(), 10))
		pipe.ZRemRangeByRank(ctx, fine, 0, -722)
		pipe.Expire(ctx, fine, time.Hour+time.Minute)
		// 分钟历史取该分钟的最后一个采样值。
		pipe.ZRemRangeByScore(ctx, coarse, strconv.FormatInt(minute, 10), "("+strconv.FormatInt(minute+60_000, 10))
		pipe.ZAdd(ctx, coarse, redis.Z{Score: score, Member: data})
		pipe.ZRemRangeByScore(ctx, coarse, "-inf", strconv.FormatInt(now.Add(-HistoryRetention).UnixMilli(), 10))
		pipe.ZRemRangeByRank(ctx, coarse, 0, -4322)
		pipe.Expire(ctx, coarse, HistoryRetention)
		if h.namespace != "" {
			// 只提前最早到期时间；新采样不得把旧采样的待清时间推迟。
			registered = pipe.ZAddLT(ctx, h.retentionIndex(),
				redis.Z{Score: score + float64(time.Hour.Milliseconds()), Member: fine},
				redis.Z{Score: score + float64(HistoryRetention.Milliseconds()), Member: coarse},
				redis.Z{Score: score + float64(HistoryRetention.Milliseconds()), Member: h.cleanup.registration},
			)
			pipe.Expire(ctx, h.retentionIndex(), HistoryRetention)
		}
		return nil
	})
	if h.namespace != "" && (err != nil || registered != nil && registered.Err() == nil && registered.Val() > 0) {
		// 重新登记或事务回执未知时保守重发现；不重放写事务，也不漏掉失活节点。
		h.cleanup.rediscover.Store(true)
	}
	if err != nil {
		return fmt.Errorf("保存监控历史失败: %w", err)
	}
	return h.trimInactive(ctx, now)
}

func (s *Service) History(ctx context.Context, window time.Duration, after int64) (History, error) {
	return s.historyAt(ctx, window, after, time.Now().UTC())
}

func (s *Service) historyAt(ctx context.Context, window time.Duration, after int64, now time.Time) (History, error) {
	if !monitoringrange.ValidDuration(window) || after < 0 || after > now.Add(SampleInterval).UnixMilli() {
		return History{}, ErrInvalidHistoryRange
	}
	if s.history == nil {
		return History{}, ErrHistoryUnavailable
	}
	result := History{NodeID: s.history.nodeID, From: now.Add(-window), To: now, IntervalSeconds: 5}
	key := s.history.key + ":5s"
	limit := int64(time.Hour/SampleInterval) + 1
	if window > time.Hour {
		key = s.history.key + ":60s"
		result.IntervalSeconds = 60
		limit = int64(min(window, HistoryRetention)/time.Minute) + 1
	}
	// 时间轴按请求返回。即使停采后旧记录尚未物理清理，也只读取保留期内且晚于游标的采样。
	cutoff := now.Add(-HistoryRetention).UnixMilli()
	minimum := max(result.From.UnixMilli(), cutoff+1, after+1)
	values, err := s.history.client.ZRangeByScore(ctx, key, &redis.ZRangeBy{
		Min: strconv.FormatInt(minimum, 10), Max: strconv.FormatInt(now.UnixMilli(), 10), Count: limit,
	}).Result()
	if err != nil {
		return History{}, fmt.Errorf("读取监控历史失败: %w", err)
	}
	result.Points = make([]Snapshot, 0, len(values))
	for _, value := range values {
		var point Snapshot
		if err := json.Unmarshal([]byte(value), &point); err != nil {
			return History{}, fmt.Errorf("读取监控采样失败: %w", err)
		}
		result.Points = append(result.Points, point)
	}
	result.Latest = s.Current()
	if result.Latest != nil && (result.Latest.CollectedAt.UnixMilli() <= cutoff || result.Latest.CollectedAt.After(now)) {
		result.Latest = nil
	}
	if result.Latest == nil && len(result.Points) > 0 {
		result.Latest = &result.Points[len(result.Points)-1]
	}
	return result, nil
}

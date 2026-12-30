package deployment

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"edo/internal/model"
	"edo/internal/monitoringrange"
	"github.com/redis/go-redis/v9"
)

const (
	usageFineStep    = 15 * time.Second
	usageBucket      = 5 * time.Minute
	usagePointBytes  = 24
	usageFineSlots   = int(time.Hour/usageFineStep) + 1
	usageBucketSlots = int(monitoringrange.Retention/usageBucket) + 1
)

type usageHistoryStore struct {
	client *redis.Client
	prefix string
}

// ConfigureUsageHistory 与系统、节点监控共用宿主机持久化的 Redis 实例，使用独立的键空间。
func (s *Service) ConfigureUsageHistory(client *redis.Client, prefix string) {
	if client != nil && prefix != "" {
		s.usageHistory = &usageHistoryStore{client: client.WithTimeout(time.Second), prefix: prefix}
	}
}

func (h *usageHistoryStore) series(key string) string {
	return fmt.Sprintf("%s:{%x}", h.prefix, sha256.Sum256([]byte(key)))
}

// 每点仅存纳秒时间、非负 CPU 毫核和内存字节。大端编码保留 uint64 精度，数值可直接逐字节比较。
func encodeUsagePoint(p model.RuntimeUsageSample) []byte {
	b := make([]byte, usagePointBytes)
	binary.BigEndian.PutUint64(b, uint64(p.At.UnixNano()))
	binary.BigEndian.PutUint64(b[8:], math.Float64bits(math.Abs(p.CPUMillicores)))
	binary.BigEndian.PutUint64(b[16:], p.MemoryBytes)
	return b
}

func decodeUsagePoint(raw string) (model.RuntimeUsageSample, error) {
	var p model.RuntimeUsageSample
	if len(raw) != usagePointBytes {
		return p, errors.New("资源用量历史样本长度异常")
	}
	b := []byte(raw)
	p.At = time.Unix(0, int64(binary.BigEndian.Uint64(b))).UTC()
	p.CPUMillicores = math.Float64frombits(binary.BigEndian.Uint64(b[8:]))
	p.MemoryBytes = binary.BigEndian.Uint64(b[16:])
	if p.CPUMillicores < 0 || math.IsNaN(p.CPUMillicores) || math.IsInf(p.CPUMillicores, 0) {
		return p, errors.New("资源用量历史样本数值异常")
	}
	return p, nil
}

// 原子维护两个环形缓冲。每个五分钟桶保留 CPU、内存峰值对应的两个真实样本，不能合成同一时刻的峰值。
// Redis 7.4 按字段到期。旧版依靠环形覆盖、整键过期和读取时的时间边界。
var appendUsageScript = redis.NewScript(`
local fine, coarse = KEYS[1], KEYS[2]
local slot, bucket, point = ARGV[1], ARGV[2], ARGV[3]
local function write(key, field, value, ttl)
 redis.call('HSET', key, field, value)
 redis.pcall('HEXPIRE', key, ttl, 'FIELDS', 1, field)
 redis.call('EXPIRE', key, ttl)
end
local old = redis.call('HGET', fine, slot)
if old and #old == 24 and string.sub(old,1,8) >= string.sub(point,1,8) then return 0 end
write(fine, slot, point, ARGV[4])
local peaks = redis.call('HGET', coarse, bucket)
local cpu, mem = point, point
if peaks and #peaks == 48 and string.sub(peaks,1,8) >= ARGV[6] then
 if string.sub(peaks,9,16) >= string.sub(point,9,16) then cpu = string.sub(peaks,1,24) end
 if string.sub(peaks,41,48) >= string.sub(point,17,24) then mem = string.sub(peaks,25,48) end
end
if peaks ~= cpu .. mem then write(coarse, bucket, cpu .. mem, ARGV[5]) end
return 1
`)

func (h *usageHistoryStore) write(ctx context.Context, key string, p model.RuntimeUsageSample, now time.Time) error {
	base := h.series(key)
	at := p.At
	// 整个桶按起始时间到期，停采也不会把老样本的期限延长到最后一次写入之后三天。
	bucket := at.Truncate(usageBucket)
	start := binary.BigEndian.AppendUint64(nil, uint64(bucket.UnixNano()))
	fineTTL := min(time.Hour, at.Add(time.Hour).Sub(now)) / time.Second
	coarseTTL := bucket.Add(monitoringrange.Retention).Sub(now) / time.Second
	return appendUsageScript.Run(ctx, h.client, []string{base + ":raw", base + ":peaks"},
		at.Unix()/int64(usageFineStep/time.Second)%int64(usageFineSlots),
		bucket.Unix()/int64(usageBucket/time.Second)%int64(usageBucketSlots), encodeUsagePoint(p),
		int64(fineTTL), int64(coarseTTL), start).Err()
}

func (h *usageHistoryStore) read(ctx context.Context, key string, from, to time.Time, coarse bool) ([]model.RuntimeUsageSample, error) {
	suffix, step, slots, size := ":raw", usageFineStep, usageFineSlots, usagePointBytes
	if coarse {
		suffix, step, slots, size = ":peaks", usageBucket, usageBucketSlots, usagePointBytes*2
	}
	fields := make([]string, 0, slots)
	for at := from.Truncate(step); !at.After(to) && len(fields) < slots; at = at.Add(step) {
		fields = append(fields, strconv.FormatInt(at.Unix()/int64(step/time.Second)%int64(slots), 10))
	}
	if len(fields) == 0 {
		return nil, nil
	}
	rows, err := h.client.HMGet(ctx, h.series(key)+suffix, fields...).Result()
	if err != nil {
		return nil, err
	}
	var result []model.RuntimeUsageSample
	for _, row := range rows {
		if row == nil {
			continue
		}
		raw, ok := row.(string)
		if !ok || len(raw) != size {
			return nil, errors.New("资源用量历史记录格式异常")
		}
		for len(raw) > 0 {
			point, err := decodeUsagePoint(raw[:usagePointBytes])
			if err != nil {
				return nil, err
			}
			if !point.At.Before(from) && !point.At.After(to) {
				result = append(result, point)
			}
			raw = raw[usagePointBytes:]
		}
	}
	slices.SortFunc(result, func(a, b model.RuntimeUsageSample) int { return a.At.Compare(b.At) })
	return slices.CompactFunc(result, func(a, b model.RuntimeUsageSample) bool { return a.At.Equal(b.At) }), nil
}

// 仅后台首次采集或本地缓存失效时恢复细粒度历史。所有持久化 I/O 均在回执锁外完成。
func (s *Service) recordUsage(ctx context.Context, key string, point model.RuntimeUsageSample, snapshotKey string, state *RuntimeState) bool {
	now := time.Now().UTC()
	durable := s.usageHistory != nil && (state == nil || state.usageGeneration != "")
	var restored []model.RuntimeUsageSample
	if points, _ := s.runtimeUsage.Get(key, now); durable && len(points) == 0 {
		var err error
		restored, err = s.usageHistory.read(ctx, key, now.Add(-time.Hour), now, false)
		if err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "恢复实例近期用量失败", "operation", "deployment_usage_restore", "err", err)
		}
	}
	if ctx.Err() != nil {
		return false
	}
	s.runtimePublishMu.Lock()
	// 容器可能在采集或恢复期间被替换，迟到回执不能写入内存或持久历史。
	if state != nil {
		current, _ := s.runtimeSnapshots.Get(snapshotKey, now)
		if current != state {
			s.runtimePublishMu.Unlock()
			return false
		}
	}
	points, _ := s.runtimeUsage.Get(key, now)
	if len(points) == 0 && len(restored) > 0 {
		points = restored
		s.runtimeUsage.Put(key, points, points[len(points)-1].At)
	}
	saved := s.appendUsage(key, points, point, now)
	s.runtimePublishMu.Unlock()
	if durable && saved {
		if err := s.usageHistory.write(ctx, key, point, now); err != nil && ctx.Err() == nil {
			s.logger.WarnContext(ctx, "保存实例用量历史失败", "operation", "deployment_usage_persist", "err", err)
		}
	}
	return saved
}

// 读取跨度超过一小时才访问历史桶。尾部保留细粒度样本，保证缩回小图时不用重新采样。
func (s *Service) runtimeUsageWindow(ctx context.Context, key, state string, minutes int, now time.Time) *RuntimeUsage {
	view := s.cachedUsage(key, state, minutes, now)
	if s.usageHistory == nil || minutes <= fineUsageMinutes || len(view.Samples) == 0 {
		return view
	}
	start := view.From
	if cutoff := now.Add(-monitoringrange.Retention); !start.After(cutoff) {
		start = cutoff.Add(time.Nanosecond)
	}
	end := view.Samples[0].At.Add(-time.Nanosecond)
	history, err := s.usageHistory.read(ctx, key, start, end, true)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.WarnContext(ctx, "读取实例用量历史失败", "operation", "deployment_usage_history", "minutes", minutes, "err", err)
		}
		view.HistoryPartial = true
		return view
	}
	interval := usageBucket
	if minutes > 24*60 {
		interval = 15 * time.Minute
		history = usagePeaks(history, interval)
	}
	if len(history) > 0 {
		view.HistoryInterval = int(interval / time.Second)
		first := view.Samples[0].At
		view.HistoryBefore = &first
		view.Samples = append(history, view.Samples...)
	}
	return view
}

// 只保留时间桶内两项指标各自达到峰值时的原始点，按实际时间排序。
func usagePeaks(samples []model.RuntimeUsageSample, interval time.Duration) []model.RuntimeUsageSample {
	out := samples[:0]
	for len(samples) > 0 {
		at := samples[0].At.Truncate(interval)
		cpu, mem := samples[0], samples[0]
		for len(samples) > 0 && samples[0].At.Truncate(interval).Equal(at) {
			p := samples[0]
			if p.CPUMillicores > cpu.CPUMillicores {
				cpu = p
			}
			if p.MemoryBytes > mem.MemoryBytes {
				mem = p
			}
			samples = samples[1:]
		}
		if cpu.At.After(mem.At) {
			cpu, mem = mem, cpu
		}
		out = append(out, cpu)
		if !mem.At.Equal(cpu.At) {
			out = append(out, mem)
		}
	}
	return out
}

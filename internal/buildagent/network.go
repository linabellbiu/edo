package buildagent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

const (
	privateNetwork = "private"
	publicNetwork  = "public"
)

var (
	ErrNetwork = errors.New("请刷新页面，添加构建机时选择内网或公网令牌")
	errScope   = errors.New("控制面地址与令牌类型不匹配，内网令牌只能连接内网，公网令牌只能连接公网")
)

func privateIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback()
}

func permitsIP(scope string, ip netip.Addr) bool {
	ip = ip.Unmap()
	switch scope {
	case privateNetwork:
		return privateIP(ip)
	case publicNetwork:
		return ip.IsGlobalUnicast() && !privateIP(ip)
	}
	return false
}

// 在系统解析后、每次 TCP 建连前核对实际目标。正常保留域名的 TLS 校验和双栈连接。
func scopedDialer(scope string, logger *slog.Logger) *net.Dialer {
	return &net.Dialer{
		Timeout: 15 * time.Second,
		ControlContext: func(ctx context.Context, _, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)
			if err != nil || !permitsIP(scope, target.Addr()) {
				logger.WarnContext(ctx, "构建机目标不符合令牌网络限制", "operation", "agent_dial", "network", scope, "target", address, "err", errScope)
				return errScope
			}
			return nil
		},
	}
}

func controlClient(scope string, logger *slog.Logger) *http.Client {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if scope != "" {
		transport := &http.Transport{}
		if defaults, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = defaults.Clone()
		}
		// 代理会让拨号目标变成代理本身，无法保证控制面地址与令牌的网络类型一致。
		transport.Proxy = nil
		transport.DialTLSContext, transport.DialTLS = nil, nil
		transport.DialContext = scopedDialer(scope, logger).DialContext
		client.Transport = transport
	}
	return client
}

// 代理来源只由服务端的可信代理配置决定。附加请求头只能收紧限制，不能把公网请求放行。
func privateRequest(r *http.Request, clientIP string) bool {
	ip, err := netip.ParseAddr(clientIP)
	if err != nil || !privateIP(ip) {
		return false
	}
	for _, key := range []string{"X-Real-IP", "X-Forwarded-For"} {
		for _, raw := range r.Header.Values(key) {
			if raw == "" {
				continue
			}
			for value := range strings.SplitSeq(raw, ",") {
				addr, err := netip.ParseAddr(strings.TrimSpace(value))
				if err != nil || !privateIP(addr) {
					return false
				}
			}
		}
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err != nil || privateIP(addr)
}

package config

import (
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
)

// ACMEResolvers 仅供证书验证记录的传播检查使用。使用 IP 避免依赖有问题的系统解析器。
type ACMEResolvers []netip.AddrPort

func (r *ACMEResolvers) UnmarshalText(raw []byte) error {
	if len(raw) == 0 {
		*r = nil
		return nil
	}
	var servers ACMEResolvers
	for item := range strings.SplitSeq(string(raw), ",") {
		item = strings.TrimSpace(item)
		server, err := netip.ParseAddrPort(item)
		if err != nil {
			ip, _ := netip.ParseAddr(item)
			server = netip.AddrPortFrom(ip, 53)
		}
		ip := server.Addr().Unmap()
		if server.Port() == 0 || ip.Zone() != "" || !(ip.IsGlobalUnicast() || ip.IsLoopback()) {
			err := errors.New("EDO_ACME_DNS_RESOLVERS 请填写逗号分隔的 DNS 服务器 IP，可指定端口")
			slog.Error("证书验证解析器配置无效", "err", err)
			return err
		}
		server = netip.AddrPortFrom(ip, server.Port())
		if !slices.Contains(servers, server) {
			servers = append(servers, server)
		}
		if len(servers) > 4 {
			err := errors.New("EDO_ACME_DNS_RESOLVERS 最多配置 4 个不同的 DNS 服务器")
			slog.Error("证书验证解析器配置过多", "err", err)
			return err
		}
	}
	*r = servers
	return nil
}

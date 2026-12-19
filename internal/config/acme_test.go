package config

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestACMEResolverConfig(t *testing.T) {
	const key = "EDO_ACME_DNS_RESOLVERS"
	t.Setenv(key, "")
	cfg, err := Load()
	if err != nil || len(cfg.ACMEDNSResolvers) != 0 {
		t.Fatalf("留空时应沿用系统解析器: %v", err)
	}
	t.Setenv(key, "192.0.2.1, 2001:db8::1, [2001:db8::2]:5353, 192.0.2.2:5353,192.0.2.1:53")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.AddrPort{
		netip.MustParseAddrPort("192.0.2.1:53"),
		netip.MustParseAddrPort("[2001:db8::1]:53"),
		netip.MustParseAddrPort("[2001:db8::2]:5353"),
		netip.MustParseAddrPort("192.0.2.2:5353"),
	}
	if !slices.Equal(cfg.ACMEDNSResolvers, want) {
		t.Fatalf("解析地址、端口或去重有误: %v", cfg.ACMEDNSResolvers)
	}
}

func TestACMEResolverConfigRejectsMalformedList(t *testing.T) {
	for _, raw := range []string{"dns.example.test", "0.0.0.0", "::", "224.0.0.1", "192.0.2.1:0", "192.0.2.1:65536", "192.0.2.1,,192.0.2.2", "192.0.2.1,192.0.2.2,192.0.2.3,192.0.2.4,192.0.2.5"} {
		t.Setenv("EDO_ACME_DNS_RESOLVERS", raw)
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "EDO_ACME_DNS_RESOLVERS") || strings.Contains(err.Error(), raw) {
			t.Fatalf("无效解析器应明确拒绝且不回显配置内容: %v", err)
		}
	}
}

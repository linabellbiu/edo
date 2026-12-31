package main

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"testing"
)

func TestLinuxHostAddress(t *testing.T) {
	const mainRoute = `{"dst":"default","dev":"ens3","gateway":"10.8.0.1"}`
	const primary = "10.8.0.7"
	networks := map[string]dockerNetwork{"bridge": {Subnets: prefixes("172.17.0.0/16")}}
	for _, tc := range []struct {
		name, routes string
		addresses    []string
		want         string
	}{
		{"private", mainRoute, []string{primary, "fe80::1", "169.254.7.1"}, primary},
		{"public", `{"dst":"0.0.0.0/0","dev":"ens3"}`, []string{"192.0.2.1"}, "192.0.2.1"},
		{"multiple", mainRoute, []string{primary, "10.8.0.8"}, ""},
		{"preferred", `{"dst":"default","dev":"ens3","prefsrc":"10.8.0.7"}`, []string{"10.8.0.8", primary}, primary},
		{"stale", `{"dst":"default","dev":"ens3","prefsrc":"10.8.0.8"}`, []string{primary}, ""},
		{"missing", `{"dst":"10.8.0.0/16","dev":"ens3"}`, []string{primary}, ""},
		{"ambiguous", mainRoute + `,{"dst":"default","dev":"ens4"}`, []string{primary}, ""},
		{"multipath", `{"dst":"default","dev":"ens3","nexthops":[{"dev":"ens4"}]}`, []string{primary}, ""},
		{"unreachable", `{"dst":"default","dev":"ens3","type":"unreachable"}`, []string{primary}, ""},
		{"docker", `{"dst":"default","dev":"docker0"}`, []string{primary}, ""},
		{"bridge", `{"dst":"default","dev":"br-123456abcdef"}`, []string{primary}, ""},
		{"veth", `{"dst":"default","dev":"veth79"}`, []string{primary}, ""},
		{"docker-subnet", mainRoute, []string{"172.17.0.2"}, ""},
		{"invalid", mainRoute, []string{"127.0.0.1", "0.0.0.0", "169.254.0.1", "224.0.0.1", "255.255.255.255", "::1", "2001:db8::1"}, ""},
		{"no-address", mainRoute, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := ipRoutes([]byte("[" + tc.routes + "]"))
			if err != nil {
				t.Fatal(err)
			}
			got := hostAddress(rows, networks, func(dev string) []net.Addr {
				if dev != "ens3" {
					t.Fatalf("不应读取其他接口 %s", dev)
				}
				var addresses []net.Addr
				for _, address := range tc.addresses {
					addresses = append(addresses, &net.IPNet{IP: net.ParseIP(address)})
				}
				return addresses
			})
			if tc.want == "" && got.IsValid() || tc.want != "" && got.String() != tc.want {
				t.Fatalf("宿主地址 %s，期望 %q", got, tc.want)
			}
		})
	}
	t.Setenv("container", "docker")
	if got := detectHostAddress(nil, nil); got != "" {
		t.Fatalf("容器内不应自动选择地址 %s", got)
	}
}

func TestHostAddressWithProcRoutes(t *testing.T) {
	rows, err := procRoutes(`Iface Destination Gateway Flags RefCnt Use Metric Mask
eth0 00000000 0103A8C0 0003 0 0 0 00000000
eth0 0003A8C0 00000000 0001 0 0 0 00FFFFFF`, binary.LittleEndian)
	checkRoutes(t, rows, err, "192.168.3.0/24")
	addr := hostAddress(rows, nil, func(dev string) []net.Addr {
		if dev != "eth0" {
			t.Fatal(dev)
		}
		return []net.Addr{&net.IPNet{IP: net.IPv4(192, 168, 3, 8)}}
	})
	if addr != netip.MustParseAddr("192.168.3.8") {
		t.Fatal(addr)
	}
}

func TestMacBandwidthOverrides(t *testing.T) {
	const services = `{"api":{},"web":{},"bandwidth-executor":{}}`
	const global = "default 192.0.2.1 UGScg en0\n"
	const scoped = "default 192.0.2.2 UGScIg en1\n"
	const preview = `{"services":{"api":{"environment":{"EDO_HOST_ADDRESS":"192.0.2.5","EDO_HOST_NETWORK_PREVIEW":"en0=192.0.2.5"}},"bandwidth-executor":{"scale":0}}}`
	const readOnly = `{"services":{"api":{"environment":{"EDO_HOST_NETWORK_PREVIEW":"="}},"bandwidth-executor":{"scale":0}}}`
	networks := map[string]dockerNetwork{"bridge": {Subnets: prefixes("172.17.0.0/16")}}
	for _, tc := range []struct {
		name, services, routes, address, want string
	}{
		{"global", services, scoped + global, "192.0.2.5", preview},
		{"explicit-address", `{"api":{"environment":{"EDO_HOST_ADDRESS":"198.51.100.1"}},"bandwidth-executor":{}}`, global, "192.0.2.5",
			`{"services":{"api":{"environment":{"EDO_HOST_NETWORK_PREVIEW":"en0=192.0.2.5"}},"bandwidth-executor":{"scale":0}}}`},
		{"scoped-only", services, scoped, "", readOnly},
		{"ambiguous", services, global + "default 192.0.2.2 UGScg en1\n", "", readOnly},
		{"no-address", services, global, "", readOnly},
		{"docker-subnet", services, global, "172.17.0.2", readOnly},
		{"no-api", `{"bandwidth-executor":{}}`, global, "", "{}"},
		{"no-executor", `{"api":{}}`, global, "", "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg project
			if err := json.Unmarshal([]byte(`{"services":`+tc.services+"}"), &cfg); err != nil {
				t.Fatal(err)
			}
			rows, err := macRoutes(tc.routes + "192.0.2 link#4 UCS en0\n")
			checkRoutes(t, rows, err, "192.0.2.0/24")
			changes := composeOverrides(cfg, map[string]overlay{"edo": {}}, func() string { return "" })
			macBandwidthOverrides(changes, cfg, rows, networks, func(dev string) []net.Addr {
				if dev != "en0" || tc.want == "{}" {
					t.Fatalf("不应读取网卡 %s", dev)
				}
				if tc.address == "" {
					return nil
				}
				return []net.Addr{&net.IPNet{IP: net.ParseIP(tc.address)}}
			})
			if changes["networks"] == nil {
				t.Fatal("丢失子网规划")
			}
			delete(changes, "networks")
			data, err := json.Marshal(changes)
			if err != nil || string(data) != tc.want {
				t.Fatalf("出口预览配置 %s，期望 %s，错误 %v", data, tc.want, err)
			}
		})
	}
}

func TestHostAddressOverridesOnlyAPI(t *testing.T) {
	const expected = `{"services":{"api":{"environment":{"EDO_HOST_ADDRESS":"10.8.0.7"}}}}`
	for _, tc := range []struct {
		name, services, detected, want string
		probe                          bool
	}{
		{"no-api", `{"agent":{}}`, "", "{}", false},
		{"admin", `{"api":{"environment":{"EDO_HOST_ADDRESS":"192.0.2.8"}}}`, "", "{}", false},
		{"no-result", `{"api":{}}`, "", "{}", true},
		{"existing", `{"api":{"environment":{"EDO_HOST_ADDRESS":"","OTHER":"test"}},"migrate":{},"web":{}}`, "10.8.0.7", expected, true},
		{"new", `{"api":{}}`, "10.8.0.7", expected, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg project
			if err := json.Unmarshal([]byte(`{"services":`+tc.services+"}"), &cfg); err != nil {
				t.Fatal(err)
			}
			didProbe := false
			changes := composeOverrides(cfg, map[string]overlay{"edo": {}}, func() string {
				didProbe = true
				return tc.detected
			})
			if changes["networks"] == nil || didProbe != tc.probe {
				t.Fatal("网络规划丢失或调用了错误的检测路径")
			}
			delete(changes, "networks")
			data, err := json.Marshal(changes)
			if err != nil || string(data) != tc.want {
				t.Fatalf("临时配置 %s，期望 %s，错误 %v", data, tc.want, err)
			}
		})
	}
}

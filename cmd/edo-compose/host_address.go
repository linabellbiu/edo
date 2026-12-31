package main

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
)

// 仅通过临时覆盖文件向 API 提供宿主机地址，不把完整 Compose 环境写回文件。
func composeOverrides(cfg project, overrides map[string]overlay, detect func() string) map[string]any {
	changes := map[string]any{}
	if len(overrides) > 0 {
		changes["networks"] = overrides
	}
	api, present := cfg.Services["api"]
	if !present || api.Environment.HostAddress != "" {
		return changes
	}
	if addr := detect(); addr != "" {
		changes["services"] = map[string]any{
			"api": map[string]any{"environment": map[string]string{"EDO_HOST_ADDRESS": addr}},
		}
	}
	return changes
}

func detectHostAddress(rows []route, networks map[string]dockerNetwork) string {
	if runtime.GOOS != "linux" || os.Getenv("container") != "" {
		return ""
	}
	for _, path := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			return ""
		}
	}
	if addr := hostAddress(rows, networks, interfaceAddresses); addr.IsValid() {
		return addr.String()
	}
	return ""
}

func interfaceAddresses(dev string) []net.Addr {
	iface, err := net.InterfaceByName(dev)
	if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
		return nil
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return nil
	}
	return addresses
}

// 只认默认出口网卡实际持有的 IPv4。多条默认路由或多个地址无法消歧时留空，
// 由管理员指定；允许私网地址，不推断 NAT 映射，也不向外部地址发包。
func hostAddress(rows []route, networks map[string]dockerNetwork, lookup func(string) []net.Addr) netip.Addr {
	var selected route
	for _, row := range rows {
		if row.prefix.Bits() != 0 {
			continue
		}
		if selected.prefix.IsValid() {
			return netip.Addr{}
		}
		selected = row
	}
	dev := selected.dev
	if dev == "" || dev == "lo" || dockerBridge.MatchString(dev) || strings.HasPrefix(dev, "veth") {
		return netip.Addr{}
	}
	var result netip.Addr
	for _, value := range lookup(dev) {
		ip, ok := value.(*net.IPNet)
		if !ok {
			continue
		}
		addr, _ := netip.AddrFromSlice(ip.IP)
		addr = addr.Unmap()
		if !addr.Is4() || !addr.IsGlobalUnicast() || addr.As4()[0] == 0 || addr.As4()[0] >= 240 {
			continue
		}
		if selected.source != "" && addr.String() != selected.source {
			continue
		}
		if result.IsValid() && result != addr {
			return netip.Addr{}
		}
		result = addr
	}
	for _, network := range networks {
		for _, subnet := range network.Subnets {
			if subnet.Contains(result) {
				return netip.Addr{}
			}
		}
	}
	return result
}

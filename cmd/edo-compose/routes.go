package main

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

type route struct {
	dev    string
	prefix netip.Prefix
	kind   string
	source string
}

func hostRoutes(read reader) ([]route, error) {
	var rows []route
	var err error
	switch runtime.GOOS {
	case "darwin":
		data, readErr := read("读取本机路由", "netstat", "-rn", "-f", "inet")
		if readErr != nil {
			return nil, readErr
		}
		rows, err = macRoutes(string(data))
	case "linux":
		if _, lookupErr := exec.LookPath("ip"); errors.Is(lookupErr, exec.ErrNotFound) {
			data, readErr := os.ReadFile("/proc/net/route")
			if readErr != nil {
				return nil, fmt.Errorf("读取本机路由失败：%w", readErr)
			}
			rows, err = procRoutes(string(data), binary.NativeEndian)
		} else {
			data, readErr := read("读取本机路由", "ip", "-j", "-4", "route", "show", "table", "all")
			if readErr != nil {
				return nil, readErr
			}
			rows, err = ipRoutes(data)
		}
	default:
		return nil, errors.New("自动选择子网仅支持 macOS 和 Linux")
	}
	if err != nil {
		return nil, fmt.Errorf("无法完整读取本机 IPv4 路由：%w", err)
	}
	return rows, nil
}

// BSD netstat 将网络缩写为 10、172.16/12 或 192.168.1。Linux 单个主机地址省略 /32。
func routePrefix(value string, bsd bool) (netip.Prefix, error) {
	addr, mask, hasMask := strings.Cut(value, "/")
	n := strings.Count(addr, ".")
	if bsd && n < 3 {
		addr += strings.Repeat(".0", 3-n)
		if !hasMask {
			mask = strconv.Itoa((n + 1) * 8)
		}
	} else if !hasMask {
		mask = "32"
	}
	p, err := netip.ParsePrefix(addr + "/" + mask)
	if err != nil || !p.Addr().Is4() {
		return netip.Prefix{}, errors.New("IPv4 路由格式错误")
	}
	return p.Masked(), nil
}

func macRoutes(text string) ([]route, error) {
	var rows []route
	for line := range strings.Lines(text) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "Routing", "Internet:", "Destination":
			continue
		}
		if len(fields) < 4 {
			return nil, errors.New("路由记录不完整")
		}
		if fields[0] == "default" {
			fields[0] = "0.0.0.0/0"
		}
		p, err := routePrefix(fields[0], true)
		if err != nil {
			return nil, err
		}
		// I 表示只对指定接口生效，不可用作全局默认出口。其他路由仍参与子网避让。
		if p.Bits() == 0 && strings.Contains(fields[2], "I") {
			continue
		}
		rows = append(rows, route{dev: fields[3], prefix: p, kind: "other"})
	}
	return rows, nil
}

func ipRoutes(data []byte) ([]route, error) {
	var table []struct {
		Dst, Dev, Type, PrefSrc          string
		Protocol, Gateway, Via, Nexthops json.RawMessage
	}
	if err := json.Unmarshal(data, &table); err != nil {
		return nil, err
	}
	var rows []route
	for _, r := range table {
		if r.Dst == "default" {
			// 保留出口接口供地址识别使用，子网规划仍跳过所有 /0。
			r.Dst = "0.0.0.0/0"
		}
		p, err := routePrefix(r.Dst, false)
		if err != nil {
			return nil, err
		}
		kind := cmp.Or(r.Type, "unicast")
		if (r.Protocol != nil && string(r.Protocol) != `"kernel"`) || r.Gateway != nil || r.Via != nil || r.Nexthops != nil {
			kind = "other"
		}
		if p.Bits() == 0 && (r.Nexthops != nil || (r.Type != "" && r.Type != "unicast")) {
			r.Dev = ""
		}
		rows = append(rows, route{dev: r.Dev, prefix: p, kind: kind, source: r.PrefSrc})
	}
	return rows, nil
}

// 没有 ip 命令的精简 Linux 才使用 /proc，字段是宿主机字节序。
func procRoutes(data string, order binary.ByteOrder) ([]route, error) {
	var rows []route
	for line := range strings.Lines(data) {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "Iface" {
			continue
		}
		if len(fields) < 8 {
			return nil, errors.New("路由记录不完整")
		}
		var values [4]uint32
		for i, idx := range []int{1, 2, 3, 7} {
			n, err := strconv.ParseUint(fields[idx], 16, 32)
			if err != nil || idx != 3 && len(fields[idx]) != 8 {
				return nil, errors.New("路由记录格式错误")
			}
			values[i] = uint32(n)
		}
		var address, netmask [4]byte
		order.PutUint32(address[:], values[0])
		order.PutUint32(netmask[:], values[3])
		addr := netip.AddrFrom4(address)
		mask := binary.BigEndian.Uint32(netmask[:])
		size := bits.LeadingZeros32(^mask)
		if bits.OnesCount32(mask) != size {
			return nil, errors.New("路由掩码不连续")
		}
		kind := "unicast"
		if values[1] != 0 || values[2]&2 != 0 {
			kind = "other"
		}
		dev := fields[0]
		if size == 0 && (values[2]&1 == 0 || values[2]&0x200 != 0) { // 未启用或拒绝路由
			dev = ""
		}
		rows = append(rows, route{dev: dev, prefix: netip.PrefixFrom(addr, size).Masked(), kind: kind})
	}
	return rows, nil
}

var dockerBridge = regexp.MustCompile(`^(docker0|br-[0-9a-f]{12})$`)

func filterRoutes(rows []route) []netip.Prefix {
	// 只排除 Docker 网桥本身的直连路由，其子网由 IPAM 计入。经网桥转发的静态路由仍须避开。
	bridges := map[string][]netip.Prefix{}
	for _, r := range rows {
		if r.kind == "unicast" && r.prefix.Bits() > 0 && dockerBridge.MatchString(r.dev) {
			bridges[r.dev] = append(bridges[r.dev], r.prefix)
		}
	}
	byDev := map[string]map[netip.Prefix]bool{}
	for _, r := range rows {
		if r.prefix.Bits() == 0 {
			continue
		}
		if (r.kind == "unicast" || r.kind == "local" || r.kind == "broadcast") && slices.ContainsFunc(bridges[r.dev], func(p netip.Prefix) bool {
			return p.Bits() <= r.prefix.Bits() && p.Contains(r.prefix.Addr())
		}) {
			continue
		}
		if byDev[r.dev] == nil {
			byDev[r.dev] = map[netip.Prefix]bool{}
		}
		byDev[r.dev][r.prefix] = true
	}
	// VPN 可能用两个半区或从 1.0.0.0 开始的连续前缀接管默认流量。
	// 只消除同一接口上的完整组合，保留更具体的内网路由。
	half := []netip.Prefix{netip.MustParsePrefix("0.0.0.0/1"), netip.MustParsePrefix("128.0.0.0/1")}
	var split []netip.Prefix
	for i := range 8 {
		split = append(split, netip.PrefixFrom(netip.AddrFrom4([4]byte{1 << i}), 8-i))
	}
	var out []netip.Prefix
	for dev, set := range byDev {
		if dev != "" {
			remove := []netip.Prefix{}
			for _, group := range [][]netip.Prefix{half, split} {
				if !slices.ContainsFunc(group, func(p netip.Prefix) bool { return !set[p] }) {
					remove = append(remove, group...)
				}
			}
			for _, p := range remove {
				delete(set, p)
			}
		}
		for p := range set {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		return cmp.Or(a.Addr().Compare(b.Addr()), cmp.Compare(a.Bits(), b.Bits()))
	})
	return slices.Compact(out)
}

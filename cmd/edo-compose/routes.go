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
}

func hostRoutes(read reader) ([]netip.Prefix, error) {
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
	routes := filterRoutes(rows)
	if len(routes) == 0 {
		return nil, errors.New("未找到本机非默认 IPv4 路由，无法安全选择子网")
	}
	return routes, nil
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
		case "Routing", "Internet:", "Destination", "default":
			continue
		}
		if len(fields) < 4 {
			return nil, errors.New("路由记录不完整")
		}
		p, err := routePrefix(fields[0], true)
		if err != nil {
			return nil, err
		}
		rows = append(rows, route{fields[3], p, "other"})
	}
	return rows, nil
}

func ipRoutes(data []byte) ([]route, error) {
	var table []struct {
		Dst, Dev, Type                   string
		Protocol, Gateway, Via, Nexthops json.RawMessage
	}
	if err := json.Unmarshal(data, &table); err != nil {
		return nil, err
	}
	var rows []route
	for _, r := range table {
		if r.Dst == "default" {
			continue
		}
		p, err := routePrefix(r.Dst, false)
		if err != nil {
			return nil, err
		}
		kind := cmp.Or(r.Type, "unicast")
		if (r.Protocol != nil && string(r.Protocol) != `"kernel"`) || r.Gateway != nil || r.Via != nil || r.Nexthops != nil {
			kind = "other"
		}
		rows = append(rows, route{r.Dev, p, kind})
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
		rows = append(rows, route{fields[0], netip.PrefixFrom(addr, size).Masked(), kind})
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

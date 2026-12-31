package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

const marker = "io.edo.auto-subnet"

type networkSpec struct {
	Name, Driver string
	External     bool
	EnableIPv4   *bool `json:"enable_ipv4"`
	IPAM         struct{ Config []struct{ Subnet string } }
}

type project struct {
	Name     string
	Networks map[string]networkSpec
	Services map[string]struct {
		Environment struct {
			HostAddress string `json:"EDO_HOST_ADDRESS"`
		}
	}
}

type dockerNetwork struct {
	Project, Key, Marker string
	Subnets              []netip.Prefix
}

type overlay struct {
	Labels map[string]string `json:"labels"`
	IPAM   *ipamConfig       `json:"ipam,omitempty"`
}

type ipamConfig struct {
	Config []map[string]string `json:"config"`
}

func managed(p netip.Prefix, explicit bool) overlay {
	data := overlay{Labels: map[string]string{marker: p.String()}}
	if !explicit {
		data.IPAM = &ipamConfig{Config: []map[string]string{{"subnet": p.String()}}}
	}
	return data
}

var private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
}

// 在私网地址空间的 /24 槽位上排除所有重叠前缀。即使 /32 的路由也占用一整格。
func choose(name string, blocked []netip.Prefix) (netip.Prefix, error) {
	var free []uint32
	for _, pool := range private {
		a := pool.Addr().As4()
		base := binary.BigEndian.Uint32(a[:]) >> 8
		used := make([]bool, 1<<(24-pool.Bits()))
		for _, p := range blocked {
			if !p.Overlaps(pool) {
				continue
			}
			b := p.Addr().As4()
			start := binary.BigEndian.Uint32(b[:]) >> 8
			end := start + (1 << max(0, 24-p.Bits()))
			for i := max(base, start); i < min(end, base+uint32(len(used))); i++ {
				used[i-base] = true
			}
		}
		for i, taken := range used {
			if !taken {
				free = append(free, base+uint32(i))
			}
		}
	}
	if len(free) == 0 {
		return netip.Prefix{}, errors.New("没有与当前路由和容器网络错开的私有子网，已停止启动")
	}
	// 保留既有按网络名分散选择的次序，最终由 Docker IPAM 仲裁并发创建。
	index := 0
	for _, b := range sha256.Sum256([]byte(name)) {
		index = (index*256 + int(b)) % len(free)
	}
	addr := [4]byte{}
	binary.BigEndian.PutUint32(addr[:], free[index]<<8)
	return netip.PrefixFrom(netip.AddrFrom4(addr), 24), nil
}

func conflict(name string, p netip.Prefix, routes []netip.Prefix) string {
	var best netip.Prefix
	for _, r := range routes {
		if p.Overlaps(r) && (!best.IsValid() || r.Bits() > best.Bits()) {
			best = r
		}
	}
	if best.IsValid() {
		return fmt.Sprintf("Docker 网络 %s（%s）与主机路由 %s 重叠", name, p, best)
	}
	return ""
}

func parseCIDR(raw string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(raw)
	if err != nil {
		return netip.Prefix{}, errors.New("Docker 网络子网格式异常")
	}
	return p.Masked(), nil
}

func plan(cfg project, routes []netip.Prefix, existing map[string]dockerNetwork) (map[string]overlay, []string, error) {
	if cfg.Name == "" {
		return nil, nil, errors.New("无法读取 Compose 项目名")
	}
	owned := map[string]bool{}
	for _, spec := range cfg.Networks {
		owned[spec.Name] = true
	}
	var report []string
	blocked := slices.Clone(routes)
	for _, name := range slices.Sorted(maps.Keys(existing)) {
		for _, p := range existing[name].Subnets {
			blocked = append(blocked, p)
			if !owned[name] {
				if msg := conflict(name, p, routes); msg != "" {
					report = append(report, msg+"，可能影响局域网访问。")
				}
			}
		}
	}
	overrides := map[string]overlay{}
	var pending []string
	for _, key := range []string{"edo", "edo-builder"} {
		spec := cfg.Networks[key]
		name := spec.Name
		if name == "" || cfg.Networks["edo"].Name == cfg.Networks["edo-builder"].Name {
			return nil, nil, errors.New("请核对 EDO 应用和构建器网络配置")
		}
		var desired []netip.Prefix
		for _, entry := range spec.IPAM.Config {
			if entry.Subnet == "" {
				continue
			}
			p, err := parseCIDR(entry.Subnet)
			if err != nil {
				return nil, nil, err
			}
			if p.Addr().Is4() {
				desired = append(desired, p)
			}
		}
		if n, ok := existing[name]; ok {
			if !spec.External && (n.Project != cfg.Name || n.Key != key) {
				return nil, nil, fmt.Errorf("同名网络 %s 不属于当前项目，已停止启动", name)
			}
			if len(desired) > 0 && (len(n.Subnets) != len(desired) || slices.ContainsFunc(desired, func(p netip.Prefix) bool { return !slices.Contains(n.Subnets, p) })) {
				return nil, nil, fmt.Errorf("网络 %s 的现有子网与配置不一致，未重建网络", name)
			}
			var subnets []string
			for _, p := range n.Subnets {
				if msg := conflict(name, p, routes); msg != "" {
					return nil, nil, errors.New(msg + "，已保留原网络并停止启动")
				}
				subnets = append(subnets, p.String())
			}
			if !spec.External && n.Marker != "" {
				if len(subnets) != 1 || subnets[0] != n.Marker {
					return nil, nil, fmt.Errorf("网络 %s 的实际子网与创建记录不一致，未重建网络", name)
				}
				overrides[key] = managed(n.Subnets[0], len(desired) > 0)
			}
			report = append(report, fmt.Sprintf("沿用 %s（%s）", name, cmp.Or(strings.Join(subnets, "、"), "无 IPv4 子网")))
			continue
		}
		if spec.External {
			return nil, nil, fmt.Errorf("找不到外部网络 %s，请核对网络配置", name)
		}
		if len(desired) == 0 {
			if cmp.Or(spec.Driver, "bridge") != "bridge" || len(spec.IPAM.Config) != 0 || (spec.EnableIPv4 != nil && !*spec.EnableIPv4) {
				return nil, nil, fmt.Errorf("网络 %s 使用自定义配置，请明确指定子网", name)
			}
			pending = append(pending, key)
		}
		for _, p := range desired {
			if i := slices.IndexFunc(blocked, p.Overlaps); i >= 0 {
				return nil, nil, fmt.Errorf("指定子网 %s（%s）与已有网段 %s 重叠", name, p, blocked[i])
			}
			blocked = append(blocked, p)
			report = append(report, fmt.Sprintf("指定 %s（%s）", name, p))
		}
	}
	// 先登记两个网络中显式指定的子网，再分配余下的子网。
	for _, key := range pending {
		name := cfg.Networks[key].Name
		p, err := choose(name, blocked)
		if err != nil {
			return nil, nil, err
		}
		blocked = append(blocked, p)
		overrides[key] = managed(p, false)
		report = append(report, fmt.Sprintf("新建 %s 选用 %s", name, p))
	}
	return overrides, report, nil
}

// 只提取网络规划所需的三个标签，避免将其他项目的配置写入日志。
const networkFormat = `{"name":{{json .Name}},{{with .Labels}}"project":{{json (index . "com.docker.compose.project")}},"key":{{json (index . "com.docker.compose.network")}},"marker":{{json (index . "io.edo.auto-subnet")}},{{end}}"config":{{json .IPAM.Config}}}`

func dockerNetworks(read reader, endpoint string) (map[string]dockerNetwork, error) {
	data, err := read("读取 Docker 网络列表", "docker", "--host", endpoint, "network", "ls", "--quiet", "--no-trunc")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(data))
	if len(ids) == 0 {
		return nil, errors.New("未找到 Docker 网络，无法安全选择子网")
	}
	args := append([]string{"--host", endpoint, "network", "inspect", "--format", networkFormat}, ids...)
	raw, err := read("读取 Docker 子网", "docker", args...)
	if err != nil {
		return nil, err
	}
	result := map[string]dockerNetwork{}
	for line := range strings.Lines(string(raw)) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var item struct {
			Name, Project, Key, Marker string
			Config                     []struct{ Subnet string }
		}
		if err := json.Unmarshal([]byte(line), &item); err != nil || item.Name == "" {
			return nil, errors.New("无法解析 Docker 网络信息")
		}
		if _, dup := result[item.Name]; dup {
			return nil, errors.New("Docker 网络名称不唯一")
		}
		n := dockerNetwork{Project: item.Project, Key: item.Key, Marker: item.Marker}
		for _, entry := range item.Config {
			p, err := parseCIDR(entry.Subnet)
			if err != nil {
				return nil, err
			}
			if p.Addr().Is4() {
				n.Subnets = append(n.Subnets, p)
			}
		}
		result[item.Name] = n
	}
	if len(result) != len(ids) {
		return nil, errors.New("Docker 网络列表不完整，请重新检查")
	}
	return result, nil
}

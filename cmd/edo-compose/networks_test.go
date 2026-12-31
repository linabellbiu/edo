package main

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func testProject() project {
	return project{Name: "qa", Networks: map[string]networkSpec{
		"edo": {Name: "qa_edo"}, "edo-builder": {Name: "qa_edo-builder"},
	}}
}

func TestDynamicNetworkAllocation(t *testing.T) {
	cfg := testProject()
	routes := prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.64.0/18")
	existing := map[string]dockerNetwork{"busy": {Subnets: prefixes("192.168.128.0/17")}}
	result, _, err := plan(cfg, routes, existing)
	if err != nil || len(result) != 2 {
		t.Fatal(result, err)
	}
	first := result["edo"].Labels[marker]
	if first == result["edo-builder"].Labels[marker] {
		t.Fatal("两个网络重复")
	}
	for _, data := range result {
		p := netip.MustParsePrefix(data.Labels[marker])
		if p.Bits() != 24 || !netip.MustParsePrefix("192.168.0.0/18").Contains(p.Addr()) {
			t.Fatal(p)
		}
	}
	routes = append(routes, netip.PrefixFrom(netip.MustParsePrefix(first).Addr().Next(), 32))
	changed, _, err := plan(cfg, routes, existing)
	if err != nil || len(changed) != 2 {
		t.Fatal(err)
	}
	for _, data := range changed {
		if data.Labels[marker] == first {
			t.Fatal("没有排除新的主机路由")
		}
	}
	if _, err := choose("qa", private); err == nil {
		t.Fatal("私有网段已用完，应报错")
	}
}

func TestExistingNetworksAndOwnership(t *testing.T) {
	cfg := testProject()
	n := dockerNetwork{Project: "qa", Key: "edo", Subnets: prefixes("192.168.0.0/20")}
	existing := map[string]dockerNetwork{"qa_edo": n}
	_, _, err := plan(cfg, prefixes("192.168.3.0/24"), existing)
	if err == nil || !strings.Contains(err.Error(), "qa_edo（192.168.0.0/20）与主机路由 192.168.3.0/24") {
		t.Fatal(err)
	}
	result, _, err := plan(cfg, nil, existing)
	if _, ok := result["edo"]; err != nil || ok {
		t.Fatal("不得改写已有普通网络", err)
	}
	n.Marker = n.Subnets[0].String()
	existing["qa_edo"] = n
	result, _, err = plan(cfg, nil, existing)
	if err != nil || result["edo"].IPAM.Config[0]["subnet"] != n.Marker {
		t.Fatal(result, err)
	}
	n.Subnets = prefixes("10.1.0.0/24")
	existing["qa_edo"] = n
	if _, _, err := plan(cfg, nil, existing); err == nil || !strings.Contains(err.Error(), "创建记录") {
		t.Fatal(err)
	}
	n.Project = "other"
	existing["qa_edo"] = n
	if _, _, err := plan(cfg, nil, existing); err == nil || !strings.Contains(err.Error(), "不属于") {
		t.Fatal(err)
	}
}

func TestManualAndExternalNetworks(t *testing.T) {
	cfg := testProject()
	var manual networkSpec
	if err := json.Unmarshal([]byte(`{"name":"qa_edo","ipam":{"config":[{"subnet":"10.33.0.0/16"}]}}`), &manual); err != nil {
		t.Fatal(err)
	}
	cfg.Networks["edo"] = manual
	if _, _, err := plan(cfg, prefixes("10.33.3.0/24"), nil); err == nil || !strings.Contains(err.Error(), "10.33.3.0/24") {
		t.Fatal(err)
	}
	cfg.Networks["edo-builder"] = networkSpec{Name: "external", External: true}
	if _, _, err := plan(cfg, nil, nil); err == nil || !strings.Contains(err.Error(), "外部网络") {
		t.Fatal(err)
	}
	existing := map[string]dockerNetwork{"external": {Subnets: prefixes("10.34.0.0/16")}}
	result, _, err := plan(cfg, nil, existing)
	if err != nil || len(result) != 0 {
		t.Fatal(result, err)
	}
	n := dockerNetwork{Project: "qa", Key: "edo", Subnets: prefixes("10.33.0.0/16"), Marker: "10.33.0.0/16"}
	existing["qa_edo"] = n
	result, _, err = plan(cfg, nil, existing)
	if err != nil || result["edo"].IPAM != nil || result["edo"].Labels[marker] != n.Marker {
		t.Fatal("已有显式子网不应重复注入 IPAM", result, err)
	}
	n.Subnets = prefixes("10.99.0.0/16")
	existing["qa_edo"] = n
	if _, _, err := plan(cfg, nil, existing); err == nil || !strings.Contains(err.Error(), "配置不一致") {
		t.Fatal(err)
	}
}

func TestComposeOptionsAndOverlayLifecycle(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DOCKER_HOST", "unix:///local.sock")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "ip"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{"--project-name=qa", "-f", "test dir/app.yml", "--env-file", "qa.env", "up", "-d"}
	flags, action, err := splitArgs(args)
	if err != nil || !slices.Equal(flags, []string{"--project-name", "qa", "-f", "test dir/app.yml", "--env-file", "qa.env"}) || !slices.Equal(action, []string{"up", "-d"}) {
		t.Fatal(flags, action, err)
	}
	for _, bad := range [][]string{{"-f", "-", "up"}, {"--file=-", "up"}, {"--env-file"}, {"--other", "x", "up"}, nil} {
		if _, _, err := splitArgs(bad); err == nil {
			t.Errorf("应拒绝 %v", bad)
		}
	}
	read := func(_ string, name string, args ...string) ([]byte, error) {
		switch {
		case name == "ip":
			return []byte(`[{"dst":"10.5.0.0/16","dev":"eth0"}]`), nil
		case name == "netstat":
			return []byte("10.5 link#1 UCS en0"), nil
		case slices.Contains(args, "ls"):
			return []byte("a"), nil
		case slices.Contains(args, "inspect"):
			return []byte(`{"name":"host"}`), nil
		case slices.Contains(args, "config"):
			cfg := testProject()
			if err := json.Unmarshal([]byte(`{"services":{"api":{},"bandwidth-executor":{}}}`), &cfg); err != nil {
				t.Fatal(err)
			}
			return json.Marshal(cfg)
		default:
			t.Fatalf("意外命令 %q", args)
			return nil, nil
		}
	}
	var file string
	err = run(args, read, func(got []string) error {
		file = got[len(got)-3]
		want := append([]string{"--host", "unix:///local.sock", "compose"}, flags...)
		want = append(want, "-f", file, "up", "-d")
		if !slices.Equal(got, want) {
			t.Fatal(got)
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var cfg project
		if err := json.Unmarshal(raw, &cfg); err != nil || len(cfg.Networks) != 2 || len(cfg.Networks["edo"].IPAM.Config) != 1 {
			t.Fatal(err, string(raw))
		}
		for _, field := range []string{`"EDO_HOST_NETWORK_PREVIEW":"="`, `"bandwidth-executor":{"scale":0}`} {
			if strings.Contains(string(raw), field) != (runtime.GOOS == "darwin") {
				t.Fatalf("启动工具未按平台处理宿主网卡 %s", raw)
			}
		}
		return nil
	})
	if err != nil || file == "" {
		t.Fatal(err)
	}
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("临时文件未清理")
	}
}

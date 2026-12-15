package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func prefixes(values ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range values {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func checkRoutes(t *testing.T, rows []route, err error, want ...string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if got := filterRoutes(rows); !slices.Equal(got, prefixes(want...)) {
		t.Fatalf("路由不匹配：%v，期望 %v", got, want)
	}
}

func TestMacRoutes(t *testing.T) {
	rows, err := macRoutes(`Routing tables
Internet:
Destination Gateway Flags Netif Expire
default 192.168.3.1 UGScg en0
10 link#16 UCS utun1
172.16/12 link#16 UCS utun1
192.168.3 link#4 UCS en0
192.168.3.40 link#4 UHLWI en0 60
`)
	checkRoutes(t, rows, err, "10.0.0.0/8", "172.16.0.0/12", "192.168.3.0/24", "192.168.3.40/32")
	for _, bad := range []string{"10 link#1", "1.2.3.999 link#2 UCS en1"} {
		if _, err := macRoutes(bad); err == nil {
			t.Errorf("接受了错误的路由 %q", bad)
		}
	}
}

func TestSplitDefaultsRequireCompleteSetOnOneInterface(t *testing.T) {
	for _, group := range [][]string{{"0/1", "128/1"}, {"1/8", "2/7", "4/6", "8/5", "16/4", "32/3", "64/2", "128/1"}} {
		var lines []string
		for _, dest := range group {
			lines = append(lines, dest+" link#7 UCS utun7")
		}
		rows, err := macRoutes(strings.Join(lines, "\n") + "\n10/8 link#7 UCS utun7\n10.20.30 link#7 UCS utun7")
		checkRoutes(t, rows, err, "10.0.0.0/8", "10.20.30.0/24")
		lines[len(lines)-1] = "128/1 link#5 UCS utun5"
		rows, err = macRoutes(strings.Join(lines, "\n"))
		if err != nil || len(filterRoutes(rows)) != len(group) {
			t.Fatalf("误删不同接口的路由 %v: %v", group, err)
		}
	}
}

func TestLinuxBridgeAndVPNRoutes(t *testing.T) {
	rows, err := ipRoutes([]byte(`[
 {"dst":"default","dev":"eth0"},
 {"dst":"0.0.0.0/0","dev":"eth0"},
 {"dst":"0.0.0.0/1","dev":"tun0"},
 {"dst":"128.0.0.0/1","dev":"tun0"},
 {"dst":"10.0.0.0/8","dev":"tun0","table":100},
 {"dst":"172.17.0.0/16","dev":"docker0","protocol":"kernel"},
 {"dst":"172.17.0.1","dev":"docker0","type":"local"},
 {"dst":"172.18.0.0/16","dev":"br-123456abcdef","scope":"link"},
 {"dst":"172.18.255.255","dev":"br-123456abcdef","type":"broadcast"},
 {"dst":"172.19.0.1","dev":"br-123456abcdef","type":"local"},
 {"dst":"172.20.0.0/16","dev":"br-123456abcdef","protocol":"static"},
 {"dst":"172.21.0.0/16","dev":"br-123456abcdef","gateway":"172.18.0.2"},
 {"dst":"172.22.0.0/16","dev":"br-office"},
 {"dst":"192.168.3.0/24","dev":"eth0"}
]`))
	checkRoutes(t, rows, err, "10.0.0.0/8", "172.19.0.1/32", "172.20.0.0/16", "172.21.0.0/16", "172.22.0.0/16", "192.168.3.0/24")
	for _, text := range []string{"", "[]", `[{"dst":"default"}]`, `[{"dst":"10.0.0.0/8"},{}]`} {
		rows, err = ipRoutes([]byte(text))
		if err == nil && len(filterRoutes(rows)) > 0 {
			t.Fatalf("错误路由不应可用：%q", text)
		}
	}
}

func TestProcFallbackRoutes(t *testing.T) {
	rows, err := procRoutes(`Iface Destination Gateway Flags RefCnt Use Metric Mask
eth0 00000000 0103A8C0 0003 0 0 0 00000000
eth0 0003A8C0 00000000 0001 0 0 0 00FFFFFF
docker0 000011AC 00000000 0001 0 0 0 0000FFFF
docker0 000012AC 010011AC 0003 0 0 0 0000FFFF`, binary.LittleEndian)
	checkRoutes(t, rows, err, "172.18.0.0/16", "192.168.3.0/24")
	if _, err = procRoutes("eth0 0003A8C0 00000000 0001 0 0 0 FF00FFFF", binary.LittleEndian); err == nil {
		t.Fatal("掩码不连续应报错")
	}
}

func TestLocalDockerEndpointAndBatchInspect(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	const socket = "unix:///home/user/.docker/run/docker.sock"
	var calls [][]string
	read := func(_ string, name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		switch len(calls) {
		case 1:
			return []byte(socket + "\n"), nil
		case 2:
			return []byte("a\nb\nc\n"), nil
		case 3:
			return []byte(`{"name":"qa","project":"qa","key":"edo","marker":"10.0.0.0/24","config":[{"Subnet":"10.0.0.0/24"},{"Subnet":"fd00::/64"},{"Subnet":"10.0.2.0/24"}]}
{"name":"host","config":null}
{"name":"other","project":"other","key":"default","marker":null}`), nil
		}
		return nil, errors.New("重复读取 Docker")
	}
	host, err := localEndpoint(read)
	if err != nil || host != socket {
		t.Fatal(host, err)
	}
	got, err := dockerNetworks(read, host)
	want := map[string]dockerNetwork{
		"qa":   {Project: "qa", Key: "edo", Marker: "10.0.0.0/24", Subnets: prefixes("10.0.0.0/24", "10.0.2.0/24")},
		"host": {}, "other": {Project: "other", Key: "default"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("网络快照有误：%v，%v", got, err)
	}
	if len(calls) != 3 || !slices.Equal(calls[1][:4], []string{"docker", "--host", socket, "network"}) ||
		!slices.Equal(calls[2], []string{"docker", "--host", socket, "network", "inspect", "--format", networkFormat, "a", "b", "c"}) {
		t.Fatal(calls)
	}
}

func TestRemoteContextRejectedBeforeNetworkListing(t *testing.T) {
	for _, explicitContext := range []bool{false, true} {
		t.Setenv("DOCKER_HOST", "tcp://remote:1234")
		t.Setenv("DOCKER_CONTEXT", "")
		if explicitContext {
			t.Setenv("DOCKER_CONTEXT", "remote")
			t.Setenv("DOCKER_HOST", "unix:///local.sock")
		}
		calls := 0
		err := run([]string{"up", "-d"}, func(_ string, name string, args ...string) ([]byte, error) {
			calls++
			if name != "docker" || args[0] != "context" {
				t.Fatal(name, args)
			}
			return []byte("ssh://remote"), nil
		}, func([]string) error { t.Fatal("不得启动远程 Docker"); return nil })
		if err == nil || !strings.Contains(err.Error(), "本机 Docker") || (calls == 1) != explicitContext {
			t.Fatal(err, calls)
		}
	}
}

func TestNetworkReadFailsClosed(t *testing.T) {
	for _, row := range [][2]string{
		{"", ""}, {"a b", `{"name":"a"}`}, {"a", `{"name":"a","config":[{"Subnet":"bad"}]}`}, {"a", "not json"}, {"a b", "{\"name\":\"a\"}\n{\"name\":\"a\"}"},
	} {
		n, err := dockerNetworks(func(_ string, _ string, args ...string) ([]byte, error) {
			if slices.Contains(args, "ls") {
				return []byte(row[0]), nil
			}
			return []byte(row[1]), nil
		}, "unix:///local.sock")
		if err == nil || n != nil {
			t.Fatalf("不应使用部分结果：%v，%v", row, n)
		}
	}
	t.Setenv("DOCKER_HOST", "unix:///local.sock")
	t.Setenv("DOCKER_CONTEXT", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ip"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	failure := errors.New("未获准读取路由")
	fail := func(_ string, name string, args ...string) ([]byte, error) {
		if name == "ip" && !slices.Equal(args, []string{"-j", "-4", "route", "show", "table", "all"}) {
			t.Fatal(args)
		}
		if name != "ip" && name != "netstat" {
			t.Fatal("读取路由失败后不应继续")
		}
		return nil, failure
	}
	var invoked bool
	invoke := func(args []string) error { invoked = true; return nil }
	if err := run([]string{"up", "-d"}, fail, invoke); !errors.Is(err, failure) || invoked {
		t.Fatal(err, invoked)
	}
	if err := run([]string{"logs"}, fail, invoke); err != nil || !invoked {
		t.Fatal(err, invoked)
	}
}

func TestCommandErrorDoesNotPrintArgsOrOutput(t *testing.T) {
	_, err := readCommand("检查退出状态", "sh", "-c", "echo secret >&2; exit 7")
	if err == nil || strings.Contains(fmt.Sprint(err), "secret") {
		t.Fatal(err)
	}
}

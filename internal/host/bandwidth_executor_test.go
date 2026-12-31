package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 使用临时 Unix 套接字和受控处理器。用例不会访问真实执行器或修改运行测试的主机。
func testBandwidthSocket(t *testing.T, run func(context.Context, bandwidthOperation) (bandwidthResult, error)) string {
	t.Helper()
	t.Chdir(t.TempDir())
	const path = "agent.sock"
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serveBandwidthExecutor(ctx, listener, run) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return path
}

func TestBandwidthExecutorShapingLifecycle(t *testing.T) {
	testBandwidthShapingLifecycle(t, true)
}

func TestBandwidthExecutorDetect(t *testing.T) {
	path := testBandwidthSocket(t, func(_ context.Context, op bandwidthOperation) (bandwidthResult, error) {
		switch op.Interface {
		case "eth1":
			return bandwidthResult{Interface: op.Interface, Address: "invalid"}, nil
		case "eth2":
			return bandwidthResult{Interface: op.Interface, Bytes: 100}, nil
		case "eth3":
			return bandwidthResult{Interface: op.Interface, Identity: bandwidthTestOwner + ":123"}, nil
		case "eth4":
			return bandwidthResult{}, ErrBandwidthExecutor
		default:
			return bandwidthResult{Interface: "eth0", Address: "192.0.2.4"}, nil
		}
	})
	op := bandwidthOperation{Action: "detect"}
	got, err := callBandwidthExecutor(t.Context(), path, op)
	if err != nil || got.Interface != "eth0" || got.Address != "192.0.2.4" {
		t.Fatalf("网卡识别错误 %+v %v", got, err)
	}
	for _, device := range []string{"eth1", "eth2", "eth3", "eth4"} {
		op.Interface = device
		if result, err := callBandwidthExecutor(t.Context(), path, op); !errors.Is(err, ErrBandwidthExecutor) || result != (bandwidthResult{}) {
			t.Fatal("畸形响应或不支持的虚拟机不能提供网卡信息")
		}
	}
}

func TestBandwidthExecutorKernel(t *testing.T) {
	for _, release := range []string{"", "6.12.54-linuxkit\n", "5.15.146.1-microsoft-standard-WSL2", "6.1.13-Docker-Desktop"} {
		if bandwidthKernelSupported(release) {
			t.Fatalf("不应把 %s 的虚拟网卡当作宿主网卡", release)
		}
	}
	for _, release := range []string{"6.1.0-26-amd64", "6.8.0-35-generic\n", "6.1.9-azure"} {
		if !bandwidthKernelSupported(release) {
			t.Fatalf("应支持 Linux 内核 %s", release)
		}
	}
}

func TestBandwidthExecutorRoundTrip(t *testing.T) {
	const id = bandwidthTestOwner + ":4026531992"
	path := testBandwidthSocket(t, func(ctx context.Context, op bandwidthOperation) (bandwidthResult, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("没有执行截止时间")
		}
		switch op.Action {
		case "sample":
			return bandwidthResult{Interface: "eth0", Identity: id, Bytes: ^uint64(0)}, nil
		case "probe":
			return bandwidthResult{Interface: "unexpected"}, nil
		case "apply":
			return bandwidthResult{}, errBandwidthConflict
		default:
			return bandwidthResult{}, errBandwidthPrerequisite
		}
	})
	op := bandwidthOperation{Action: "sample", Interface: "eth0", Owner: bandwidthTestOwner, Kbps: 500}
	got, err := callBandwidthExecutor(t.Context(), path, op)
	if err != nil || got.Interface != "eth0" || got.Identity != id || got.Bytes != ^uint64(0) {
		t.Fatalf("采样错误 %+v %v", got, err)
	}
	for action, want := range map[string]error{"probe": ErrBandwidthExecutor, "apply": errBandwidthConflict, "remove": errBandwidthPrerequisite} {
		op.Action = action
		if _, err := callBandwidthExecutor(t.Context(), path, op); !errors.Is(err, want) {
			t.Errorf("%s 应返回 %v，得到 %v", action, want, err)
		}
	}
	if _, err := callBandwidthExecutor(t.Context(), "absent.sock", op); !errors.Is(err, ErrBandwidthExecutor) {
		t.Fatal("未能识别执行器离线")
	}
}

func TestBandwidthExecutorRejectsUntrustedRequests(t *testing.T) {
	var count atomic.Int32
	path := testBandwidthSocket(t, func(context.Context, bandwidthOperation) (bandwidthResult, error) {
		count.Add(1)
		return bandwidthResult{}, nil
	})
	messages := []string{
		`{"Action":"sample","Script":"uptime"}`,
		`{"Action":"sample"} {"Action":"probe"}`,
		`{"Action":"sample","Interface":"eth0; uptime"}`,
		`{"Action":"shell"}`,
		`{"Action":"sample"}` + strings.Repeat(" ", bandwidthExecutorLimit),
	}
	for _, op := range []bandwidthOperation{
		{Action: "detect", Owner: bandwidthTestOwner},
		{Action: "detect", Kbps: 1},
		{Action: "detect", ExcludeCIDRs: []string{"192.0.2.0/24"}},
		{Action: "detect", Interface: "lo"},
		{Action: "apply", Interface: "eth0", Owner: bandwidthTestOwner, Kbps: 99},
		{Action: "apply", Interface: "eth0", Owner: bandwidthTestOwner, Kbps: 100_000_001},
		{Action: "apply", Interface: "eth0", Owner: bandwidthTestOwner, Kbps: 1000, ExcludeCIDRs: make([]string, 17)},
		{Action: "apply", Interface: "eth0", Owner: bandwidthTestOwner, Kbps: 1000, ExcludeCIDRs: []string{"10.0.0.2/24"}},
		{Action: "remove", Interface: "eth0", Owner: "invalid"},
	} {
		data, err := json.Marshal(op)
		if err != nil {
			t.Fatal(err)
		}
		messages = append(messages, string(data))
	}
	for i, message := range messages {
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = io.WriteString(conn, message)
		_ = conn.CloseWrite()
		var reply bandwidthExecutorReply
		err = readBandwidthMessage(conn, &reply)
		_ = conn.Close()
		if err == nil && reply.Code != "prerequisite" {
			t.Fatalf("非法请求 %d 被接受", i)
		}
	}
	if count.Load() != 0 {
		t.Fatal("执行器执行了未授权参数")
	}
}

func TestBandwidthExecutorConcurrency(t *testing.T) {
	started := make(chan struct{}, 5)
	path := testBandwidthSocket(t, func(ctx context.Context, op bandwidthOperation) (bandwidthResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return bandwidthResult{}, ctx.Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	op := bandwidthOperation{Action: "sample"}
	for range 4 {
		go func() { _, _ = callBandwidthExecutor(ctx, path, op) }()
	}
	for range 4 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("执行器未能同时处理四个请求")
		}
	}
	if _, err := callBandwidthExecutor(ctx, path, op); !errors.Is(err, ErrBandwidthExecutor) || len(started) > 0 {
		t.Fatal("超过并发限制的请求仍被执行")
	}
}

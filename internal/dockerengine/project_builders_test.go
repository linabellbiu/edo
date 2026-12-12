package dockerengine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edo/internal/config"
)

const buildProject = "eed6602f-ee30-4817-bc76-6596614697be"
const otherProject = "aed6602f-ee30-4817-bc76-6596614697be"

func poolService(t *testing.T, entries ...config.ProjectBuilder) *Service {
	t.Helper()
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(nil, nil, config.Runtime{DockerBuilderPools: string(data), DockerBuilderHost: "unix:///default.sock", ConnectTimeout: time.Second, RequestTimeout: time.Second})
	if s.projectBuilders.err != nil {
		t.Fatal(s.projectBuilders.err)
	}
	return s
}

func TestProjectBuilderBoundedQueueAndIsolation(t *testing.T) {
	s := poolService(t,
		config.ProjectBuilder{ProjectID: buildProject, Host: "unix:///a.sock", Capacity: 1},
		config.ProjectBuilder{ProjectID: buildProject, Host: "unix:///b.sock", Capacity: 1},
		config.ProjectBuilder{ProjectID: otherProject, Host: "unix:///c.sock", Capacity: 1},
	)
	if s.HasProjectBuilders("unknown") {
		t.Fatal("未配置项目不应选择构建池")
	}
	if _, err := s.AcquireProjectBuilder(t.Context(), "unknown"); !errors.Is(err, ErrProjectBuilderUnavailable) {
		t.Fatalf("跨项目未阻断 %v", err)
	}
	acquire := func(project string) *BuilderLease {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		lease, err := s.AcquireProjectBuilder(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	first, second, third := acquire(buildProject), acquire(buildProject), acquire(otherProject)
	if first.Number() != 1 || second.Number() != 2 || third.service.config.DockerBuilderHost != "unix:///c.sock" || s.config.DockerBuilderHost != "unix:///default.sock" {
		t.Fatal("未按项目独立路由")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.AcquireProjectBuilder(ctx, buildProject); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("满载时未限流 %v", err)
	}
	first.Release(context.DeadlineExceeded)
	first.Release(nil)
	second.Release(nil)
	third.Release(nil)
	next := acquire(buildProject)
	if next.Number() != 2 {
		t.Fatal("临时故障节点没有暂停接单")
	}
	next.Release(nil)
}

func TestProjectBuilderConcurrency(t *testing.T) {
	s := poolService(t,
		config.ProjectBuilder{ProjectID: buildProject, Host: "unix:///a.sock", Capacity: 2},
		config.ProjectBuilder{ProjectID: buildProject, Host: "unix:///b.sock", Capacity: 3},
	)
	var active [3]atomic.Int32
	var group sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for range 60 {
		group.Go(func() {
			lease, err := s.AcquireProjectBuilder(ctx, buildProject)
			if err != nil {
				t.Error(err)
				return
			}
			idx := lease.Number()
			if active[idx].Add(1) > int32(idx+1) {
				t.Error("构建端点容量被突破")
			}
			time.Sleep(time.Millisecond)
			active[idx].Add(-1)
			lease.Release(nil)
		})
	}
	group.Wait()
}

func TestProjectBuilderCLIAndSDKUseAssignedMTLS(t *testing.T) {
	certificate, directory, roots := pushStreamTestCertificate(t)
	var push atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			t.Error("未核验项目构建器证书")
		}
		if pushStreamTestPing(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/images/registry.invalid/team/api/push"):
			push.Add(1)
			_, _ = io.WriteString(w, "{\"status\":\"Pushed\"}\n")
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/images/registry.invalid/team/api:release/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "sha256:" + strings.Repeat("a", 64), "RepoDigests": []string{"registry.invalid/team/api@sha256:" + strings.Repeat("b", 64)}, "Size": 12345})
		default:
			t.Error("出现意外请求")
			http.NotFound(w, r)
		}
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	_, source := pushStreamTestService(t, "http://127.0.0.1:1")
	endpoint := "tcp://" + strings.TrimPrefix(server.URL, "https://")
	t.Setenv("EXPECTED_TEST_ENDPOINT", endpoint)
	t.Setenv("EXPECTED_TEST_CERT", directory)
	t.Setenv("BUILDX_BUILDER", "inherited")
	t.Setenv("BUILDKIT_HOST", "inherited")
	t.Setenv("EDO_DOCKER_BUILDER_POOLS", "private")
	script := `#!/bin/sh
set -e
test "$DOCKER_HOST" = "$EXPECTED_TEST_ENDPOINT"
test "$DOCKER_CERT_PATH" = "$EXPECTED_TEST_CERT"
test "$DOCKER_TLS_VERIFY" = 1
test -z "$BUILDX_BUILDER$BUILDKIT_HOST$EDO_DOCKER_BUILDER_POOLS"
test "$1" = buildx
test -f "$DOCKER_CONFIG/config.json"
`
	if err := os.WriteFile(filepath.Join(source, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := poolService(t, config.ProjectBuilder{ProjectID: buildProject, Host: endpoint, TLSCertPath: directory, Capacity: 1})
	lease, err := s.AcquireProjectBuilder(t.Context(), buildProject)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release(nil)
	built, err := lease.BuildAndPushArtifactWithOptions(t.Context(), source, "Dockerfile", pushStreamTestImage, RegistryAuth{}, BuildOptions{CacheEnabled: true}, 3*time.Second, io.Discard)
	if err != nil || built.SizeBytes != 12345 || push.Load() != 1 {
		t.Fatalf("项目构建、推送和摘要查询未使用同一端点 %v", err)
	}
}

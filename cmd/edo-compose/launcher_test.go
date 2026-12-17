package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 同时经过两个真实入口和随仓库分发的本机工具。PATH 中没有 Go 或 Buildx，也没有 bin 缓存。
func TestCheckoutStartsWithoutCompiler(t *testing.T) {
	root := filepath.Join(t.TempDir(), "EDO checkout")
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	tool := "deploy/compose-tools/edo-compose-" + runtime.GOOS + "-" + runtime.GOARCH
	for _, name := range []string{"edo.sh", "edo-compose", tool, "go.mod", "Dockerfile", "cmd/edo-compose/main.go"} {
		data, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		write(name, string(data))
	}
	for _, name := range []string{"dirname", "uname"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	write("ip", "#!/bin/sh\necho '[{\"dst\":\"192.0.2.0/24\",\"dev\":\"eth0\"}]'\n")
	write("netstat", "#!/bin/sh\necho '192.0.2/24 link#1 UCS en0'\n")
	write("docker", `#!/bin/sh
printf '%s\n' "$*" >> calls
case "$*" in
  *" network ls "*) echo bridge ;;
  *" network inspect "*) echo '{"name":"bridge","config":[{"subnet":"172.17.0.0/16"}]}' ;;
  *" config --format json") echo "$PROJECT" ;;
  *"/networks.json config --quiet"|*"/networks.json up -d --no-build --wait"|*"/networks.json run --rm -T register --if-missing") ;;
  *" ps --all --quiet "*|*" stop "*|*" pull api web"|*" pull agent"|*" pull --policy missing agent docker-builder"|*" pull --policy missing docker-builder") ;;
  *) exit 42 ;;
esac
`)
	run := func(action, project string, wantError string) string {
		t.Helper()
		write("calls", "")
		cmd := exec.CommandContext(t.Context(), filepath.Join(root, "edo.sh"), strings.Fields(action)...)
		cmd.Env = []string{"PATH=" + root, "DOCKER_HOST=unix:///test.sock", "PROJECT=" + project}
		output, err := cmd.CombinedOutput()
		log, readErr := os.ReadFile(filepath.Join(root, "calls"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		calls := string(log)
		if (err != nil) != (wantError != "") || !strings.Contains(string(output), wantError) ||
			strings.Contains(calls, " build ") || strings.Contains(calls, "buildx") {
			t.Fatalf("%s：%v，输出 %s，调用 %s", action, err, output, calls)
		}
		return calls
	}
	const project = `{"name":"qa","networks":{"edo":{"name":"qa_edo"},"edo-builder":{"name":"qa_builder"}}}`
	for _, role := range []string{"", "control ", "agent "} {
		for _, action := range []string{"start", "check", "restart", "upgrade"} {
			calls := run(role+action, project, "")
			if !strings.Contains(calls, " network inspect ") ||
				strings.Contains(calls, " run --rm -T register --if-missing") != (role == "agent " && (action == "start" || action == "upgrade")) ||
				strings.Contains(calls, " pull ") != (action == "upgrade" || role == "agent " && action == "start") ||
				strings.Contains(calls, "/networks.json up -d --no-build --wait") != (action != "check") ||
				strings.Contains(calls, "/networks.json config --quiet") != (action != "start") {
				t.Fatalf("%s%s 未按预期检查网络和启动：%s", role, action, calls)
			}
			if register := strings.Index(calls, " run --rm -T register"); register >= 0 {
				if pull := strings.Index(calls, " docker-builder\n"); pull < 0 || pull > register {
					t.Fatalf("构建机登记前必须拉取缺失的 DinD 镜像：%s", calls)
				}
			}
		}
	}
	// 网络冲突时保留已有服务，不能直接跳到 stop 或 up。
	conflict := strings.Replace(project, `"name":"qa_edo"`, `"name":"qa_edo","ipam":{"config":[{"subnet":"192.0.2.0/24"}]}`, 1)
	if calls := run("control restart", conflict, "重叠"); strings.Contains(calls, " stop ") || strings.Contains(calls, " up ") {
		t.Fatal(calls)
	}
	if err := os.Remove(filepath.Join(root, tool)); err != nil {
		t.Fatal(err)
	}
	if calls := run("control start", project, "网络检查工具"); calls != "" {
		t.Fatalf("工具缺失时不应调用 Docker：%s", calls)
	}
}

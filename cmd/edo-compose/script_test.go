package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEDOScript(t *testing.T) {
	root := filepath.Join(t.TempDir(), "EDO test")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	src, err := os.ReadFile("../../edo.sh")
	if err != nil {
		t.Fatal(err)
	}
	write("edo.sh", string(src))
	// 独立记录命令，以便同时模拟 ps 与 inspect 的标准输出。
	write("docker", `#!/bin/sh
printf 'docker %s\n' "$*" >> calls
case "$*" in
  *" ps --all --quiet "*)
    if [ -n "$FILES" ]; then echo current-id; fi ;;
  "inspect "*)
    if [ "$FILES" = unavailable ]; then exit 1; fi
    echo "$FILES" ;;
  *" build "*) if [ "$FAIL" = build ]; then exit 1; fi ;;
  *" pull "*) if [ "$FAIL" = pull ]; then exit 1; fi ;;
esac
`)
	write("edo-compose", `#!/bin/sh
printf 'guard %s\n' "$*" >> calls
if [ "$FAIL" = guard ]; then exit 1; fi
case "$*" in
  *" run --rm "*) if [ "$FAIL" = register ]; then exit 1; fi ;;
esac
`)
	for _, name := range []string{"dirname", "cat"} {
		file, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	// 仅允许 Shell 基本命令和两个可观察的入口，不依赖开发机环境。
	var files, fail string
	run := func(args string, success bool) []string {
		t.Helper()
		write("calls", "")
		cmd := exec.CommandContext(t.Context(), filepath.Join(root, "edo.sh"), strings.Fields(args)...)
		cmd.Env = []string{"PATH=" + root, "FILES=" + files, "FAIL=" + fail}
		raw, err := cmd.Output()
		if (err == nil) != success {
			t.Fatalf("%s：%v，输出 %s", args, err, raw)
		}
		calls, err := os.ReadFile(filepath.Join(root, "calls"))
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, calls...)
		if len(raw) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
	check := func(args string, success bool, expected ...string) {
		t.Helper()
		if got := run(args, success); !slices.Equal(got, expected) {
			t.Fatalf("%s：实际 %q，期望 %q", args, got, expected)
		}
	}
	help := strings.Join(run("--help", true), "\n")
	for _, role := range []string{"", "control ", "agent "} {
		for _, action := range []string{"start", "build start", "upgrade"} {
			if !strings.Contains(help, "./edo.sh "+role+action) {
				t.Fatalf("缺少启动说明 %s%s", role, action)
			}
		}
	}
	for _, args := range []string{
		"down", "stop -v", "control", "agent", "control down", "other stop", "agent stop -v",
		"register", "control register", "agent register extra", "agent start extra",
		"build stop", "build restart", "start build", "build start -d", "control build logs", "agent build start --pull",
		"build upgrade", "control upgrade --force", "agent upgrade extra",
	} {
		check(args, false)
	}
	const base = "-f docker-compose.yml "
	const control = base + "-f docker-compose.control.yml "
	const source = "-f deploy/compose.build.yml "
	const agent = "-p edo-agent -f docker-compose.agent.yml "
	const agentSource = "-f deploy/compose.agent-build.yml "
	const legacy = "-f deploy/compose.agent-legacy.yml "
	const register = "run --rm -T register"
	const ensure = register + " --if-missing"
	const prepare = "pull --policy missing agent docker-builder"
	const dind = "pull --policy missing docker-builder"
	const up = "up -d --no-build --wait"
	const direct = "docker compose "
	const guard = "guard "
	check("start", true, guard+base+up)
	check("build", true, direct+base+"pull api web")
	check("status", true, direct+base+"ps -a")
	check("logs", true, direct+base+"logs --tail=100 -f api web")
	check("check", true, guard+base+"check")
	check("control build", true, direct+control+"pull api web")
	check("control start", true, guard+control+up)
	check("upgrade", true, guard+base+"check", direct+base+"pull api web", guard+base+up)
	check("control upgrade", true, guard+control+"check", direct+control+"pull api web", guard+control+up)
	check("agent upgrade", true, guard+agent+"check", direct+agent+"pull agent", direct+agent+dind, guard+agent+ensure, guard+agent+up)
	check("agent build", true, direct+agent+"pull agent")
	check("agent check", true, guard+agent+"check")
	check("agent register", true, direct+agent+"ps --all --quiet agent", direct+agent+prepare, guard+agent+register)
	check("agent start", true, direct+agent+prepare, guard+agent+ensure, guard+agent+up)
	check("agent start --url http://lan.example", false)
	check("control start --url http://lan.example", false)
	fail = "pull"
	check("agent start", false, direct+agent+prepare)
	check("agent register", false, direct+agent+"ps --all --quiet agent", direct+agent+prepare)
	fail = "register"
	check("agent start", false, direct+agent+prepare, guard+agent+ensure)
	fail = ""
	write("edo-agent-token", "test.registration")
	check("agent start", true, guard+agent+legacy+up)
	check("agent register", false)
	// 发布包不能将明确的源码构建请求悄悄改成拉取或启动。
	for _, role := range []string{"", "control ", "agent "} {
		check(role+"build start", false)
	}
	write("edo-agent-token", "")
	write("docker-compose.override.yml", "")
	const override = "-f docker-compose.override.yml "
	check("start", true, guard+base+override+up)
	check("upgrade", true, guard+base+override+"check", direct+base+override+"pull api web", guard+base+override+up)
	check("control check", true, guard+control+"check")
	write("Dockerfile", "")
	for _, dir := range []string{"deploy", "web"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("deploy/compose.build.yml", "")
	check("build start", false)
	write("web/Dockerfile", "")
	write("deploy/compose.agent-build.yml", "")
	check("check", true, guard+base+override+"check")
	check("start", true, guard+base+override+up)
	check("build start", true, guard+base+source+override+"check", direct+base+source+override+"build api web", guard+base+source+override+up)
	if err := os.Remove(filepath.Join(root, "docker-compose.override.yml")); err != nil {
		t.Fatal(err)
	}
	check("agent build", true, direct+agent+agentSource+"build agent")
	check("agent stop", true, direct+agent+"stop")
	check("agent start", true, direct+agent+prepare, guard+agent+ensure, guard+agent+up)
	check("agent build start", true, guard+agent+agentSource+"check", direct+agent+agentSource+"build agent", direct+agent+agentSource+dind, guard+agent+agentSource+ensure, guard+agent+agentSource+up)
	fail = "pull"
	check("agent build start", false, guard+agent+agentSource+"check", direct+agent+agentSource+"build agent", direct+agent+agentSource+dind)
	fail = "register"
	check("agent build start", false, guard+agent+agentSource+"check", direct+agent+agentSource+"build agent", direct+agent+agentSource+dind, guard+agent+agentSource+ensure)
	fail = ""
	write("edo-agent-token", "test.registration")
	write(".env.agent", "EDO_AGENT_URL=https://control.example.org")
	if err := os.Mkdir(filepath.Join(root, "edo-agent-git"), 0700); err != nil {
		t.Fatal(err)
	}
	const withEnv = "--env-file .env.agent " + agent
	const withGit = legacy + "-f deploy/compose.agent-git.yml "
	const inspect = `docker inspect --format {{index .Config.Labels "com.docker.compose.project.config_files"}} current-id`
	for _, tc := range []struct {
		role, imageFlags, buildFlags, apps, overlay string
	}{
		{"", base, base + source, "api web", "compose.build.yml"},
		{"control ", control, control + source, "api web", "compose.build.yml"},
		{"agent ", withEnv + withGit, withEnv + agentSource + withGit, "agent", "compose.agent-build.yml"},
	} {
		img, src := tc.imageFlags, tc.buildFlags
		build := direct + src + "build " + tc.apps
		check(tc.role+"start", true, guard+img+up)
		check(tc.role+"build", true, build)
		check(tc.role+"build start", true, guard+src+"check", build, guard+src+up)
		check(tc.role+"stop", true, direct+img+"stop")
		ps := direct + img + "ps --all --quiet " + strings.Fields(tc.apps)[0]
		stop := "stop " + tc.apps
		files = ""
		check(tc.role+"restart", true, ps, guard+img+"check", direct+img+stop, guard+img+up)
		files = "/EDO test/docker-compose.yml"
		check(tc.role+"restart", true, ps, inspect, guard+img+"check", direct+img+stop, guard+img+up)
		files += ",/EDO test/deploy/" + tc.overlay + ",/tmp/networks.json"
		check(tc.role+"restart", true, ps, inspect, guard+src+"check", direct+src+stop, guard+src+up)
		// 即使有源码，upgrade 也只拉取此角色的发布镜像，保留现有环境及登记方式。
		check(tc.role+"upgrade", true, guard+img+"check", direct+img+"pull "+tc.apps, guard+img+up)
		fail = "pull"
		check(tc.role+"upgrade", false, guard+img+"check", direct+img+"pull "+tc.apps)
		// 未能定位镜像来源、配置检查或构建失败时，不停已有服务，也不回退到成品镜像。
		fail = "guard"
		check(tc.role+"upgrade", false, guard+img+"check")
		check(tc.role+"restart", false, ps, inspect, guard+src+"check")
		check(tc.role+"start", false, guard+img+up)
		check(tc.role+"build start", false, guard+src+"check")
		fail = "build"
		check(tc.role+"build start", false, guard+src+"check", build)
		fail = ""
		files = "unavailable"
		check(tc.role+"restart", false, ps, inspect)
	}
}

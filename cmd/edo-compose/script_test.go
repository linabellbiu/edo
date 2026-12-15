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
	write("docker", "#!/bin/sh\nprintf 'docker %s\\n' \"$*\"\n")
	write("edo-compose", "#!/bin/sh\nprintf 'guard %s\\n' \"$*\"\n")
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
	run := func(args string, success bool) []string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), filepath.Join(root, "edo.sh"), strings.Fields(args)...)
		cmd.Env = []string{"PATH=" + root}
		raw, err := cmd.Output()
		if (err == nil) != success {
			t.Fatalf("%s：%v，输出 %s", args, err, raw)
		}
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
	if !strings.Contains(strings.Join(run("--help", true), "\n"), "./edo.sh start") {
		t.Fatal("缺少单机启动说明")
	}
	for _, args := range []string{"down", "stop -v", "control", "agent", "control down", "other stop", "agent stop -v", "agent start"} {
		check(args, false)
	}
	const base = "-f docker-compose.yml "
	const control = base + "-f docker-compose.control.yml "
	const source = "-f deploy/compose.build.yml "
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
	write("docker-compose.override.yml", "")
	const override = "-f docker-compose.override.yml "
	check("start", true, guard+base+override+up)
	check("control check", true, guard+control+"check")
	write("Dockerfile", "")
	if err := os.Mkdir(filepath.Join(root, "deploy"), 0700); err != nil {
		t.Fatal(err)
	}
	write("deploy/compose.build.yml", "")
	check("check", true, guard+base+source+override+"check")
	if err := os.Remove(filepath.Join(root, "docker-compose.override.yml")); err != nil {
		t.Fatal(err)
	}
	for role, flags := range map[string]string{"": base + source, "control ": control + source} {
		check(role+"build", true, direct+flags+"build api web")
		check(role+"start", true, guard+flags+"check", direct+flags+"build api web", guard+flags+up)
		check(role+"restart", true, guard+flags+"check", direct+flags+"stop api web", guard+flags+up)
		check(role+"stop", true, direct+flags+"stop")
	}
	const agent = "-p edo-agent -f docker-compose.agent.yml -f deploy/compose.agent-build.yml "
	check("agent build", true, direct+agent+"build agent")
	check("agent stop", true, direct+agent+"stop")
	check("agent start", false)
	write("edo-agent-token", "test.registration")
	write(".env.agent", "EDO_AGENT_URL=https://control.example.org")
	if err := os.Mkdir(filepath.Join(root, "edo-agent-git"), 0700); err != nil {
		t.Fatal(err)
	}
	const withGit = "--env-file .env.agent " + agent + "-f deploy/compose.agent-git.yml "
	check("agent start", true, guard+withGit+"check", direct+withGit+"build agent", guard+withGit+up)
	check("agent restart", true, guard+withGit+"check", direct+withGit+"stop agent", guard+withGit+up)
	write("edo-compose", "#!/bin/sh\nprintf 'guard %s\\n' \"$*\"\nexit 1\n")
	check("restart", false, guard+base+source+"check")
	check("start", false, guard+base+source+"check")
	check("agent restart", false, guard+withGit+"check")
}

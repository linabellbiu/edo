package dockerengine

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDockerRunCommandArgumentsInjectsManagedRuntimeValues(t *testing.T) {
	steps, err := dockerRunCommandArguments(
		"docker run -it --name ${EDO_CONTAINER_NAME} -e APP_ENV=production ${EDO_IMAGE}",
		"sha256:"+strings.Repeat("a", 64), "registry.example.com/team/app:run-1",
		"order_api-a1b2c3d4", "target-1", "deployment-1",
	)
	if err != nil {
		t.Fatalf("生成 Docker 主机命令失败: %v", err)
	}
	arguments := steps[0].arguments
	checks := [][]string{
		{"--init"},
		{"--name", "order_api-a1b2c3d4"},
		{"--network", "bridge"},
		{"--label", "edo.managed=true"},
		{"--label", "edo.deployment.target.id=target-1"},
		{"sha256:" + strings.Repeat("a", 64)},
	}
	for _, expected := range checks {
		if !containsArgumentSequence(arguments, expected) {
			t.Fatalf("Docker 主机命令缺少受控参数 %v: %v", expected, arguments)
		}
	}
	if !slices.Contains(arguments, "--detach") {
		t.Fatalf("Docker 主机命令没有强制使用后台运行: %v", arguments)
	}
}

func TestDockerRunCommandPreservesExplicitInit(t *testing.T) {
	for _, setting := range []string{"--init", "--init=true", "--init=false"} {
		steps, err := dockerRunCommandArguments("docker run "+setting+" ${EDO_IMAGE}", "image", "", "app", "target", "deployment")
		if err != nil {
			t.Fatal(err)
		}
		var count int
		for _, arg := range steps[0].arguments {
			if arg == "--init" || strings.HasPrefix(arg, "--init=") {
				count++
				if arg != setting {
					t.Fatal("显式 init 参数被覆盖")
				}
			}
		}
		if count != 1 {
			t.Fatal("init 参数缺失或重复")
		}
	}
}

func TestDockerRunExplicitNetworkAndMounts(t *testing.T) {
	template := "docker run --privileged --net=host --name=${EDO_CONTAINER_NAME} -v/data:/data --volume cache:/cache --mount 'type=bind,src=/app files,dst=/files' ${EDO_IMAGE}"
	steps, err := dockerRunCommandArguments(template, "image", "", "app", "target", "deployment")
	if err != nil {
		t.Fatal(err)
	}
	args := steps[0].arguments
	if !containsArgumentSequence(args, []string{"--privileged", "--net=host", "--name=app", "-v/data:/data", "--volume", "cache:/cache", "--mount", "type=bind,src=/app files,dst=/files"}) ||
		slices.Contains(args, "--network") || slices.Contains(args, "--name") || !slices.Contains(args, "--detach") {
		t.Fatalf("显式参数被覆盖或误识别: %q", args)
	}
}

func TestDockerRunCommandChain(t *testing.T) {
	template := "false && echo skipped || echo ready; docker run -itd --network host -v /srv/app:/app ${EDO_IMAGE} && docker logs ${EDO_CONTAINER_NAME}\necho 'a && b'"
	steps, err := dockerRunCommandArguments(template, "image", "", "app", "target", "deployment")
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	err = executeDockerSteps(t.Context(), steps, func(args []string) error {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "false" {
			return errors.New("前置检查未通过")
		}
		return nil
	})
	if err != nil || len(calls) != 5 || calls[0] != "false" || calls[1] != "echo ready" ||
		!strings.HasPrefix(calls[2], "docker run -itd --network host -v /srv/app:/app --init --name app") ||
		strings.Contains(calls[2], "bridge") || strings.Contains(calls[2], "--detach") ||
		calls[3] != "docker logs app" || calls[4] != "echo a && b" {
		t.Fatalf("命令顺序或条件分支错误: %q %v", calls, err)
	}
}

func TestDockerRunFailureCannotBeHidden(t *testing.T) {
	steps, err := dockerRunCommandArguments("docker run ${EDO_IMAGE} || echo failed; echo cleanup", "image", "", "app", "target", "deployment")
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("创建失败")
	err = executeDockerSteps(t.Context(), steps, func(args []string) error {
		if args[0] == "docker" {
			return failed
		}
		return nil
	})
	if !errors.Is(err, failed) {
		t.Fatalf("后续命令掩盖了创建失败: %v", err)
	}
}

func TestDockerRunSkippedByConditionCannotSucceed(t *testing.T) {
	steps, err := dockerRunCommandArguments("true || docker run ${EDO_IMAGE}; echo done", "image", "", "app", "target", "deployment")
	if err != nil {
		t.Fatal(err)
	}
	err = executeDockerSteps(t.Context(), steps, func(args []string) error {
		if args[0] == "docker" {
			t.Fatal("短路条件未生效")
		}
		return nil
	})
	if err == nil {
		t.Fatal("未创建容器不能报告部署成功")
	}
}

func TestDockerRunPostCommandFailure(t *testing.T) {
	steps, err := dockerRunCommandArguments("docker run ${EDO_IMAGE} && false && echo skipped", "image", "", "app", "target", "deployment")
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("后置操作失败")
	err = executeDockerSteps(t.Context(), steps, func(args []string) error {
		switch args[0] {
		case "false":
			return failed
		case "echo":
			t.Fatal("后置操作失败后没有短路")
		}
		return nil
	})
	if !errors.Is(err, failed) {
		t.Fatalf("未返回后置操作错误: %v", err)
	}
}

func TestDockerRunSSHChainKeepsSudoSeparate(t *testing.T) {
	address, fingerprint, commands := startDockerSSHPasswordSudoTestServer(t, "fixture")
	bundle := SSHBundle{Password: "fixture", UseSudo: true}
	connector, err := newSSHConnector("ssh://deploy@"+address, bundle, fingerprint, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	conn, err := connector.connectPinned(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	mode, err := resolveDockerSSHCommandMode(ctx, conn, bundle)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := dockerRunCommandArguments("echo ready && docker run --privileged --network=host -v /srv/data:/data ${EDO_IMAGE} && echo 'done; okay'", "image", "", "app", "target", "deployment")
	if err != nil {
		t.Fatal(err)
	}
	if err = executeDockerSSHSteps(ctx, conn, mode, steps, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	<-commands // sudo 探测
	before, run, after := <-commands, <-commands, <-commands
	if before != "'echo' 'ready'" || after != "'echo' 'done; okay'" ||
		!strings.HasPrefix(run, "sudo -S -p '' -- 'docker' 'run' '--privileged' '--network=host' '-v' '/srv/data:/data'") ||
		strings.Contains(run, "fixture") || strings.Contains(run, "bridge") {
		t.Fatalf("SSH 命令或提权范围错误: %q %q %q", before, run, after)
	}
}

func TestParseDockerRunTemplateRejectsUnmanagedOrInvalidCommands(t *testing.T) {
	invalid := []string{
		"docker run ${EDO_IMAGE} && docker run ${EDO_IMAGE}",
		"docker run --network ${EDO_IMAGE}",
		"docker run --volume ${EDO_IMAGE}",
		"docker run --mount= ${EDO_IMAGE}",
		"docker run --label edo.managed=false ${EDO_IMAGE}",
		"docker run -dledo.deployment.id=foreign ${EDO_IMAGE}",
		"docker run --env-file /tmp/env ${EDO_IMAGE}",
		"docker run --rm ${EDO_IMAGE}",
		"docker run --use-api-socket ${EDO_IMAGE}",
		"docker run ${EDO_IMAGE} && docker inspect other ${EDO_CONTAINER_NAME}",
		"docker run ${EDO_IMAGE} && docker stats --format ${EDO_CONTAINER_NAME}",
		"docker run other-image ${EDO_IMAGE}",
		"docker run ${EDO_IMAGE} &&",
		"docker run ${EDO_IMAGE} &",
		"docker run ${EDO_IMAGE} && docker --host other info",
		"docker run --name fixed ${EDO_IMAGE}",
		"docker run example.com/team/app:latest",
		"sh -c 'docker run ${EDO_IMAGE}'",
	}
	for _, command := range invalid {
		if _, err := parseDockerRunTemplate(command); err == nil {
			t.Fatalf("不安全的 Docker 主机命令未被拒绝: %s", command)
		}
	}
}

func containsArgumentSequence(arguments, expected []string) bool {
	if len(expected) == 0 || len(expected) > len(arguments) {
		return false
	}
	for index := 0; index <= len(arguments)-len(expected); index++ {
		if slices.Equal(arguments[index:index+len(expected)], expected) {
			return true
		}
	}
	return false
}

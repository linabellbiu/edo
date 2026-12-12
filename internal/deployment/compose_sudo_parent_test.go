package deployment

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"edo/internal/dockerengine"
)

func TestComposeDockerSudoKeepsShellParentDuringRecreateAndRollback(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const state = ".edo/compose/orders/"
	currentID, priorID := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	current, prior := "example/app@"+currentID, "example/app@"+priorID
	id, hash := strings.Repeat("1", 64), strings.Repeat("2", 64)
	sourceID, previousID := uuid.NewString(), uuid.NewString()
	content := "services:\n  api:\n    image: " + current
	previous := "services:\n  api:\n    image: " + prior
	write := stackTestWriter(t, root)
	write(state+"current.yml", content+"\n")
	write(state+sourceID+"/compose.yml", content+"\n")
	write(state+previousID+"/compose.yml", previous+"\n")
	write("bin/flock", "#!/bin/sh\nexit 0\n")
	if _, err := os.Stat("/usr/bin/sha256sum"); err != nil {
		write("bin/sha256sum", "#!/bin/sh\nexec /usr/bin/shasum -a 256 \"$@\"\n")
	}
	write("bin/docker", "#!/bin/sh\nexit 90\n")
	write("bin/sudo", `#!/bin/sh
set -eu
[ "$PPID" = "$expected_parent" ] && [ "$1 $2" = "-n docker" ] || exit 91
shift 2
for arg do last=$arg; done
case "$1" in
image) echo "${last#*@}";;
inspect)
 case "$3" in
  '{{.Config.Image}}') echo "$TEST_CURRENT";;
  *Config.Image*) echo "$TEST_PRIOR $TEST_HASH";;
  *Image*config-hash*) echo "${TEST_CURRENT#*@} true $TEST_HASH";;
  *config-hash*) echo "$TEST_HASH";;
  *) echo "${TEST_PRIOR#*@} true healthy";;
 esac;;
compose)
 while [ "$1" != --file ]; do shift; done
 shift 2
 case "$1" in
  config) if [ "$2" = --hash ]; then echo "api $TEST_HASH"; fi;;
  ps) echo "$TEST_ID"; [ ! -e fail_ps ];;
  up) echo "$*" >> actions;;
  *) exit 92;;
 esac;;
*) exit 93;;
esac
`)
	run := func(script string, expected int) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "sh", "-se")
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + root + "/bin:/bin:/usr/bin", "TEST_CURRENT=" + current, "TEST_PRIOR=" + prior, "TEST_HASH=" + hash, "TEST_ID=" + id}
		cmd.Stdin = strings.NewReader("export expected_parent=$$\n" + script)
		output, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != expected {
			t.Fatalf("Compose 脚本退出异常: %v %s", err, output)
		}
		if names, err := filepath.Glob(filepath.Join(root, state, ".edo-capture-*")); err != nil || len(names) > 0 {
			t.Fatalf("未清理命令输出: %v %v", names, err)
		}
	}
	recreate, err := composeRecreateScript(sourceID, dockerengine.ComposeProjectScope{ProjectName: "orders", WorkingDirectory: root, UseSudo: true},
		&dockerengine.ComposeContainerControlPlan{Action: "recreate", Service: "api", Containers: []dockerengine.ComposeContainerState{{ID: id, ImageID: currentID}}}, content)
	if err != nil {
		t.Fatal(err)
	}
	write("fail_ps", "")
	run(recreate, 24)
	if err := os.Remove(filepath.Join(root, "fail_ps")); err != nil {
		t.Fatal(err)
	}
	run(recreate, 0)
	digest := func(body string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(body+"\n"))) }
	rollback, err := stackRollbackScript(&stackRollbackPlan{
		SourceID: sourceID, PreviousID: previousID, Project: "orders", Directory: root, Timeout: 120, UseSudo: true,
		CurrentFileHash: digest(content), TargetFileHash: digest(previous),
		Services: []stackRollbackService{{StackImageChange: StackImageChange{Service: "api", Current: current, Target: prior, Replicas: 1},
			CurrentID: currentID, TargetID: priorID, Containers: []string{id}, ConfigHash: hash}},
	}, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	run(rollback, 0)
	actions, err := os.ReadFile(filepath.Join(root, "actions"))
	if err != nil || strings.Count(string(actions), "up ") != 2 || !strings.Contains(string(actions), "--force-recreate") || !strings.Contains(string(actions), "--wait") {
		t.Fatalf("重建和回退应各只执行一次: %s %v", actions, err)
	}
}

package cicd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentBuildPathsUseCheckedOutContext(t *testing.T) {
	root := t.TempDir()
	ctx := filepath.Join(root, "service")
	if err := os.Mkdir(ctx, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Dockerfile", "service/Buildfile"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("FROM scratch"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := filepath.EvalSymlinks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir, file, err := BuildPaths(root, "service", "service/Buildfile")
	if err != nil || dir != resolved || file != "Buildfile" {
		t.Fatal("没有正确转换 Dockerfile 相对路径", dir, file, err)
	}
	for _, pair := range [][2]string{{"service", "Dockerfile"}, {"..", "Dockerfile"}, {".", "service"}, {"service", "service/missing"}, {"service", filepath.Join(root, "service", "Buildfile")}} {
		if _, _, err := BuildPaths(root, pair[0], pair[1]); !errors.Is(err, ErrInvalidWorkspace) {
			t.Fatal("未拒绝非法上下文或 Dockerfile", pair)
		}
	}
	if err := os.Symlink(filepath.Join(root, "Dockerfile"), filepath.Join(ctx, "link")); err == nil {
		if _, _, err := BuildPaths(root, "service", "service/link"); !errors.Is(err, ErrInvalidWorkspace) {
			t.Fatal("允许符号链接越出构建上下文")
		}
	}
}

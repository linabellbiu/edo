package cicd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var ErrInvalidWorkspace = errors.New("工作目录或构建文件不在允许的工作区内")

// BuildPaths 在实际检出源码的机器上解析路径，Dockerfile 必须位于构建上下文内。
func BuildPaths(workspace, contextPath, dockerfilePath string) (string, string, error) {
	contextDirectory, err := WorkspacePath(workspace, contextPath)
	if err != nil {
		return "", "", ErrInvalidWorkspace
	}
	dockerfileAbsolute, err := WorkspacePath(workspace, dockerfilePath)
	if err != nil {
		return "", "", ErrInvalidWorkspace
	}
	info, err := os.Stat(contextDirectory)
	if err != nil || !info.IsDir() {
		return "", "", ErrInvalidWorkspace
	}
	info, err = os.Stat(dockerfileAbsolute)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", ErrInvalidWorkspace
	}
	dockerfileRelative, err := filepath.Rel(contextDirectory, dockerfileAbsolute)
	if err != nil || dockerfileRelative == ".." || strings.HasPrefix(dockerfileRelative, ".."+string(filepath.Separator)) {
		return "", "", ErrInvalidWorkspace
	}
	return contextDirectory, dockerfileRelative, nil
}

func WorkspacePath(workspace, relative string) (string, error) {
	relative = strings.TrimSpace(relative)
	if relative == "" {
		relative = "."
	}
	cleaned := filepath.Clean(relative)
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", ErrInvalidWorkspace
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(root, cleaned)
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	relativeToRoot, err := filepath.Rel(root, resolved)
	if err != nil || relativeToRoot == ".." || strings.HasPrefix(relativeToRoot, ".."+string(filepath.Separator)) {
		return "", ErrInvalidWorkspace
	}
	return resolved, nil
}

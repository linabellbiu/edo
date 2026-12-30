package pipeline

import (
	"context"
	"errors"
	"strings"
	"time"

	"edo/internal/database"
	"edo/internal/dockerengine"
)

var (
	ErrInvalidWorkflowRuntime     = errors.New("构建语言或版本无效")
	ErrWorkflowRuntimeUnavailable = errors.New("构建运行时暂不可用，请先启用 Docker 构建能力")
	ErrWorkflowRuntimeNotPrepared = errors.New("请先下载并准备所选构建版本")
)

type WorkflowRuntimeVersion struct {
	OnAgent            bool   `json:"on_agent,omitempty"`
	Language           string `json:"language"`
	Version            string `json:"version"`
	Image              string `json:"image"`
	Recommended        bool   `json:"recommended"`
	Legacy             bool   `json:"legacy,omitempty"`
	Installed          bool   `json:"installed"`
	PreparationStatus  string `json:"preparation_status,omitempty"`
	PreparationMessage string `json:"preparation_message,omitempty"`
}

const (
	workflowRuntimePreparing = "preparing"
	workflowRuntimeFailed    = "failed"
	workflowRuntimeTimeout   = 30 * time.Minute
)

type workflowRuntimePreparation struct {
	Status  string
	Message string
	waiting map[database.DepartmentScope]struct{}
}

// 同一镜像只下载一次，只通知发起下载或读到准备中的项目。调用时持有 workflowRuntimeMu。
func (p workflowRuntimePreparation) observe(ctx context.Context) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.DepartmentID == "" || scope.ProjectID == "" || p.waiting == nil {
		return
	}
	p.waiting[database.DepartmentScope{DepartmentID: scope.DepartmentID, ProjectID: scope.ProjectID}] = struct{}{}
}

// WorkflowRuntimeManager 把语言版本管理限定在 EDO 的构建运行时。
// dockerengine.Service 在本地模式下连接当前 Docker，在 Compose 模式下连接独立 DinD。
type WorkflowRuntimeManager interface {
	InspectScriptRuntimeImage(context.Context, string) (dockerengine.ScriptRuntimeImageStatus, error)
	PrepareScriptRuntimeImage(context.Context, string) (dockerengine.ScriptRuntimeImageStatus, error)
}

var workflowRuntimeVersions = map[string][]WorkflowRuntimeVersion{
	workflowPresetGo: {
		{Language: workflowPresetGo, Version: "1.26", Image: "golang:1.26-alpine", Recommended: true},
		{Language: workflowPresetGo, Version: "1.25", Image: "golang:1.25-alpine"},
		{Language: workflowPresetGo, Version: "1.24", Image: "golang:1.24-alpine", Legacy: true},
		{Language: workflowPresetGo, Version: "1.23", Image: "golang:1.23-alpine", Legacy: true},
		{Language: workflowPresetGo, Version: "1.22", Image: "golang:1.22-alpine", Legacy: true},
	},
	workflowPresetNodeJS: {
		{Language: workflowPresetNodeJS, Version: "24", Image: "node:24-alpine", Recommended: true},
		{Language: workflowPresetNodeJS, Version: "26", Image: "node:26-alpine"},
		{Language: workflowPresetNodeJS, Version: "22", Image: "node:22-alpine"},
		{Language: workflowPresetNodeJS, Version: "20", Image: "node:20-alpine", Legacy: true},
		{Language: workflowPresetNodeJS, Version: "18", Image: "node:18-alpine", Legacy: true},
	},
	workflowPresetPython: {
		{Language: workflowPresetPython, Version: "3.14", Image: "python:3.14-alpine", Recommended: true},
		{Language: workflowPresetPython, Version: "3.13", Image: "python:3.13-alpine"},
		{Language: workflowPresetPython, Version: "3.12", Image: "python:3.12-alpine"},
		{Language: workflowPresetPython, Version: "3.11", Image: "python:3.11-alpine"},
		{Language: workflowPresetPython, Version: "3.10", Image: "python:3.10-alpine", Legacy: true},
	},
}

func (s *Service) ConfigureWorkflowRuntimeManager(manager WorkflowRuntimeManager) {
	s.workflowRuntimes = manager
}

func (s *Service) runtimeOnAgent(ctx context.Context) bool {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	return s.agents.Enabled(scope.ProjectID)
}

func (s *Service) ListWorkflowRuntimeVersions(ctx context.Context, language string) ([]WorkflowRuntimeVersion, error) {
	language = strings.ToLower(strings.TrimSpace(language))
	versions, ok := workflowRuntimeVersions[language]
	if !ok {
		return nil, ErrInvalidWorkflowRuntime
	}
	if s.workflowRuntimes == nil {
		return nil, ErrWorkflowRuntimeUnavailable
	}
	result := make([]WorkflowRuntimeVersion, len(versions))
	copy(result, versions)
	if s.runtimeOnAgent(ctx) {
		for i := range result {
			result[i].OnAgent = true
		}
		return result, nil
	}
	for i := range result {
		status, err := s.workflowRuntimes.InspectScriptRuntimeImage(ctx, result[i].Image)
		if err != nil {
			if s.logger != nil {
				s.logger.Error("检查构建语言版本失败", "operation", "workflow_runtime_inspect", "language", language, "version", result[i].Version, "image", result[i].Image, "err", err)
			}
			return nil, ErrWorkflowRuntimeUnavailable
		}
		result[i].Installed = status.Installed
		if status.Installed {
			s.clearWorkflowRuntimePreparation(result[i].Image)
		} else if preparation, exists := s.workflowRuntimePreparation(ctx, result[i].Image); exists {
			result[i].PreparationStatus = preparation.Status
			result[i].PreparationMessage = preparation.Message
		}
	}
	return result, nil
}

// StartPrepareWorkflowRuntimeVersion 只启动后台拉取并立即返回，避免大型镜像下载
// 长时间占用 HTTP 连接而被开发代理或外部网关误判为 502。
func (s *Service) StartPrepareWorkflowRuntimeVersion(ctx context.Context, language, version string) (*WorkflowRuntimeVersion, error) {
	runtime, ok := findWorkflowRuntimeVersion(language, version)
	if !ok {
		return nil, ErrInvalidWorkflowRuntime
	}
	if s.workflowRuntimes == nil {
		return nil, ErrWorkflowRuntimeUnavailable
	}
	if s.runtimeOnAgent(ctx) {
		runtime.OnAgent = true
		return &runtime, nil
	}
	status, err := s.workflowRuntimes.InspectScriptRuntimeImage(ctx, runtime.Image)
	if err != nil {
		if s.logger != nil {
			s.logger.Error("启动构建语言版本下载前检查失败", "operation", "workflow_runtime_prepare_inspect", "language", runtime.Language, "version", runtime.Version, "image", runtime.Image, "err", err)
		}
		return nil, ErrWorkflowRuntimeUnavailable
	}
	if status.Installed {
		runtime.Installed = true
		s.clearWorkflowRuntimePreparation(runtime.Image)
		return &runtime, nil
	}

	s.workflowRuntimeMu.Lock()
	if s.workflowRuntimeJobs == nil {
		s.workflowRuntimeJobs = make(map[string]workflowRuntimePreparation)
	}
	if current, exists := s.workflowRuntimeJobs[runtime.Image]; exists && current.Status == workflowRuntimePreparing {
		current.observe(ctx)
		s.workflowRuntimeMu.Unlock()
		runtime.PreparationStatus = workflowRuntimePreparing
		return &runtime, nil
	}
	preparation := workflowRuntimePreparation{Status: workflowRuntimePreparing, waiting: make(map[database.DepartmentScope]struct{})}
	preparation.observe(ctx)
	s.workflowRuntimeJobs[runtime.Image] = preparation
	s.workflowRuntimeMu.Unlock()

	go s.prepareWorkflowRuntimeVersion(runtime, preparation)
	runtime.PreparationStatus = workflowRuntimePreparing
	return &runtime, nil
}

func (s *Service) prepareWorkflowRuntimeVersion(runtime WorkflowRuntimeVersion, preparation workflowRuntimePreparation) {
	ctx, cancel := context.WithTimeout(context.Background(), workflowRuntimeTimeout)
	defer cancel()
	// 成功删除任务或失败替换任务后，读取方不会再向原任务登记订阅范围。
	defer func() {
		for scope := range preparation.waiting {
			s.realtime.Changed(database.WithDepartmentScope(context.Background(), scope), "workflow_runtime", runtime.Language+":"+runtime.Version)
		}
	}()
	status, err := s.workflowRuntimes.PrepareScriptRuntimeImage(ctx, runtime.Image)
	if err == nil && status.Installed {
		s.clearWorkflowRuntimePreparation(runtime.Image)
		return
	}
	if err == nil {
		err = ErrWorkflowRuntimeUnavailable
	}
	if s.logger != nil {
		s.logger.Error("后台下载构建语言版本失败", "operation", "workflow_runtime_prepare_async", "language", runtime.Language, "version", runtime.Version, "image", runtime.Image, "err", err)
	}
	s.workflowRuntimeMu.Lock()
	if s.workflowRuntimeJobs == nil {
		s.workflowRuntimeJobs = make(map[string]workflowRuntimePreparation)
	}
	s.workflowRuntimeJobs[runtime.Image] = workflowRuntimePreparation{
		Status:  workflowRuntimeFailed,
		Message: "构建版本下载失败，请检查 Docker 构建运行时和镜像网络后重试",
	}
	s.workflowRuntimeMu.Unlock()
}

func (s *Service) workflowRuntimePreparation(ctx context.Context, image string) (workflowRuntimePreparation, bool) {
	s.workflowRuntimeMu.Lock()
	defer s.workflowRuntimeMu.Unlock()
	preparation, exists := s.workflowRuntimeJobs[image]
	preparation.observe(ctx)
	return preparation, exists
}

func (s *Service) clearWorkflowRuntimePreparation(image string) {
	s.workflowRuntimeMu.Lock()
	defer s.workflowRuntimeMu.Unlock()
	delete(s.workflowRuntimeJobs, image)
}

func (s *Service) PrepareWorkflowRuntimeVersion(ctx context.Context, language, version string) (*WorkflowRuntimeVersion, error) {
	runtime, ok := findWorkflowRuntimeVersion(language, version)
	if !ok {
		return nil, ErrInvalidWorkflowRuntime
	}
	if s.workflowRuntimes == nil {
		return nil, ErrWorkflowRuntimeUnavailable
	}
	if s.runtimeOnAgent(ctx) {
		runtime.OnAgent = true
		return &runtime, nil
	}
	status, err := s.workflowRuntimes.PrepareScriptRuntimeImage(ctx, runtime.Image)
	if err != nil {
		if s.logger != nil {
			s.logger.Error("下载构建语言版本失败", "operation", "workflow_runtime_prepare", "language", runtime.Language, "version", runtime.Version, "image", runtime.Image, "err", err)
		}
		return nil, ErrWorkflowRuntimeUnavailable
	}
	runtime.Installed = status.Installed
	if !runtime.Installed {
		return nil, ErrWorkflowRuntimeUnavailable
	}
	return &runtime, nil
}

func (s *Service) requirePreparedWorkflowRuntime(ctx context.Context, language, version string) (WorkflowRuntimeVersion, error) {
	runtime, ok := findWorkflowRuntimeVersion(language, version)
	if !ok {
		return WorkflowRuntimeVersion{}, ErrInvalidWorkflowRuntime
	}
	if s.runtimeOnAgent(ctx) {
		runtime.OnAgent = true
		return runtime, nil
	}
	if s.workflowRuntimes == nil {
		return WorkflowRuntimeVersion{}, ErrWorkflowRuntimeUnavailable
	}
	status, err := s.workflowRuntimes.InspectScriptRuntimeImage(ctx, runtime.Image)
	if err != nil {
		if s.logger != nil {
			s.logger.Error("校验流水线构建版本失败", "operation", "workflow_runtime_validate", "language", runtime.Language, "version", runtime.Version, "image", runtime.Image, "err", err)
		}
		return WorkflowRuntimeVersion{}, ErrWorkflowRuntimeUnavailable
	}
	if !status.Installed {
		return WorkflowRuntimeVersion{}, ErrWorkflowRuntimeNotPrepared
	}
	runtime.Installed = true
	return runtime, nil
}

func findWorkflowRuntimeVersion(language, version string) (WorkflowRuntimeVersion, bool) {
	language = strings.ToLower(strings.TrimSpace(language))
	version = strings.TrimSpace(version)
	for _, runtime := range workflowRuntimeVersions[language] {
		if runtime.Version == version {
			return runtime, true
		}
	}
	return WorkflowRuntimeVersion{}, false
}

func defaultWorkflowRuntime(language string) WorkflowRuntimeVersion {
	for _, runtime := range workflowRuntimeVersions[language] {
		if runtime.Recommended {
			return runtime
		}
	}
	return WorkflowRuntimeVersion{}
}

func workflowRuntimeBuildArg(language string) string {
	switch language {
	case workflowPresetGo:
		return "GO_VERSION"
	case workflowPresetNodeJS:
		return "NODE_VERSION"
	case workflowPresetPython:
		return "PYTHON_VERSION"
	default:
		return ""
	}
}

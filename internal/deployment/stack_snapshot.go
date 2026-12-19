package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"edo/internal/configfile"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/sshdeploy"
)

// 只记录发布时实际运行的镜像和配置身份。变量沿用运行冻结的授权版本，不保存正文。
type stackReleaseSnapshot struct {
	Endpoint string                          `json:"endpoint"`
	Digest   string                          `json:"command_digest"`
	Files    []stackEnvFile                  `json:"files"`
	Bindings []model.DeliveryVariableBinding `json:"bindings"`
	Services map[string]stackServiceIdentity `json:"services"`
}

type stackEnvFile struct {
	Path string `json:"path"`
	Hash string `json:"hash"`
}

type stackServiceIdentity struct {
	ImageID string `json:"image_id"`
	Hash    string `json:"config_hash"`
	Count   int    `json:"count"`
}

func stackInputFiles(ctx context.Context, scope dockerengine.ComposeProjectScope) ([]stackEnvFile, error) {
	parameters, err := configfile.ParseEnvFileParameters(scope.ConfigurationParameters, nil)
	if err != nil {
		return nil, errStackDynamic
	}
	staged, _ := ctx.Value(preparedFilesKey{}).([]sshdeploy.FileInput)
	files := make(map[string]string, len(staged))
	for _, file := range staged {
		if file.Directory != scope.WorkingDirectory || !configfile.ValidPath(file.Path) || files[file.Path] != "" || !dockerengine.IsValidImageID(file.Digest) {
			return nil, errStackDynamic
		}
		files[file.Path] = strings.TrimPrefix(file.Digest, "sha256:")
	}
	var result []stackEnvFile
	referenced := make(map[string]bool)
	for _, parameter := range parameters {
		if parameter.Configuration || files[parameter.Path] == "" {
			return nil, errStackDynamic
		}
		result = append(result, stackEnvFile{Path: parameter.Path, Hash: files[parameter.Path]})
		referenced[parameter.Path] = true
	}
	if len(files) != len(referenced) {
		return nil, errStackDynamic
	}
	return result, nil
}

func validStackBindings(record *model.DeploymentRecord, scope dockerengine.ComposeProjectScope) bool {
	if record.UsesDeliveryVariables != (len(scope.VariableBindings) > 0) {
		return false
	}
	for _, binding := range scope.VariableBindings {
		if binding.Kind != "env" || binding.IsSecret || binding.VariableID == "" || binding.Version == 0 ||
			binding.Name == "" || strings.HasPrefix(binding.Name, "COMPOSE_") || strings.HasPrefix(binding.Name, "EDO_") {
			return false
		}
	}
	return true
}

// 发布本身已在项目锁下通过镜像与健康检查。额外记录失败时只禁用此次快捷回退。
func (s *Service) captureStackRelease(ctx context.Context, record *model.DeploymentRecord) (string, error) {
	endpoint, scope, err := s.composeRuntimeScope(ctx, record)
	if err != nil {
		return "", err
	}
	files, err := stackInputFiles(ctx, scope)
	if err != nil || !validStackBindings(record, scope) {
		return "", errStackDynamic
	}
	snapshot := stackReleaseSnapshot{
		Endpoint: endpoint, Digest: record.CommandDigest, Files: files, Bindings: scope.VariableBindings,
		Services: make(map[string]stackServiceIdentity, len(scope.Services)),
	}
	_, images, _, err := readStackDefinition(record, scope, &snapshot)
	if err != nil {
		return "", err
	}
	// 纯摘要、无动态输入的历史路径不需要额外读取容器，也可与升级前的发布配对。
	if len(files) == 0 && len(scope.VariableBindings) == 0 {
		immutable := true
		for _, image := range images {
			if !immutableImageReference(image) {
				immutable = false
				break
			}
		}
		if immutable {
			return "", nil
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	state, err := s.docker.ComposeProjectRuntimeState(readCtx, endpoint, scope)
	if err != nil {
		return "", err
	}
	if len(state.Services) != len(images) {
		return "", errStackBaseline
	}
	for _, service := range state.Services {
		if service.Count == 0 || service.Count != service.ReadyCount || len(service.Containers) != service.Count {
			return "", errStackBaseline
		}
		first := service.Containers[0]
		if !dockerengine.IsValidImageID(first.ImageID) || !validStackHash(first.ConfigurationHash) {
			return "", errStackBaseline
		}
		for _, container := range service.Containers {
			if !container.Running || container.Image != images[service.Name] ||
				container.ImageID != first.ImageID || container.ConfigurationHash != first.ConfigurationHash {
				return "", errStackBaseline
			}
		}
		snapshot.Services[service.Name] = stackServiceIdentity{ImageID: first.ImageID, Hash: first.ConfigurationHash, Count: service.Count}
	}
	value, err := json.Marshal(snapshot)
	return string(value), err
}

func (s *Service) recordStackRelease(ctx context.Context, record *model.DeploymentRecord) {
	value, err := s.captureStackRelease(ctx, record)
	if err != nil && !errors.Is(err, errStackDynamic) {
		s.logger.WarnContext(ctx, "未能核实 Compose 镜像快照，此次发布无法快捷回退", "operation", "compose_stack_capture", "deployment_id", record.ID, "err", err)
	}
	record.ComposeRollbackSnapshot = value
}

func stackReleaseIdentity(record *model.DeploymentRecord, endpoint string, scope dockerengine.ComposeProjectScope) (*stackReleaseSnapshot, error) {
	if record.ComposeRollbackSnapshot == "" {
		return nil, nil
	}
	var snapshot stackReleaseSnapshot
	if json.Unmarshal([]byte(record.ComposeRollbackSnapshot), &snapshot) != nil ||
		snapshot.Digest != record.CommandDigest || snapshot.Endpoint != endpoint ||
		!validStackBindings(record, scope) || !slices.Equal(snapshot.Bindings, scope.VariableBindings) ||
		len(snapshot.Services) != len(scope.Services) {
		return nil, errStackChanged
	}
	parameters, err := configfile.ParseEnvFileParameters(scope.ConfigurationParameters, nil)
	if err != nil || len(parameters) != len(snapshot.Files) {
		return nil, errStackChanged
	}
	for index, file := range snapshot.Files {
		if parameters[index].Configuration || parameters[index].Path != file.Path || !configfile.ValidPath(file.Path) || !validStackHash(file.Hash) {
			return nil, errStackChanged
		}
	}
	for _, service := range scope.Services {
		identity := snapshot.Services[service]
		if !dockerengine.IsValidImageID(identity.ImageID) || !validStackHash(identity.Hash) || identity.Count < 1 || identity.Count > 256 {
			return nil, errStackHistory
		}
	}
	return &snapshot, nil
}

func matchingStackInputs(current, prior *stackReleaseSnapshot) bool {
	if current == nil || prior == nil {
		return current == prior
	}
	return slices.Equal(current.Files, prior.Files) && slices.Equal(current.Bindings, prior.Bindings)
}

func verifiedStackEnvFiles(value any, snapshot *stackReleaseSnapshot) bool {
	if snapshot == nil {
		return false
	}
	entries, ok := value.([]any)
	if !ok {
		entries = []any{value}
	}
	for _, entry := range entries {
		name, ok := entry.(string)
		if !ok || !slices.ContainsFunc(snapshot.Files, func(file stackEnvFile) bool {
			return file.Path == strings.TrimPrefix(name, "./")
		}) {
			return false
		}
	}
	return len(entries) > 0
}

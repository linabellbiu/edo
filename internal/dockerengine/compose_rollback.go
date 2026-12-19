package dockerengine

import (
	"context"
	"errors"

	"github.com/distribution/reference"
)

// ComposeRollbackImages 仅在用户预检或回退执行时读取，校验工作目录、全部副本以及不可变镜像的本机身份。
func (s *Service) ComposeRollbackImages(ctx context.Context, endpointID string, scope ComposeProjectScope, references []string) (RuntimeState, map[string]string, error) {
	return s.composeRollbackImages(ctx, endpointID, scope, references, nil)
}

// VerifiedComposeRollbackImages 仅允许校验发布时从容器冻结过镜像 ID 的引用。
// 标签从不作为身份依据，删除或重打标签后必须停止回退。
func (s *Service) VerifiedComposeRollbackImages(ctx context.Context, endpointID string, scope ComposeProjectScope, references []string, frozen map[string]string) (RuntimeState, map[string]string, error) {
	if len(frozen) == 0 {
		return RuntimeState{}, nil, ErrComposeImageUnavailable
	}
	return s.composeRollbackImages(ctx, endpointID, scope, references, frozen)
}

func (s *Service) composeRollbackImages(ctx context.Context, endpointID string, scope ComposeProjectScope, references []string, frozen map[string]string) (RuntimeState, map[string]string, error) {
	api, err := s.composeProjectClient(ctx, endpointID, scope)
	if err != nil {
		return RuntimeState{}, nil, err
	}
	defer api.Close()
	state, _, err := inspectComposeProject(ctx, api, scope)
	if err != nil {
		return RuntimeState{}, nil, err
	}
	ids := make(map[string]string)
	for _, ref := range references {
		if ids[ref] != "" {
			continue
		}
		if frozen != nil {
			if _, err := reference.ParseNormalizedNamed(ref); err != nil || !IsValidImageID(frozen[ref]) {
				return RuntimeState{}, nil, ErrComposeImageUnavailable
			}
		} else if _, err := parseImmutableComposeImage(ref); err != nil {
			return RuntimeState{}, nil, err
		}
		image, err := api.ImageInspect(ctx, ref)
		if err != nil || !IsValidImageID(image.ID) || frozen != nil && image.ID != frozen[ref] {
			return RuntimeState{}, nil, errors.Join(ErrComposeImageUnavailable, err)
		}
		ids[ref] = image.ID
	}
	return state, ids, nil
}

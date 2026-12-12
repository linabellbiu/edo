package dockerengine

import (
	"context"
	"errors"
)

// ComposeRollbackImages 仅在用户预检或回退执行时读取，校验工作目录、全部副本以及不可变镜像的本机身份。
func (s *Service) ComposeRollbackImages(ctx context.Context, endpointID string, scope ComposeProjectScope, references []string) (RuntimeState, map[string]string, error) {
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
		if _, err := parseImmutableComposeImage(ref); err != nil {
			return RuntimeState{}, nil, err
		}
		image, err := api.ImageInspect(ctx, ref)
		if err != nil || !IsValidImageID(image.ID) {
			return RuntimeState{}, nil, errors.Join(ErrComposeImageUnavailable, err)
		}
		ids[ref] = image.ID
	}
	return state, ids, nil
}

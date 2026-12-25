package deployment

import (
	"testing"

	"edo/internal/dockerengine"
)

func TestDeploymentPlatformsRespectContainerAndImageIdentity(t *testing.T) {
	cross := dockerengine.ContainerPlatform{ImageArchitecture: "amd64", HostArchitecture: "arm64"}
	native := dockerengine.ContainerPlatform{ImageArchitecture: "arm64", HostArchitecture: "arm64"}
	items := []dockerengine.Container{
		{ID: "old", Names: []string{"app"}, ImageID: "one", ContainerPlatform: cross},
		{ID: "two", ImageID: "other", ContainerPlatform: native},
	}
	single := &RuntimeState{Kind: "docker", ResourceID: "new", Name: "app"}
	applyContainerPlatforms(single, items)
	if single.ImageArchitecture != "" || single.HostArchitecture != "" {
		t.Fatal("重建后的同名容器沿用了原容器的架构")
	}
	single.ResourceID = "old"
	applyContainerPlatforms(single, items)
	if single.ContainerPlatform != cross {
		t.Fatal("单容器未显示实际平台")
	}
	for _, kind := range []string{"compose", "custom"} {
		state := &RuntimeState{Kind: kind, Services: []dockerengine.ComposeServiceState{
			{Containers: []dockerengine.ComposeContainerState{{ID: "old", ImageID: "one"}, {ID: "two", ImageID: "other"}, {ID: "old", ImageID: "changed"}}},
		}}
		applyContainerPlatforms(state, items)
		c := state.Services[0].Containers
		if c[0].ContainerPlatform != cross || c[1].ContainerPlatform != native || c[2].ImageArchitecture != "" || state.ImageArchitecture != "" {
			t.Fatalf("%s 实例未匹配真实容器及镜像: %+v", kind, state)
		}
	}
}

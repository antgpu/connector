package docker

import (
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
)

func runtimeInspection() container.InspectResponse {
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{State: &container.State{Running: true}, HostConfig: &container.HostConfig{NetworkMode: "bridge"}},
		Config:            &container.Config{Labels: map[string]string{"managed-by": "template-manager", "ai.antgpu.runtime": "unsloth", "ai.antgpu.runtime.port": "8000"}, Env: []string{"ANTGPU_RUNTIME_TOKEN=private"}},
		NetworkSettings:   &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{"bridge": {IPAddress: "172.18.0.2"}}},
	}
}

func TestDesktopIdleRuntimeUsesOnlyAuthenticatedLoopbackBinding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*container.InspectResponse)
		token  string
		valid  bool
	}{
		{"private loopback", func(*container.InspectResponse) {}, "private", true},
		{"wrong container name", func(i *container.InspectResponse) { i.Name = "/unrelated" }, "private", false},
		{"missing secret", func(*container.InspectResponse) {}, "", false},
		{"public port", func(i *container.InspectResponse) { i.NetworkSettings.Ports["8000/tcp"][0].HostIP = "0.0.0.0" }, "private", false},
		{"fixed port", func(i *container.InspectResponse) { i.HostConfig.PortBindings["8000/tcp"][0].HostPort = "12345" }, "private", false},
		{"other published port", func(i *container.InspectResponse) {
			i.NetworkSettings.Ports["22/tcp"] = []nat.PortBinding{{HostIP: "127.0.0.1", HostPort: "2222"}}
		}, "private", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := runtimeInspection()
			i.Name = "/antgpu-idle-" + fixtureIdleID
			i.Config.Labels["antgpu.idle_allocation_id"] = fixtureIdleID
			i.Config.Labels["ai.antgpu.runtime"] = "openai"
			i.HostConfig.PortBindings = nat.PortMap{"8000/tcp": {{HostIP: "127.0.0.1"}}}
			i.NetworkSettings.Ports = nat.PortMap{"8000/tcp": {{HostIP: "127.0.0.1", HostPort: "12345"}}, "22/tcp": nil}
			tc.mutate(&i)
			target, err := desktopIdleRuntimeURL(i, 8000, tc.token)
			if tc.valid {
				if err != nil || target.String() != "http://127.0.0.1:12345" {
					t.Fatalf("incorrect idle runtime URL: %v (%v)", target, err)
				}
			} else if err == nil {
				t.Fatal("unsafe runtime accepted")
			}
		})
	}
}

func TestRuntimeTargetUsesOnlyInspectedPrivateContainer(t *testing.T) {
	insp := runtimeInspection()
	target, err := runtimeTarget(insp)
	if err != nil || target.URL.String() != "http://172.18.0.2:8000" || target.Token != "private" {
		t.Fatalf("unexpected target: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*container.InspectResponse)
	}{
		{"unmanaged", func(i *container.InspectResponse) { delete(i.Config.Labels, "managed-by") }},
		{"stopped", func(i *container.InspectResponse) { i.State.Running = false }},
		{"host-network", func(i *container.InspectResponse) { i.HostConfig.NetworkMode = "host" }},
		{"other-container-network", func(i *container.InspectResponse) { i.HostConfig.NetworkMode = "container:other" }},
		{"invalid-port", func(i *container.InspectResponse) { i.Config.Labels["ai.antgpu.runtime.port"] = "65536" }},
		{"unknown-runtime", func(i *container.InspectResponse) { i.Config.Labels["ai.antgpu.runtime"] = "shell" }},
		{"public-address", func(i *container.InspectResponse) { i.NetworkSettings.Networks["bridge"].IPAddress = "8.8.8.8" }},
		{"loopback", func(i *container.InspectResponse) { i.NetworkSettings.Networks["bridge"].IPAddress = "127.0.0.1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := runtimeInspection()
			tc.mutate(&i)
			if _, err := runtimeTarget(i); err == nil {
				t.Fatal("unsafe/unavailable runtime accepted")
			}
		})
	}
}

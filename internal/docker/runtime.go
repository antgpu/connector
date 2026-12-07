package docker

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
)

type RuntimeTarget struct {
	Kind     string
	URL      *url.URL
	Token    string
	Username string
	Password string
}

func (s *Service) ContainerRuntime(ctx context.Context, id string) (RuntimeTarget, error) {
	insp, err := s.InspectContainer(ctx, id)
	if err != nil {
		return RuntimeTarget{}, err
	}
	return runtimeTarget(insp)
}

func runtimeTarget(insp container.InspectResponse) (RuntimeTarget, error) {
	var target RuntimeTarget
	if insp.ContainerJSONBase == nil || insp.State == nil || !insp.State.Running || insp.Config == nil || insp.HostConfig == nil || insp.NetworkSettings == nil {
		return target, fmt.Errorf("runtime container is not running")
	}
	if insp.Config.Labels["managed-by"] != "template-manager" {
		return target, fmt.Errorf("runtime requires a managed container")
	}
	// Host/container network modes would let a template address another runtime.
	mode := string(insp.HostConfig.NetworkMode)
	if mode == "host" || strings.HasPrefix(mode, "container:") {
		return target, fmt.Errorf("runtime requires an isolated container network")
	}
	target.Kind = insp.Config.Labels["ai.antgpu.runtime"]
	if target.Kind != "unsloth" && target.Kind != "openai" {
		return target, fmt.Errorf("template has no supported runtime configured")
	}
	port, err := strconv.Atoi(insp.Config.Labels["ai.antgpu.runtime.port"])
	if err != nil || port < 1 || port > 65535 {
		return target, fmt.Errorf("template runtime port is missing or invalid")
	}
	for _, entry := range insp.Config.Env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "ANTGPU_RUNTIME_TOKEN":
			target.Token = value
		case "ANTGPU_UNSLOTH_USERNAME":
			target.Username = value
		case "ANTGPU_UNSLOTH_PASSWORD":
			target.Password = value
		}
	}
	if runtime.GOOS == "windows" && insp.Config.Labels["antgpu.idle_allocation_id"] != "" {
		target.URL, err = desktopIdleRuntimeURL(insp, port, target.Token)
		return target, err
	}
	// Native Linux can dial the inspected container's private bridge directly.
	names := make([]string, 0, len(insp.NetworkSettings.Networks))
	for name := range insp.NetworkSettings.Networks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		n := insp.NetworkSettings.Networks[name]
		if n == nil {
			continue
		}
		ip := net.ParseIP(n.IPAddress)
		if ip == nil || !ip.IsPrivate() || ip.IsLoopback() {
			continue
		}
		target.URL = &url.URL{Scheme: "http", Host: net.JoinHostPort(ip.String(), strconv.Itoa(port))}
		return target, nil
	}
	return target, fmt.Errorf("runtime container has no private network address")
}

func desktopIdleRuntimeURL(insp container.InspectResponse, port int, token string) (*url.URL, error) {
	id := insp.Config.Labels["antgpu.idle_allocation_id"]
	if !idleID.MatchString(id) || insp.Name != "/antgpu-idle-"+id || insp.Config.Labels["ai.antgpu.runtime"] != "openai" || token == "" {
		return nil, fmt.Errorf("Docker Desktop runtime requires an authenticated idle workload")
	}
	key := nat.Port(strconv.Itoa(port) + "/tcp")
	requested := insp.HostConfig.PortBindings[key]
	bound := insp.NetworkSettings.Ports[key]
	if len(insp.HostConfig.PortBindings) != 1 || len(requested) != 1 || requested[0].HostIP != "127.0.0.1" || requested[0].HostPort != "" ||
		len(bound) != 1 || bound[0].HostIP != "127.0.0.1" {
		return nil, fmt.Errorf("Docker Desktop idle workload requires one dynamically assigned IPv4 loopback port")
	}
	for other, bindings := range insp.NetworkSettings.Ports {
		if other != key && len(bindings) != 0 {
			return nil, fmt.Errorf("Docker Desktop idle workload binds an unexpected port")
		}
	}
	hostPort, err := strconv.Atoi(bound[0].HostPort)
	if err != nil || hostPort < 1 || hostPort > 65535 {
		return nil, fmt.Errorf("Docker Desktop idle runtime port is invalid")
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(hostPort))}, nil
}

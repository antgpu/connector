package docker

import (
	"context"
	"errors"
	"fmt"

	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/errdefs"
)

// One atomic eviction unit for a multi-file model. Never accept a volume
// name, path or driver from a template. Docker refuses to delete a live mount.
const idleCacheName = "antgpu-idle-weights-v1"
const idleCacheLabel = "ai.antgpu.idle-weights"

type cacheVolumes interface {
	VolumeInspect(context.Context, string) (volume.Volume, error)
	VolumeCreate(context.Context, volume.CreateOptions) (volume.Volume, error)
	VolumeRemove(context.Context, string, bool) error
}

func ownedCache(v volume.Volume) bool {
	return v.Name == idleCacheName && v.Driver == "local" && v.Scope == "local" && len(v.Options) == 0 && v.Labels[idleCacheLabel] == "v1"
}

func mountIdleCache(ctx context.Context, cli cacheVolumes, create bool) (mount.Mount, error) {
	v, err := cli.VolumeInspect(ctx, idleCacheName)
	if create && errdefs.IsNotFound(err) {
		v, err = cli.VolumeCreate(ctx, volume.CreateOptions{Name: idleCacheName, Driver: "local", Labels: map[string]string{idleCacheLabel: "v1"}})
	}
	if err != nil {
		return mount.Mount{}, fmt.Errorf("inspect or create idle cache: %w", err)
	}
	if !ownedCache(v) {
		return mount.Mount{}, errors.New("idle cache volume ownership mismatch")
	}
	return mount.Mount{Type: mount.TypeVolume, Source: v.Name, Target: "/models", VolumeOptions: &mount.VolumeOptions{NoCopy: true}}, nil
}

// RemoveIdleCache only removes the Connector's own unmounted local volume.
// The caller must remeasure the filesystem even on success.
func RemoveIdleCache(ctx context.Context, cli cacheVolumes) error {
	v, err := cli.VolumeInspect(ctx, idleCacheName)
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !ownedCache(v) {
		return errors.New("idle cache volume ownership mismatch")
	}
	if err = cli.VolumeRemove(ctx, v.Name, false); errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// CheckIdleCache only inspects local objects. Weight integrity is checked
// independently by the worker before a replica can become ready.
func CheckIdleCache(ctx context.Context, cli cacheVolumes) error {
	_, err := mountIdleCache(ctx, cli, false)
	return err
}

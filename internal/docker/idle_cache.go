package docker

import (
	"context"
	"errors"
	"slices"
	"strings"

	protocol "github.com/antgpu/connector-protocol"
	"github.com/antgpu/connector/internal/hw"
	pkgdocker "github.com/antgpu/connector/pkg/docker"
)

// Only the backend can opt in a reviewed template. Keep the shared volume
// free of startup scripts, runtime overrides and client-provided paths.
func validateWeightCache(t protocol.Template) error {
	minDisk := (45000000000 + (1 << 20) - 1) >> 20
	if slices.Contains(t.EnvironmentVariables, "SWARMIND_FETCH_PILOT=cached") {
		minDisk = 8192
	}
	if t.OnStartScript != "" || t.DiskSpaceMB < minDisk || !strings.HasPrefix(t.ImagePath, "registry.swarmind.ai/") {
		return ErrIdleConflict
	}
	seen := map[string]bool{}
	for _, entry := range t.EnvironmentVariables {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || seen[key] {
			return ErrIdleConflict
		}
		seen[key] = true
		switch key {
		case "SWARMIND_FETCH_PILOT":
			if value != "1" && value != "cached" {
				return ErrIdleConflict
			}
		case "SWARMIND_CACHE_MAX_BYTES":
			if value != "45000000000" {
				return ErrIdleConflict
			}
		case "SWARMIND_ORIGIN_RANGES":
			if value != "1" && value != "4" {
				return ErrIdleConflict
			}
		case "SWARMIND_PILOT_MODEL":
			if value == "" {
				return ErrIdleConflict
			}
		default:
			return ErrIdleConflict
		}
	}
	if !seen["SWARMIND_FETCH_PILOT"] || !seen["SWARMIND_CACHE_MAX_BYTES"] || !seen["SWARMIND_PILOT_MODEL"] {
		return ErrIdleConflict
	}
	return nil
}

// PrepareIdleStorage serializes with launch, release and expiry. Never infer
// free bytes from the volume size: Desktop's backing disk can remain full.
func (s *Service) PrepareIdleStorage(ctx context.Context, required uint64, measure func(context.Context) (*hw.DockerStorageInfo, error)) (*hw.DockerStorageInfo, error) {
	if required == 0 {
		return nil, errors.New("missing rental storage requirement")
	}
	if err := lockIdleWorkload(ctx); err != nil {
		return nil, err
	}
	defer func() { <-idleWorkload }()
	sample, err := measure(ctx)
	if err != nil {
		return nil, err
	}
	if sample.FreeBytes >= required || required > sample.TotalBytes {
		return sample, nil
	}
	cli, err := s.newClient()
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	if err = pkgdocker.RemoveIdleCache(ctx, cli); err != nil {
		return nil, err
	}
	return measure(ctx)
}

func (s *Service) CheckIdleCache(ctx context.Context, image string) error {
	if !idleImage.MatchString(image) || !strings.HasPrefix(image, "registry.swarmind.ai/") {
		return ErrIdleConflict
	}
	if err := lockIdleWorkload(ctx); err != nil {
		return err
	}
	defer func() { <-idleWorkload }()
	cli, err := s.newClient()
	if err != nil {
		return err
	}
	defer cli.Close()
	if _, err = cli.ImageInspect(ctx, image); err != nil {
		return err
	}
	return pkgdocker.CheckIdleCache(ctx, cli)
}

// DiscardIdleCache ends a provider's retention window. Serialize with launches
// and still rely on Docker to refuse any volume referenced by a container.
func (s *Service) DiscardIdleCache(ctx context.Context) error {
	if err := lockIdleWorkload(ctx); err != nil {
		return err
	}
	defer func() { <-idleWorkload }()
	cli, err := s.newClient()
	if err != nil {
		return err
	}
	defer cli.Close()
	return pkgdocker.RemoveIdleCache(ctx, cli)
}

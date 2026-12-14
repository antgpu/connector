package docker

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/errdefs"
)

type cacheFixture struct {
	v    volume.Volume
	busy bool
}

func (f *cacheFixture) VolumeInspect(_ context.Context, n string) (volume.Volume, error) {
	if n != f.v.Name {
		return volume.Volume{}, errdefs.NotFound(errors.New("missing"))
	}
	return f.v, nil
}
func (f *cacheFixture) VolumeCreate(_ context.Context, o volume.CreateOptions) (volume.Volume, error) {
	f.v = volume.Volume{Name: o.Name, Labels: o.Labels, Driver: o.Driver, Scope: "local"}
	return f.v, nil
}
func (f *cacheFixture) VolumeRemove(_ context.Context, n string, force bool) error {
	if n != f.v.Name || force || f.busy {
		return errors.New("in use")
	}
	f.v = volume.Volume{}
	return nil
}
func TestIdleCacheLifecycle(t *testing.T) {
	ctx := t.Context()
	f := new(cacheFixture)
	if _, err := mountIdleCache(ctx, f, false); err == nil || f.v.Name != "" {
		t.Fatal("created cache on warm-only miss")
	}
	m, err := mountIdleCache(ctx, f, true)
	if err != nil || m.Target != "/models" || !m.VolumeOptions.NoCopy || m.Source != idleCacheName {
		t.Fatal(m, err)
	}
	if _, err := mountIdleCache(ctx, f, false); err != nil {
		t.Fatal(err)
	}
	f.busy = true
	if RemoveIdleCache(ctx, f) == nil {
		t.Fatal("deleted active cache")
	}
	f.busy = false
	for range 2 {
		if err := RemoveIdleCache(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
}
func TestRejectProviderVolume(t *testing.T) {
	for _, mutate := range []func(*volume.Volume){
		func(v *volume.Volume) { v.Labels = nil },
		func(v *volume.Volume) { v.Driver = "other" },
		func(v *volume.Volume) { v.Scope = "global" },
		func(v *volume.Volume) { v.Options = map[string]string{"type": "none", "o": "bind"} },
	} {
		f := new(cacheFixture)
		if _, err := mountIdleCache(t.Context(), f, true); err != nil {
			t.Fatal(err)
		}
		mutate(&f.v)
		if _, err := mountIdleCache(t.Context(), f, true); err == nil {
			t.Fatal("accepted foreign volume")
		}
		if RemoveIdleCache(t.Context(), f) == nil || f.v.Name == "" {
			t.Fatal("removed foreign volume")
		}
	}
}

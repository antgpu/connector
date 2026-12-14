package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

// Run on a local daemon with alpine:3.24 already present. Translate the
// production name to a unique fixture so an existing cache is never touched.
type temporaryCache struct {
	*client.Client
	name string
}

func (v temporaryCache) VolumeInspect(ctx context.Context, name string) (volume.Volume, error) {
	if name != idleCacheName {
		return volume.Volume{}, fmt.Errorf("unexpected volume")
	}
	x, err := v.Client.VolumeInspect(ctx, v.name)
	x.Name = name
	return x, err
}
func (v temporaryCache) VolumeCreate(ctx context.Context, o volume.CreateOptions) (volume.Volume, error) {
	if o.Name != idleCacheName {
		return volume.Volume{}, fmt.Errorf("unexpected volume")
	}
	o.Name = v.name
	x, err := v.Client.VolumeCreate(ctx, o)
	x.Name = idleCacheName
	return x, err
}
func (v temporaryCache) VolumeRemove(ctx context.Context, name string, force bool) error {
	if name != idleCacheName || force {
		return fmt.Errorf("unexpected removal")
	}
	return v.Client.VolumeRemove(ctx, v.name, false)
}

func TestLocalDockerIdleCache(t *testing.T) {
	if os.Getenv("ANTGPU_TEST_LOCAL_IDLE_CACHE") != "1" {
		t.Skip("local Docker opt-in")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	name := fmt.Sprintf("antgpu-test-idle-%d", time.Now().UnixNano())
	v := temporaryCache{cli, name}
	mount, err := mountIdleCache(ctx, v, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.VolumeRemove(context.Background(), name, false)
	run := func(args ...string) {
		t.Helper()
		if b, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	spec := "type=volume,src=" + name + ",dst=" + mount.Target + ",volume-nocopy"
	run("run", "--rm", "--network=none", "--pull=never", "--mount", spec, "alpine:3.24", "sh", "-ec", "dd if=/dev/urandom of=/models/fixture bs=1048576 count=4; sha256sum /models/fixture >/models/check")
	if _, err := mountIdleCache(ctx, v, false); err != nil {
		t.Fatal(err)
	}
	run("create", "--name", name, "--network=none", "--pull=never", "--mount", spec, "alpine:3.24", "sha256sum", "-c", "/models/check")
	defer exec.Command("docker", "rm", "-f", name).Run()
	if err := RemoveIdleCache(ctx, v); err == nil {
		t.Fatal("removed referenced volume")
	}
	run("start", "-a", name)
	run("rm", "-v", name)
	if err := RemoveIdleCache(ctx, v); err != nil {
		t.Fatal(err)
	}
	if _, err := mountIdleCache(ctx, v, false); err == nil {
		t.Fatal("cache survived cleanup")
	}
	if err := RemoveIdleCache(ctx, v); err != nil {
		t.Fatal(err)
	}
}

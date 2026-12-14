package docker

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	protocol "github.com/antgpu/connector-protocol"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
)

const fixtureIdleID = "cd60673e-2495-42f8-aad7-31e936b7ecb4"

func TestIdleWorkloadCheckUsesRentalManagedFilter(t *testing.T) {
	for _, tc := range []struct {
		name, filteredContainers string
		blocked                  bool
	}{
		{"provider workload excluded", `[]`, false},
		{"managed workload blocks", `[{"Id":"managed","State":"running"}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				f, err := filters.FromJSON(r.URL.Query().Get("filters"))
				labels := f.Get("label")
				if err != nil || r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/containers/json") ||
					r.URL.Query().Get("all") == "1" || len(labels) != 1 || labels[0] != "managed-by=template-manager" {
					t.Errorf("unexpected Docker workload check: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, tc.filteredContainers)
			}))
			defer server.Close()
			cli, err := client.NewClientWithOpts(client.WithHost(strings.Replace(server.URL, "http://", "tcp://", 1)), client.WithVersion("1.47"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			err = checkIdleManagedWorkloads(t.Context(), cli)
			if (tc.blocked && !errors.Is(err, ErrIdleConflict)) || (!tc.blocked && err != nil) {
				t.Fatalf("workload check returned %v, want blocked=%t", err, tc.blocked)
			}
		})
	}
}

func idleFixtureDocker(t *testing.T, exists bool, owner string) (*Service, *atomic.Bool, *atomic.Int32) {
	t.Helper()
	containerID := strings.Repeat("a", 64)
	present, removes := new(atomic.Bool), new(atomic.Int32)
	present.Store(exists)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/") && strings.HasSuffix(r.URL.Path, "/json"):
			if !present.Load() {
				http.Error(w, `{"message":"No such container"}`, http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"Id":%q,"Config":{"Labels":{"managed-by":"template-manager","antgpu.idle_allocation_id":%q}},"State":{"Running":true}}`, containerID, owner)
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/"+containerID):
			removes.Add(1)
			present.Store(false)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Docker operation: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	return &Service{newClient: func() (*client.Client, error) {
		return client.NewClientWithOpts(client.WithHost(strings.Replace(server.URL, "http://", "tcp://", 1)), client.WithVersion("1.47"))
	}}, present, removes
}

func idleFixtureDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "private")
}

func TestIdleReleasePersistsFenceBeforeAWorkloadStarts(t *testing.T) {
	s, _, removes := idleFixtureDocker(t, false, fixtureIdleID)
	path := filepath.Join(idleFixtureDir(t), fixtureIdleID+".json")
	if err := s.releaseIdleLocked(t.Context(), path, fixtureIdleID); err != nil {
		t.Fatal(err)
	}
	reopened, err := readIdle(path)
	if err != nil || reopened.Phase != "released" || removes.Load() != 0 {
		t.Fatalf("durable release = %+v, %v", reopened, err)
	}
	if err := s.releaseIdleLocked(t.Context(), path, fixtureIdleID); err != nil {
		t.Fatal(err)
	}
}

func TestIdleReleaseRemovesOnlyOwnedWorkloadAndRecovers(t *testing.T) {
	s, present, removes := idleFixtureDocker(t, true, fixtureIdleID)
	path := filepath.Join(idleFixtureDir(t), fixtureIdleID+".json")
	if err := writeIdle(path, idleRecord{"starting", time.Now().Add(time.Minute), ""}); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseIdleLocked(t.Context(), path, fixtureIdleID); err != nil {
		t.Fatal(err)
	}
	if present.Load() || removes.Load() != 1 {
		t.Fatal("owned workload was not released")
	}
	reopened, err := readIdle(path)
	if err != nil || reopened.Phase != "released" {
		t.Fatalf("release not persisted: %+v, %v", reopened, err)
	}
	if err := s.releaseIdleLocked(t.Context(), path, fixtureIdleID); err != nil || removes.Load() != 1 {
		t.Fatalf("release repeated Docker remove: %v", err)
	}
}

func TestIdleReleaseAfterConfirmedCreateAndFailedStart(t *testing.T) {
	s, _, removes := idleFixtureDocker(t, false, fixtureIdleID)
	path := filepath.Join(idleFixtureDir(t), fixtureIdleID+".json")
	if err := writeIdle(path, idleRecord{"starting", time.Now().Add(time.Minute), strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseIdleLocked(t.Context(), path, fixtureIdleID); err != nil {
		t.Fatal(err)
	}
	reopened, err := readIdle(path)
	if err != nil || reopened.Phase != "released" || removes.Load() != 0 {
		t.Fatalf("expected to release the absent, previously identified container: %+v, %v", reopened, err)
	}
}

func TestIdleReleaseRefusesUnknownLaunchOrForeignWorkload(t *testing.T) {
	for _, tc := range []struct {
		name   string
		exists bool
		owner  string
	}{
		{"ambiguous launch", false, fixtureIdleID},
		{"foreign workload", true, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, removes := idleFixtureDocker(t, tc.exists, tc.owner)
			path := filepath.Join(idleFixtureDir(t), fixtureIdleID+".json")
			if err := writeIdle(path, idleRecord{"starting", time.Now().Add(time.Minute), ""}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := s.releaseIdleLocked(t.Context(), path, fixtureIdleID); !errors.Is(err, ErrIdleConflict) {
					t.Fatalf("unconfirmed released: %v", err)
				}
			}
			if removes.Load() != 0 {
				t.Fatal("removed a workload without ownership")
			}
		})
	}
}

func TestIdleReleaseCancelsBeforeCreateAndFencesLateLaunch(t *testing.T) {
	id := "d38e4ed1-4530-4b9e-989e-57f149d990d0"
	ctx, done, err := beginIdlePull(t.Context(), id, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	defer completeIdleRelease(id)
	signalIdleRelease(id)
	if ctx.Err() == nil {
		t.Fatal("release did not cancel an image pull")
	}
	if err := allowIdleCreate(ctx, id); err == nil {
		t.Fatal("release allowed a late Docker create")
	}
	if _, _, err := beginIdlePull(t.Context(), id, time.Now().Add(time.Minute)); !errors.Is(err, ErrIdleConflict) {
		t.Fatalf("late pull was not fenced: %v", err)
	}
}

func TestIdleReleaseStillFencesStartAfterConnectorRestart(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("idle workloads require Linux or Windows with Docker Desktop")
	}
	s, _, removes := idleFixtureDocker(t, false, fixtureIdleID)
	dir := idleFixtureDir(t)
	if err := s.ReleaseIdle(t.Context(), dir, fixtureIdleID); err != nil {
		t.Fatal(err)
	}
	restarted := Service{newClient: func() (*client.Client, error) {
		t.Error("a late start contacted Docker after durable release")
		return nil, errors.New("unexpected Docker call")
	}}
	template := protocol.Template{IsPrivate: true, VRAMRequiredGB: 1, ImagePath: "example/fixture@sha256:" + strings.Repeat("a", 64),
		DockerOptions: "--label ai.antgpu.runtime=openai --label ai.antgpu.runtime.port=8080"}
	if _, err := restarted.StartIdle(t.Context(), dir, fixtureIdleID, time.Now().Add(time.Minute), template, false, nil); !errors.Is(err, ErrIdleConflict) {
		t.Fatalf("released allocation accepted after restart: %v", err)
	}
	if removes.Load() != 0 {
		t.Fatal("unused allocation removed a container")
	}
}

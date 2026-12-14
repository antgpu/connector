package docker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	protocol "github.com/antgpu/connector-protocol"
	"github.com/antgpu/connector/internal/hw"
	"github.com/docker/docker/client"
)

func TestIdleCacheSettings(t *testing.T) {
	valid := protocol.Template{ImagePath: "registry.swarmind.ai/worker@sha256:" + strings.Repeat("a", 64), DiskSpaceMB: 73728, EnvironmentVariables: []string{"SWARMIND_FETCH_PILOT=cached", "SWARMIND_PILOT_MODEL=qwen", "SWARMIND_CACHE_MAX_BYTES=45000000000"}}
	if err := validateWeightCache(valid); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*protocol.Template){
		func(v *protocol.Template) { v.DiskSpaceMB = 10 },
		func(v *protocol.Template) { v.ImagePath = "foreign.example/worker" },
		func(v *protocol.Template) { v.OnStartScript = "true" },
		func(v *protocol.Template) {
			v.EnvironmentVariables = append(v.EnvironmentVariables, "SWARMIND_MODEL_CACHE=/tmp")
		},
		func(v *protocol.Template) {
			v.EnvironmentVariables = append(v.EnvironmentVariables, "SWARMIND_FETCH_PILOT=1")
		},
	} {
		v := valid
		change(&v)
		if validateWeightCache(v) == nil {
			t.Fatal("allowed unapproved cache settings")
		}
	}
}

func TestPrepareIdleStorageMeasuresActualSpace(t *testing.T) {
	for _, after := range []uint64{10, 15} {
		removed := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/volumes/antgpu-idle-weights-v1") {
				t.Error(r.URL.Path)
			}
			if r.Method == "GET" {
				fmt.Fprint(w, `{"Name":"antgpu-idle-weights-v1","Driver":"local","Scope":"local","Labels":{"ai.antgpu.idle-weights":"v1"}}`)
				return
			}
			if r.Method != "DELETE" || r.URL.Query().Get("force") == "1" {
				t.Error("unexpected deletion")
			}
			removed = true
			w.WriteHeader(204)
		}))
		defer srv.Close()
		s := &Service{newClient: func() (*client.Client, error) {
			return client.NewClientWithOpts(client.WithHost("tcp://"+strings.TrimPrefix(srv.URL, "http://")), client.WithVersion("1.47"))
		}}
		probe := func(context.Context) (*hw.DockerStorageInfo, error) {
			free := uint64(10)
			if removed {
				free = after
			}
			return &hw.DockerStorageInfo{TotalBytes: 20, FreeBytes: free}, nil
		}
		if _, err := s.PrepareIdleStorage(t.Context(), 10, probe); err != nil || removed {
			t.Fatal("unneeded eviction", err)
		}
		got, err := s.PrepareIdleStorage(t.Context(), 14, probe)
		if err != nil || !removed || got.FreeBytes != after {
			t.Fatal("failed to use actual post-delete space", got, err)
		}
	}
}

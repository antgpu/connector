package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"

	protocol "github.com/antgpu/connector-protocol"
	"github.com/antgpu/connector/internal/docker"
	"github.com/antgpu/connector/internal/hw"
	"github.com/go-chi/chi/v5"
)

func (s APIService) startIdle(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpiresAt      time.Time         `json:"expires_at"`
		PersistWeights bool              `json:"persist_weights,omitempty"`
		Template       protocol.Template `json:"template"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid idle workload request", http.StatusBadRequest)
		return
	}
	allocationID := chi.URLParam(r, "id")
	progress := s.idlePullReporter(r.Context(), allocationID, time.Now)
	id, err := s.dockerService().StartIdle(r.Context(), s.StateDir, allocationID, input.ExpiresAt, input.Template, input.PersistWeights, progress)
	if err != nil {
		log.Printf("idle allocation %q start failed: %v", allocationID, err)
		http.Error(w, "idle workload start is not confirmed", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"container_id": id})
}

// Docker serializes progress events. Sample one layer at a time, without
// forwarding raw registry messages or holding up a pull or paid handoff.
func (s APIService) idlePullReporter(ctx context.Context, id string, now func() time.Time) func(docker.PullProgress) {
	var next time.Time
	layers := make(map[string]int)
	return func(p docker.PullProgress) {
		if ctx.Err() != nil || p.LayerID == "" || p.Total <= 0 || p.Current < 0 || p.Current > p.Total {
			return
		}
		if p.Status != "Downloading" && p.Status != "Extracting" {
			return
		}
		if layers[p.LayerID] == 0 {
			layers[p.LayerID] = len(layers) + 1
		}
		at := now()
		if at.Before(next) {
			return
		}
		next = at.Add(30 * time.Second)
		entry := ConnectorLogInput{
			Phase: "idle_pull", Message: "Idle image layer progress",
			Fields: map[string]any{"allocation_id": id, "stage": p.Status, "layer": layers[p.LayerID], "layer_current": p.Current, "layer_total": p.Total},
		}
		go func() { _ = s.SendConnectorLog(ctx, s.MachineAuthData.MachineToken, entry) }()
	}
}

func (s APIService) releaseIdle(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.dockerService().ReleaseIdle(r.Context(), s.StateDir, id); err != nil {
		log.Printf("idle allocation %q release failed: %v", id, err)
		http.Error(w, "idle workload release is not confirmed", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// The private backend calls this only after fencing new idle claims and
// confirming release. No caller-supplied volume, path or container ID.
func (s APIService) prepareIdleStorage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Required uint64 `json:"required_free_bytes"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.Required == 0 || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid storage requirement", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	result, err := s.dockerService().PrepareIdleStorage(ctx, in.Required, hw.MeasureDockerStorage)
	if err != nil {
		http.Error(w, "fresh storage measurement unavailable", http.StatusConflict)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (s APIService) checkIdleCache(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Image string `json:"runtime_image"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.Image == "" || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid cache check", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	if err := s.dockerService().CheckIdleCache(ctx, in.Image); err != nil {
		http.Error(w, "local cache unavailable", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s APIService) discardIdleCache(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 || r.URL.RawQuery != "" || r.Header.Get("X-AntGPU-Cache-Action") != "end-retention" {
		http.Error(w, "invalid cache discard", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.dockerService().DiscardIdleCache(ctx); err != nil {
		http.Error(w, "idle cache removal not confirmed", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

package api

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	protocol "github.com/antgpu/connector-protocol"
	"github.com/go-chi/chi/v5"
)

func (s APIService) startIdle(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpiresAt time.Time         `json:"expires_at"`
		Template  protocol.Template `json:"template"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid idle workload request", http.StatusBadRequest)
		return
	}
	allocationID := chi.URLParam(r, "id")
	id, err := s.dockerService().StartIdle(r.Context(), s.StateDir, allocationID, input.ExpiresAt, input.Template)
	if err != nil {
		log.Printf("idle allocation %q start failed: %v", allocationID, err)
		http.Error(w, "idle workload start is not confirmed", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"container_id": id})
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

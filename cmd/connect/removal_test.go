package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/antgpu/connector/internal/api"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	nebulaConfig "github.com/slackhq/nebula/config"
)

func TestRemovedMachineDoesNotUseCachedTunnelConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(TunnelConfigPath, []byte("cached: true"), 0o600); err != nil {
		t.Fatal(err)
	}
	machineID, removalID := uuid.NewString(), uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		fmt.Fprintf(w, `{"code":"machine_removed","machine_id":%q,"removal_id":%q}`, machineID, removalID)
	}))
	defer server.Close()
	s := api.APIService{APIAddr: server.URL, MachineAuthData: api.MachineAuthData{MachineID: machineID, MachineToken: "old-token"}}
	var removed *api.MachineRemovedError
	err := loadOrFetchConnectionConfig(nebulaConfig.NewC(logrus.New()), &s, "")
	if !errors.As(err, &removed) || removed.Notice.RemovalID != removalID {
		t.Fatalf("expected removal notice instead of cached config, got %v", err)
	}
}

func TestRemovalMarkerStopsStartupWithoutCredentials(t *testing.T) {
	t.Chdir(t.TempDir())
	want := api.ConnectorRemoveInput{MachineID: uuid.NewString(), RemovalID: uuid.NewString(), Reason: "removed_from_platform"}
	if err := writeRemovalMarker(want); err != nil {
		t.Fatal(err)
	}
	got, err := readRemovalMarker()
	if err != nil || got == nil || *got != want {
		t.Fatalf("removal marker = %+v, %v", got, err)
	}
	if err := run(context.Background(), runtimeOptions{}, nil); err != nil {
		t.Fatalf("stopped connector tried to start again: %v", err)
	}
}

func TestAcknowledgeRemovalRetriesTemporaryFailure(t *testing.T) {
	removalID := uuid.NewString()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := requests.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/machines/removals/"+removalID+"/ack" ||
			r.Header.Get("Authorization") != "Bearer old-token" {
			t.Errorf("unexpected acknowledgement request: %s %s", r.Method, r.URL.Path)
		}
		if count == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	s := api.APIService{APIAddr: server.URL, MachineAuthData: api.MachineAuthData{MachineToken: "old-token"}}
	if err := acknowledgeConnectorRemoval(s, removalID); err != nil || requests.Load() != 2 {
		t.Fatalf("acknowledgement after %d requests: %v", requests.Load(), err)
	}
}

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/antgpu/connector/internal/docker"
)

func TestIdlePullReporter(t *testing.T) {
	events := make(chan ConnectorLogInput, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/machines/connector/logs" || r.Header.Get("Authorization") != "Bearer machine" {
			t.Error("incorrect log route or identity")
		}
		var entry ConnectorLogInput
		if err := json.NewDecoder(r.Body).Decode(&entry); err != nil {
			t.Error(err)
		}
		events <- entry
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	s := APIService{APIAddr: server.URL, MachineAuthData: MachineAuthData{MachineToken: "machine"}}
	now := time.Now()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	report := s.idlePullReporter(ctx, "qa-id", func() time.Time { calls++; return now })
	check := func(stage string, layer float64) {
		t.Helper()
		select {
		case entry := <-events:
			encoded, _ := json.Marshal(entry)
			f := entry.Fields
			if strings.Contains(string(encoded), "private") || entry.Phase != "idle_pull" || f["allocation_id"] != "qa-id" || f["stage"] != stage || f["layer"] != layer || f["layer_current"] != float64(4) || f["layer_total"] != float64(8) {
				t.Fatalf("unexpected progress: %s", encoded)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing progress")
		}
	}
	p := docker.PullProgress{LayerID: "private-layer", Status: "private registry response", Current: 4, Total: 8}
	report(p)
	p.Status = "Downloading"
	report(p)
	check("Downloading", 1)
	p.LayerID = "private-next"
	now = now.Add(29 * time.Second)
	report(p)
	now = now.Add(time.Second)
	p.Status = "Extracting"
	report(p)
	check("Extracting", 2)
	cancel()
	now = now.Add(time.Minute)
	report(p)
	if calls != 3 {
		t.Fatal("unexpected progress sampling", calls)
	}
}

func TestIdleCacheRequiresMachineAuthentication(t *testing.T) {
	s := APIService{MachineAuthData: MachineAuthData{MachineToken: "fixture"}}
	for path, handler := range map[string]http.HandlerFunc{"/idle-cache": s.discardIdleCache, "/idle-cache/check": s.checkIdleCache, "/idle-cache/prepare-rent": s.prepareIdleStorage} {
		for _, tc := range []struct {
			token string
			code  int
		}{{"", 401}, {"other", 401}, {"fixture", 400}} {
			req := httptest.NewRequest("POST", path, strings.NewReader(`{"volume":"foreign","required_free_bytes":1}`))
			req.Header.Set("X-Machine-Token", tc.token)
			out := httptest.NewRecorder()
			s.machineTokenAuthMiddleware(handler).ServeHTTP(out, req)
			if out.Code != tc.code {
				t.Fatalf("%s got %d want %d", path, out.Code, tc.code)
			}
		}
	}
}

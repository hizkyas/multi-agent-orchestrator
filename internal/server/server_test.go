package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/hizkyas/orchestrator/internal/fsm"
	"github.com/hizkyas/orchestrator/internal/store"
)

func TestServerListDetailAndApprove(t *testing.T) {
	st, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "runs.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateRun(store.RunRecord{
		RunID:        "run-ui-1",
		Prompt:       "Add healthcheck",
		Status:       "NEEDS_HUMAN",
		CurrentState: string(fsm.StateNeedsHuman),
		TotalTokens:  420,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.RecordTransition("run-ui-1", "INIT", "NEEDS_HUMAN", "ready for human review")

	orch := fsm.NewOrchestrator(fsm.Config{}, nil, st, nil, nil)
	h := NewHandler(st, orch)

	req := httptest.NewRequest(http.MethodGet, "/api/runs", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs status=%d", rec.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/runs/run-ui-1/approve", bytes.NewBufferString(`{"reviewer":"alice","note":"lgtm"}`))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST approve status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	var body struct {
		Run store.RunRecord `json:"run"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Run.CurrentState != string(fsm.StateApproved) {
		t.Fatalf("expected APPROVED, got %s", body.Run.CurrentState)
	}

	req3 := httptest.NewRequest(http.MethodGet, "/api/runs/run-ui-1/stream", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("GET stream status=%d", rec3.Code)
	}
	if ct := rec3.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("expected text/event-stream, got %s", ct)
	}
}

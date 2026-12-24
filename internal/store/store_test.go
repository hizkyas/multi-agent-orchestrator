package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLiteStoreAndTraceWriter(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "runs.db")
	st, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	run := RunRecord{
		RunID:        "run-1",
		Prompt:       "Add CRUD endpoint",
		Status:       "RUNNING",
		CurrentState: "PM",
		WorkspaceDir: dir,
	}
	if err := st.CreateRun(run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := st.RecordTransition("run-1", "INIT", "PM", "started"); err != nil {
		t.Fatalf("RecordTransition: %v", err)
	}
	if err := st.SaveArtifact("run-1", "SpecTicket", `{"ticket_id":"T-1"}`); err != nil {
		t.Fatalf("SaveArtifact: %v", err)
	}
	art, err := st.GetArtifact("run-1", "SpecTicket")
	if err != nil || art != `{"ticket_id":"T-1"}` {
		t.Fatalf("GetArtifact mismatch: %q, err=%v", art, err)
	}
	got, err := st.GetRun("run-1")
	if err != nil || got.CurrentState != "PM" {
		t.Fatalf("GetRun mismatch: %+v, err=%v", got, err)
	}
	transitions, err := st.ListTransitions("run-1")
	if err != nil || len(transitions) != 1 {
		t.Fatalf("ListTransitions mismatch: %+v, err=%v", transitions, err)
	}

	tracePath := filepath.Join(dir, "trace.jsonl")
	tw, err := NewTraceWriter(tracePath, nil)
	if err != nil {
		t.Fatalf("NewTraceWriter: %v", err)
	}
	if err := tw.Append(TraceEvent{RunID: "run-1", EventType: "transition", FromState: "INIT", ToState: "PM"}); err != nil {
		t.Fatalf("TraceWriter.Append: %v", err)
	}
	raw, err := os.ReadFile(tracePath)
	if err != nil || !strings.Contains(string(raw), `"from_state":"INIT"`) {
		t.Fatalf("unexpected trace.jsonl: %q, err=%v", string(raw), err)
	}

	otelPath := filepath.Join(dir, "otel_spans.json")
	spans, err := ExportOTelSpans(st, "run-1", otelPath)
	if err != nil || len(spans) != 1 {
		t.Fatalf("ExportOTelSpans failed: spans=%+v, err=%v", spans, err)
	}
}

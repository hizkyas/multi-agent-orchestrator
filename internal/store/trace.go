package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// TraceEvent represents a single machine-readable event written to trace.jsonl and SQLite.
type TraceEvent struct {
	Timestamp    string  `json:"timestamp"`
	RunID        string  `json:"run_id"`
	EventType    string  `json:"event_type"` // transition | llm_call | tool_call | approval | error
	AgentRole    string  `json:"agent_role,omitempty"`
	FromState    string  `json:"from_state,omitempty"`
	ToState      string  `json:"to_state,omitempty"`
	PromptHash   string  `json:"prompt_hash,omitempty"`
	ResponseHash string  `json:"response_hash,omitempty"`
	Command      string  `json:"command,omitempty"`
	ExitCode     int     `json:"exit_code,omitempty"`
	LatencyMs    int64   `json:"latency_ms,omitempty"`
	Tokens       int     `json:"tokens,omitempty"`
	CostUSD      float64 `json:"cost_usd,omitempty"`
	Reason       string  `json:"reason,omitempty"`
}

// TraceWriter appends JSONL trace events to a run's trace.jsonl file.
type TraceWriter struct {
	mu       sync.Mutex
	path     string
	redactor func(string) string
}

// NewTraceWriter creates a TraceWriter at the specified file path.
func NewTraceWriter(path string, redactor func(string) string) (*TraceWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create trace dir: %w", err)
	}
	return &TraceWriter{path: path, redactor: redactor}, nil
}

// Append writes a TraceEvent as a single JSON line to trace.jsonl.
func (t *TraceWriter) Append(ev TraceEvent) error {
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if t.redactor != nil {
		ev.Reason = t.redactor(ev.Reason)
		ev.Command = t.redactor(ev.Command)
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal trace event: %w", err)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	f, err := os.OpenFile(t.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open trace file: %w", err)
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

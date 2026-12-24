package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// OTelSpan represents an OpenTelemetry-compatible span for a run transition or LLM call.
type OTelSpan struct {
	TraceID    string         `json:"traceId"`
	SpanID     string         `json:"spanId"`
	Name       string         `json:"name"`
	Timestamp  string         `json:"timestamp"`
	DurationMs int64          `json:"durationMs"`
	Attributes map[string]any `json:"attributes"`
}

// ExportOTelSpans converts a run's persisted events and transitions into OTel-compatible JSON spans.
func ExportOTelSpans(st Store, runID, outPath string) ([]OTelSpan, error) {
	events, err := st.ListEvents(runID)
	if err != nil {
		return nil, err
	}
	transitions, err := st.ListTransitions(runID)
	if err != nil {
		return nil, err
	}

	var spans []OTelSpan
	for i, tr := range transitions {
		spans = append(spans, OTelSpan{
			TraceID:   runID,
			SpanID:    fmt.Sprintf("tr-%d", i+1),
			Name:      fmt.Sprintf("fsm.%s->%s", tr.FromState, tr.ToState),
			Timestamp: tr.Timestamp,
			Attributes: map[string]any{
				"from_state": tr.FromState,
				"to_state":   tr.ToState,
				"reason":     tr.Reason,
			},
		})
	}
	for i, ev := range events {
		spans = append(spans, OTelSpan{
			TraceID:    runID,
			SpanID:     fmt.Sprintf("ev-%d", i+1),
			Name:       fmt.Sprintf("agent.%s", ev.AgentRole),
			Timestamp:  ev.Timestamp,
			DurationMs: ev.LatencyMs,
			Attributes: map[string]any{
				"event_type":    ev.EventType,
				"tokens":        ev.Tokens,
				"cost_usd":      ev.CostUSD,
				"prompt_hash":   ev.PromptHash,
				"response_hash": ev.ResponseHash,
			},
		})
	}

	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return nil, err
		}
		data, err := json.MarshalIndent(spans, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(outPath, data, 0o644); err != nil {
			return nil, err
		}
	}
	return spans, nil
}

package fsm

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hizkyas/orchestrator/internal/agents"
	"github.com/hizkyas/orchestrator/internal/llm"
	"github.com/hizkyas/orchestrator/internal/sandbox"
	"github.com/hizkyas/orchestrator/internal/store"
)

type scriptedClient struct {
	handlers map[string]func() string
}

func (s *scriptedClient) Name() string { return "scripted" }

func (s *scriptedClient) Complete(_ context.Context, req llm.CompletionRequest) (llm.CompletionResponse, error) {
	fn := s.handlers[req.AgentRole]
	return llm.CompletionResponse{
		Content:          fn(),
		Model:            "scripted-model",
		PromptTokens:     50,
		CompletionTokens: 50,
		TotalTokens:      100,
		LatencyMs:        2,
	}, nil
}

func TestFSMHappyPathAndHumanGate(t *testing.T) {
	dir := t.TempDir()
	ws, err := sandbox.NewWorkspace(filepath.Join(dir, "ws"), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.NewSQLiteStore(filepath.Join(dir, "runs.db"))
	if err != nil {
		t.Fatal(err)
	}
	tw, err := store.NewTraceWriter(filepath.Join(dir, "trace.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}

	client := &scriptedClient{handlers: map[string]func() string{
		"pm": func() string {
			return `{"ticket_id":"T-1","title":"Add item endpoint","summary":"Implement POST /items with validation.","scope":["POST /items"],"acceptance_criteria":["201 on valid"],"non_goals":["Auth"],"edge_cases":["Empty name -> 400"]}`
		},
		"architect": func() string {
			return `{"ticket_id":"T-1","architecture_summary":"Modular handler and UI form.","file_map":[{"path":"api/items.go","owner":"backend","purpose":"HTTP handler"},{"path":"ui/Items.tsx","owner":"frontend","purpose":"Form UI"}],"api_contracts":[{"method":"POST","path":"/items","request_fields":["name"],"response_fields":["id","name"],"status_codes":[201,400]}],"db_contracts":[{"table":"items","columns":["id","name"]}],"security_threat_notes":["Validate name length"],"test_plan":["Unit test handler"]}`
		},
		"backend": func() string {
			return `{"summary":"Added items handler","files":[{"path":"api/items.go","content":"package api\n// POST /items\n"}]}`
		},
		"frontend": func() string {
			return `{"summary":"Added Items UI","files":[{"path":"ui/Items.tsx","content":"export function Items() { return null; }\n"}]}`
		},
		"qa": func() string {
			return `{"ticket_id":"T-1","passed":true,"build_ok":true,"lint_ok":true,"tests_total":2,"tests_passed":2,"tests_failed":0,"coverage_delta_pct":4.5,"logs":"ok","checks":[{"name":"go test","command":"go test ./...","exit_code":0,"passed":true}]}`
		},
		"reviewer": func() string {
			return `{"ticket_id":"T-1","verdict":"APPROVE","summary":"Matches spec and design.","findings":[],"security_checks":{"injection_safe":true,"authz_checked":true,"secrets_clean":true,"dependency_hygiene":true},"contract_checks":{"api_matches_design":true,"db_matches_design":true,"spec_criteria_met":true}}`
		},
	}}

	router := llm.NewRouter(llm.RouterConfig{
		Routes: llm.DefaultRoutes("scripted", "scripted-model"),
	}, map[string]llm.ModelClient{"scripted": client})

	runner := &agents.Runner{
		Router:    router,
		SchemaDir: filepath.Join("..", "..", "schemas"),
		Workspace: ws,
	}
	orch := NewOrchestrator(Config{MaxStageRetries: 2, MaxTotalRetries: 5}, runner, st, tw, nil)

	rec, err := orch.Run(context.Background(), "run-happy", "Add POST /items")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if rec.CurrentState != string(StateNeedsHuman) {
		t.Fatalf("expected NEEDS_HUMAN gate, got %s", rec.CurrentState)
	}
	if err := orch.Approve("run-happy", "alice", "LGTM"); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	updated, err := st.GetRun("run-happy")
	if err != nil || updated.CurrentState != string(StateApproved) {
		t.Fatalf("expected APPROVED, got %+v, err=%v", updated, err)
	}
}

func TestFSMBoundedSchemaRetryToNeedsHuman(t *testing.T) {
	dir := t.TempDir()
	ws, _ := sandbox.NewWorkspace(filepath.Join(dir, "ws"), nil)
	st, _ := store.NewSQLiteStore(filepath.Join(dir, "runs.db"))
	tw, _ := store.NewTraceWriter(filepath.Join(dir, "trace.jsonl"), nil)

	client := &scriptedClient{handlers: map[string]func() string{
		"pm": func() string { return `{"bad": "schema"}` },
	}}
	router := llm.NewRouter(llm.RouterConfig{
		Routes: llm.DefaultRoutes("scripted", "scripted-model"),
	}, map[string]llm.ModelClient{"scripted": client})

	runner := &agents.Runner{
		Router:    router,
		SchemaDir: filepath.Join("..", "..", "schemas"),
		Workspace: ws,
	}
	orch := NewOrchestrator(Config{MaxStageRetries: 1, MaxTotalRetries: 3}, runner, st, tw, nil)

	rec, err := orch.Run(context.Background(), "run-bad-schema", "Add feature")
	if err != nil {
		t.Fatalf("Run returned unexpected error: %v", err)
	}
	if rec.CurrentState != string(StateNeedsHuman) {
		t.Fatalf("expected NEEDS_HUMAN on schema exhaustion, got %s", rec.CurrentState)
	}
	if rec.Retries != 1 {
		t.Fatalf("expected 1 retry, got %d", rec.Retries)
	}
}

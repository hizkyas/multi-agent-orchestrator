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

func TestFSMParallelCodersAndRealQA(t *testing.T) {
	dir := t.TempDir()
	ws, err := sandbox.NewWorkspace(filepath.Join(dir, "ws"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Seed a real Go module in workspace so RunQA executes real `go vet` and `go test`.
	_ = ws.WriteFile("go.mod", "module example.com/demo\n\ngo 1.22\n")

	st, _ := store.NewSQLiteStore(filepath.Join(dir, "runs.db"))
	tw, _ := store.NewTraceWriter(filepath.Join(dir, "trace.jsonl"), nil)

	client := &scriptedClient{handlers: map[string]func() string{
		"pm": func() string {
			return `{"ticket_id":"T-2","title":"Parallel add","summary":"Add Add(a,b) function.","scope":["Add"],"acceptance_criteria":["Tests pass"],"non_goals":["UI"],"edge_cases":["Zero"]}`
		},
		"architect": func() string {
			return `{"ticket_id":"T-2","architecture_summary":"Math package + UI stub.","file_map":[{"path":"math.go","owner":"backend","purpose":"Add"},{"path":"math_test.go","owner":"backend","purpose":"Test"}],"api_contracts":[],"db_contracts":[],"security_threat_notes":["Pure function"],"test_plan":["go test ./..."]}`
		},
		"backend": func() string {
			return `{"summary":"Added math.go","files":[{"path":"math.go","content":"package demo\nfunc Add(a, b int) int { return a + b }\n"},{"path":"math_test.go","content":"package demo\nimport \"testing\"\nfunc TestAdd(t *testing.T) { if Add(1,2) != 3 { t.Fatal(\"bad\") } }\n"}]}`
		},
		"frontend": func() string {
			return `{"summary":"Added UI stub","files":[{"path":"ui.ts","content":"export const ready = true;\n"}]}`
		},
		"qa": func() string {
			return `{"ticket_id":"T-2","passed":true,"build_ok":true,"lint_ok":true,"tests_total":1,"tests_passed":1,"tests_failed":0,"coverage_delta_pct":10.0,"logs":"qa","checks":[{"name":"initial","command":"echo ok","exit_code":0,"passed":true}]}`
		},
		"reviewer": func() string {
			return `{"ticket_id":"T-2","verdict":"APPROVE","summary":"Clean","findings":[],"security_checks":{"injection_safe":true,"authz_checked":true,"secrets_clean":true,"dependency_hygiene":true},"contract_checks":{"api_matches_design":true,"db_matches_design":true,"spec_criteria_met":true}}`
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
	orch := NewOrchestrator(Config{MaxStageRetries: 2, MaxTotalRetries: 5, ParallelCoders: true}, runner, st, tw, nil)

	rec, err := orch.Run(context.Background(), "run-parallel", "Add Add(a,b)")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if rec.CurrentState != string(StateNeedsHuman) {
		t.Fatalf("expected NEEDS_HUMAN, got %s (err=%s)", rec.CurrentState, rec.ErrorMsg)
	}
	repJSON, err := st.GetArtifact("run-parallel", "TestReport")
	if err != nil {
		t.Fatalf("missing TestReport: %v", err)
	}
	if !containsAll(repJSON, "real-go-vet", "real-go-test") {
		t.Fatalf("expected real-go-vet and real-go-test in TestReport, got %s", repJSON)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !contains(s, sub) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

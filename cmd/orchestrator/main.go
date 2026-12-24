package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/hizkyas/orchestrator/internal/agents"
	"github.com/hizkyas/orchestrator/internal/eval"
	"github.com/hizkyas/orchestrator/internal/fsm"
	"github.com/hizkyas/orchestrator/internal/llm"
	"github.com/hizkyas/orchestrator/internal/sandbox"
	"github.com/hizkyas/orchestrator/internal/server"
	"github.com/hizkyas/orchestrator/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	subcmd := os.Args[1]
	switch subcmd {
	case "run":
		cmdRun(os.Args[2:])
	case "status":
		cmdStatus(os.Args[2:])
	case "approve":
		cmdApprove(os.Args[2:], true)
	case "reject":
		cmdApprove(os.Args[2:], false)
	case "eval":
		cmdEval(os.Args[2:])
	case "serve":
		cmdServe(os.Args[2:])
	default:
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`Usage:
  orchestrate run --prompt "..." [--state-dir .orchestrator] [--workspace ./workspace] [--provider ollama|openai] [--base-url http://localhost:11434/v1] [--model qwen2.5-coder:7b]
  orchestrate status <run-id> [--state-dir .orchestrator]
  orchestrate approve <run-id> [--reviewer human] [--note "..."] [--state-dir .orchestrator]
  orchestrate reject <run-id> [--reviewer human] [--note "..."] [--state-dir .orchestrator]
  orchestrate eval [--state-dir .orchestrator]
  orchestrate serve [--addr :8080] [--state-dir .orchestrator]`)
}

func cmdRun(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	prompt := fs.String("prompt", "", "Feature request prompt")
	stateDir := fs.String("state-dir", ".orchestrator", "Directory for SQLite DB and trace.jsonl")
	workspaceDir := fs.String("workspace", "./workspace", "Sandboxed workspace directory")
	provider := fs.String("provider", "ollama", "LLM provider (ollama | openai)")
	baseURL := fs.String("base-url", "http://localhost:11434/v1", "OpenAI-compatible base URL")
	model := fs.String("model", "qwen2.5-coder:7b", "Model name")
	schemaDir := fs.String("schemas", "./schemas", "Path to JSON schemas directory")
	maxBudget := fs.Float64("max-budget", 1.0, "Max USD budget per run")
	maxTokens := fs.Int("max-tokens", 50000, "Max total tokens per run")
	_ = fs.Parse(args)

	if *prompt == "" {
		fmt.Fprintln(os.Stderr, "error: --prompt is required")
		os.Exit(1)
	}

	runID := fmt.Sprintf("run-%d", time.Now().Unix())
	redactor := sandbox.NewRedactor()

	ws, err := sandbox.NewWorkspace(*workspaceDir, redactor)
	must(err)
	st, err := store.NewSQLiteStore(filepath.Join(*stateDir, "runs.db"))
	must(err)
	tw, err := store.NewTraceWriter(filepath.Join(*stateDir, runID, "trace.jsonl"), redactor.Redact)
	must(err)
	logger := store.NewLogger(os.Stderr, redactor.Redact)

	apiKey := os.Getenv("OPENAI_API_KEY")
	client := llm.NewOpenAICompatClient(llm.OpenAICompatConfig{
		ProviderName: *provider,
		BaseURL:      *baseURL,
		APIKey:       apiKey,
	})
	router := llm.NewRouter(llm.RouterConfig{
		Routes:         llm.DefaultRoutes(*provider, *model),
		DefaultRoute:   llm.RouteConfig{Provider: *provider, Model: *model, Temperature: 0.1},
		MaxRetries:     2,
		MaxTotalTokens: *maxTokens,
		MaxBudgetUSD:   *maxBudget,
		Redactor:       redactor.Redact,
	}, map[string]llm.ModelClient{*provider: client})

	runner := &agents.Runner{
		Router:    router,
		SchemaDir: *schemaDir,
		Workspace: ws,
	}
	orch := fsm.NewOrchestrator(fsm.Config{MaxStageRetries: 2, MaxTotalRetries: 5}, runner, st, tw, logger)
	rec, err := orch.Run(context.Background(), runID, *prompt)
	must(err)

	out, _ := json.MarshalIndent(rec, "", "  ")
	fmt.Println(string(out))
}

func cmdStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	stateDir := fs.String("state-dir", ".orchestrator", "Directory for SQLite DB")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "error: <run-id> is required")
		os.Exit(1)
	}
	runID := fs.Arg(0)
	st, err := store.NewSQLiteStore(filepath.Join(*stateDir, "runs.db"))
	must(err)
	rec, err := st.GetRun(runID)
	must(err)
	transitions, err := st.ListTransitions(runID)
	must(err)

	out, _ := json.MarshalIndent(map[string]any{
		"run":         rec,
		"transitions": transitions,
	}, "", "  ")
	fmt.Println(string(out))
}

func cmdApprove(args []string, approve bool) {
	name := "approve"
	if !approve {
		name = "reject"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	stateDir := fs.String("state-dir", ".orchestrator", "Directory for SQLite DB")
	reviewer := fs.String("reviewer", "human", "Reviewer name")
	note := fs.String("note", "", "Approval/rejection note")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "error: <run-id> is required")
		os.Exit(1)
	}
	runID := fs.Arg(0)
	st, err := store.NewSQLiteStore(filepath.Join(*stateDir, "runs.db"))
	must(err)
	orch := fsm.NewOrchestrator(fsm.Config{}, nil, st, nil, nil)
	if approve {
		must(orch.Approve(runID, *reviewer, *note))
		fmt.Printf("Run %s APPROVED by %s\n", runID, *reviewer)
	} else {
		must(orch.Reject(runID, *reviewer, *note))
		fmt.Printf("Run %s REJECTED by %s\n", runID, *reviewer)
	}
}

func cmdEval(args []string) {
	fs := flag.NewFlagSet("eval", flag.ExitOnError)
	stateDir := fs.String("state-dir", ".orchestrator/eval", "Directory for eval runs")
	schemaDir := fs.String("schemas", "./schemas", "Path to JSON schemas directory")
	_ = fs.Parse(args)

	results, err := eval.RunSuite(context.Background(), *stateDir, *schemaDir)
	must(err)

	out, _ := json.MarshalIndent(results, "", "  ")
	fmt.Println(string(out))
	for _, r := range results {
		if !r.Passed {
			os.Exit(1)
		}
	}
}

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", ":8080", "HTTP listen address")
	stateDir := fs.String("state-dir", ".orchestrator", "Directory for SQLite DB")
	_ = fs.Parse(args)

	st, err := store.NewSQLiteStore(filepath.Join(*stateDir, "runs.db"))
	must(err)
	orch := fsm.NewOrchestrator(fsm.Config{}, nil, st, nil, nil)
	fmt.Printf("Orchestrator inspection API listening on %s\n", *addr)
	must(http.ListenAndServe(*addr, server.NewHandler(st, orch)))
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

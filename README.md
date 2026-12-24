# Multi-Agent Software Engineering Orchestrator

A deterministic, schema-validated multi-agent software engineering orchestrator in Go. It coordinates **PM**, **Architect**, **Backend**, **Frontend**, **QA**, and **Reviewer** agents through an explicit Finite State Machine (FSM) with sandboxed workspace execution, SQLite + `trace.jsonl` observability, bounded retry loops, and mandatory human-in-the-loop approval gates.

## Repository Layout

- `cmd/orchestrator/main.go` — CLI entrypoint (`run`, `status`, `approve`, `reject`, `eval`).
- `internal/fsm/` — Deterministic FSM transition table, bounded retry enforcement, and human approval gates.
- `internal/agents/` — Agent contracts, JSON Schema validator, prompt-injection detector, and role runners.
- `internal/llm/` — Provider-agnostic `ModelClient`, OpenAI-compatible/Ollama HTTP client, per-agent router, retries, and token/cost accounting.
- `internal/sandbox/` — Workspace path confinement (anti-traversal & anti-symlink-escape), command allowlist, sanitized env, and secret redactor.
- `internal/store/` — SQLite persistence (`runs.db`), `trace.jsonl` event writer, and structured JSON logger.
- `internal/server/` — HTTP inspection & approval API for the UI (`orchestrate serve`).
- `internal/eval/` — Evaluation harness with 3 deterministic fixture tasks.
- `ui/` — React + TypeScript inspection UI (run timeline, patch/diff viewer, token/latency metrics, approval buttons).
- `.github/workflows/ci.yml` — GitHub Actions CI pipeline for Go tests/eval and UI build.
- `schemas/` — JSON Schemas (`spec_ticket`, `design_doc`, `test_report`, `review_verdict`).

## Architecture & FSM Flow

```text
INIT -> PM (SpecTicket) -> ARCHITECT (DesignDoc) -> BACKEND -> FRONTEND -> QA (TestReport) -> REVIEWER (ReviewVerdict) -> NEEDS_HUMAN -> [Human Gate: APPROVED | REJECTED]
```

### Mandatory Guardrails
1. **Strict Schema Contracts:** Every stage artifact (`SpecTicket`, `DesignDoc`, `TestReport`, `ReviewVerdict`) is validated against its JSON Schema in `schemas/` before advancing.
2. **Bounded Loops:** `MaxStageRetries` (default `2`) and `MaxTotalRetries` (default `5`) prevent infinite agent loops; exhaustion transitions to `NEEDS_HUMAN`.
3. **Sandboxed Tooling:** File writes are confined to `Workspace.RootDir` (blocking `..` traversal, absolute paths, and symlink escapes). Shell execution is blocked (`bash`/`sh` not allowlisted); only allowlisted binaries (`go`, `git`, `python3`, etc.) run directly with sensitive environment variables stripped.
4. **Secret Redaction:** `sandbox.Redactor` scrubs API keys, tokens, and sensitive env values from prompts, command outputs, logs, and `trace.jsonl`.
5. **Security & Contract Gate:** `ReviewVerdict` deterministically enforces `BLOCK` on prompt-injection patterns or failed security checks, and `Approve()` refuses to approve a `BLOCK`ed run.
6. **Observability:** Every FSM transition, LLM call (`prompt_hash`, `response_hash`, `latency_ms`, `tokens`, `cost_usd`), and human approval is persisted to SQLite (`runs.db`) and appended to `trace.jsonl`.

## Failure Modes & Mitigations

| Failure Mode | Detection | Mitigation |
| --- | --- | --- |
| Malformed LLM JSON / missing schema fields | `ExtractJSON` + `ValidateAgainstSchema` | Retries up to `MaxStageRetries`, then transitions to `NEEDS_HUMAN`. |
| API / DB contract drift between Backend & Frontend | Reviewer `ContractChecks` | `REQUEST_CHANGES` routes back to `BACKEND` with feedback (bounded by `MaxTotalRetries`). |
| Prompt injection in issue or generated diff | `DetectPromptInjection` at intake & Reviewer | Deterministic `BLOCK` verdict -> `NEEDS_HUMAN`; `approve` CLI rejects blocked runs. |
| Token / USD budget overrun | `llm.Router` budget check before each call | Returns `ErrBudgetExceeded` and halts cleanly in `NEEDS_HUMAN`. |
| Path traversal / unsafe shell command | `sandbox.Workspace` path & allowlist checks | Returns `ErrPathEscape` / `ErrCommandBlocked` without touching host filesystem. |

## Cost & Latency Trade-offs

- **Per-Agent Model Routing:** `llm.DefaultRoutes` allows routing planning roles (`pm`, `architect`) to higher-reasoning models while routing deterministic verification (`qa`, `reviewer`) at `temperature: 0.0` to faster/cheaper or local Ollama models.
- **Zero-Dependency Stdlib Build:** Uses Go standard library + `python3` built-in `sqlite3` for persistence so builds and tests run offline with no external Go module downloads.
- **Retry vs. Budget:** Increasing `MaxStageRetries` improves self-healing on flaky formatting or test failures at the cost of linear token/latency growth; `MaxTotalTokens` and `MaxBudgetUSD` provide hard ceilings.

## Running & Testing

### 1. Run Unit & Evaluation Tests
```bash
go test -v ./...
```

### 2. Build the CLI
```bash
go build -o orchestrate ./cmd/orchestrator
```

### 3. Run the Evaluation Harness
```bash
./orchestrate eval
```

### 4. Run Against a Local Ollama or OpenAI-Compatible Endpoint
```bash
./orchestrate run \
  --prompt "Add POST /v1/tasks endpoint with title validation" \
  --provider ollama \
  --base-url http://localhost:11434/v1 \
  --model qwen2.5-coder:7b

./orchestrate status <run-id>
./orchestrate approve <run-id> --reviewer alice --note "Reviewed diff and tests"
```

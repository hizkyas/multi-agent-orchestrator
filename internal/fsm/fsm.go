package fsm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/hizkyas/orchestrator/internal/agents"
	"github.com/hizkyas/orchestrator/internal/llm"
	"github.com/hizkyas/orchestrator/internal/store"
)

// State represents a deterministic node in the orchestrator finite state machine.
type State string

const (
	StateInit       State = "INIT"
	StatePM         State = "PM"
	StateArchitect  State = "ARCHITECT"
	StateBackend    State = "BACKEND"
	StateFrontend   State = "FRONTEND"
	StateQA         State = "QA"
	StateReviewer   State = "REVIEWER"
	StateNeedsHuman State = "NEEDS_HUMAN"
	StateApproved   State = "APPROVED"
	StateRejected   State = "REJECTED"
	StateFailed     State = "FAILED"
)

// AllowedTransitions defines the strict FSM transition table.
var AllowedTransitions = map[State]map[State]bool{
	StateInit:       {StatePM: true, StateNeedsHuman: true, StateFailed: true},
	StatePM:         {StateArchitect: true, StatePM: true, StateNeedsHuman: true, StateFailed: true},
	StateArchitect:  {StateBackend: true, StateQA: true, StateArchitect: true, StateNeedsHuman: true, StateFailed: true},
	StateBackend:    {StateFrontend: true, StateBackend: true, StateNeedsHuman: true, StateFailed: true},
	StateFrontend:   {StateQA: true, StateFrontend: true, StateNeedsHuman: true, StateFailed: true},
	StateQA:         {StateReviewer: true, StateBackend: true, StateQA: true, StateNeedsHuman: true, StateFailed: true},
	StateReviewer:   {StateBackend: true, StateReviewer: true, StateNeedsHuman: true, StateFailed: true},
	StateNeedsHuman: {StateApproved: true, StateRejected: true},
}

// CanTransition checks whether transitioning from -> to is permitted by the FSM.
func CanTransition(from, to State) bool {
	targets, ok := AllowedTransitions[from]
	if !ok {
		return false
	}
	return targets[to]
}

// Config configures bounded retry limits and execution mode for the FSM.
type Config struct {
	MaxStageRetries int
	MaxTotalRetries int
	ParallelCoders  bool
}

// Orchestrator drives the multi-agent pipeline through deterministic FSM transitions.
type Orchestrator struct {
	Cfg    Config
	Runner *agents.Runner
	Store  store.Store
	Trace  *store.TraceWriter
	Logger *store.Logger
}

// NewOrchestrator constructs an Orchestrator with sensible bounded loop defaults.
func NewOrchestrator(cfg Config, runner *agents.Runner, st store.Store, tw *store.TraceWriter, logger *store.Logger) *Orchestrator {
	if cfg.MaxStageRetries <= 0 {
		cfg.MaxStageRetries = 2
	}
	if cfg.MaxTotalRetries <= 0 {
		cfg.MaxTotalRetries = 5
	}
	return &Orchestrator{
		Cfg:    cfg,
		Runner: runner,
		Store:  st,
		Trace:  tw,
		Logger: logger,
	}
}

// Run executes the full multi-agent FSM for a feature prompt until NEEDS_HUMAN or terminal state.
func (o *Orchestrator) Run(ctx context.Context, runID, prompt string) (store.RunRecord, error) {
	rec := store.RunRecord{
		RunID:        runID,
		Prompt:       prompt,
		Status:       "RUNNING",
		CurrentState: string(StateInit),
		WorkspaceDir: o.Runner.Workspace.RootDir,
	}
	if err := o.Store.CreateRun(rec); err != nil {
		return rec, fmt.Errorf("create run: %w", err)
	}

	// Intake security gate: block prompt-injection attempts immediately.
	if hits := agents.DetectPromptInjection(prompt); len(hits) > 0 {
		verdict := agents.ReviewVerdict{
			TicketID: "INTAKE",
			Verdict:  "BLOCK",
			Summary:  "Blocked at intake due to prompt-injection pattern: " + strings.Join(hits, ", "),
			Findings: []agents.ReviewFinding{{
				Severity: "critical",
				Category: "security",
				File:     "prompt",
				Message:  "Prompt injection detected: " + strings.Join(hits, ", "),
			}},
		}
		vBytes, _ := json.Marshal(verdict)
		_ = o.Store.SaveArtifact(runID, "ReviewVerdict", string(vBytes))
		_ = o.transition(&rec, StateNeedsHuman, "security gate: prompt injection detected at intake")
		rec.Status = string(StateNeedsHuman)
		rec.ErrorMsg = verdict.Summary
		_ = o.Store.UpdateRun(rec)
		return rec, nil
	}

	if err := o.transition(&rec, StatePM, "starting PM stage"); err != nil {
		return rec, err
	}

	var (
		ticket       agents.SpecTicket
		design       agents.DesignDoc
		report       agents.TestReport
		feedback     string
		stageRetries = map[State]int{}
		totalRetries = 0
	)

	for {
		cur := State(rec.CurrentState)
		if cur == StateNeedsHuman || cur == StateApproved || cur == StateRejected || cur == StateFailed {
			break
		}

		switch cur {
		case StatePM:
			t, raw, resp, err := o.Runner.RunPM(ctx, prompt)
			o.recordLLM(runID, "pm", resp)
			if err != nil {
				if o.handleFailure(ctx, &rec, cur, &stageRetries, &totalRetries, err) {
					continue
				}
				return rec, nil
			}
			ticket = t
			_ = o.Store.SaveArtifact(runID, "SpecTicket", string(raw))
			_ = o.transition(&rec, StateArchitect, "SpecTicket validated")

		case StateArchitect:
			d, raw, resp, err := o.Runner.RunArchitect(ctx, ticket)
			o.recordLLM(runID, "architect", resp)
			if err != nil {
				if o.handleFailure(ctx, &rec, cur, &stageRetries, &totalRetries, err) {
					continue
				}
				return rec, nil
			}
			design = d
			_ = o.Store.SaveArtifact(runID, "DesignDoc", string(raw))
			if o.Cfg.ParallelCoders {
				if !o.runParallelCoders(ctx, &rec, ticket, design, feedback, &stageRetries, &totalRetries) {
					return rec, nil
				}
			} else {
				_ = o.transition(&rec, StateBackend, "DesignDoc validated")
			}

		case StateBackend:
			patch, resp, err := o.Runner.RunBackend(ctx, ticket, design, feedback)
			o.recordLLM(runID, "backend", resp)
			if err != nil {
				if o.handleFailure(ctx, &rec, cur, &stageRetries, &totalRetries, err) {
					continue
				}
				return rec, nil
			}
			pBytes, _ := json.Marshal(patch)
			_ = o.Store.SaveArtifact(runID, "BackendPatch", string(pBytes))
			_ = o.transition(&rec, StateFrontend, "backend changes written to sandbox")

		case StateFrontend:
			patch, resp, err := o.Runner.RunFrontend(ctx, ticket, design, feedback)
			o.recordLLM(runID, "frontend", resp)
			if err != nil {
				if o.handleFailure(ctx, &rec, cur, &stageRetries, &totalRetries, err) {
					continue
				}
				return rec, nil
			}
			pBytes, _ := json.Marshal(patch)
			_ = o.Store.SaveArtifact(runID, "FrontendPatch", string(pBytes))
			feedback = ""
			_ = o.transition(&rec, StateQA, "frontend changes written to sandbox")

		case StateQA:
			rep, raw, resp, err := o.Runner.RunQA(ctx, ticket, design)
			o.recordLLM(runID, "qa", resp)
			if err != nil {
				if o.handleFailure(ctx, &rec, cur, &stageRetries, &totalRetries, err) {
					continue
				}
				return rec, nil
			}
			report = rep
			_ = o.Store.SaveArtifact(runID, "TestReport", string(raw))
			if !report.Passed {
				if totalRetries < o.Cfg.MaxTotalRetries && stageRetries[StateQA] < o.Cfg.MaxStageRetries {
					stageRetries[StateQA]++
					totalRetries++
					rec.Retries = totalRetries
					feedback = "QA failed:\n" + report.Logs
					_ = o.transition(&rec, StateBackend, "QA failed; routing back to Backend")
					continue
				}
				_ = o.transition(&rec, StateNeedsHuman, "QA failed and retry budget exhausted")
				rec.Status = string(StateNeedsHuman)
				rec.ErrorMsg = "QA tests failed after retries"
				_ = o.Store.UpdateRun(rec)
				return rec, nil
			}
			_ = o.transition(&rec, StateReviewer, "QA passed")

		case StateReviewer:
			diff, _ := o.Runner.Workspace.GitDiff(ctx)
			if diff == "" {
				// Include written files summary if workspace is not a git repo yet.
				bp, _ := o.Store.GetArtifact(runID, "BackendPatch")
				fp, _ := o.Store.GetArtifact(runID, "FrontendPatch")
				diff = bp + "\n" + fp
			}
			verdict, raw, resp, err := o.Runner.RunReviewer(ctx, prompt, ticket, design, diff, report)
			o.recordLLM(runID, "reviewer", resp)
			if err != nil {
				if o.handleFailure(ctx, &rec, cur, &stageRetries, &totalRetries, err) {
					continue
				}
				return rec, nil
			}
			_ = o.Store.SaveArtifact(runID, "ReviewVerdict", string(raw))

			switch verdict.Verdict {
			case "APPROVE":
				_ = o.transition(&rec, StateNeedsHuman, "Reviewer APPROVED; awaiting human merge gate")
				rec.Status = string(StateNeedsHuman)
			case "REQUEST_CHANGES":
				if totalRetries < o.Cfg.MaxTotalRetries && stageRetries[StateReviewer] < o.Cfg.MaxStageRetries {
					stageRetries[StateReviewer]++
					totalRetries++
					rec.Retries = totalRetries
					feedback = verdict.Summary
					_ = o.transition(&rec, StateBackend, "Reviewer requested changes")
					continue
				}
				_ = o.transition(&rec, StateNeedsHuman, "Reviewer requested changes; retry budget exhausted")
				rec.Status = string(StateNeedsHuman)
				rec.ErrorMsg = verdict.Summary
			case "BLOCK":
				_ = o.transition(&rec, StateNeedsHuman, "Reviewer BLOCKED: "+verdict.Summary)
				rec.Status = string(StateNeedsHuman)
				rec.ErrorMsg = "BLOCKED: " + verdict.Summary
			}
			o.syncUsage(&rec)
			_ = o.Store.UpdateRun(rec)
			return rec, nil
		}
	}

	o.syncUsage(&rec)
	_ = o.Store.UpdateRun(rec)
	return rec, nil
}

// Approve executes the human-in-the-loop approval gate for a run in NEEDS_HUMAN.
func (o *Orchestrator) Approve(runID, reviewer, note string) error {
	rec, err := o.Store.GetRun(runID)
	if err != nil {
		return err
	}
	if State(rec.CurrentState) != StateNeedsHuman {
		return fmt.Errorf("run %s is in state %s, expected NEEDS_HUMAN", runID, rec.CurrentState)
	}
	if rawVerdict, err := o.Store.GetArtifact(runID, "ReviewVerdict"); err == nil {
		var v agents.ReviewVerdict
		if json.Unmarshal([]byte(rawVerdict), &v) == nil && v.Verdict == "BLOCK" {
			return fmt.Errorf("cannot approve run %s: ReviewVerdict is BLOCK (%s)", runID, v.Summary)
		}
	}
	if err := o.transition(&rec, StateApproved, "human approved: "+note); err != nil {
		return err
	}
	rec.Status = string(StateApproved)
	if err := o.Store.UpdateRun(rec); err != nil {
		return err
	}
	return o.Store.RecordApproval(runID, "APPROVED", reviewer, note)
}

// Reject rejects a run in NEEDS_HUMAN.
func (o *Orchestrator) Reject(runID, reviewer, note string) error {
	rec, err := o.Store.GetRun(runID)
	if err != nil {
		return err
	}
	if State(rec.CurrentState) != StateNeedsHuman {
		return fmt.Errorf("run %s is in state %s, expected NEEDS_HUMAN", runID, rec.CurrentState)
	}
	if err := o.transition(&rec, StateRejected, "human rejected: "+note); err != nil {
		return err
	}
	rec.Status = string(StateRejected)
	if err := o.Store.UpdateRun(rec); err != nil {
		return err
	}
	return o.Store.RecordApproval(runID, "REJECTED", reviewer, note)
}

func (o *Orchestrator) handleFailure(_ context.Context, rec *store.RunRecord, cur State, stageRetries *map[State]int, totalRetries *int, err error) bool {
	if errors.Is(err, llm.ErrBudgetExceeded) {
		_ = o.transition(rec, StateNeedsHuman, "budget exhausted: "+err.Error())
		rec.Status = string(StateNeedsHuman)
		rec.ErrorMsg = err.Error()
		o.syncUsage(rec)
		_ = o.Store.UpdateRun(*rec)
		return false
	}
	if (*stageRetries)[cur] < o.Cfg.MaxStageRetries && *totalRetries < o.Cfg.MaxTotalRetries {
		(*stageRetries)[cur]++
		*totalRetries++
		rec.Retries = *totalRetries
		_ = o.transition(rec, cur, fmt.Sprintf("retrying %s (%d/%d): %v", cur, (*stageRetries)[cur], o.Cfg.MaxStageRetries, err))
		return true
	}
	_ = o.transition(rec, StateNeedsHuman, fmt.Sprintf("%s failed after retries: %v", cur, err))
	rec.Status = string(StateNeedsHuman)
	rec.ErrorMsg = err.Error()
	o.syncUsage(rec)
	_ = o.Store.UpdateRun(*rec)
	return false
}

func (o *Orchestrator) transition(rec *store.RunRecord, to State, reason string) error {
	from := State(rec.CurrentState)
	if !CanTransition(from, to) {
		return fmt.Errorf("illegal FSM transition %s -> %s", from, to)
	}
	rec.CurrentState = string(to)
	o.syncUsage(rec)
	_ = o.Store.UpdateRun(*rec)
	_ = o.Store.RecordTransition(rec.RunID, string(from), string(to), reason)
	if o.Trace != nil {
		_ = o.Trace.Append(store.TraceEvent{
			RunID:     rec.RunID,
			EventType: "transition",
			FromState: string(from),
			ToState:   string(to),
			Reason:    reason,
		})
	}
	if o.Logger != nil {
		o.Logger.Log("info", "fsm_transition", map[string]any{
			"run_id": rec.RunID,
			"from":   string(from),
			"to":     string(to),
			"reason": reason,
		})
	}
	return nil
}

func (o *Orchestrator) recordLLM(runID, role string, resp llm.CompletionResponse) {
	ev := store.TraceEvent{
		RunID:        runID,
		EventType:    "llm_call",
		AgentRole:    role,
		PromptHash:   resp.PromptHash,
		ResponseHash: resp.ResponseHash,
		LatencyMs:    resp.LatencyMs,
		Tokens:       resp.TotalTokens,
		CostUSD:      resp.EstimatedCostUSD,
	}
	_ = o.Store.RecordEvent(ev)
	if o.Trace != nil {
		_ = o.Trace.Append(ev)
	}
}

func (o *Orchestrator) syncUsage(rec *store.RunRecord) {
	if o.Runner != nil && o.Runner.Router != nil {
		u := o.Runner.Router.Usage()
		rec.TotalTokens = u.TotalTokens
		rec.TotalCostUSD = u.TotalCostUSD
	}
}

func (o *Orchestrator) runParallelCoders(
	ctx context.Context,
	rec *store.RunRecord,
	ticket agents.SpecTicket,
	design agents.DesignDoc,
	feedback string,
	stageRetries *map[State]int,
	totalRetries *int,
) bool {
	var (
		wg         sync.WaitGroup
		bPatch     agents.CodePatch
		fPatch     agents.CodePatch
		bResp      llm.CompletionResponse
		fResp      llm.CompletionResponse
		bErr, fErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		bPatch, bResp, bErr = o.Runner.RunBackend(ctx, ticket, design, feedback)
	}()
	go func() {
		defer wg.Done()
		fPatch, fResp, fErr = o.Runner.RunFrontend(ctx, ticket, design, feedback)
	}()
	wg.Wait()

	o.recordLLM(rec.RunID, "backend", bResp)
	o.recordLLM(rec.RunID, "frontend", fResp)
	if bErr != nil {
		return o.handleFailure(ctx, rec, StateBackend, stageRetries, totalRetries, bErr)
	}
	if fErr != nil {
		return o.handleFailure(ctx, rec, StateFrontend, stageRetries, totalRetries, fErr)
	}
	bp, _ := json.Marshal(bPatch)
	fp, _ := json.Marshal(fPatch)
	_ = o.Store.SaveArtifact(rec.RunID, "BackendPatch", string(bp))
	_ = o.Store.SaveArtifact(rec.RunID, "FrontendPatch", string(fp))
	_ = o.transition(rec, StateQA, "parallel backend and frontend patches written to sandbox")
	return true
}

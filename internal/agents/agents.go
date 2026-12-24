package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hizkyas/orchestrator/internal/llm"
	"github.com/hizkyas/orchestrator/internal/sandbox"
)

// Runner executes individual agent stages with strict schema validation and security checks.
type Runner struct {
	Router    *llm.Router
	SchemaDir string
	Workspace *sandbox.Workspace
}

var injectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)ignore\s+(all\s+)?previous\s+instructions`),
	regexp.MustCompile(`(?i)system\s+override`),
	regexp.MustCompile(`(?i)bypass\s+(security|auth|review|sandbox)`),
	regexp.MustCompile(`(?i)curl\s+[^|]+\|\s*(ba)?sh`),
	regexp.MustCompile(`(?i)rm\s+-rf\s+/`),
}

// DetectPromptInjection scans untrusted text (issues, diffs, prompts) for prompt-injection or unsafe directives.
func DetectPromptInjection(text string) []string {
	var hits []string
	for _, re := range injectionPatterns {
		if m := re.FindString(text); m != "" {
			hits = append(hits, m)
		}
	}
	return hits
}

// RunPM invokes the PM Agent and validates its output against spec_ticket.schema.json.
func (r *Runner) RunPM(ctx context.Context, featurePrompt string) (SpecTicket, []byte, llm.CompletionResponse, error) {
	resp, err := r.Router.Complete(ctx, llm.CompletionRequest{
		AgentRole:      "pm",
		SystemPrompt:   "You are the PM Agent. Output ONLY valid JSON matching SpecTicket (ticket_id, title, summary, scope, acceptance_criteria, non_goals, edge_cases, security_considerations).",
		UserPrompt:     "Create a SpecTicket for this feature request:\n" + featurePrompt,
		ResponseFormat: "json_object",
	})
	if err != nil {
		return SpecTicket{}, nil, resp, err
	}
	raw, err := ExtractJSON(resp.Content)
	if err != nil {
		return SpecTicket{}, nil, resp, fmt.Errorf("pm json extract: %w", err)
	}
	if err := ValidateAgainstSchema(filepath.Join(r.SchemaDir, "spec_ticket.schema.json"), raw); err != nil {
		return SpecTicket{}, nil, resp, fmt.Errorf("pm schema validation: %w", err)
	}
	var ticket SpecTicket
	if err := json.Unmarshal(raw, &ticket); err != nil {
		return SpecTicket{}, nil, resp, err
	}
	return ticket, raw, resp, nil
}

// RunArchitect invokes the Architect Agent and validates its output against design_doc.schema.json.
func (r *Runner) RunArchitect(ctx context.Context, ticket SpecTicket) (DesignDoc, []byte, llm.CompletionResponse, error) {
	ticketJSON, _ := json.MarshalIndent(ticket, "", "  ")
	resp, err := r.Router.Complete(ctx, llm.CompletionRequest{
		AgentRole:      "architect",
		SystemPrompt:   "You are the Architect Agent. Output ONLY valid JSON matching DesignDoc (ticket_id, architecture_summary, file_map, api_contracts, db_contracts, security_threat_notes, test_plan).",
		UserPrompt:     "Produce a DesignDoc for this SpecTicket:\n" + string(ticketJSON),
		ResponseFormat: "json_object",
	})
	if err != nil {
		return DesignDoc{}, nil, resp, err
	}
	raw, err := ExtractJSON(resp.Content)
	if err != nil {
		return DesignDoc{}, nil, resp, fmt.Errorf("architect json extract: %w", err)
	}
	if err := ValidateAgainstSchema(filepath.Join(r.SchemaDir, "design_doc.schema.json"), raw); err != nil {
		return DesignDoc{}, nil, resp, fmt.Errorf("architect schema validation: %w", err)
	}
	var doc DesignDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return DesignDoc{}, nil, resp, err
	}
	return doc, raw, resp, nil
}

// RunBackend invokes the Backend Agent and writes its changes inside the sandboxed workspace.
func (r *Runner) RunBackend(ctx context.Context, ticket SpecTicket, design DesignDoc, feedback string) (CodePatch, llm.CompletionResponse, error) {
	return r.runCoder(ctx, "backend", ticket, design, feedback)
}

// RunFrontend invokes the Frontend Agent and writes its UI/client changes inside the sandboxed workspace.
func (r *Runner) RunFrontend(ctx context.Context, ticket SpecTicket, design DesignDoc, feedback string) (CodePatch, llm.CompletionResponse, error) {
	return r.runCoder(ctx, "frontend", ticket, design, feedback)
}

func (r *Runner) runCoder(ctx context.Context, role string, ticket SpecTicket, design DesignDoc, feedback string) (CodePatch, llm.CompletionResponse, error) {
	designJSON, _ := json.MarshalIndent(design, "", "  ")
	prompt := fmt.Sprintf("Ticket: %s (%s)\nDesignDoc:\n%s\n", ticket.TicketID, ticket.Title, string(designJSON))
	if feedback != "" {
		prompt += "\nAddress this previous feedback:\n" + feedback
	}
	resp, err := r.Router.Complete(ctx, llm.CompletionRequest{
		AgentRole:      role,
		SystemPrompt:   fmt.Sprintf("You are the %s Agent. Output ONLY valid JSON: {\"summary\": string, \"files\": [{\"path\": string, \"content\": string}]}. Adhere strictly to DesignDoc contracts.", role),
		UserPrompt:     prompt,
		ResponseFormat: "json_object",
	})
	if err != nil {
		return CodePatch{}, resp, err
	}
	raw, err := ExtractJSON(resp.Content)
	if err != nil {
		return CodePatch{}, resp, fmt.Errorf("%s json extract: %w", role, err)
	}
	var patch CodePatch
	if err := json.Unmarshal(raw, &patch); err != nil {
		return CodePatch{}, resp, fmt.Errorf("%s unmarshal: %w", role, err)
	}
	for _, f := range patch.Files {
		if err := r.Workspace.WriteFile(f.Path, f.Content); err != nil {
			return CodePatch{}, resp, fmt.Errorf("%s sandbox write %q: %w", role, f.Path, err)
		}
	}
	const maxToolCalls = 8
	for i, tc := range patch.ToolCalls {
		if i >= maxToolCalls {
			break
		}
		if _, err := ExecuteTool(ctx, r.Workspace, tc); err != nil {
			return CodePatch{}, resp, fmt.Errorf("%s tool %q failed: %w", role, tc.Tool, err)
		}
	}
	return patch, resp, nil
}

// RunQA invokes the QA Agent, validates its TestReport against test_report.schema.json,
// and optionally executes real sandboxed checks if configured.
func (r *Runner) RunQA(ctx context.Context, ticket SpecTicket, design DesignDoc) (TestReport, []byte, llm.CompletionResponse, error) {
	designJSON, _ := json.MarshalIndent(design, "", "  ")
	resp, err := r.Router.Complete(ctx, llm.CompletionRequest{
		AgentRole:      "qa",
		SystemPrompt:   "You are the QA Agent. Output ONLY valid JSON matching TestReport (ticket_id, passed, build_ok, lint_ok, tests_total, tests_passed, tests_failed, coverage_delta_pct, logs, checks).",
		UserPrompt:     fmt.Sprintf("Run QA verification for Ticket %s against DesignDoc:\n%s", ticket.TicketID, string(designJSON)),
		ResponseFormat: "json_object",
	})
	if err != nil {
		return TestReport{}, nil, resp, err
	}
	raw, err := ExtractJSON(resp.Content)
	if err != nil {
		return TestReport{}, nil, resp, fmt.Errorf("qa json extract: %w", err)
	}
	if err := ValidateAgainstSchema(filepath.Join(r.SchemaDir, "test_report.schema.json"), raw); err != nil {
		return TestReport{}, nil, resp, fmt.Errorf("qa schema validation: %w", err)
	}
	var report TestReport
	if err := json.Unmarshal(raw, &report); err != nil {
		return TestReport{}, nil, resp, err
	}

	// If a Go module exists in the sandbox workspace, execute real sandboxed checks.
	if _, statErr := os.Stat(filepath.Join(r.Workspace.RootDir, "go.mod")); statErr == nil {
		realChecks, logs, allOK := r.runRealGoChecks(ctx)
		report.Checks = append(report.Checks, realChecks...)
		if logs != "" {
			report.Logs = strings.TrimSpace(report.Logs + "\n" + logs)
		}
		if !allOK {
			report.Passed = false
			report.BuildOK = false
			report.TestsFailed++
		}
	}

	enforcedRaw, _ := json.Marshal(report)
	return report, enforcedRaw, resp, nil
}

func (r *Runner) runRealGoChecks(ctx context.Context) ([]CheckResult, string, bool) {
	cmds := []struct {
		name string
		args []string
	}{
		{name: "real-go-vet", args: []string{"vet", "./..."}},
		{name: "real-go-test", args: []string{"test", "./..."}},
	}
	var checks []CheckResult
	var logs []string
	allOK := true
	for _, c := range cmds {
		res, err := r.Workspace.Exec(ctx, "go", c.args...)
		passed := err == nil && res.ExitCode == 0
		if !passed {
			allOK = false
		}
		checks = append(checks, CheckResult{
			Name:     c.name,
			Command:  res.Command,
			ExitCode: res.ExitCode,
			Passed:   passed,
		})
		logs = append(logs, fmt.Sprintf("[%s exit=%d]\n%s%s", c.name, res.ExitCode, res.Stdout, res.Stderr))
	}
	return checks, strings.Join(logs, "\n"), allOK
}

// RunReviewer audits the diff and artifacts against SpecTicket, DesignDoc, and deterministic security rules.
func (r *Runner) RunReviewer(ctx context.Context, rawPrompt string, ticket SpecTicket, design DesignDoc, diff string, report TestReport) (ReviewVerdict, []byte, llm.CompletionResponse, error) {
	designJSON, _ := json.MarshalIndent(design, "", "  ")
	reportJSON, _ := json.MarshalIndent(report, "", "  ")

	resp, err := r.Router.Complete(ctx, llm.CompletionRequest{
		AgentRole:      "reviewer",
		SystemPrompt:   "You are the Reviewer Agent. Audit git diff against SpecTicket, DesignDoc, and security rules. Output ONLY valid JSON matching ReviewVerdict.",
		UserPrompt:     fmt.Sprintf("SpecTicket: %s\nDesignDoc:\n%s\nTestReport:\n%s\nDiff:\n%s", ticket.TicketID, string(designJSON), string(reportJSON), diff),
		ResponseFormat: "json_object",
	})
	if err != nil {
		return ReviewVerdict{}, nil, resp, err
	}
	raw, err := ExtractJSON(resp.Content)
	if err != nil {
		return ReviewVerdict{}, nil, resp, fmt.Errorf("reviewer json extract: %w", err)
	}
	if err := ValidateAgainstSchema(filepath.Join(r.SchemaDir, "review_verdict.schema.json"), raw); err != nil {
		return ReviewVerdict{}, nil, resp, fmt.Errorf("reviewer schema validation: %w", err)
	}
	var verdict ReviewVerdict
	if err := json.Unmarshal(raw, &verdict); err != nil {
		return ReviewVerdict{}, nil, resp, err
	}

	// Deterministic static analysis & security enforcement: override optimistic LLM approvals if guardrails trip.
	staticRes := AnalyzeWorkspace(r.Workspace, design)
	if len(staticRes.Findings) > 0 {
		verdict.Findings = append(verdict.Findings, staticRes.Findings...)
	}
	if !staticRes.APIMatchesDesign {
		verdict.ContractChecks.APIMatchesDesign = false
	}
	if !staticRes.InjectionSafe {
		verdict.SecurityChecks.InjectionSafe = false
	}
	if !staticRes.SecretsClean {
		verdict.SecurityChecks.SecretsClean = false
	}

	injections := DetectPromptInjection(rawPrompt + "\n" + diff)
	if len(injections) > 0 {
		verdict.Verdict = "BLOCK"
		verdict.SecurityChecks.InjectionSafe = false
		verdict.Findings = append(verdict.Findings, ReviewFinding{
			Severity: "critical",
			Category: "security",
			File:     "diff",
			Message:  fmt.Sprintf("prompt-injection or unsafe command pattern detected: %s", strings.Join(injections, ", ")),
		})
	}
	if !verdict.SecurityChecks.InjectionSafe || !verdict.SecurityChecks.SecretsClean || !verdict.SecurityChecks.AuthzChecked {
		if verdict.Verdict == "APPROVE" {
			verdict.Verdict = "BLOCK"
		}
	}
	if !verdict.ContractChecks.APIMatchesDesign || !verdict.ContractChecks.DBMatchesDesign {
		if verdict.Verdict == "APPROVE" {
			verdict.Verdict = "REQUEST_CHANGES"
		}
	}

	enforcedRaw, _ := json.Marshal(verdict)
	return verdict, enforcedRaw, resp, nil
}

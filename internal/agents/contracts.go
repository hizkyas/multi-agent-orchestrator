package agents

// SpecTicket is the PM Agent's schema-validated output.
type SpecTicket struct {
	TicketID               string   `json:"ticket_id"`
	Title                  string   `json:"title"`
	Summary                string   `json:"summary"`
	Scope                  []string `json:"scope"`
	AcceptanceCriteria     []string `json:"acceptance_criteria"`
	NonGoals               []string `json:"non_goals"`
	EdgeCases              []string `json:"edge_cases"`
	SecurityConsiderations []string `json:"security_considerations,omitempty"`
}

// FileMapping maps a planned file to its owning agent and purpose.
type FileMapping struct {
	Path    string `json:"path"`
	Owner   string `json:"owner"`
	Purpose string `json:"purpose"`
}

// APIContract defines an HTTP endpoint contract between Backend and Frontend.
type APIContract struct {
	Method         string   `json:"method"`
	Path           string   `json:"path"`
	RequestFields  []string `json:"request_fields"`
	ResponseFields []string `json:"response_fields"`
	StatusCodes    []int    `json:"status_codes"`
}

// DBContract defines a database table and its columns.
type DBContract struct {
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
}

// DesignDoc is the Architect Agent's schema-validated output.
type DesignDoc struct {
	TicketID            string        `json:"ticket_id"`
	ArchitectureSummary string        `json:"architecture_summary"`
	FileMap             []FileMapping `json:"file_map"`
	APIContracts        []APIContract `json:"api_contracts"`
	DBContracts         []DBContract  `json:"db_contracts"`
	SecurityThreatNotes []string      `json:"security_threat_notes"`
	TestPlan            []string      `json:"test_plan"`
}

// FileChange represents a file written by Backend, Frontend, or QA agents.
type FileChange struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// CodePatch is the structured output of Backend and Frontend coding agents.
type CodePatch struct {
	Summary   string       `json:"summary"`
	Files     []FileChange `json:"files"`
	ToolCalls []ToolCall   `json:"tool_calls,omitempty"`
}

// CheckResult records an individual build, lint, or test command execution.
type CheckResult struct {
	Name     string `json:"name"`
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	Passed   bool   `json:"passed"`
}

// TestReport is the QA Agent's schema-validated output.
type TestReport struct {
	TicketID         string        `json:"ticket_id"`
	Passed           bool          `json:"passed"`
	BuildOK          bool          `json:"build_ok"`
	LintOK           bool          `json:"lint_ok"`
	TestsTotal       int           `json:"tests_total"`
	TestsPassed      int           `json:"tests_passed"`
	TestsFailed      int           `json:"tests_failed"`
	CoverageDeltaPct float64       `json:"coverage_delta_pct"`
	Logs             string        `json:"logs"`
	Checks           []CheckResult `json:"checks"`
}

// ReviewFinding describes a single issue found during code review.
type ReviewFinding struct {
	Severity string `json:"severity"` // info | warning | error | critical
	Category string `json:"category"` // spec | contract | security | quality
	File     string `json:"file"`
	Message  string `json:"message"`
}

// SecurityChecks records mandatory security audit booleans.
type SecurityChecks struct {
	InjectionSafe     bool `json:"injection_safe"`
	AuthzChecked      bool `json:"authz_checked"`
	SecretsClean      bool `json:"secrets_clean"`
	DependencyHygiene bool `json:"dependency_hygiene"`
}

// ContractChecks records spec and design contract conformance booleans.
type ContractChecks struct {
	APIMatchesDesign bool `json:"api_matches_design"`
	DBMatchesDesign  bool `json:"db_matches_design"`
	SpecCriteriaMet  bool `json:"spec_criteria_met"`
}

// ReviewVerdict is the Reviewer Agent's schema-validated output.
type ReviewVerdict struct {
	TicketID       string          `json:"ticket_id"`
	Verdict        string          `json:"verdict"` // APPROVE | REQUEST_CHANGES | BLOCK
	Summary        string          `json:"summary"`
	Findings       []ReviewFinding `json:"findings"`
	SecurityChecks SecurityChecks  `json:"security_checks"`
	ContractChecks ContractChecks  `json:"contract_checks"`
}

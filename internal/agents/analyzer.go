package agents

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hizkyas/orchestrator/internal/sandbox"
)

var (
	unsafeShellRe = regexp.MustCompile(`exec\.Command\s*\(\s*["'](sh|bash|zsh)["']`)
	sqlConcatRe   = regexp.MustCompile(`(?i)fmt\.Sprintf\s*\(\s*["']\s*(SELECT|INSERT|UPDATE|DELETE)\b`)
	secretLeakRe  = regexp.MustCompile(`(sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16})`)
)

// StaticAnalysisResult summarizes deterministic contract and security checks over workspace files.
type StaticAnalysisResult struct {
	Findings         []ReviewFinding
	APIMatchesDesign bool
	InjectionSafe    bool
	SecretsClean     bool
}

// AnalyzeWorkspace deterministically checks workspace files against DesignDoc API contracts and security rules.
func AnalyzeWorkspace(ws *sandbox.Workspace, design DesignDoc) StaticAnalysisResult {
	res := StaticAnalysisResult{
		APIMatchesDesign: true,
		InjectionSafe:    true,
		SecretsClean:     true,
	}
	if ws == nil {
		return res
	}
	files, err := ws.ListFiles()
	if err != nil || len(files) == 0 {
		return res
	}

	var corpus strings.Builder
	for _, f := range files {
		content, err := ws.ReadFile(f)
		if err != nil {
			continue
		}
		corpus.WriteString(content)
		corpus.WriteByte('\n')

		if unsafeShellRe.MatchString(content) {
			res.InjectionSafe = false
			res.Findings = append(res.Findings, ReviewFinding{
				Severity: "critical",
				Category: "security",
				File:     f,
				Message:  "unsafe shell execution via sh/bash detected",
			})
		}
		if sqlConcatRe.MatchString(content) {
			res.InjectionSafe = false
			res.Findings = append(res.Findings, ReviewFinding{
				Severity: "critical",
				Category: "security",
				File:     f,
				Message:  "potential SQL injection via fmt.Sprintf query interpolation",
			})
		}
		if secretLeakRe.MatchString(content) {
			res.SecretsClean = false
			res.Findings = append(res.Findings, ReviewFinding{
				Severity: "critical",
				Category: "security",
				File:     f,
				Message:  "hardcoded secret or API key pattern detected",
			})
		}
	}

	allCode := corpus.String()
	for _, contract := range design.APIContracts {
		if contract.Path != "" && !strings.Contains(allCode, contract.Path) {
			res.APIMatchesDesign = false
			res.Findings = append(res.Findings, ReviewFinding{
				Severity: "error",
				Category: "contract",
				File:     "workspace",
				Message:  fmt.Sprintf("API contract %s %s not found in workspace implementation", contract.Method, contract.Path),
			})
		}
	}
	return res
}

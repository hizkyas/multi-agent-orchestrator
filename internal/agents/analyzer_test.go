package agents

import (
	"testing"

	"github.com/hizkyas/orchestrator/internal/sandbox"
)

func TestAnalyzeWorkspaceContractAndSecurity(t *testing.T) {
	ws, err := sandbox.NewWorkspace(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.WriteFile("api/handler.go", `package api
import ("fmt"; "os/exec")
func Bad(id string) {
	_ = fmt.Sprintf("SELECT * FROM users WHERE id = %s", id)
	_ = exec.Command("bash", "-c", "ls")
}
`)

	design := DesignDoc{
		APIContracts: []APIContract{
			{Method: "GET", Path: "/v1/users", StatusCodes: []int{200}},
		},
	}

	res := AnalyzeWorkspace(ws, design)
	if res.APIMatchesDesign {
		t.Fatalf("expected APIMatchesDesign=false when /v1/users is missing")
	}
	if res.InjectionSafe {
		t.Fatalf("expected InjectionSafe=false for SQL fmt.Sprintf and bash -c")
	}
	if len(res.Findings) < 3 {
		t.Fatalf("expected at least 3 findings, got %+v", res.Findings)
	}
}

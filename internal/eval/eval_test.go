package eval

import (
	"context"
	"path/filepath"
	"testing"
)

func TestEvaluationSuite(t *testing.T) {
	results, err := RunSuite(context.Background(), t.TempDir(), filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatalf("RunSuite failed: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 fixture results, got %d", len(results))
	}
	for _, r := range results {
		if !r.Passed {
			t.Errorf("fixture %s failed: %s (state=%s verdict=%s)", r.Name, r.FailureReason, r.FinalState, r.Verdict)
		}
	}
}

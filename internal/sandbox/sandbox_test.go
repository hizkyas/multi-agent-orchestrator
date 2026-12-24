package sandbox

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestWorkspacePathConfinement(t *testing.T) {
	ws, err := NewWorkspace(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}

	if err := ws.WriteFile("pkg/hello.txt", "world"); err != nil {
		t.Fatalf("WriteFile valid path: %v", err)
	}
	got, err := ws.ReadFile("pkg/hello.txt")
	if err != nil || got != "world" {
		t.Fatalf("ReadFile mismatch: %q, err=%v", got, err)
	}

	for _, bad := range []string{"../escape.txt", "/etc/passwd", "a/../../escape.txt"} {
		if err := ws.WriteFile(bad, "x"); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("expected ErrPathEscape for %q, got %v", bad, err)
		}
	}
}

func TestCommandAllowlistAndRedaction(t *testing.T) {
	redactor := NewRedactor("SUPER_SECRET_TOKEN_XYZ")
	ws, err := NewWorkspace(t.TempDir(), redactor)
	if err != nil {
		t.Fatalf("NewWorkspace: %v", err)
	}

	if _, err := ws.Exec(context.Background(), "bash", "-c", "echo hi"); !errors.Is(err, ErrCommandBlocked) {
		t.Fatalf("expected bash to be blocked, got %v", err)
	}
	if _, err := ws.Exec(context.Background(), "git", "push", "origin", "main"); !errors.Is(err, ErrCommandBlocked) {
		t.Fatalf("expected git push to be blocked, got %v", err)
	}

	res, err := ws.Exec(context.Background(), "python3", "-c", "print('token=SUPER_SECRET_TOKEN_XYZ')")
	if err != nil {
		t.Fatalf("python3 exec failed: %v (%s)", err, res.Stderr)
	}
	if strings.Contains(res.Stdout, "SUPER_SECRET_TOKEN_XYZ") {
		t.Fatalf("expected secret to be redacted from stdout, got %q", res.Stdout)
	}
}

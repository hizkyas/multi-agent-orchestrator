package sandbox

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCreateAndRemoveWorktree(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	wtDir := filepath.Join(tmp, "wt-1")

	wsRepo, err := NewWorkspace(repoDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.WriteFile("README.md", "# hello\n"); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}

	wtWS, err := CreateWorktree(context.Background(), repoDir, wtDir, "feat/test-wt", nil)
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if err := wtWS.WriteFile("pkg/a.go", "package pkg\n"); err != nil {
		t.Fatalf("WriteFile in worktree failed: %v", err)
	}
	files, err := wtWS.ListFiles()
	if err != nil || len(files) < 2 {
		t.Fatalf("ListFiles unexpected: %v, err=%v", files, err)
	}
	if err := RemoveWorktree(context.Background(), repoDir, wtDir); err != nil {
		t.Fatalf("RemoveWorktree failed: %v", err)
	}
}

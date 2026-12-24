package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ListFiles returns all relative file paths inside the sandbox workspace (excluding .git).
func (w *Workspace) ListFiles() ([]string, error) {
	var files []string
	err := filepath.WalkDir(w.RootDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(w.RootDir, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, err
}

// CreateWorktree creates an isolated git worktree at worktreeDir on a new branch,
// returning a sandboxed Workspace rooted at that worktree.
func CreateWorktree(ctx context.Context, repoDir, worktreeDir, branch string, redactor *Redactor) (*Workspace, error) {
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, fmt.Errorf("abs repo: %w", err)
	}
	absWT, err := filepath.Abs(worktreeDir)
	if err != nil {
		return nil, fmt.Errorf("abs worktree: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absWT), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir worktree parent: %w", err)
	}

	cmd := exec.CommandContext(ctx, "git", "-C", absRepo, "worktree", "add", "-b", branch, absWT)
	cmd.Env = SanitizedEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git worktree add failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return NewWorkspace(absWT, redactor)
}

// RemoveWorktree removes an isolated git worktree cleanly.
func RemoveWorktree(ctx context.Context, repoDir, worktreeDir string) error {
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return err
	}
	absWT, err := filepath.Abs(worktreeDir)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "git", "-C", absRepo, "worktree", "remove", "--force", absWT)
	cmd.Env = SanitizedEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git worktree remove failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

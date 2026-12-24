package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var (
	// ErrPathEscape is returned when a file operation attempts to escape the sandbox root.
	ErrPathEscape = errors.New("path escapes sandbox workspace")
	// ErrCommandBlocked is returned when a command or subcommand is outside the allowlist.
	ErrCommandBlocked = errors.New("command blocked by sandbox allowlist")
)

// ExecResult captures the outcome of a sandboxed command execution.
type ExecResult struct {
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMs int64  `json:"duration_ms"`
}

// Workspace enforces path confinement, command allowlisting, and secret redaction.
type Workspace struct {
	RootDir   string
	Allowlist map[string]bool
	Redactor  *Redactor
	Timeout   time.Duration
}

// DefaultAllowlist returns the safe set of development binaries permitted in the sandbox.
func DefaultAllowlist() map[string]bool {
	return map[string]bool{
		"go":            true,
		"git":           true,
		"gofmt":         true,
		"golangci-lint": true,
		"npm":           true,
		"node":          true,
		"python3":       true,
		"pytest":        true,
		"ls":            true,
		"cat":           true,
	}
}

// NewWorkspace initializes a sandboxed workspace rooted at rootDir.
func NewWorkspace(rootDir string, redactor *Redactor) (*Workspace, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve root: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		realRoot = absRoot
	}
	if redactor == nil {
		redactor = NewRedactor()
	}
	return &Workspace{
		RootDir:   realRoot,
		Allowlist: DefaultAllowlist(),
		Redactor:  redactor,
		Timeout:   60 * time.Second,
	}, nil
}

// ResolvePath verifies that relPath resolves strictly inside RootDir (preventing ../ and symlink escapes).
func (w *Workspace) ResolvePath(relPath string) (string, error) {
	if relPath == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathEscape)
	}
	if filepath.IsAbs(relPath) {
		return "", fmt.Errorf("%w: absolute path %q not allowed", ErrPathEscape, relPath)
	}
	cleaned := filepath.Clean(relPath)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrPathEscape, relPath)
	}
	target := filepath.Join(w.RootDir, cleaned)

	// Walk up to the deepest existing ancestor to verify no symlink escapes RootDir.
	probe := target
	for {
		if _, err := os.Lstat(probe); err == nil {
			realProbe, err := filepath.EvalSymlinks(probe)
			if err != nil {
				return "", fmt.Errorf("eval symlinks: %w", err)
			}
			rel, err := filepath.Rel(w.RootDir, realProbe)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("%w: symlink escape via %q", ErrPathEscape, relPath)
			}
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	return target, nil
}

// WriteFile writes content to relPath inside the sandboxed workspace.
func (w *Workspace) WriteFile(relPath, content string) error {
	target, err := w.ResolvePath(relPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	return os.WriteFile(target, []byte(content), 0o644)
}

// ReadFile reads a file from inside the sandboxed workspace.
func (w *Workspace) ReadFile(relPath string) (string, error) {
	target, err := w.ResolvePath(relPath)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

var blockedGitSubcommands = map[string]bool{
	"push":   true,
	"tag":    true,
	"remote": true,
	"fetch":  true,
	"pull":   true,
	"clone":  true,
}

// Exec runs an allowlisted command directly (no shell) inside RootDir with sanitized env and redacted output.
func (w *Workspace) Exec(ctx context.Context, bin string, args ...string) (ExecResult, error) {
	base := filepath.Base(bin)
	if !w.Allowlist[base] || bin != base {
		return ExecResult{}, fmt.Errorf("%w: %q is not allowlisted", ErrCommandBlocked, bin)
	}
	if base == "git" && len(args) > 0 && blockedGitSubcommands[args[0]] {
		return ExecResult{}, fmt.Errorf("%w: git subcommand %q requires human gate", ErrCommandBlocked, args[0])
	}

	runCtx, cancel := context.WithTimeout(ctx, w.Timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, base, args...)
	cmd.Dir = w.RootDir
	cmd.Env = SanitizedEnv()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	dur := time.Since(start).Milliseconds()

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	res := ExecResult{
		Command:    strings.TrimSpace(base + " " + strings.Join(args, " ")),
		ExitCode:   exitCode,
		Stdout:     w.Redactor.Redact(stdout.String()),
		Stderr:     w.Redactor.Redact(stderr.String()),
		DurationMs: dur,
	}
	return res, err
}

// GitDiff returns the current unified git diff in the workspace (staged + unstaged).
func (w *Workspace) GitDiff(ctx context.Context) (string, error) {
	res, err := w.Exec(ctx, "git", "diff", "HEAD")
	if err != nil && res.Stdout == "" {
		// Fallback if HEAD does not exist yet
		res2, err2 := w.Exec(ctx, "git", "diff")
		if err2 != nil && res2.Stdout == "" {
			return "", fmt.Errorf("git diff failed: %v (%s)", err2, res2.Stderr)
		}
		return res2.Stdout, nil
	}
	return res.Stdout, nil
}

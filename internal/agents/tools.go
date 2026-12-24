package agents

import (
	"context"
	"fmt"
	"strings"

	"github.com/hizkyas/orchestrator/internal/sandbox"
)

// ToolCall represents a sandboxed tool invocation requested by a coding or QA agent.
type ToolCall struct {
	Tool    string   `json:"tool"`              // read_file | write_file | list_files | exec
	Path    string   `json:"path,omitempty"`    // for read_file / write_file
	Content string   `json:"content,omitempty"` // for write_file
	Command string   `json:"command,omitempty"` // binary name for exec
	Args    []string `json:"args,omitempty"`    // args for exec
}

// ExecuteTool runs a ToolCall strictly inside the sandboxed Workspace.
func ExecuteTool(ctx context.Context, ws *sandbox.Workspace, call ToolCall) (string, error) {
	switch call.Tool {
	case "read_file":
		return ws.ReadFile(call.Path)
	case "write_file":
		if err := ws.WriteFile(call.Path, call.Content); err != nil {
			return "", err
		}
		return "wrote " + call.Path, nil
	case "list_files":
		files, err := ws.ListFiles()
		if err != nil {
			return "", err
		}
		return strings.Join(files, "\n"), nil
	case "exec":
		res, err := ws.Exec(ctx, call.Command, call.Args...)
		out := fmt.Sprintf("exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		return out, err
	default:
		return "", fmt.Errorf("unknown tool %q", call.Tool)
	}
}

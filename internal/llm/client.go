package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
)

// Message represents a chat message in a completion request.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// CompletionRequest describes a provider-agnostic LLM invocation.
type CompletionRequest struct {
	AgentRole      string  `json:"agent_role"`
	Model          string  `json:"model,omitempty"`
	SystemPrompt   string  `json:"system_prompt"`
	UserPrompt     string  `json:"user_prompt"`
	Temperature    float64 `json:"temperature"`
	MaxTokens      int     `json:"max_tokens,omitempty"`
	ResponseFormat string  `json:"response_format,omitempty"`
}

// CompletionResponse captures the output, usage, cost, and hashes of an LLM call.
type CompletionResponse struct {
	Content          string  `json:"content"`
	Model            string  `json:"model"`
	Provider         string  `json:"provider"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
	LatencyMs        int64   `json:"latency_ms"`
	PromptHash       string  `json:"prompt_hash"`
	ResponseHash     string  `json:"response_hash"`
}

// ModelClient is the provider-agnostic interface for local (Ollama/vLLM) and cloud LLM endpoints.
type ModelClient interface {
	Name() string
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}

// HashText returns a deterministic SHA-256 hex digest for observability and trace auditing.
func HashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

package llm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrBudgetExceeded is returned when token or USD cost budgets are exhausted.
var ErrBudgetExceeded = errors.New("llm budget exceeded")

// RouteConfig defines per-agent model routing, temperature, retry, and pricing parameters.
type RouteConfig struct {
	Provider           string
	Model              string
	Temperature        float64
	MaxTokens          int
	CostPer1KInputUSD  float64
	CostPer1KOutputUSD float64
}

// UsageSnapshot captures cumulative token and cost accounting across a run.
type UsageSnapshot struct {
	TotalPromptTokens     int            `json:"total_prompt_tokens"`
	TotalCompletionTokens int            `json:"total_completion_tokens"`
	TotalTokens           int            `json:"total_tokens"`
	TotalCostUSD          float64        `json:"total_cost_usd"`
	TotalCalls            int            `json:"total_calls"`
	ByAgent               map[string]int `json:"by_agent_tokens"`
}

// RedactorFunc redacts secrets/env values from prompts before sending or hashing.
type RedactorFunc func(string) string

// RouterConfig configures the multi-provider LLM router.
type RouterConfig struct {
	Routes         map[string]RouteConfig
	DefaultRoute   RouteConfig
	MaxRetries     int
	RetryBaseDelay time.Duration
	MaxTotalTokens int
	MaxBudgetUSD   float64
	Redactor       RedactorFunc
}

// Router dispatches requests to registered ModelClients based on agent role,
// enforces retries and budgets, redacts secrets, and tracks token/cost metrics.
type Router struct {
	mu      sync.Mutex
	clients map[string]ModelClient
	cfg     RouterConfig
	usage   UsageSnapshot
}

// NewRouter creates a Router with the given config and registered provider clients.
func NewRouter(cfg RouterConfig, clients map[string]ModelClient) *Router {
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 2
	}
	if cfg.RetryBaseDelay <= 0 {
		cfg.RetryBaseDelay = 50 * time.Millisecond
	}
	if cfg.Routes == nil {
		cfg.Routes = map[string]RouteConfig{}
	}
	return &Router{
		clients: clients,
		cfg:     cfg,
		usage: UsageSnapshot{
			ByAgent: map[string]int{},
		},
	}
}

// DefaultRoutes returns sensible per-agent routing defaults (deterministic low temperature for QA/Reviewer).
func DefaultRoutes(provider, model string) map[string]RouteConfig {
	return map[string]RouteConfig{
		"pm":        {Provider: provider, Model: model, Temperature: 0.2, MaxTokens: 2048},
		"architect": {Provider: provider, Model: model, Temperature: 0.1, MaxTokens: 3072},
		"backend":   {Provider: provider, Model: model, Temperature: 0.1, MaxTokens: 4096},
		"frontend":  {Provider: provider, Model: model, Temperature: 0.1, MaxTokens: 4096},
		"qa":        {Provider: provider, Model: model, Temperature: 0.0, MaxTokens: 2048},
		"reviewer":  {Provider: provider, Model: model, Temperature: 0.0, MaxTokens: 2048},
	}
}

// Complete routes an agent completion request, applying secret redaction, retries, and budget checks.
func (r *Router) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	if err := r.checkBudget(); err != nil {
		return CompletionResponse{}, err
	}

	route := r.resolveRoute(req.AgentRole)
	client, ok := r.clients[route.Provider]
	if !ok {
		return CompletionResponse{}, fmt.Errorf("no client registered for provider %q", route.Provider)
	}

	if req.Model == "" {
		req.Model = route.Model
	}
	if req.Temperature == 0 && route.Temperature != 0 {
		req.Temperature = route.Temperature
	}
	if req.MaxTokens == 0 && route.MaxTokens > 0 {
		req.MaxTokens = route.MaxTokens
	}

	if r.cfg.Redactor != nil {
		req.SystemPrompt = r.cfg.Redactor(req.SystemPrompt)
		req.UserPrompt = r.cfg.Redactor(req.UserPrompt)
	}

	var lastErr error
	for attempt := 0; attempt <= r.cfg.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := r.cfg.RetryBaseDelay * time.Duration(1<<(attempt-1))
			select {
			case <-ctx.Done():
				return CompletionResponse{}, ctx.Err()
			case <-time.After(delay):
			}
		}

		resp, err := client.Complete(ctx, req)
		if err != nil {
			lastErr = err
			continue
		}

		if r.cfg.Redactor != nil {
			resp.Content = r.cfg.Redactor(resp.Content)
		}
		if resp.PromptHash == "" {
			resp.PromptHash = HashText(req.SystemPrompt + "\n" + req.UserPrompt)
		}
		if resp.ResponseHash == "" {
			resp.ResponseHash = HashText(resp.Content)
		}
		if resp.Provider == "" {
			resp.Provider = client.Name()
		}
		if resp.TotalTokens == 0 {
			resp.TotalTokens = resp.PromptTokens + resp.CompletionTokens
		}
		if resp.EstimatedCostUSD == 0 {
			resp.EstimatedCostUSD = (float64(resp.PromptTokens)/1000.0)*route.CostPer1KInputUSD +
				(float64(resp.CompletionTokens)/1000.0)*route.CostPer1KOutputUSD
		}

		r.recordUsage(req.AgentRole, resp)
		return resp, nil
	}

	return CompletionResponse{}, fmt.Errorf("llm call failed after %d attempts: %w", r.cfg.MaxRetries+1, lastErr)
}

func (r *Router) resolveRoute(role string) RouteConfig {
	if route, ok := r.clientsAndRoute(role); ok {
		return route
	}
	return r.cfg.DefaultRoute
}

func (r *Router) clientsAndRoute(role string) (RouteConfig, bool) {
	route, ok := r.cfg.Routes[role]
	return route, ok
}

func (r *Router) checkBudget() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.MaxTotalTokens > 0 && r.usage.TotalTokens >= r.cfg.MaxTotalTokens {
		return fmt.Errorf("%w: token limit %d reached (%d used)", ErrBudgetExceeded, r.cfg.MaxTotalTokens, r.usage.TotalTokens)
	}
	if r.cfg.MaxBudgetUSD > 0 && r.usage.TotalCostUSD >= r.cfg.MaxBudgetUSD {
		return fmt.Errorf("%w: cost limit $%.4f reached ($%.4f used)", ErrBudgetExceeded, r.cfg.MaxBudgetUSD, r.usage.TotalCostUSD)
	}
	return nil
}

func (r *Router) recordUsage(role string, resp CompletionResponse) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usage.TotalPromptTokens += resp.PromptTokens
	r.usage.TotalCompletionTokens += resp.CompletionTokens
	r.usage.TotalTokens += resp.TotalTokens
	r.usage.TotalCostUSD += resp.EstimatedCostUSD
	r.usage.TotalCalls++
	r.usage.ByAgent[role] += resp.TotalTokens
}

// Usage returns a copy of the cumulative token and cost accounting snapshot.
func (r *Router) Usage() UsageSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	byAgent := make(map[string]int, len(r.usage.ByAgent))
	for k, v := range r.usage.ByAgent {
		byAgent[k] = v
	}
	cp := r.usage
	cp.ByAgent = byAgent
	return cp
}

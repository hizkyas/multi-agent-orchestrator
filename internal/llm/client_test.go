package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stubClient struct {
	name      string
	failUntil int
	calls     int
}

func (s *stubClient) Name() string { return s.name }

func (s *stubClient) Complete(_ context.Context, req CompletionRequest) (CompletionResponse, error) {
	s.calls++
	if s.calls <= s.failUntil {
		return CompletionResponse{}, errors.New("transient error")
	}
	return CompletionResponse{
		Content:          "ok:" + req.UserPrompt,
		Model:            req.Model,
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
		LatencyMs:        5,
	}, nil
}

func TestRouterRetriesRedactionAndBudget(t *testing.T) {
	stub := &stubClient{name: "mock", failUntil: 1}
	router := NewRouter(RouterConfig{
		Routes: map[string]RouteConfig{
			"pm": {
				Provider:           "mock",
				Model:              "test-model",
				Temperature:        0.2,
				CostPer1KInputUSD:  0.01,
				CostPer1KOutputUSD: 0.02,
			},
		},
		MaxRetries:     2,
		MaxTotalTokens: 200,
		Redactor: func(s string) string {
			return strings.ReplaceAll(s, "SECRET_123", "[REDACTED]")
		},
	}, map[string]ModelClient{"mock": stub})

	resp, err := router.Complete(context.Background(), CompletionRequest{
		AgentRole:  "pm",
		UserPrompt: "use key SECRET_123",
	})
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if stub.calls != 2 {
		t.Fatalf("expected 2 calls (1 retry), got %d", stub.calls)
	}
	if strings.Contains(resp.Content, "SECRET_123") {
		t.Fatalf("expected secret to be redacted, got %q", resp.Content)
	}
	if resp.EstimatedCostUSD <= 0 {
		t.Fatalf("expected positive cost estimate, got %f", resp.EstimatedCostUSD)
	}

	// Second call fits within <200 before call, but after first call total is 150 (<200),
	// so second call succeeds and pushes total to 300, third call must fail budget.
	_, err = router.Complete(context.Background(), CompletionRequest{AgentRole: "pm", UserPrompt: "two"})
	if err != nil {
		t.Fatalf("unexpected error on second call: %v", err)
	}
	_, err = router.Complete(context.Background(), CompletionRequest{AgentRole: "pm", UserPrompt: "three"})
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}
}

func TestOpenAICompatClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "qwen2.5-coder:7b",
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": `{"ok":true}`}},
			},
			"usage": map[string]int{
				"prompt_tokens":     12,
				"completion_tokens": 8,
				"total_tokens":      20,
			},
		})
	}))
	defer srv.Close()

	client := NewOpenAICompatClient(OpenAICompatConfig{
		ProviderName: "ollama",
		BaseURL:      srv.URL + "/v1",
	})
	resp, err := client.Complete(context.Background(), CompletionRequest{
		Model:          "qwen2.5-coder:7b",
		SystemPrompt:   "sys",
		UserPrompt:     "usr",
		ResponseFormat: "json_object",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Content != `{"ok":true}` || resp.TotalTokens != 20 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func newAIUsageTestServer(t *testing.T, events ...string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
}

func TestMessagesRoundPromptTokensIncludeCacheReadAndCreation(t *testing.T) {
	server := newAIUsageTestServer(t,
		`{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":0,"cache_creation_input_tokens":300,"cache_read_input_tokens":600}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`,
		`{"type":"message_delta","usage":{"output_tokens":50}}`,
		`{"type":"message_stop"}`,
	)
	defer server.Close()

	service := newAIStreamErrorTestService(server.Client())
	result, err := service.requestMessagesAIChatRound(context.Background(), "request-1", AIChatRequestPayload{SkipSystemPrompt: true}, AIProviderProfile{
		Provider: "Messages",
		BaseURL:  server.URL,
		Model:    "test-model",
	}, []AIChatRequestMessage{{Role: "user", Content: "hello"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.PromptTokens != 1000 {
		t.Fatalf("PromptTokens = %d, want 1000", result.PromptTokens)
	}
	if result.CacheReadTokens != 600 || result.CacheCreationTokens != 300 || result.OutputTokens != 50 {
		t.Fatalf("unexpected usage: cacheRead=%d cacheCreation=%d output=%d", result.CacheReadTokens, result.CacheCreationTokens, result.OutputTokens)
	}
}

func TestCompatibleRoundPromptTokensEqualInputTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var requestBody map[string]any
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		streamOptions, _ := requestBody["stream_options"].(map[string]any)
		includeUsage, _ := streamOptions["include_usage"].(bool)
		if !includeUsage {
			http.Error(w, "missing stream_options.include_usage", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"choices":[{"delta":{"content":"hi"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":1200,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":900}}}`,
			`[DONE]`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer server.Close()

	service := newAIStreamErrorTestService(server.Client())
	result, err := service.requestCompatibleAIChatRound(context.Background(), "request-1", AIChatRequestPayload{SkipSystemPrompt: true}, AIProviderProfile{
		Provider: "Compatible",
		BaseURL:  server.URL,
		Model:    "test-model",
	}, []AIChatRequestMessage{{Role: "user", Content: "hello"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.PromptTokens != 1200 {
		t.Fatalf("PromptTokens = %d, want 1200", result.PromptTokens)
	}
	if result.CacheReadTokens != 900 {
		t.Fatalf("CacheReadTokens = %d, want 900", result.CacheReadTokens)
	}
}

func TestCompatibleRoundRetriesWithoutStreamOptionsOnBadRequest(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var requestBody map[string]any
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, ok := requestBody["stream_options"]; ok {
			http.Error(w, `{"error":{"message":"unknown field stream_options"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"choices":[{"delta":{"content":"hi"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":1200,"completion_tokens":40}}`,
			`[DONE]`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer server.Close()

	service := newAIStreamErrorTestService(server.Client())
	result, err := service.requestCompatibleAIChatRound(context.Background(), "request-1", AIChatRequestPayload{SkipSystemPrompt: true}, AIProviderProfile{
		Provider: "Compatible",
		BaseURL:  server.URL,
		Model:    "test-model",
	}, []AIChatRequestMessage{{Role: "user", Content: "hello"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if result.PromptTokens != 1200 {
		t.Fatalf("PromptTokens = %d, want 1200", result.PromptTokens)
	}
}

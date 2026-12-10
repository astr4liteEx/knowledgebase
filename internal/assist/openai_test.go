package assist

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func envelope(content string) string {
	data, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": content}}},
	})
	return string(data)
}

func testType() *domain.Type {
	return &domain.Type{
		Name: "note", Title: "Note",
		Fields:    []domain.Field{{Name: "body", Type: domain.FieldMarkdown, Default: json.RawMessage(`"do not send default"`)}},
		Relations: []domain.Relation{{Name: "related"}},
	}
}

func TestOpenAIPayloadAndValidSuggestion(t *testing.T) {
	const prompt, excerpt, key = "Describe a reusable issue", "Selected excerpt only", "fake-provider-key"
	calls := 0
	provider := &OpenAI{Model: "example-model", APIKey: key, Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != endpoint || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key {
			t.Fatal("provider request destination or authorization is wrong")
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		var request struct {
			Model    string `json:"model"`
			Store    bool   `json:"store"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(data, &request); err != nil || len(request.Messages) != 2 || request.Model != "example-model" || request.Store {
			t.Fatalf("invalid provider request: %v", err)
		}
		var input map[string]any
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &input); err != nil {
			t.Fatal(err)
		}
		if len(input) != 4 || input["prompt"] != prompt || input["selected_excerpts"] != excerpt ||
			strings.Contains(string(data), "do not send default") {
			t.Fatal("provider received unexpected or missing data")
		}
		return response(http.StatusOK, envelope(`{"title":"Example","summary":"Summary","tags":["web"],"content":{"body":"Suggested text"},"links":[]}`)), nil
	})}}
	draft, err := provider.Generate(context.Background(), testType(), prompt, excerpt)
	if err != nil || calls != 1 || draft.Title != "Example" || draft.Content["body"] != "Suggested text" {
		t.Fatalf("generate = %#v, %v; calls %d", draft, err, calls)
	}
}

func TestOpenAIRejectsUntrustedResponses(t *testing.T) {
	tests := []struct {
		name, body string
		status     int
	}{
		{"error-body", "fake-secret-error-body", http.StatusInternalServerError},
		{"redirect", "redirect", http.StatusFound},
		{"envelope", "not json", http.StatusOK},
		{"large", strings.Repeat("x", maxResponseBytes+1), http.StatusOK},
		{"unknown field", envelope(`{"title":"x","content":{"unknown":"x"}}`), http.StatusOK},
		{"wrong type", envelope(`{"title":"x","content":{"body":12}}`), http.StatusOK},
		{"wrong link", envelope(`{"links":[{"relation":"unknown","target":"kb_01arz3ndektsv4rrffq69g5fav"}]}`), http.StatusOK},
		{"invalid tag", envelope(`{"tags":["NOT VALID"]}`), http.StatusOK},
		{"trailing", envelope(`{} {}`), http.StatusOK},
		{"null", envelope(`null`), http.StatusOK},
		{"empty", envelope(`{}`), http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := &OpenAI{Model: "model", APIKey: "fake-secret-key", Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return response(tt.status, tt.body), nil
			})}}
			draft, err := provider.Generate(context.Background(), testType(), "fake-prompt-text", "")
			if draft != nil || err == nil || strings.Contains(err.Error(), "fake-") {
				t.Fatalf("untrusted response result = %#v, %v", draft, err)
			}
		})
	}
}

func TestOpenAICancellationAndInputBounds(t *testing.T) {
	calls := 0
	provider := &OpenAI{Model: "model", APIKey: "fake-key", Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return nil, r.Context().Err()
	})}}
	if _, err := provider.Generate(context.Background(), testType(), strings.Repeat("a", MaxPromptBytes+1), ""); err == nil || calls != 0 {
		t.Fatal("oversized input reached provider")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := provider.Generate(ctx, testType(), "example", ""); err == nil {
		t.Fatal("cancelled request succeeded")
	}
}

func TestOpenAITimeoutAndRedirect(t *testing.T) {
	t.Run("deadline", func(t *testing.T) {
		provider := &OpenAI{Model: "model", APIKey: "fake-key", Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if _, ok := r.Context().Deadline(); !ok {
				t.Error("provider request lacks a deadline")
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		if _, err := provider.Generate(ctx, testType(), "example", ""); err == nil {
			t.Fatal("timed-out request succeeded")
		}
	})
	t.Run("redirect", func(t *testing.T) {
		calls := 0
		provider := &OpenAI{Model: "model", APIKey: "fake-key", Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			resp := response(http.StatusFound, "")
			resp.Header.Set("Location", "https://example.test/elsewhere")
			return resp, nil
		})}}
		if _, err := provider.Generate(context.Background(), testType(), "example", ""); err == nil || calls != 1 {
			t.Fatal("provider redirect was followed or accepted")
		}
	})
}

func TestPreflightIsAdvisory(t *testing.T) {
	for _, test := range []struct {
		input string
		found bool
	}{
		{"Plain reusable text.", false},
		{fmt.Sprintf("api_key=%s", strings.Repeat("x", 20)), true},
		{"-----BEGIN PRIVATE KEY-----", true},
	} {
		found, err := Preflight(test.input, "")
		if err != nil || found != test.found {
			t.Fatalf("preflight = %v, %v", found, err)
		}
	}
}

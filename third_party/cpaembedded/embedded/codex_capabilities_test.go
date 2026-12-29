package embedded

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	"github.com/tidwall/gjson"
)

func TestCodexCapabilityPreservesUpdatesAcrossTurns(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer c.Close()
		for i := 0; i < 5; i++ {
			_, b, e := c.ReadMessage()
			if e != nil {
				t.Error(e)
				return
			}
			wantBaseline := "high"
			if i == 4 {
				wantBaseline = "low"
			}
			if gjson.GetBytes(b, "reasoning.effort").String() != wantBaseline {
				t.Errorf("round %d baseline changed", i)
			}
			if i == 1 && gjson.GetBytes(b, "input.0.reasoning.effort").String() != "max" {
				t.Error("update lost")
			}
			if e = c.WriteMessage(websocket.TextMessage, wsCompleted(fmt.Sprintf("cap_%d", i))); e != nil {
				t.Error(e)
				return
			}
		}
		_, _, _ = c.ReadMessage()
	}))
	defer server.Close()
	session := wsTestSession(t, server.URL)
	for i := 0; i < 5; i++ {
		body := map[string]any{"model": "gpt-6.1-sol", "reasoning": map[string]any{"effort": "high"}, "input": []any{map[string]any{"role": "user", "content": "hello"}}}
		if (i > 0 && i < 3) || i == 4 {
			body["previous_response_id"] = fmt.Sprintf("cap_%d", i-1)
		}
		if i == 1 {
			body["input"] = []any{map[string]any{"type": "configuration_update", "reasoning": map[string]any{"effort": "max"}}, map[string]any{"role": "user", "content": "next"}}
		}
		if i == 4 {
			body["reasoning"] = map[string]any{"effort": "low"}
		}
		raw, _ := json.Marshal(body)
		result, e := session.ExecuteTurn(t.Context(), raw, nil)
		if e != nil {
			t.Fatal(e)
		}
		// 调用结束后释放请求体，结果和后续轮次仍需保留独立的档位值。
		clear(raw)
		want := "high"
		if i > 0 && i < 3 {
			want = "max"
		}
		if i == 4 {
			want = "low"
		}
		if result.AppliedReasoningEffort != want {
			t.Errorf("round %d effort %q want %q", i, result.AppliedReasoningEffort, want)
		}
	}
}

func TestCodexWSPersistentUpdateCarriesAcrossTurns(t *testing.T) {
	// GPT-6.3 Astra 原生支持 configuration_update：基线档位不变，切到 Persistent 后延续到下一轮。
	turns := []struct{ body, baseline, update, applied string }{
		{`{"model":"gpt-6.3-astra","reasoning":{"effort":"high"},"input":[{"role":"user","content":"first"}]}`, "high", "", "high"},
		{`{"model":"gpt-6.3-astra","previous_response_id":"r0","reasoning":{"effort":"high"},"input":[{"type":"configuration_update","reasoning":{"effort":"disabled"}},{"role":"user","content":"second"}]}`, "high", "disabled", "disabled"},
		{`{"model":"gpt-6.3-astra","previous_response_id":"r1","reasoning":{"effort":"high"},"input":[{"role":"user","content":"third"}]}`, "high", "", "disabled"},
		{`{"model":"gpt-6.3-astra","previous_response_id":"r2","reasoning":{"effort":"high"},"input":[{"type":"configuration_update","reasoning":{"effort":"low"}},{"role":"user","content":"fourth"}]}`, "high", "low", "low"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		for i, turn := range turns {
			_, b, err := conn.ReadMessage()
			if err != nil {
				t.Error(err)
				return
			}
			baseline := gjson.GetBytes(b, "reasoning.effort").String()
			update := gjson.GetBytes(b, `input.#(type=="configuration_update").reasoning.effort`).String()
			if baseline != turn.baseline || update != turn.update {
				t.Errorf("turn %d: baseline=%q update=%q, want %q and %q", i, baseline, update, turn.baseline, turn.update)
			}
			if err = conn.WriteMessage(websocket.TextMessage, wsCompleted(fmt.Sprintf("r%d", i))); err != nil {
				t.Error(err)
				return
			}
		}
		_, _, _ = conn.ReadMessage()
	}))
	defer server.Close()
	session := wsTestSession(t, server.URL)
	for i, turn := range turns {
		result, err := session.ExecuteTurn(t.Context(), []byte(turn.body), nil)
		if err != nil {
			t.Fatalf("turn %d: %v", i, err)
		}
		if result.AppliedReasoningEffort != turn.applied {
			t.Errorf("turn %d applied effort=%q, want %q", i, result.AppliedReasoningEffort, turn.applied)
		}
	}
}

func TestCodexPersistentRequiresSupportedResponsesWireEffort(t *testing.T) {
	transport := environmentRoundTripperFunc(func(*http.Request) (*http.Response, error) {
		t.Error("invalid effort reached upstream")
		return nil, errors.New("unexpected dispatch")
	})
	ctx := context.WithValue(t.Context(), "cliproxy.roundtripper", http.RoundTripper(transport))
	for _, tc := range []struct{ model, format, payload string }{
		{"gpt-6.3-astra", "openai-response", `{"model":"gpt-6.3-astra","reasoning":{"effort":"persistent"},"input":"hello"}`},
		{"gpt-6.2-astra", "openai-response", `{"model":"gpt-6.2-astra","reasoning":{"effort":"disabled"},"input":"hello"}`},
		{"gpt-6.3-astra", "openai", `{"model":"gpt-6.3-astra","reasoning_effort":"disabled","messages":[{"role":"user","content":"hello"}]}`},
	} {
		_, err := NewCodexHTTPExecutor().ExecuteCanonical(ctx, "test", CodexCredential{Type: ProviderCodex, AccessToken: "synthetic", AccountID: "synthetic"}, ExecuteRequest{
			Model: tc.model, Format: tc.format, Payload: []byte(tc.payload),
		})
		var failure *thinking.ThinkingError
		if !errors.As(err, &failure) || failure.Code != thinking.ErrLevelNotSupported {
			t.Errorf("%s %s: expected unsupported effort, got %v", tc.model, tc.format, err)
		}
	}
}

func TestCodexCredentialPreservesPlan(t *testing.T) {
	c, e := ParseCodexCredentialJSON([]byte(`{"type":"codex","access_token":"access","refresh_token":"refresh","account_id":"account","plan_type":"pro"}`))
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(c)
	if e != nil {
		t.Fatal(e)
	}
	if gjson.GetBytes(b, "plan_type").String() != "pro" {
		t.Fatal("plan was lost")
	}
}

func TestCodexPlanClaimsAndMissingClaims(t *testing.T) {
	token := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_plan_type":"plus"}}`)) + ".signature"
	if got := CodexCredentialPlan(CodexCredential{AccessToken: token}); got != "plus" {
		t.Fatalf("claim = %q", got)
	}
	if got := CodexCredentialPlan(CodexCredential{AccessToken: "opaque"}); got != "" {
		t.Fatal("missing claim became free")
	}
	if got := CodexCredentialPlan(CodexCredential{PlanType: "pro", IDToken: token}); got != "pro" {
		t.Fatal("older ID token replaced refreshed plan")
	}
}
func TestCodexHTTPPreservesConfigurationUpdates(t *testing.T) {
	transport := environmentRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
		b, e := io.ReadAll(r.Body)
		if e != nil {
			return nil, e
		}
		if gjson.GetBytes(b, "reasoning.effort").String() != "high" || gjson.GetBytes(b, "input.0.reasoning.effort").String() != "max" {
			t.Error("wire update changed")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + string(wsCompleted("http-cap")) + "\n\n")), Request: r}, nil
	})
	ctx := context.WithValue(t.Context(), "cliproxy.roundtripper", http.RoundTripper(transport))
	response, e := NewCodexHTTPExecutor().ExecuteCanonical(ctx, "cap", CodexCredential{Type: ProviderCodex, AccessToken: "synthetic", RefreshToken: "synthetic", AccountID: "synthetic"}, ExecuteRequest{Model: "gpt-6.1-sol", Format: "openai-response", Payload: []byte(`{"model":"gpt-6.1-sol","reasoning":{"effort":"high"},"input":[{"type":"configuration_update","reasoning":{"effort":"max"}},{"role":"user","content":"hello"}]}`)})
	if e != nil {
		t.Fatal(e)
	}
	if response.AppliedReasoningEffort != "max" {
		t.Fatalf("applied effort %q", response.AppliedReasoningEffort)
	}
}

package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/platform/encryption"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
	"gpt-load/internal/testutil/encryptiontest"
	"gpt-load/internal/testutil/fakeupstream"
)

func installMetaCredentials(t *testing.T, registry *state.CredentialRegistry, service encryption.Service, credentials ...string) {
	t.Helper()
	entries := make([]state.CredentialEntry, len(credentials))
	for i, raw := range credentials {
		entry := testCredentialEntry(t, service, uint(i+1), 1, "placeholder")
		var err error
		entry.EncryptedValue, err = service.Encrypt(raw)
		if err != nil {
			t.Fatal(err)
		}
		entries[i] = entry
	}
	if err := registry.ReplaceCredentials(entries); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialMetadataFollowsSameGroupRetry(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			fixture := "success.json"
			if stream {
				fixture = "stream.sse"
			}
			upstream := fakeupstream.New(
				fakeupstream.Step{Status: 401, Fixture: "401.json"},
				fakeupstream.Step{Status: 200, Fixture: fixture, Stream: stream},
			)
			defer upstream.Close()
			engine, registry := newDialectGatewayEngine(t, protocol.OpenAICompletions, "public", dialect.NewSet(dialect.NewOpenAI()), dialectGatewayGroup{
				id: 1, name: "metadata", upstreamURL: upstream.URL, apiKeys: []string{"first", "second"},
				headerRules: state.HeaderRules{
					Set:     map[string]string{"Harness-Account": "${meta.account}", "X-Source": "src-${meta.source}", "X-Fixed": "worker-agent"},
					Default: map[string]string{"X-Fallback": "${meta.missing}"},
				},
				settings: config.Settings{state.SettingParameterOverrides: []any{map[string]any{"set": map[string]any{"user": "user-${meta.account}"}}}},
			})
			installMetaCredentials(t, registry, encryptiontest.Service(t, "dialect-gateway-test-master-key"),
				`{"api_key":"synthetic-alpha","meta":{"account":"acct-alpha","source":"one","zone":"1"}}`,
				`{"api_key":"synthetic-beta","meta":{"account":"acct-beta","source":"two","zone":"2"}}`)
			body := fmt.Sprintf(`{"model":"public","stream":%t,"messages":[{"role":"user","content":"${meta.account}"}]}`, stream)
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer gl-client")
			request.Header.Set("Harness-Account", "wrong")
			request.Header.Set("X-Fallback", "keep")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			attempts := upstream.Requests()
			if response.Code != http.StatusOK || len(attempts) != 2 {
				t.Fatalf("status=%d attempts=%d response=%s", response.Code, len(attempts), response.Body.String())
			}
			seen := map[string]bool{}
			for _, attempt := range attempts {
				account := strings.TrimPrefix(attempt.Headers.Get("Authorization"), "Bearer synthetic-")
				source := map[string]string{"alpha": "one", "beta": "two"}[account]
				var decoded struct {
					User     string
					Messages []struct{ Content string }
				}
				if err := json.Unmarshal(attempt.Body, &decoded); err != nil {
					t.Fatal(err)
				}
				if seen[account] || source == "" || attempt.Headers.Get("Harness-Account") != "acct-"+account ||
					attempt.Headers.Get("X-Source") != "src-"+source || attempt.Headers.Get("X-Fixed") != "worker-agent" ||
					attempt.Headers.Get("X-Fallback") != "keep" || decoded.User != "user-acct-"+account ||
					len(decoded.Messages) != 1 || decoded.Messages[0].Content != "${meta.account}" {
					t.Fatalf("attempt mismatch: %v %s", attempt.Headers, attempt.Body)
				}
				seen[account] = true
			}
		})
	}
}

func TestCredentialMetadataMissingSkipsOnlyThatCredential(t *testing.T) {
	for _, target := range []string{"header", "parameter"} {
		t.Run(target, func(t *testing.T) {
			group := dialectGatewayGroup{id: 1, name: "mixed", upstreamURL: "https://upstream.example", apiKeys: []string{"one", "two"}}
			if target == "header" {
				group.headerRules.Set = map[string]string{"X-Account": "${meta.account}"}
			} else {
				group.settings = config.Settings{state.SettingParameterOverrides: []any{map[string]any{"set": map[string]any{"user": "${meta.account}"}}}}
			}
			forwarder := &scriptedForwarder{results: []UpstreamResult{{StatusCode: 200, Header: make(http.Header), Body: []byte(`{"ok":true}`), RequestWritten: true}}}
			engine, registry := newDialectGatewayEngineWithForwarder(t, protocol.OpenAICompletions, "public", dialect.NewSet(dialect.NewOpenAI()), forwarder, group)
			installMetaCredentials(t, registry, encryptiontest.Service(t, "dialect-gateway-test-master-key"), `{"api_key":"synthetic-missing"}`, `{"api_key":"synthetic-ready","meta":{"account":"acct-ready"}}`)
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"public","messages":[]}`))
			request.Header.Set("Authorization", "Bearer gl-client")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			if response.Code != 200 || len(forwarder.inputs) != 1 || forwarder.inputs[0].APIKey != "synthetic-ready" {
				t.Fatalf("status=%d forwards=%d response=%s", response.Code, len(forwarder.inputs), response.Body.String())
			}
		})
	}
}

func TestStreamCredentialMetadataRedactedAcrossChunks(t *testing.T) {
	input := executionForwardInput()
	input.APIKey = "fixture-key"
	input.credentialMeta = map[string]string{"token": "fixture-key-private-suffix", "zone": "1"}
	input.CredentialSecrets = []string{"fixture-key-private-suffix", "fixture-key", "1"}
	w := httptest.NewRecorder()
	executor := fakeExecutionExecutor{stream: func(_ context.Context, _ execution.AttemptSpec, sink execution.StreamSink) execution.StreamResult {
		header := http.Header{"Content-Type": {"text/event-stream"}}
		if err := sink(execution.StreamEvent{Sequence: 1, Kind: execution.StreamEventReady, StatusCode: http.StatusOK, Header: header}); err != nil {
			t.Fatal(err)
		}
		chunks := []string{
			": keep-alive\r\n\r\nid: 5\r\ndata: " + `{"choices":[{"delta":{"content":"fixture-key-pri`,
			`vate-suffix + fixture\u002dkey-private-suffix + fixture-key"},` + "\r\ndata: " + `"index":1}]}` + "\r\n\r",
			"\ndata: [DONE]\n\n",
		}
		for i, chunk := range chunks {
			if err := sink(execution.StreamEvent{Sequence: uint64(i + 2), Kind: execution.StreamEventData, Data: []byte(chunk)}); err != nil {
				t.Fatal(err)
			}
			if i == 0 && strings.Contains(w.Body.String(), "fixture") {
				t.Fatal("partial credential forwarded before SSE boundary")
			}
		}
		return execution.StreamResult{DispatchState: execution.DispatchMaybeSent, ResponseStarted: true, StatusCode: http.StatusOK, Header: header}
	}}
	res := NewExecutionForwarder(executor).ForwardStream(context.Background(), input, w)
	want := ": keep-alive\r\n\r\nid: 5\r\ndata: " + `{"choices":[{"delta":{"content":"[REDACTED] + [REDACTED] + [REDACTED]"},"index":1}]}` + "\r\n\r\ndata: [DONE]\n\n"
	if res.Err != nil || !res.Committed || w.Body.String() != want {
		t.Fatalf("err=%v committed=%v data=%q", res.Err, res.Committed, w.Body)
	}
}

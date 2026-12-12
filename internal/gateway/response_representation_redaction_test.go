package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	"gpt-load/internal/platform/redact"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

func TestGatewayShortAPIKeyPreservesChatResponse(t *testing.T) {
	const contentType = "application/json; charset=utf-8"
	const response = `{"id":"chatcmpl-1","object":"chat.completion","created":123456,"model":"some-model","choices":[{"index":0,"message":{"role":"assistant","content":"latest banana","refusal":null},"finish_reason":"stop"}],"cached":false,"error":null}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || gjson.GetBytes(body, "model").Str != "some-model" {
			t.Error("unexpected upstream model")
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, response)
	}))
	defer upstream.Close()

	for _, key := range []string{"a", "test", "message", "stop", "null", "false", "123456"} {
		t.Run(key, func(t *testing.T) {
			engine, _ := newDialectGatewayEngine(t, protocol.OpenAICompletions, "Alpha-7B",
				dialect.NewSet(dialect.NewOpenAI()), dialectGatewayGroup{
					id: 1, name: "local", upstreamURL: upstream.URL, apiKeys: []string{key},
					models: []state.ModelConfig{{ID: "some-model", Alias: "Alpha-7B"}},
				})
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
				strings.NewReader(`{"model":"Alpha-7B","stream":false,"messages":[{"role":"user","content":"ping"}]}`))
			req.Header.Set("Authorization", "Bearer gl-client")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("chat returned %d: %s", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != contentType {
				t.Fatalf("Content-Type = %q, want %q", got, contentType)
			}
			want := strings.Replace(response, "some-model", "Alpha-7B", 1)
			assertJSONEqual(t, rec.Body.String(), want)
		})
	}
}

func TestChatShortAPIKeyAllowsRebuiltLength(t *testing.T) {
	body := []byte(`{"text":"ok"}`)
	input := executionForwardInput()
	input.APIKey = strconv.Itoa(len(body))
	headers := http.Header{"X-Provider-Trace": {"echo " + input.APIKey}}
	got, err := (&responseProcessor{}).prepareSuccessRepresentation(input, http.StatusOK, headers, body, []string{input.APIKey})
	if err != nil || got.headers.Get("Content-Length") != strconv.Itoa(len(body)) || got.headers.Get("X-Provider-Trace") != "" {
		t.Fatalf("expected rebuilt length and no provider trace, got %v", err)
	}
}

func TestChatShortAPIKeyMatchesRequestedModel(t *testing.T) {
	input := executionForwardInput()
	input.APIKey = "test"
	input.ExternalModel = "test"
	input.UpstreamModelID = "test"
	body := []byte(`{"model":"test","choices":[{"message":{"content":"test"}}]}`)
	got, err := (&responseProcessor{}).prepareSuccessRepresentation(input, http.StatusOK, nil, body, []string{input.APIKey})
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, string(got.downstream), `{"model":"test","choices":[{"message":{"content":"[REDACTED]"}}]}`)
}

func TestShortAPIKeyUsesProtocolPositions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		dialect    dialect.Dialect
		key        string
		body, want string
	}{
		{
			"Anthropic tool input", dialect.NewAnthropic(), "q7z",
			`{"type":"message","content":[{"type":"tool_use","name":"lookup","input":{"type":"q7z","status":"q7z","value":"q7z"}}]}`,
			`{"type":"message","content":[{"type":"tool_use","name":"lookup","input":{"type":"[REDACTED]","status":"[REDACTED]","value":"[REDACTED]"}}]}`,
		},
		{
			"Gemini tool argument named role", dialect.NewGemini(), "model",
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"role":"model","type":"model"}}}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"role":"[REDACTED]","type":"[REDACTED]"}}}]}}]}`,
		},
		{
			"Gemini business error", dialect.NewGemini(), "a",
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{"error":{"retryable":false}}}}]}}]}`,
			"",
		},
		{
			"Anthropic content type", dialect.NewAnthropic(), "text",
			`{"content":[{"type":"text","text":"text"}]}`,
			`{"content":[{"type":"text","text":"[REDACTED]"}]}`,
		},
		{
			"Chat marker and business field", dialect.NewOpenAI(), "stop",
			`{"choices":[{"finish_reason":"stop","message":{"metadata":{"finish_reason":"stop"}}}]}`,
			`{"choices":[{"finish_reason":"stop","message":{"metadata":{"finish_reason":"[REDACTED]"}}}]}`,
		},
		{
			"Chat custom tool", dialect.NewOpenAI(), "custom",
			`{"choices":[{"message":{"tool_calls":[{"type":"custom","custom":{"name":"lookup","input":"custom"}}]}}]}`,
			`{"choices":[{"message":{"tool_calls":[{"type":"custom","custom":{"name":"lookup","input":"[REDACTED]"}}]}}]}`,
		},
		{
			"Chat service tier", dialect.NewOpenAI(), "default",
			`{"service_tier":"default","choices":[{"message":{"content":"default"}}]}`,
			`{"service_tier":"default","choices":[{"message":{"content":"[REDACTED]"}}]}`,
		},
		{
			"Responses service tier and tool choice", dialect.NewOpenAIResponses(), "auto",
			`{"service_tier":"auto","tool_choice":"auto","metadata":{"tool_choice":"auto","service_tier":"auto"}}`,
			`{"service_tier":"auto","tool_choice":"auto","metadata":{"tool_choice":"[REDACTED]","service_tier":"[REDACTED]"}}`,
		},
		{
			"Responses reasoning effort", dialect.NewOpenAIResponses(), "none",
			`{"reasoning":{"effort":"none"},"metadata":{"reasoning":{"effort":"none"}}}`,
			`{"reasoning":{"effort":"none"},"metadata":{"reasoning":{"effort":"[REDACTED]"}}}`,
		},
		{
			"Responses text format", dialect.NewOpenAIResponses(), "text",
			`{"response":{"text":{"format":{"type":"text"}},"metadata":{"text":{"format":{"type":"text"}}}}}`,
			`{"response":{"text":{"format":{"type":"text"}},"metadata":{"text":{"format":{"type":"[REDACTED]"}}}}}`,
		},
		{
			"Unknown Responses values", dialect.NewOpenAIResponses(), "q7z",
			`{"service_tier":"q7z","tool_choice":"q7z","reasoning":{"effort":"q7z"},"text":{"format":{"type":"q7z"}}}`,
			`{"service_tier":"[REDACTED]","tool_choice":"[REDACTED]","reasoning":{"effort":"[REDACTED]"},"text":{"format":{"type":"[REDACTED]"}}}`,
		},
		{
			"Responses output and metadata", dialect.NewOpenAIResponses(), "message",
			`{"output":[{"type":"message","metadata":{"type":"message"}}]}`,
			`{"output":[{"type":"message","metadata":{"type":"[REDACTED]"}}]}`,
		},
		{
			"Responses error envelope", dialect.NewOpenAIResponses(), "q7z",
			`{"response":{"error":{"message":"invalid q7z!"}},"metadata":{"error":"notes q7z!"}}`,
			`{"response":{"error":{"message":"invalid [REDACTED]!"}},"metadata":{"error":"notes q7z!"}}`,
		},
		{
			"Unknown marker value", dialect.NewAnthropic(), "q7z",
			`{"content":[{"type":"q7z"}]}`,
			`{"content":[{"type":"[REDACTED]"}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := ForwardInput{APIKey: tc.key, Dialect: tc.dialect, ClientProtocol: tc.dialect.Protocol(), Operation: execution.OperationChatCompletion}
			if in.ClientProtocol == protocol.OpenAIResponses {
				in.Operation = execution.OperationResponsesCreate
			}
			got, err := (&responseProcessor{}).prepareSuccessRepresentation(in, http.StatusOK, nil, []byte(tc.body), []string{tc.key})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				tc.want = tc.body
			}
			assertJSONEqual(t, string(got.downstream), tc.want)
			assertJSONEqual(t, string(got.inspectable), tc.want)
		})
	}
}

func TestChatSuccessRedactsWholeShortKeyAndOtherCredentials(t *testing.T) {
	input := executionForwardInput()
	input.APIKey = "short-7"
	body := []byte(`{"text":"prefix short-7 suffix","echo":"short-\u0037","other":"prefix xyz suffix"}`)
	got, err := (&responseProcessor{}).prepareSuccessRepresentation(input, http.StatusOK, nil, body,
		[]string{input.APIKey, "xyz", input.APIKey})
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range [][]byte{got.downstream, got.inspectable} {
		if gjson.GetBytes(output, "text").Str != "prefix short-7 suffix" ||
			gjson.GetBytes(output, "echo").Str != redact.Placeholder ||
			gjson.GetBytes(output, "other").Str != "prefix [REDACTED] suffix" {
			t.Fatal("short API key or additional credential handled incorrectly")
		}
	}
}

func TestChatCredentialSubstringProtection(t *testing.T) {
	processor := &responseProcessor{redactor: redact.New()}
	input := executionForwardInput()
	input.APIKey = "abcdefgh"
	got, err := processor.prepareSuccessRepresentation(input, http.StatusOK, nil,
		[]byte(`{"content":"echo abcdefgh!"}`), []string{input.APIKey})
	if err != nil || gjson.GetBytes(got.downstream, "content").Str != "echo [REDACTED]!" {
		t.Fatalf("eight-byte API key lost substring protection: %v", err)
	}
	input.APIKey = "q7z"
	input.ExternalModel = input.UpstreamModelID
	for _, body := range []string{`{"error":{"message":"invalid q7z!"}}`, "invalid q7z!"} {
		got, err := processor.prepareSuccessRepresentation(input, http.StatusOK, nil, []byte(body), []string{input.APIKey})
		if err != nil || bytes.Contains(got.downstream, []byte(input.APIKey)) {
			t.Fatalf("unexpected credential handling for upstream diagnostic: %v", err)
		}
		failure := processor.prepareErrorRepresentation(input, nil, []byte(body), []string{input.APIKey})
		if bytes.Contains(failure.downstream, []byte(input.APIKey)) || bytes.Contains(failure.classification, []byte(input.APIKey)) {
			t.Fatal("short API key exposed in error response")
		}
	}
}

func TestChatShortAPIKeyChecksRestoredText(t *testing.T) {
	input := executionForwardInput()
	input.APIKey = "a"
	input.Credential = execution.NewCredentialSnapshot(1, 1, 1, []byte(`{"api_key":"a"}`))
	input.RedactionCipher = websocketRedactionTestCipher(t)
	for _, text := range []string{"hello", "contains a"} {
		token, err := input.RedactionCipher.EncryptToken(text)
		if err != nil {
			t.Fatal(err)
		}
		body := []byte(`{"choices":[{"message":{"role":"assistant","content":"` + token + `"}}]}`)
		got, err := (&responseProcessor{}).prepareSuccessRepresentation(input, http.StatusOK, nil, body, []string{input.APIKey})
		if text == "hello" {
			if err != nil || gjson.GetBytes(got.downstream, "choices.0.message.content").Str != text {
				t.Fatalf("safe restore failed: %v", err)
			}
		} else if !errors.Is(err, errUnaryRestore) {
			t.Fatalf("expected credential conflict on restore, got %v", err)
		}
	}
}

func TestShortAPIKeyChecksAssembledToolArguments(t *testing.T) {
	input := executionForwardInput()
	input.APIKey = "abc"
	input.Credential = execution.NewCredentialSnapshot(1, 1, 1, []byte(`{"api_key":"abc"}`))
	input.RedactionCipher = websocketRedactionTestCipher(t)
	token, err := input.RedactionCipher.EncryptToken("ab")
	if err != nil {
		t.Fatal(err)
	}
	quoted, err := input.RedactionCipher.EncryptToken("x\"\\\ny")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, args, want string
	}{
		{"complete", `{"x":"` + token + `c"}`, ""},
		{"truncated", `{"x":"` + token + `c`, ""},
		{"escaped suffix", `{"x":"` + token + `\u0063","y":`, ""},
		{"escaped content", `{"x":"` + quoted + `\uD83D\uDE00\/`, `{"x":"x\"\\\ny\uD83D\uDE00\/`},
		{"raw control", `{"x":"` + token + "\n", ""},
		{"separate values", `{"abc":"keep abc","x":"` + token + `","y":"c`, `{"abc":"keep abc","x":"ab","y":"c`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := redactionBoundaryJSON(t, map[string]any{"choices": []any{map[string]any{
				"message": redactionBoundaryTool(tc.args), "finish_reason": "length",
			}}})
			got, err := (&responseProcessor{}).prepareSuccessRepresentation(input, http.StatusOK, nil, body, []string{input.APIKey})
			if tc.want == "" {
				if !errors.Is(err, errUnaryRestore) || len(got.downstream) != 0 {
					t.Fatalf("expected a blocked credential conflict, got %v", err)
				}
				return
			}
			if err != nil || gjson.GetBytes(got.downstream, "choices.0.message.tool_calls.0.function.arguments").Str != tc.want {
				t.Fatalf("safe partial arguments changed or rejected: %v", err)
			}
		})
	}
}

func TestSuccessResponsePreservesBusinessTextWithoutKnownCredential(t *testing.T) {
	processor := &responseProcessor{redactor: redact.New()}
	input := ForwardInput{Dialect: dialect.NewOpenAI(), ClientProtocol: protocol.OpenAICompletions}
	for _, body := range [][]byte{
		[]byte(`{"choices":[{"message":{"content":"https://example.com/s?q=go"}}]}`),
		[]byte(`{"choices":[{"message":{"content":"Use password: x"}}]}`),
	} {
		prepared, err := processor.prepareSuccessRepresentation(input, http.StatusOK, http.Header{}, body, nil)
		if err != nil {
			t.Fatalf("prepareSuccessRepresentation() error = %v", err)
		}
		if !json.Valid(prepared.downstream) || !bytes.Equal(prepared.downstream, body) {
			t.Fatalf("business response changed or invalid JSON: %s", prepared.downstream)
		}
		if !bytes.Equal(prepared.inspectable, body) {
			t.Fatalf("inspectable response changed: %s", prepared.inspectable)
		}
	}
}

func TestSuccessResponseRedactsOnlyKnownCredentialLiteral(t *testing.T) {
	processor := &responseProcessor{redactor: redact.New()}
	input := ForwardInput{Dialect: dialect.NewOpenAI(), ClientProtocol: protocol.OpenAICompletions}
	body := []byte(`{"choices":[{"message":{"content":"Visit https://example.com/s?q=go with password: x; infrastructure key is upstream-secret"}}]}`)

	prepared, err := processor.prepareSuccessRepresentation(input, http.StatusOK, http.Header{}, body, []string{"upstream-secret"})
	if err != nil {
		t.Fatalf("prepareSuccessRepresentation() error = %v", err)
	}
	if !json.Valid(prepared.downstream) || bytes.Contains(prepared.downstream, []byte("upstream-secret")) ||
		!bytes.Contains(prepared.downstream, []byte("https://example.com/s?q=go with password: x")) ||
		!bytes.Contains(prepared.downstream, []byte(redact.Placeholder)) {
		t.Fatalf("downstream credential handling = %s", prepared.downstream)
	}
	if bytes.Contains(prepared.inspectable, []byte("upstream-secret")) {
		t.Fatalf("inspectable response leaked known credential: %s", prepared.inspectable)
	}
}

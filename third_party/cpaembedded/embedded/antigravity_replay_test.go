package embedded

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	internalcache "github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/tidwall/gjson"
)

func TestAntigravityResponsesKeepsParallelToolArgumentsSeparate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// 两个同名调用按相反顺序返回参数，后续片段仅携带 partIndex。
		for _, parts := range []string{
			`{"partIndex":1,"functionCall":{"name":"weather","id":"a","willContinue":true}},{"partIndex":2,"functionCall":{"name":"weather","id":"b","willContinue":true}}`,
			`{"partIndex":2,"functionCall":{"partialArgs":[{"jsonPath":"$.city","stringValue":"London","willContinue":true}],"willContinue":true}},{"partIndex":1,"functionCall":{"partialArgs":[{"jsonPath":"$.city","stringValue":"Geneva","willContinue":true}],"willContinue":true}}`,
			`{"partIndex":1,"functionCall":{"partialArgs":[{"jsonPath":"$.city","stringValue":""}]}},{"partIndex":2,"functionCall":{"partialArgs":[{"jsonPath":"$.city","stringValue":""}]}}`,
		} {
			if _, err := fmt.Fprintf(w, "data: "+`{"response":{"candidates":[{"content":{"role":"model","parts":[%s]}}]}}`+"\n\n", parts); err != nil {
				t.Error(err)
				return
			}
		}
		if _, err := io.WriteString(w, "data: "+`{"response":{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"totalTokenCount":5}}}`+"\n\n"); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "synthetic", RefreshToken: "synthetic",
		AccountID: "account", Email: "test@example.com", ProjectID: "project", Expire: time.Now().Add(time.Hour).Format(time.RFC3339),
	}
	body := []byte(`{"model":"gemini-3-flash","input":"weather","tools":[{"type":"function","name":"weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}]}`)
	stream, err := newAntigravityHTTPExecutor(server.URL).ExecuteStreamCanonical(t.Context(), "test", credential, ExecuteRequest{
		Model: "gemini-3-flash", Format: "openai-response", Payload: body, OriginalRequest: body,
	})
	if err != nil {
		t.Fatal(err)
	}
	cities := map[string]string{}
	for chunk := range stream.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		for _, line := range bytes.Split(chunk.Payload, []byte("\n")) {
			event := gjson.ParseBytes(bytes.TrimPrefix(line, []byte("data:")))
			if event.Get("type").String() == "response.output_item.done" && event.Get("item.type").String() == "function_call" {
				cities[event.Get("item.call_id").String()] = gjson.Get(event.Get("item.arguments").String(), "city").String()
			}
		}
	}
	if len(cities) != 2 || cities["a"] != "Geneva" || cities["b"] != "London" {
		t.Fatalf("cities by call = %v", cities)
	}
}

func TestAntigravityReplayStaysWithinPrivateContinuityScope(t *testing.T) {
	// 只满足 SDK 的签名格式校验，不包含真实上游数据。
	const signature = "EjQKMgEMOdbHO0Gd+c9Mxk4ELwPGbpCEcp2mFfYYLix2UVtBH3fL8GECc4+JITVnHF4qZDsA"
	const first = `{"model":"gemini-3-flash","messages":[{"role":"user","content":"What time is it?"}],"tools":[{"type":"function","function":{"name":"get_time","parameters":{"type":"object","properties":{"tz":{"type":"string"}}}}}]}`
	const email = "fixture@example.invalid"
	// 第二轮的会话范围、凭据、access token 与邮箱；同一账号刷新 token 或邮箱时签名仍须补回。
	followups := []struct {
		name, scope, credentialID, accessToken, email string
		keepSignature                                 bool
	}{
		{"same_scope", "trusted-tenant-A/credential/model", "credential", "synthetic-access", email, true},
		{"different_scope", "trusted-tenant-B/credential/model", "credential", "synthetic-access", email, false},
		{"refreshed_token", "trusted-tenant-A/credential/model", "credential", "synthetic-access-refreshed", email, true},
		{"refreshed_email", "trusted-tenant-A/credential/model", "credential", "synthetic-access-refreshed", "renamed@example.invalid", true},
		{"different_credential", "trusted-tenant-A/credential/model", "credential-two", "synthetic-access-two", email, false},
	}
	for _, stream := range []bool{false, true} {
		for _, followupCase := range followups {
			t.Run(fmt.Sprintf("stream=%t/%s", stream, followupCase.name), func(t *testing.T) {
				internalcache.ClearAntigravityReasoningReplayCache()
				t.Cleanup(internalcache.ClearAntigravityReasoningReplayCache)
				previous := internalcache.SignatureCacheEnabled()
				t.Cleanup(func() { internalcache.SetSignatureCacheEnabled(previous) })
				requests := make(chan []byte, 2)
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					body, err := io.ReadAll(request.Body)
					if err != nil {
						t.Error(err)
						writer.WriteHeader(http.StatusInternalServerError)
						return
					}
					requests <- body
					response := `{"response":{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_time","args":{"tz":"UTC"}},"thoughtSignature":"` + signature + `"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}}`
					if strings.Contains(string(body), "functionResponse") {
						response = `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"Done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1,"totalTokenCount":11}}}`
					}
					if stream {
						writer.Header().Set("Content-Type", "text/event-stream")
						response = "data: " + response + "\n\n"
					} else {
						writer.Header().Set("Content-Type", "application/json")
					}
					if _, err := io.WriteString(writer, response); err != nil {
						t.Error(err)
					}
				}))
				defer server.Close()
				executor := newAntigravityHTTPExecutor(server.URL)
				execute := func(payload []byte, scope, credentialID, accessToken, email string) string {
					credential := AntigravityCredential{
						Type: ProviderAntigravity, AccessToken: accessToken, RefreshToken: "synthetic-refresh",
						AccountID: "account", Email: email, ProjectID: "project",
						Expire: time.Now().Add(time.Hour).Format(time.RFC3339),
					}
					request := ExecuteRequest{
						Model: "gemini-3-flash", Payload: payload, OriginalRequest: payload, Format: "openai",
						Headers: http.Header{"Session_id": {"shared-client-session"}}, ContinuityKey: scope,
					}
					if !stream {
						response, err := executor.ExecuteCanonical(t.Context(), credentialID, credential, request)
						if err != nil {
							t.Fatal(err)
						}
						return gjson.GetBytes(response.Payload, "choices.0.message.tool_calls.0.id").String()
					}
					response, err := executor.ExecuteStreamCanonical(t.Context(), credentialID, credential, request)
					if err != nil {
						t.Fatal(err)
					}
					var callID string
					for chunk := range response.Chunks {
						if chunk.Err != nil {
							t.Fatal(chunk.Err)
						}
						for _, line := range bytes.Split(chunk.Payload, []byte("\n")) {
							line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
							if id := gjson.GetBytes(line, "choices.0.delta.tool_calls.0.id").String(); id != "" {
								callID = id
							}
						}
					}
					return callID
				}
				callID := execute([]byte(first), "trusted-tenant-A/credential/model", "credential", "synthetic-access", email)
				<-requests
				if callID == "" {
					t.Fatal("first response did not return a tool call")
				}
				encodedID, err := json.Marshal(callID)
				if err != nil {
					t.Fatal(err)
				}
				// 客户端只回传工具调用和结果，签名必须由正确的私有缓存补回。
				followup := fmt.Appendf(nil, `{"model":"gemini-3-flash","messages":[{"role":"user","content":"What time is it?"},{"role":"assistant","tool_calls":[{"id":%s,"type":"function","function":{"name":"get_time","arguments":"{\"tz\":\"UTC\"}"}}]},{"role":"tool","tool_call_id":%s,"content":"12:00 UTC"}],"tools":[{"type":"function","function":{"name":"get_time","parameters":{"type":"object","properties":{"tz":{"type":"string"}}}}}]}`, encodedID, encodedID)
				execute(followup, followupCase.scope, followupCase.credentialID, followupCase.accessToken, followupCase.email)
				var got string
				var found bool
				for _, content := range gjson.GetBytes(<-requests, "request.contents").Array() {
					for _, part := range content.Get("parts").Array() {
						if part.Get("functionCall.name").String() == "get_time" {
							found = true
							got = part.Get("thoughtSignature").String()
						}
					}
				}
				if !found {
					t.Fatal("follow-up request lost the historical tool call")
				}
				if followupCase.keepSignature && got != signature {
					t.Fatalf("follow-up lost the upstream signature: %q", got)
				}
				if !followupCase.keepSignature && got == signature {
					t.Fatal("follow-up reused another scope's upstream signature")
				}
			})
		}
	}
}

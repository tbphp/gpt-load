package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	bifrostexecutor "gpt-load/internal/execution/bifrost"
	"gpt-load/internal/requestredact"
	"gpt-load/internal/state"
)

// Claude 要求思考块原样回传。思考经转换通道交给 Responses 客户端后，下一轮仍须逐字节还给上游：
// 其中既有模型抄回的外发值，也有模型自己写的、恰好命中规则的文字。这里走真实转换通道，
// SDK 改变推理项形态时也能发现。
func TestGatewayResponsesReplaysClaudeThinkingUnchanged(t *testing.T) {
	const signature = "c2lnbmF0dXJlLW9uZQ=="
	// 客户端可能从非流响应、逐项完成事件或整体完成事件里取历史，三种来源都要能还原。
	sources := []struct {
		name   string
		stream bool
		items  func([]byte) []gjson.Result
	}{
		{"unary", false, func(body []byte) []gjson.Result { return gjson.GetBytes(body, "output").Array() }},
		{"stream item done", true, func(body []byte) (items []gjson.Result) {
			for _, payload := range redactionContractPayloads(body) {
				if gjson.GetBytes(payload, "type").Str == "response.output_item.done" {
					items = append(items, gjson.GetBytes(payload, "item"))
				}
			}
			return items
		}},
		{"stream completed", true, func(body []byte) (items []gjson.Result) {
			for _, payload := range redactionContractPayloads(body) {
				if gjson.GetBytes(payload, "type").Str == "response.completed" {
					items = gjson.GetBytes(payload, "response.output").Array()
				}
			}
			return items
		}},
	}
	for mode, rule := range map[string]requestredact.Rule{
		"encrypt": {Pattern: `[a-z]+@example\.invalid`, Mode: requestredact.ModeEncrypt},
		"replace": {Pattern: `[a-z]+@example\.invalid`, Replacement: "[EMAIL]"},
	} {
		for _, source := range sources {
			t.Run(mode+"/"+source.name, func(t *testing.T) {
				var thinking string
				var second []byte
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
						return
					}
					if thinking != "" {
						second = body
					} else {
						seen := gjson.GetBytes(body, "messages.0.content.0.text").Str
						thinking = "user " + strings.TrimPrefix(seen, "contact ") + "; test with bob@example.invalid"
					}
					blocks := []string{
						`{"type":"thinking","thinking":` + jsonString(t, thinking) + `,"signature":"` + signature + `"}`,
						`{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"q":"mail"}}`,
					}
					if !source.stream {
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-8","content":[`+strings.Join(blocks, ",")+
							`],"stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":4,"output_tokens":9}}`)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					for _, event := range []string{
						`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-8","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":4,"output_tokens":0}}}`,
						`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
						`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":` + jsonString(t, thinking[:12]) + `}}`,
						`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":` + jsonString(t, thinking[12:]) + `}}`,
						`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"` + signature + `"}}`,
						`{"type":"content_block_stop","index":0}`,
						`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`,
						`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"mail\"}"}}`,
						`{"type":"content_block_stop","index":1}`,
						`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":9}}`,
						`{"type":"message_stop"}`,
					} {
						_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", gjson.Get(event, "type").Str, event)
					}
				}))
				defer upstream.Close()
				runtime, err := bifrostexecutor.NewRuntime(context.Background(), channel.NewRegistry())
				if err != nil {
					t.Fatal(err)
				}
				defer runtime.Shutdown()
				engine, handler, manager, _ := newRequestLogHandlerTestRuntime(t, NewExecutionForwarder(runtime), &recordingAccessKeyRPMLimiter{}, &recordingRequestLogSink{}, "sk-upstream")
				handler.dialects = dialect.NewSet(dialect.NewOpenAIResponses())
				params, err := json.Marshal(map[string]string{"base_url": upstream.URL})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = manager.Publish(state.CompileInput{
					ChannelRegistry: channel.NewRegistry(),
					Groups: []state.GroupConfig{{ConnectionType: "api_key", ID: 1, Name: "claude", ChannelID: channel.Anthropic, Params: params,
						Models: []state.ModelConfig{{ID: "claude-opus-4-8", Alias: "public"}}, Enabled: true}},
					Credentials:      []state.CredentialConfig{testCredentialConfig(1, 1)},
					AccessKeys:       []state.AccessKeyConfig{{ID: 1, Name: "client", KeyHash: handler.encryption.Hash("gl-client"), Status: state.AccessKeyStatusActive}},
					RequestRedaction: []requestredact.Rule{rule},
				}); err != nil {
					t.Fatal(err)
				}
				send := func(input []string) []byte {
					t.Helper()
					body := fmt.Sprintf(`{"model":"public","store":false,"stream":%t,"max_output_tokens":4096,"include":["reasoning.encrypted_content"],"reasoning":{"effort":"high","summary":"auto"},"input":[%s],"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}]}`,
						source.stream, strings.Join(input, ","))
					request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
					request.Header.Set("Authorization", "Bearer gl-client")
					recorder := httptest.NewRecorder()
					engine.ServeHTTP(recorder, request)
					if recorder.Code != http.StatusOK {
						t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body)
					}
					return recorder.Body.Bytes()
				}

				user := `{"role":"user","content":[{"type":"input_text","text":"contact alice@example.invalid"}]}`
				items := source.items(send([]string{user}))
				if len(items) != 2 || items[0].Get("type").Str != "reasoning" {
					t.Fatalf("first turn output = %v", items)
				}
				if strings.Contains(thinking, "alice@example.invalid") {
					t.Fatalf("upstream saw plaintext: %q", thinking)
				}
				if mode == "encrypt" && !strings.Contains(items[0].Raw, "alice@example.invalid") {
					t.Fatalf("client reasoning was not restored: %s", items[0].Raw)
				}
				send([]string{user, items[0].Raw, items[1].Raw, `{"type":"function_call_output","call_id":"toolu_1","output":"done"}`})
				block := gjson.GetBytes(second, "messages.1.content.0")
				if block.Get("type").Str != "thinking" || block.Get("thinking").Str != thinking || block.Get("signature").Str != signature {
					t.Fatalf("replayed thinking differs from upstream:\n got: %s\nwant: %q", block.Raw, thinking)
				}
			})
		}
	}
}

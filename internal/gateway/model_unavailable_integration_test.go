package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

// New API 在模型已配置但没有可用渠道时返回 503 model_not_found。同一分组的其他凭据连接同一上游，
// 重试应跳过该分组，交给同优先级的健康分组。
func TestGatewayServerModelUnavailableSkipsGroup(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol protocol.Protocol
		model    string
		dialects dialect.Set
		request  func() *http.Request
		success  string
	}{
		{
			name: "chat completions", protocol: protocol.OpenAICompletions, model: "public-model",
			dialects: dialect.NewSet(dialect.NewOpenAI()),
			request: func() *http.Request {
				request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
					strings.NewReader(`{"model":"public-model","messages":[{"role":"user","content":"hi"}]}`))
				request.Header.Set("Authorization", "Bearer gl-client")
				request.Header.Set("Content-Type", "application/json")
				return request
			},
			success: `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"public-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		},
		{
			name: "images generate", protocol: protocol.OpenAIImages, model: "public-image",
			dialects: dialect.NewSet(dialect.NewOpenAIImages()),
			request:  func() *http.Request { return imagesJSONRequest(`{"model":"public-image","prompt":"draw"}`) },
			success:  `{"data":[{"b64_json":"aW1hZ2U="}]}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var primaryCalls, backupCalls atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_, _ = io.Copy(io.Discard, request.Body)
				primaryCalls.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				writer.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(writer, `{"error":{"message":"no available channel for this model","type":"new_api_error","param":"","code":"model_not_found"}}`)
			}))
			defer primary.Close()
			backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_, _ = io.Copy(io.Discard, request.Body)
				backupCalls.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, test.success)
			}))
			defer backup.Close()
			// 同优先级内按凭据顺序轮转：不跳组时第二次尝试会落到主组的第二把密钥。
			engine, _ := newDialectGatewayEngineWithSystemSettings(t, test.protocol, test.model, test.dialects,
				newTestExecutionForwarder(t), config.Settings{state.SettingRetryCount: 1},
				dialectGatewayGroup{id: 1, name: "primary", channelID: channel.NewAPI, params: openAIBaseURLParams(t, primary.URL), apiKeys: []string{"primary-one", "primary-two"}},
				dialectGatewayGroup{id: 2, name: "backup", channelID: channel.NewAPI, params: openAIBaseURLParams(t, backup.URL), apiKeys: []string{"backup-key"}},
			)

			response := httptest.NewRecorder()
			engine.ServeHTTP(response, test.request())

			if response.Code != http.StatusOK || primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
				t.Fatalf("response = %d %s, primary calls = %d, backup calls = %d",
					response.Code, response.Body.String(), primaryCalls.Load(), backupCalls.Load())
			}
		})
	}
}

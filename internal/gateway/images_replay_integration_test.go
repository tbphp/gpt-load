package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

// 生图请求只在上游以 429/503 明确拒绝时换分组重试；其余 5xx 无法确认上游是否已开始生成，保持不重放。
func TestGatewayImagesRetryOnlyExplicitUpstreamRejection(t *testing.T) {
	for _, request := range []struct {
		name   string
		stream bool
		build  func(t *testing.T) *http.Request
	}{
		{name: "generate", build: func(t *testing.T) *http.Request {
			return imagesJSONRequest(`{"model":"public-image","prompt":"draw"}`)
		}},
		{name: "generate-stream", stream: true, build: func(t *testing.T) *http.Request {
			return imagesJSONRequest(`{"model":"public-image","prompt":"draw","stream":true}`)
		}},
		{name: "edit", build: imagesMultipartEditRequest},
	} {
		for _, test := range []struct {
			status int
			retry  bool
		}{
			{status: http.StatusTooManyRequests, retry: true},
			{status: http.StatusServiceUnavailable, retry: true},
			{status: http.StatusInternalServerError},
			{status: http.StatusBadGateway},
			{status: http.StatusGatewayTimeout},
		} {
			t.Run(fmt.Sprintf("%s/%d", request.name, test.status), func(t *testing.T) {
				var calls atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, upstreamRequest *http.Request) {
					_, _ = io.Copy(io.Discard, upstreamRequest.Body)
					if calls.Add(1) == 1 {
						writer.Header().Set("Content-Type", "application/json")
						writer.WriteHeader(test.status)
						_, _ = io.WriteString(writer, `{"error":{"type":"server_error","message":"upstream unavailable"}}`)
						return
					}
					if request.stream {
						writer.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(writer, "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aW1hZ2U=\"}\n\n")
						return
					}
					writer.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
				}))
				defer upstream.Close()
				params := imagesUpstreamParams(t, upstream.URL)
				engine, _ := newDialectGatewayEngineWithSystemSettings(t, protocol.OpenAIImages, "public-image",
					dialect.NewSet(dialect.NewOpenAIImages()), newTestExecutionForwarder(t), nil,
					dialectGatewayGroup{id: 1, name: "primary", channelID: channel.OpenAI, params: params, apiKeys: []string{"primary-key"}},
					dialectGatewayGroup{id: 2, name: "backup", channelID: channel.OpenAI, params: params, apiKeys: []string{"backup-key"}},
				)

				response := httptest.NewRecorder()
				engine.ServeHTTP(response, request.build(t))

				wantStatus, wantCalls := test.status, int32(1)
				if test.retry {
					wantStatus, wantCalls = http.StatusOK, 2
				}
				if response.Code != wantStatus || calls.Load() != wantCalls ||
					response.Header().Get(debugHeaderAttempts) != strconv.Itoa(int(wantCalls)) {
					t.Fatalf("response = %d %s, upstream calls = %d, attempts = %q",
						response.Code, response.Body.String(), calls.Load(), response.Header().Get(debugHeaderAttempts))
				}
				if test.retry && !strings.Contains(response.Body.String(), "aW1hZ2U=") {
					t.Fatalf("retried image was not delivered: %s", response.Body.String())
				}
			})
		}
	}
}

// 上游 HTTP 状态本身证明的拒绝在换候选时保留原有健康动作：429 冷却，503 跳过当前分组。
// 错误码与首个流事件报告的临时容量错误相同，也不能按临时容量处理。
func TestGatewayImagesStatusRejectionKeepsHealthEffects(t *testing.T) {
	t.Run("rate limit cools down", func(t *testing.T) {
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = io.Copy(io.Discard, request.Body)
			calls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.Header().Set("Retry-After", "120")
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(writer, `{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"rate limited"}}`)
		}))
		defer upstream.Close()
		engine, _ := newDialectGatewayEngineWithSystemSettings(t, protocol.OpenAIImages, "public-image",
			dialect.NewSet(dialect.NewOpenAIImages()), newTestExecutionForwarder(t), nil,
			dialectGatewayGroup{id: 1, name: "primary", channelID: channel.OpenAI, params: imagesUpstreamParams(t, upstream.URL), apiKeys: []string{"primary-key"}},
		)
		for range 2 {
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, imagesJSONRequest(`{"model":"public-image","prompt":"draw"}`))
			if response.Code != http.StatusTooManyRequests {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("rate-limited image model was called %d times", calls.Load())
		}
	})
	t.Run("overload skips group", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = io.Copy(io.Discard, request.Body)
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"overloaded"}}`)
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = io.Copy(io.Discard, request.Body)
			backupCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
		}))
		defer backup.Close()
		// 同优先级内按凭据顺序轮转：不跳组时第二次尝试会落到主组的第二把密钥。
		engine, _ := newDialectGatewayEngineWithSystemSettings(t, protocol.OpenAIImages, "public-image",
			dialect.NewSet(dialect.NewOpenAIImages()), newTestExecutionForwarder(t),
			config.Settings{state.SettingRetryCount: 1},
			dialectGatewayGroup{id: 1, name: "primary", channelID: channel.OpenAI, params: imagesUpstreamParams(t, primary.URL), apiKeys: []string{"primary-one", "primary-two"}},
			dialectGatewayGroup{id: 2, name: "backup", channelID: channel.OpenAI, params: imagesUpstreamParams(t, backup.URL), apiKeys: []string{"backup-key"}},
		)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, imagesJSONRequest(`{"model":"public-image","prompt":"draw"}`))
		if response.Code != http.StatusOK || primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
			t.Fatalf("response = %d %s, primary calls = %d, backup calls = %d",
				response.Code, response.Body.String(), primaryCalls.Load(), backupCalls.Load())
		}
	})
}

func imagesUpstreamParams(t *testing.T, upstreamURL string) json.RawMessage {
	t.Helper()
	params, err := json.Marshal(map[string]string{"base_url": upstreamURL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	return params
}

func imagesJSONRequest(body string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer gl-client")
	request.Header.Set("Content-Type", "application/json")
	return request
}

func imagesMultipartEditRequest(t *testing.T) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("model", "public-image"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("prompt", "edit"); err != nil {
		t.Fatal(err)
	}
	image, err := writer.CreateFormFile("image", "input.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := image.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
	request.Header.Set("Authorization", "Bearer gl-client")
	request.Header.Set("Content-Type", writer.FormDataContentType())
	return request
}

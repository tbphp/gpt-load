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
	"gpt-load/internal/protocol"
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
				params, err := json.Marshal(map[string]string{"base_url": upstream.URL + "/v1"})
				if err != nil {
					t.Fatal(err)
				}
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

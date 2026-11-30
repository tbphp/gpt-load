package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	"gpt-load/internal/health"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/state"
	"gpt-load/internal/telemetry"
	"gpt-load/internal/testutil/encryptiontest"
)

type imageRetryGatewayGroup struct {
	id          uint
	name        string
	priority    int32
	upstreamURL string
	apiKey      string
	models      []state.ModelConfig
	settings    config.Settings
}

func newImageRetryGatewayEngine(
	t *testing.T,
	systemSettings config.Settings,
	groups ...imageRetryGatewayGroup,
) (*gin.Engine, *recordingRequestLogSink) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	keyService := encryptiontest.Service(t, "image-retry-gateway-test-master-key")

	groupConfigs := make([]state.GroupConfig, 0, len(groups))
	entries := make([]state.CredentialEntry, 0, len(groups))
	credConfigs := make([]state.CredentialConfig, 0, len(groups))
	for index, group := range groups {
		credID := uint(index + 1)
		params, err := json.Marshal(map[string]string{"base_url": group.upstreamURL + "/v1"})
		if err != nil {
			t.Fatal(err)
		}
		models := group.models
		if len(models) == 0 {
			models = []state.ModelConfig{{ID: "public-image"}}
		}
		groupConfigs = append(groupConfigs, state.GroupConfig{
			Priority:       group.priority,
			ID:             group.id,
			Name:           group.name,
			ChannelID:      channel.OpenAICompatible,
			ConnectionType: "api_key",
			Params:         params,
			Models:         models,
			Settings:       group.settings,
			Enabled:        true,
		})
		entries = append(entries, testCredentialEntry(t, keyService, credID, group.id, group.apiKey))
		credConfigs = append(credConfigs, testCredentialConfig(credID, group.id))
	}

	manager := state.NewManager()
	if _, err := manager.Publish(state.CompileInput{
		SystemSettings:  systemSettings,
		ChannelRegistry: channel.NewRegistry(),
		Groups:          groupConfigs,
		Credentials:     credConfigs,
		AccessKeys: []state.AccessKeyConfig{{
			ID:      1,
			Name:    "client",
			KeyHash: keyService.Hash("gl-client"),
			Status:  state.AccessKeyStatusActive,
		}},
	}); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}

	registry := state.NewCredentialRegistry()
	if err := registry.ReplaceCredentials(entries); err != nil {
		t.Fatalf("ReplaceCredentials() error = %v", err)
	}
	sink := &recordingRequestLogSink{}
	handler := NewHandler(
		manager,
		registry,
		keyService,
		newTestExecutionForwarder(t),
		dialect.NewSet(dialect.NewOpenAIImages()),
		health.NewStatsStore(),
		health.NewMutationCoordinator(),
		nil,
		nil,
		nil,
	)
	handler.requestLogSink = sink

	engine := gin.New()
	bindGatewayRoutesForTest(t, engine, handler)
	return engine, sink
}

func buildMultipartImageEditRequest(t *testing.T, model, prompt string, imageBytes []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("model", model); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("prompt", prompt); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("image", "sample.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(imageBytes); err != nil {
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

func TestGatewayImageServerErrorRetryMultipartEdit(t *testing.T) {
	samplePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x01, 0x02, 0x03, 0x04}

	t.Run("disabled by default does not retry 503", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"message":"upstream unavailable"}}`)
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			backupCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
		}))
		defer backup.Close()

		engine, sink := newImageRetryGatewayEngine(
			t,
			config.Settings{state.SettingRetryCount: 1},
			imageRetryGatewayGroup{id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary"},
			imageRetryGatewayGroup{id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup"},
		)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, buildMultipartImageEditRequest(t, "public-image", "edit this", samplePNG))

		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503, body = %s", response.Code, response.Body.String())
		}
		if primaryCalls.Load() != 1 || backupCalls.Load() != 0 {
			t.Fatalf("calls primary=%d backup=%d, want 1/0", primaryCalls.Load(), backupCalls.Load())
		}
		logs := sink.snapshot()
		if len(logs) != 1 || len(logs[0].Attempts) != 1 {
			t.Fatalf("logs = %+v", logs)
		}
		attempt := logs[0].Attempts[0]
		if attempt.RuleID != "upstream.host_error.replay_unsafe" || attempt.WillRetry || attempt.Effect != telemetry.EffectSkipGroup {
			t.Fatalf("attempt = %+v", attempt)
		}
	})

	t.Run("enabled retries 503 across groups preserving multipart body and alias", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"message":"upstream unavailable"}}`)
		}))
		defer primary.Close()
		var gotModel, gotPrompt string
		var gotImage []byte
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			backupCalls.Add(1)
			reader, err := request.MultipartReader()
			if err != nil {
				t.Errorf("MultipartReader() error = %v", err)
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			for {
				part, nextErr := reader.NextPart()
				if nextErr == io.EOF {
					break
				}
				if nextErr != nil {
					t.Errorf("NextPart() error = %v", nextErr)
					writer.WriteHeader(http.StatusBadRequest)
					return
				}
				data, _ := io.ReadAll(part)
				switch part.FormName() {
				case "model":
					gotModel = string(data)
				case "prompt":
					gotPrompt = string(data)
				case "image":
					gotImage = data
				}
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
		}))
		defer backup.Close()

		engine, sink := newImageRetryGatewayEngine(
			t,
			config.Settings{
				state.SettingRetryCount:            1,
				state.SettingImageServerErrorRetry: true,
			},
			imageRetryGatewayGroup{
				id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary",
				models: []state.ModelConfig{{ID: "public-image"}},
			},
			imageRetryGatewayGroup{
				id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup",
				models: []state.ModelConfig{{ID: "backup-image-upstream", Alias: "public-image"}},
			},
		)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, buildMultipartImageEditRequest(t, "public-image", "edit this", samplePNG))

		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", response.Code, response.Body.String())
		}
		if primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
			t.Fatalf("calls primary=%d backup=%d, want 1/1", primaryCalls.Load(), backupCalls.Load())
		}
		if gotModel != "backup-image-upstream" || gotPrompt != "edit this" || !bytes.Equal(gotImage, samplePNG) {
			t.Fatalf("backup received model=%q prompt=%q image=%x", gotModel, gotPrompt, gotImage)
		}
		logs := sink.snapshot()
		if len(logs) != 1 || len(logs[0].Attempts) != 2 {
			t.Fatalf("logs = %+v", logs)
		}
		first := logs[0].Attempts[0]
		if first.GroupID != 1 || first.StatusCode != http.StatusServiceUnavailable ||
			first.RuleID != "upstream.host_error.image_server_error_retry" ||
			!first.WillRetry || first.Effect != telemetry.EffectSkipGroup {
			t.Fatalf("first attempt = %+v", first)
		}
		second := logs[0].Attempts[1]
		if second.GroupID != 2 || second.StatusCode != http.StatusOK || second.WillRetry {
			t.Fatalf("second attempt = %+v", second)
		}
	})
}

func TestGatewayImageServerErrorRetryGenerateStreamAndBoundaries(t *testing.T) {
	t.Run("json generate retries 503 with group override when global disabled", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"message":"overloaded"}}`)
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			backupCalls.Add(1)
			var payload map[string]any
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["model"] != "public-image" {
				t.Errorf("backup payload = %+v, err = %v", payload, err)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
		}))
		defer backup.Close()

		engine, _ := newImageRetryGatewayEngine(
			t,
			config.Settings{
				state.SettingRetryCount:            1,
				state.SettingImageServerErrorRetry: false,
			},
			imageRetryGatewayGroup{
				id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary",
				settings: config.Settings{state.SettingImageServerErrorRetry: true},
			},
			imageRetryGatewayGroup{
				id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup",
			},
		)
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"public-image","prompt":"draw"}`))
		request.Header.Set("Authorization", "Bearer gl-client")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)

		if response.Code != http.StatusOK || primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
			t.Fatalf("status=%d primary=%d backup=%d body=%s", response.Code, primaryCalls.Load(), backupCalls.Load(), response.Body.String())
		}
	})

	t.Run("group override false suppresses retry when global enabled", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"message":"overloaded"}}`)
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			backupCalls.Add(1)
			_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
		}))
		defer backup.Close()

		engine, _ := newImageRetryGatewayEngine(
			t,
			config.Settings{
				state.SettingRetryCount:            1,
				state.SettingImageServerErrorRetry: true,
			},
			imageRetryGatewayGroup{
				id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary",
				settings: config.Settings{state.SettingImageServerErrorRetry: false},
			},
			imageRetryGatewayGroup{
				id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup",
			},
		)
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"public-image","prompt":"draw"}`))
		request.Header.Set("Authorization", "Bearer gl-client")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)

		if response.Code != http.StatusServiceUnavailable || primaryCalls.Load() != 1 || backupCalls.Load() != 0 {
			t.Fatalf("status=%d primary=%d backup=%d", response.Code, primaryCalls.Load(), backupCalls.Load())
		}
	})

	t.Run("streaming generate retries pre-commit 503", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"message":"busy"}}`)
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			backupCalls.Add(1)
			writer.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(writer, "data: {\"type\":\"image_generation.completed\",\"b64_json\":\"aW1hZ2U=\"}\n\n")
		}))
		defer backup.Close()

		engine, _ := newImageRetryGatewayEngine(
			t,
			config.Settings{
				state.SettingRetryCount:            1,
				state.SettingImageServerErrorRetry: true,
			},
			imageRetryGatewayGroup{id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary"},
			imageRetryGatewayGroup{id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup"},
		)
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"public-image","prompt":"draw","stream":true}`))
		request.Header.Set("Authorization", "Bearer gl-client")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)

		if response.Code != http.StatusOK || primaryCalls.Load() != 1 || backupCalls.Load() != 1 ||
			!strings.Contains(response.Body.String(), `"b64_json":"aW1hZ2U="`) {
			t.Fatalf("status=%d primary=%d backup=%d body=%s", response.Code, primaryCalls.Load(), backupCalls.Load(), response.Body.String())
		}
	})

	t.Run("retries exhausted returns last upstream 503", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"message":"primary down"}}`)
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			backupCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(writer, `{"error":{"message":"backup down"}}`)
		}))
		defer backup.Close()

		engine, _ := newImageRetryGatewayEngine(
			t,
			config.Settings{
				state.SettingRetryCount:            1,
				state.SettingImageServerErrorRetry: true,
			},
			imageRetryGatewayGroup{id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary"},
			imageRetryGatewayGroup{id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup"},
		)
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"public-image","prompt":"draw"}`))
		request.Header.Set("Authorization", "Bearer gl-client")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)

		if response.Code != http.StatusServiceUnavailable || primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
			t.Fatalf("status=%d primary=%d backup=%d body=%s", response.Code, primaryCalls.Load(), backupCalls.Load(), response.Body.String())
		}
	})

	t.Run("429 does not retry even when enabled", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(writer, `{"error":{"message":"rate limit"}}`)
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			backupCalls.Add(1)
			_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
		}))
		defer backup.Close()

		engine, _ := newImageRetryGatewayEngine(
			t,
			config.Settings{
				state.SettingRetryCount:            1,
				state.SettingImageServerErrorRetry: true,
			},
			imageRetryGatewayGroup{id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary"},
			imageRetryGatewayGroup{id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup"},
		)
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"public-image","prompt":"draw"}`))
		request.Header.Set("Authorization", "Bearer gl-client")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)

		if response.Code != http.StatusTooManyRequests || primaryCalls.Load() != 1 || backupCalls.Load() != 0 {
			t.Fatalf("status=%d primary=%d backup=%d", response.Code, primaryCalls.Load(), backupCalls.Load())
		}
	})

	t.Run("disconnect before headers does not retry even when enabled", func(t *testing.T) {
		var primaryCalls, backupCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			primaryCalls.Add(1)
			hijacker, ok := writer.(http.Hijacker)
			if !ok {
				return
			}
			conn, _, err := hijacker.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}))
		defer primary.Close()
		backup := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			backupCalls.Add(1)
			_, _ = io.WriteString(writer, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
		}))
		defer backup.Close()

		engine, _ := newImageRetryGatewayEngine(
			t,
			config.Settings{
				state.SettingRetryCount:            1,
				state.SettingImageServerErrorRetry: true,
			},
			imageRetryGatewayGroup{id: 1, name: "primary", priority: 10, upstreamURL: primary.URL, apiKey: "sk-primary"},
			imageRetryGatewayGroup{id: 2, name: "backup", priority: 0, upstreamURL: backup.URL, apiKey: "sk-backup"},
		)
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"public-image","prompt":"draw"}`))
		request.Header.Set("Authorization", "Bearer gl-client")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)

		if primaryCalls.Load() != 1 || backupCalls.Load() != 0 {
			t.Fatalf("status=%d primary=%d backup=%d", response.Code, primaryCalls.Load(), backupCalls.Load())
		}
	})
}

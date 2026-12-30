package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	bifrostexecutor "gpt-load/internal/execution/bifrost"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

func TestAudioTranscriptionGateway(t *testing.T) {
	const path = "/v1/audio/transcriptions"
	audio := []byte("RIFF\x00\xff\r\n\x10")
	for _, test := range []struct {
		name       string
		id         channel.ID
		permission protocol.Protocol
		status     int
	}{
		{"compatible", channel.OpenAICompatible, protocol.AudioTranscription, http.StatusOK},
		{"openai", channel.OpenAI, protocol.AudioTranscription, http.StatusOK},
		{"mistral", channel.Mistral, protocol.AudioTranscription, http.StatusOK},
		{"legacy mistral", channel.Mistral, protocol.Mistral, http.StatusOK},
		{"legacy scope", channel.OpenAICompatible, protocol.Mistral, http.StatusServiceUnavailable},
		{"speech cannot transcribe", channel.OpenAICompatible, protocol.AudioSpeech, http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != path || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer sk-upstream" {
					t.Error("unexpected upstream path, method or credentials")
				}
				f, h, err := r.FormFile("file")
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				defer f.Close()
				b, err := io.ReadAll(f)
				if err != nil || !bytes.Equal(b, audio) || h.Filename != "clip.wav" || r.FormValue("model") != "native" || r.FormValue("language") != "zh" || r.FormValue("response_format") != "text" {
					t.Error("multipart fields or file changed")
				}
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = io.WriteString(w, "你好")
			}))
			defer upstream.Close()
			base := upstream.URL
			if test.id != channel.OpenAI {
				base += "/v1"
			}
			runtime, err := bifrostexecutor.NewRuntime(context.Background(), channel.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			defer runtime.Shutdown()
			sink := &recordingRequestLogSink{}
			engine, handler, manager, _ := newRequestLogHandlerTestRuntime(t, NewExecutionForwarder(runtime), &recordingAccessKeyRPMLimiter{}, sink, "sk-upstream")
			handler.dialects = dialect.NewSet(dialect.NewAudioTranscription(), dialect.NewMistral())
			params, _ := json.Marshal(map[string]string{"base_url": base})
			_, err = manager.Publish(state.CompileInput{
				ChannelRegistry: channel.NewRegistry(),
				Groups: []state.GroupConfig{{
					ConnectionType: "api_key", ID: 1, Name: "stt", ChannelID: test.id,
					Params: params, Models: []state.ModelConfig{{ID: "native", Alias: "public"}}, Enabled: true,
				}},
				Credentials: []state.CredentialConfig{testCredentialConfig(1, 1)},
				AccessKeys: []state.AccessKeyConfig{{
					ID: 1, Name: "client", KeyHash: handler.encryption.Hash("gl-client"),
					Status:  state.AccessKeyStatusActive,
					Filters: state.FilterSet{Protocols: map[protocol.Protocol]struct{}{test.permission: {}}},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			file, err := writer.CreateFormFile("file", "clip.wav")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = file.Write(audio); err != nil {
				t.Fatal(err)
			}
			for k, v := range map[string]string{"model": "public", "language": "zh", "response_format": "text"} {
				if err := writer.WriteField(k, v); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, path, &body)
			req.Header.Set("Authorization", "Bearer gl-client")
			req.Header.Set("Content-Type", writer.FormDataContentType())
			res := httptest.NewRecorder()
			engine.ServeHTTP(res, req)
			if res.Code != test.status {
				t.Fatalf("status=%d body=%s", res.Code, res.Body)
			}
			if test.status != http.StatusOK {
				if calls.Load() != 0 {
					t.Error("blocked request reached upstream")
				}
				return
			}
			if calls.Load() != 1 || res.Body.String() != "你好" {
				t.Fatalf("calls=%d body=%q", calls.Load(), res.Body.String())
			}
			operation := execution.OperationAudioTranscription
			if test.permission == protocol.Mistral {
				operation = execution.OperationMistralAudioTranscription
			}
			events := sink.snapshot()
			if len(events) != 1 || events[0].Protocol != test.permission || events[0].Operation != operation {
				t.Errorf("unexpected transcription log")
			}
		})
	}
}

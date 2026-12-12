package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	"gpt-load/internal/health"
	"gpt-load/internal/pricing"
	"gpt-load/internal/protocol"
	"gpt-load/internal/requestredact"
	"gpt-load/internal/state"
	"gpt-load/internal/telemetry"
	"gpt-load/internal/usage"
)

func TestOpenAIDecisionsGatewayRoutesRedactsAndObservesUsage(t *testing.T) {
	for _, test := range []struct {
		name      string
		channelID channel.ID
		params    func(serverURL string) json.RawMessage
		wantPath  string
		wantAuth  func(t *testing.T, header http.Header)
		filters   state.FilterSet
		status    int
		calls     int64
	}{
		{
			name:      "openai compatible allowed",
			channelID: channel.OpenAICompatible,
			params:    func(serverURL string) json.RawMessage { return json.RawMessage(`{"base_url":"` + serverURL + `/v1"}`) },
			wantPath:  "/v1/decisions",
			wantAuth: func(t *testing.T, header http.Header) {
				if header.Get("Authorization") != "Bearer sk-upstream" {
					t.Errorf("Authorization = %q", header.Get("Authorization"))
				}
			},
			status: http.StatusOK,
			calls:  1,
		},
		{
			name:      "azure openai allowed",
			channelID: channel.AzureOpenAI,
			params:    func(serverURL string) json.RawMessage { return json.RawMessage(`{"endpoint":"` + serverURL + `"}`) },
			wantPath:  "/openai/v1/decisions",
			wantAuth: func(t *testing.T, header http.Header) {
				if header.Get("Api-Key") != "sk-upstream" || header.Get("Authorization") != "" {
					t.Errorf("auth headers = %#v", header)
				}
			},
			status: http.StatusOK,
			calls:  1,
		},
		{
			name:      "Jev decisions key denied",
			channelID: channel.OpenAICompatible,
			params:    func(serverURL string) json.RawMessage { return json.RawMessage(`{"base_url":"` + serverURL + `/v1"}`) },
			wantPath:  "/v1/decisions",
			filters:   state.FilterSet{Protocols: map[protocol.Protocol]struct{}{protocol.Decisions: {}}},
			status:    http.StatusServiceUnavailable,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Error(err)
					return
				}
				if request.URL.Path != test.wantPath ||
					!bytes.Contains(body, []byte(`"model":"decision-deployment"`)) ||
					bytes.Contains(body, []byte("order-sentinel")) || bytes.Count(body, []byte("[VALUE]")) != 3 {
					t.Errorf("upstream request %s %s", request.URL, body)
				}
				if test.wantAuth != nil {
					test.wantAuth(t, request.Header)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, `{"id":"dec-1","model":"decision-deployment","answers":[{"name":"tier","type":"choice","choice":"broken","probabilities":[{"value":"broken","probability":0.9},{"value":"fine","probability":0.1}],"confidence":0.9}],"usage":{"input_tokens":1000000,"input_tokens_details":{"cached_tokens":200000,"cache_write_tokens":0},"output_tokens":0,"total_tokens":1000000}}`)
			}))
			defer server.Close()

			sink := &recordingRequestLogSink{}
			engine, handler, manager, _ := newRequestLogHandlerTestRuntime(
				t, newTestExecutionForwarder(t), &recordingAccessKeyRPMLimiter{}, sink, "sk-upstream",
			)
			handler.dialects = dialect.NewSet(dialect.NewOpenAIDecisions())
			if _, err := manager.Publish(state.CompileInput{
				ChannelRegistry:  channel.NewRegistry(),
				RequestRedaction: []requestredact.Rule{{Pattern: "order-sentinel", Replacement: "[VALUE]"}},
				Groups: []state.GroupConfig{{
					ConnectionType: "api_key", ID: 1, Name: "decisions", ChannelID: test.channelID,
					Params: test.params(server.URL),
					Models: []state.ModelConfig{{ID: "decision-deployment", Alias: "public"}}, Enabled: true,
				}},
				Credentials: []state.CredentialConfig{testCredentialConfig(1, 1)},
				AccessKeys: []state.AccessKeyConfig{{
					ID: 1, Name: "client", KeyHash: handler.encryption.Hash("gl-client"),
					Status: state.AccessKeyStatusActive, Filters: test.filters,
				}},
			}); err != nil {
				t.Fatal(err)
			}
			table, err := pricing.NewTable([]pricing.Rule{{
				Identity: pricing.Identity{ChannelID: string(test.channelID), ModelID: "decision-deployment"},
				Prices: pricing.Prices{
					Input:     pricing.Price{NanoUSDPerMillion: 100_000_000, Set: true},
					CacheRead: pricing.Price{NanoUSDPerMillion: 10_000_000, Set: true},
				},
			}})
			if err != nil {
				t.Fatal(err)
			}
			handler.priceTables = &mutableGatewayPriceTableProvider{table: table}

			request := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(
				`{"model":"public","input":"Order order-sentinel arrived cracked.","questions":[{"name":"tier","type":"choice","instructions":"Is order-sentinel broken?","choices":[{"value":"broken","description":"order-sentinel is broken"},{"value":"fine"}]}]}`,
			))
			request.Header.Set("Authorization", "Bearer gl-client")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			if response.Code != test.status || calls.Load() != test.calls {
				t.Fatalf("status=%d calls=%d body=%s", response.Code, calls.Load(), response.Body)
			}
			if test.calls == 0 {
				return
			}
			if !strings.Contains(response.Body.String(), `"model":"public"`) ||
				!strings.Contains(response.Body.String(), `"choice":"broken"`) {
				t.Fatalf("response changed: %s", response.Body)
			}
			events := sink.snapshot()
			if len(events) != 1 || events[0].Protocol != protocol.OpenAIDecisions ||
				events[0].Operation != execution.OperationDecisionsCreate {
				t.Fatalf("events = %#v", events)
			}
			observation := events[0].Usage
			if observation.Result.State != usage.StateComplete || observation.Result.Tokens != (usage.Tokens{UncachedInput: 800_000, CacheRead: 200_000}) ||
				observation.Pricing.EstimatedCostNanoUSD != 82_000_000 || observation.Pricing.CostState != string(pricing.CostStatePriced) {
				t.Fatalf("usage = %#v", observation)
			}
		})
	}
}

func TestVisibleOpenAIModelIDsIncludesOpenAIDecisionsRoutes(t *testing.T) {
	t.Parallel()

	snapshot := &state.ConfigSnapshot{ExecutionCandidates: state.ExecutionCandidateIndex{
		protocol.OpenAICompletions: {
			execution.OperationChatCompletion: {"gpt-4o": {{GroupID: 1}}},
		},
		protocol.OpenAIDecisions: {
			execution.OperationDecisionsCreate: {"decision-model": {{GroupID: 2}}},
		},
	}}
	for _, test := range []struct {
		name      string
		protocols map[protocol.Protocol]struct{}
		want      []string
	}{
		{name: "unrestricted union", want: []string{"decision-model", "gpt-4o"}},
		{name: "openai decisions protocol filter", protocols: map[protocol.Protocol]struct{}{protocol.OpenAIDecisions: {}}, want: []string{"decision-model"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			accessKey := state.AccessKeyView{Filters: state.FilterSet{Protocols: test.protocols}}
			if got := visibleModelIDs(snapshot, accessKey, protocol.OpenAICompletions); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("visibleModelIDs() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestOpenAIDecisionsRequestLogFreezesProviderInputEcho(t *testing.T) {
	t.Parallel()

	sink := &recordingRequestLogSink{}
	recorder := newRequestRecorder(
		sink,
		"req-openai-decisions-error",
		time.Unix(100, 0),
		9,
		protocol.OpenAIDecisions,
		func() time.Time { return time.Unix(101, 0) },
	)
	recorder.setOperation(execution.OperationDecisionsCreate)
	providerSummary := "invalid input=input-sentinel"
	index := recorder.appendAttempt(
		requestLogSelection(12, 22, "openai-decisions"),
		UpstreamResult{StatusCode: http.StatusBadRequest},
		telemetry.FailureCategoryClientError,
		telemetry.ActionTerminate,
		"upstream_client_error",
		providerSummary,
		time.Unix(100, 0),
		time.Unix(100, 0),
	)
	recorder.completeResponse(
		UpstreamResult{StatusCode: http.StatusBadRequest, ErrorSummary: providerSummary},
		health.Decision{Category: health.FailureCategoryClientError},
		"decision-deployment",
		index,
	)
	recorder.emit()

	if len(sink.events) != 1 {
		t.Fatalf("events = %#v", sink.events)
	}
	encoded, _ := json.Marshal(sink.events[0])
	if bytes.Contains(encoded, []byte("input-sentinel")) {
		t.Fatalf("OpenAI Decisions request log retained provider input echo: %s", encoded)
	}
}

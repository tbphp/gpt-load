package bifrost

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"gpt-load/internal/channel"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
	"gpt-load/internal/usage"
)

const openAIDecisionsResponse = `{"id":"dec_123","model":"decision-upstream","answers":[{"name":"is_damaged","type":"predicate","probability":0.99}],"usage":{"input_tokens":100,"output_tokens":5,"total_tokens":105},"future":1.2300}`

func openAIDecisionsSpec(id channel.ID, targetConfig string, body string) execution.AttemptSpec {
	routeMode := execution.RouteNative
	if id == channel.AzureOpenAI {
		routeMode = execution.RouteConverted
	}
	return freezeTestAttempt(execution.NewAttemptSpec(execution.AttemptSpec{
		RequestID: "openai-decisions-request", AttemptID: "openai-decisions-attempt", Sequence: 1,
		ChannelID: string(id), ClientProtocol: protocol.OpenAIDecisions,
		Operation: execution.OperationDecisionsCreate, RouteMode: routeMode,
		RouteRequirement: execution.RouteRequirementAny,
		ClientModel:      "public", UpstreamModel: "decision-upstream",
		Method: http.MethodPost, Path: "/v1/decisions",
		RawQuery: "trace=kept&api_key=client-query",
		Header: http.Header{
			"Authorization": {"Bearer client"},
			"Api-Key":       {"client-azure"},
			"Content-Type":  {"application/json"},
		},
		Body:         []byte(body),
		TargetConfig: json.RawMessage(targetConfig),
		Credential:   execution.NewCredentialSnapshot(11, 1, 1, []byte(`{"api_key":"`+testAPIKey+`"}`)),
	}))
}

func TestOpenAIDecisionsPassthroughAcrossSupportedChannels(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name         string
		channelID    channel.ID
		targetConfig func(serverURL string) string
		wantPath     string
		wantAuth     func(t *testing.T, header http.Header)
	}{
		{
			name:      "OpenAI",
			channelID: channel.OpenAI,
			targetConfig: func(serverURL string) string {
				return `{"base_url":"` + serverURL + `/tenant"}`
			},
			wantPath: "/tenant/v1/decisions",
			wantAuth: func(t *testing.T, header http.Header) {
				if header.Get("Authorization") != "Bearer "+testAPIKey || header.Get("Api-Key") != "" {
					t.Errorf("auth headers = %#v", header)
				}
			},
		},
		{
			name:      "OpenAI Compatible",
			channelID: channel.OpenAICompatible,
			targetConfig: func(serverURL string) string {
				return `{"base_url":"` + serverURL + `/openai/v1"}`
			},
			wantPath: "/openai/v1/decisions",
			wantAuth: func(t *testing.T, header http.Header) {
				if header.Get("Authorization") != "Bearer "+testAPIKey || header.Get("Api-Key") != "" {
					t.Errorf("auth headers = %#v", header)
				}
			},
		},
		{
			name:      "Azure OpenAI",
			channelID: channel.AzureOpenAI,
			targetConfig: func(serverURL string) string {
				return `{"endpoint":"` + serverURL + `"}`
			},
			wantPath: "/openai/v1/decisions",
			wantAuth: func(t *testing.T, header http.Header) {
				if got := header.Values("Api-Key"); len(got) != 1 || got[0] != testAPIKey || header.Get("Authorization") != "" {
					t.Errorf("auth headers = %#v", header)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				if request.Method != http.MethodPost || request.URL.Path != test.wantPath ||
					request.URL.Query().Get("trace") != "kept" || request.URL.Query().Get("api_key") != "" {
					t.Errorf("upstream target = %s %s?%s", request.Method, request.URL.Path, request.URL.RawQuery)
				}
				test.wantAuth(t, request.Header)
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Errorf("read upstream body: %v", err)
					return
				}
				var object map[string]json.RawMessage
				if err := json.Unmarshal(body, &object); err != nil {
					t.Errorf("decode upstream body %s: %v", body, err)
					return
				}
				if string(object["model"]) != `"decision-upstream"` ||
					string(object["input"]) != `"The mug arrived cracked."` ||
					string(object["questions"]) != `[{"name":"is_damaged","type":"predicate","instructions":"Did the item arrive damaged?"}]` ||
					string(object["future"]) != "1.2300" {
					t.Errorf("upstream body = %s", body)
				}
				for _, field := range []string{"stream", "api_key", "fallbacks"} {
					if _, exists := object[field]; exists {
						t.Errorf("control field %s retained: %s", field, body)
					}
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("X-Request-Id", "openai-decision-req")
				_, _ = io.WriteString(writer, openAIDecisionsResponse)
			}))
			defer server.Close()

			runtime := newProtocolTestRuntime(t, testRuntimeOptions{allowPrivateNetwork: true})
			spec := openAIDecisionsSpec(
				test.channelID,
				test.targetConfig(server.URL),
				`{"model":"public","input":"The mug arrived cracked.","questions":[{"name":"is_damaged","type":"predicate","instructions":"Did the item arrive damaged?"}],"stream":false,"api_key":"injected","fallbacks":["other"],"future":1.2300}`,
			)
			result := runtime.Execute(t.Context(), spec)
			if err := result.Validate(); err != nil || result.Error != nil || result.StatusCode != http.StatusOK {
				t.Fatalf("result = %+v, error = %+v, validation = %v", result, result.Error, err)
			}
			if result.UpstreamProtocol != protocol.OpenAIDecisions || result.UpstreamRequestID != "openai-decision-req" {
				t.Fatalf("result protocol = %q requestID = %q", result.UpstreamProtocol, result.UpstreamRequestID)
			}
			for _, snippet := range []string{`"model":"public"`, `"is_damaged"`, `"future":1.2300`} {
				if !bytes.Contains(result.Body, []byte(snippet)) {
					t.Fatalf("response missing %s: %s", snippet, result.Body)
				}
			}
			assertUsage(t, result.Usage, usage.Tokens{UncachedInput: 100, Output: 5})
			if calls.Load() != 1 {
				t.Fatalf("upstream calls = %d", calls.Load())
			}
			assertNoPrivateLeak(t, result, testAPIKey)
		})
	}
}

func TestOpenAIDecisionsProbeUsesPredicateQuestion(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name         string
		channelID    channel.ID
		targetConfig func(serverURL string) string
		wantPath     string
		responseBody string
		valid        bool
	}{
		{
			name:         "OpenAI answered",
			channelID:    channel.OpenAI,
			targetConfig: func(serverURL string) string { return `{"base_url":"` + serverURL + `"}` },
			wantPath:     "/v1/decisions",
			responseBody: `{"answers":[{"name":"ready","type":"predicate","probability":0.99}],"usage":{"input_tokens":12,"output_tokens":0,"total_tokens":12}}`,
			valid:        true,
		},
		{
			name:         "OpenAI Compatible answered",
			channelID:    channel.OpenAICompatible,
			targetConfig: func(serverURL string) string { return `{"base_url":"` + serverURL + `/v1"}` },
			wantPath:     "/v1/decisions",
			responseBody: `{"answers":[{"name":"ready","type":"predicate","probability":0}],"usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11}}`,
			valid:        true,
		},
		{
			name:         "Azure answered",
			channelID:    channel.AzureOpenAI,
			targetConfig: func(serverURL string) string { return `{"endpoint":"` + serverURL + `"}` },
			wantPath:     "/openai/v1/decisions",
			responseBody: `{"answers":[{"name":"ready","type":"predicate","probability":1}],"usage":{"input_tokens":8,"output_tokens":0,"total_tokens":8}}`,
			valid:        true,
		},
		{
			name:         "Azure missing answer",
			channelID:    channel.AzureOpenAI,
			targetConfig: func(serverURL string) string { return `{"endpoint":"` + serverURL + `"}` },
			wantPath:     "/openai/v1/decisions",
			responseBody: `{"answers":[],"usage":{"input_tokens":8,"output_tokens":0,"total_tokens":8}}`,
			valid:        false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodPost || request.URL.Path != test.wantPath {
					t.Errorf("probe target = %s %s, want POST %s", request.Method, request.URL.Path, test.wantPath)
				}
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Errorf("read probe body: %v", err)
					return
				}
				var object map[string]json.RawMessage
				if err := json.Unmarshal(body, &object); err != nil {
					t.Errorf("decode probe body %s: %v", body, err)
					return
				}
				var questions []map[string]string
				if string(object["model"]) != `"decision-upstream"` || string(object["input"]) != `"ping"` ||
					json.Unmarshal(object["questions"], &questions) != nil || len(questions) != 1 ||
					questions[0]["name"] != "ready" || questions[0]["type"] != "predicate" || questions[0]["instructions"] == "" {
					t.Errorf("probe body = %s", body)
				}
				if _, exists := object["state"]; exists {
					t.Error("probe used the Jev state field")
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, test.responseBody)
			}))
			defer server.Close()

			spec := openAIDecisionsSpec(test.channelID, test.targetConfig(server.URL), "")
			spec.Operation = execution.OperationProbe
			spec.Method, spec.Path, spec.RawQuery = "", "", ""
			spec.Body = nil
			runtime := newProtocolTestRuntime(t, testRuntimeOptions{allowPrivateNetwork: true})
			result := runtime.Execute(t.Context(), freezeTestAttempt(spec))
			if err := result.Validate(); err != nil || (result.Error == nil) != test.valid {
				t.Fatalf("result = %+v error = %+v contract = %v", result, result.Error, err)
			}
		})
	}
}

func TestOpenAIDecisionsProbeRejectsInvalidAnswers(t *testing.T) {
	for _, body := range []string{
		``,
		`{"answers":[{"name":"other","type":"predicate","probability":0.8}]}`,
		`{"answers":[{"name":"ready","type":"refusal"}]}`,
		`{"answers":[{"name":"ready","type":"choice","probability":0.8}]}`,
		`{"answers":[{"name":"ready","type":"predicate"}]}`,
		`{"answers":[{"name":"ready","type":"predicate","probability":1.1}]}`,
		`{"answers":[{"name":"ready","type":"predicate","probability":true}]}`,
		`{"answers":{"ready":{"noul":0.9}}}`,
	} {
		spec := execution.AttemptSpec{ClientProtocol: protocol.OpenAIDecisions, Operation: execution.OperationProbe}
		result := execution.AttemptResult{StatusCode: http.StatusOK, ResponseStarted: true, Body: []byte(body)}
		normalizeDecisionsAttemptResult(spec, &result)
		if result.Error == nil {
			t.Errorf("accepted invalid probe response %q", body)
		}
	}
}

func TestOpenAIDecisionsRouteCapabilities(t *testing.T) {
	t.Parallel()

	manager, err := NewManagedRuntime(channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		provider channel.ProviderKind
		mode     execution.RouteMode
		op       execution.Operation
		wantOK   bool
	}{
		{channel.ProviderOpenAI, execution.RouteNative, execution.OperationDecisionsCreate, true},
		{channel.ProviderOpenAI, execution.RouteNative, execution.OperationProbe, true},
		{channel.ProviderOpenAICompatible, execution.RouteNative, execution.OperationDecisionsCreate, true},
		{channel.ProviderOpenAICompatible, execution.RouteNative, execution.OperationProbe, true},
		{channel.ProviderAzureOpenAI, execution.RouteConverted, execution.OperationDecisionsCreate, true},
		{channel.ProviderAzureOpenAI, execution.RouteConverted, execution.OperationProbe, true},
		{channel.ProviderAzureOpenAI, execution.RouteNative, execution.OperationDecisionsCreate, false},
		{channel.ProviderAzureOpenAI, execution.RouteConverted, execution.OperationListModels, false},
		{channel.ProviderAnthropic, execution.RouteConverted, execution.OperationProbe, false},
		{channel.ProviderAnthropic, execution.RouteNative, execution.OperationDecisionsCreate, false},
	} {
		err := manager.ValidateRouteCapability(tc.provider, channel.RouteDescriptor{
			ClientProtocol: protocol.OpenAIDecisions,
			Operation:      tc.op,
			RouteMode:      tc.mode,
		})
		if (err == nil) != tc.wantOK {
			t.Errorf("%s %s %s: err = %v, wantOK = %t", tc.provider, tc.mode, tc.op, err, tc.wantOK)
		}
	}
}

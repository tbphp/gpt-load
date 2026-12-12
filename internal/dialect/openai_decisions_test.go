package dialect

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
	"gpt-load/internal/usage"
)

func openAIDecisionsDialect(t *testing.T) Dialect {
	t.Helper()
	selected, request, err := standardRequest(protocol.OpenAIDecisions, "public")
	if err != nil {
		t.Fatalf("OpenAI Decisions standard request unavailable: %v", err)
	}
	if _, err := selected.InspectRequest(request); err != nil {
		t.Fatalf("OpenAI Decisions standard request rejected: %v", err)
	}
	return selected
}

func TestOpenAIDecisionsRequestContract(t *testing.T) {
	d := openAIDecisionsDialect(t)
	for _, test := range []struct {
		name, body string
		valid      bool
	}{
		{"predicate question", `{"model":"public","input":"The mug arrived cracked.","questions":[{"name":"is_damaged","type":"predicate","instructions":"Did the item arrive damaged?"}]}`, true},
		{"choice and extensions", `{"model":"public","input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}],"questions":[{"name":"tier","type":"choice","instructions":"Choose","choices":[{"value":"low"},{"value":"high"}]}],"future":1.2300}`, true},
		// 输入与题目由上游校验，网关只读取 model。
		{"questions left to upstream", `{"model":"public","input":"hello","questions":[]}`, true},
		{"missing model", `{"input":"hello","questions":[{"name":"q","type":"predicate","instructions":"Ready?"}]}`, false},
		{"stream", `{"model":"public","input":"hello","questions":[{"name":"q","type":"predicate","instructions":"Ready?"}],"stream":true}`, false},
		{"not an object", `[]`, false},
		{"trailing data", `{"model":"public"}{}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata, err := d.InspectRequest(&ParsedRequest{Method: http.MethodPost, Path: "/v1/decisions", Body: []byte(test.body)})
			if (err == nil) != test.valid {
				t.Fatalf("valid=%t, err=%v", test.valid, err)
			}
			if err == nil && (metadata.Model == nil || *metadata.Model != "public" ||
				metadata.Operation != execution.OperationDecisionsCreate || metadata.Stream || !metadata.ObserveUsage ||
				metadata.RouteRequirement != execution.RouteRequirementAny) {
				t.Fatalf("metadata = %#v", metadata)
			}
		})
	}
	for _, request := range []*ParsedRequest{
		nil,
		{Method: http.MethodGet, Path: "/v1/decisions", Body: []byte(`{"model":"public"}`)},
		{Method: http.MethodPost, Path: "/v1/systemone", Body: []byte(`{"model":"public"}`)},
		{Method: http.MethodPost, Path: "/v1beta/decisions", Body: []byte(`{"model":"public"}`)},
		{Method: http.MethodPost, Path: "/v1/decisions", Header: http.Header{"Content-Type": {"text/plain"}}, Body: []byte(`{"model":"public"}`)},
	} {
		if _, err := d.InspectRequest(request); err == nil {
			t.Fatalf("invalid request accepted: %#v", request)
		}
	}
}

func TestOpenAIDecisionsModelRewritePreservesNativePayload(t *testing.T) {
	d := openAIDecisionsDialect(t).(ModelRewriter)
	body := []byte(`{"model":"public","input":"hello","questions":[{"name":"q","type":"predicate","instructions":"Ready?"}],"stream":false,"api_key":"injected","fallbacks":["other"],"future":1.2300}`)
	got, err := d.RewriteRequestModel(&ParsedRequest{Method: http.MethodPost, Path: "/v1/decisions", Body: body}, "decision-deployment")
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(got.Body, &object); err != nil {
		t.Fatal(err)
	}
	if string(object["model"]) != `"decision-deployment"` || string(object["input"]) != `"hello"` ||
		string(object["questions"]) != `[{"name":"q","type":"predicate","instructions":"Ready?"}]` || string(object["future"]) != "1.2300" {
		t.Fatalf("body = %s", got.Body)
	}
	for _, field := range []string{"stream", "api_key", "fallbacks"} {
		if _, exists := object[field]; exists {
			t.Fatalf("control field %s retained: %s", field, got.Body)
		}
	}
	if got.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("Content-Type = %q", got.Header.Get("Content-Type"))
	}

	withModel := []byte(`{"id":"dec-1","model":"decision-deployment","answers":[{"name":"q","type":"predicate","probability":0.99}]}`)
	rewritten, err := d.RewriteResponseModel(withModel, "public")
	if err != nil || !bytes.Contains(rewritten, []byte(`"model":"public"`)) {
		t.Fatalf("response with model = %s, %v", rewritten, err)
	}

	withoutModel := []byte(`{"answers":[{"name":"q","type":"predicate","probability":0.99}]}`)
	unchanged, err := d.RewriteResponseModel(withoutModel, "public")
	if err != nil || !bytes.Equal(unchanged, withoutModel) {
		t.Fatalf("response without model = %s, %v; want unchanged", unchanged, err)
	}
}

func TestOpenAIDecisionsUsage(t *testing.T) {
	d := openAIDecisionsDialect(t).(UsageExtractor)
	for _, test := range []struct {
		name       string
		body       string
		want       usage.Tokens
		state      usage.State
		diagnostic usage.DiagnosticCode
	}{
		{
			name: "plain input",
			body: `{"usage":{"input_tokens":100,"output_tokens":5,"total_tokens":105}}`,
			want: usage.Tokens{UncachedInput: 100, Output: 5}, state: usage.StateComplete,
		},
		{
			name: "cache reads included in input",
			body: `{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":0},"output_tokens":0,"total_tokens":100}}`,
			want: usage.Tokens{UncachedInput: 70, CacheRead: 30}, state: usage.StateComplete,
		},
		{
			name:  "cache reads and writes included in input",
			body:  `{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":10},"output_tokens":5,"total_tokens":105}}`,
			want:  usage.Tokens{UncachedInput: 60, CacheRead: 30, CacheWriteUnknown: 10, Output: 5},
			state: usage.StateComplete, diagnostic: usage.DiagnosticUnsupportedBillableDetail,
		},
		{
			name:  "ignore chat usage",
			body:  `{"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`,
			state: usage.StateMissing, diagnostic: usage.DiagnosticMissingRequiredField,
		},
		{
			name: "partial",
			body: `{"usage":{"input_tokens":7}}`,
			want: usage.Tokens{UncachedInput: 7}, state: usage.StatePartial, diagnostic: usage.DiagnosticMissingRequiredField,
		},
		{
			name: "total with missing output",
			body: `{"usage":{"input_tokens":7,"total_tokens":8}}`,
			want: usage.Tokens{UncachedInput: 7}, state: usage.StatePartial, diagnostic: usage.DiagnosticMissingRequiredField,
		},
		{
			name: "total with missing input",
			body: `{"usage":{"output_tokens":1,"total_tokens":8}}`,
			want: usage.Tokens{Output: 1}, state: usage.StatePartial, diagnostic: usage.DiagnosticMissingRequiredField,
		},
		{name: "missing", body: `{"answers":[]}`, state: usage.StateMissing},
		{
			name:  "inconsistent total",
			body:  `{"usage":{"input_tokens":7,"output_tokens":1,"total_tokens":10}}`,
			state: usage.StateMissing, diagnostic: usage.DiagnosticInconsistentTotal,
		},
		{
			name:  "cache exceeds input",
			body:  `{"usage":{"input_tokens":7,"input_tokens_details":{"cached_tokens":6,"cache_write_tokens":2},"output_tokens":0}}`,
			state: usage.StateMissing, diagnostic: usage.DiagnosticNegativeValue,
		},
		{
			name:  "invalid cache count",
			body:  `{"usage":{"input_tokens":7,"input_tokens_details":{"cached_tokens":1.5},"output_tokens":0}}`,
			state: usage.StateMissing, diagnostic: usage.DiagnosticInvalidNumber,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := d.ExtractUsage([]byte(test.body))
			if err != nil || got.State != test.state || got.Tokens != test.want {
				t.Fatalf("usage = %#v, err = %v", got, err)
			}
			if test.diagnostic != "" && !got.Diagnostics.Has(test.diagnostic) {
				t.Fatalf("missing %s in %#v", test.diagnostic, got.Diagnostics)
			}
			if test.state == usage.StatePartial && got.Diagnostics.Has(usage.DiagnosticInconsistentTotal) {
				t.Fatalf("partial usage reported an inconsistent total: %#v", got.Diagnostics)
			}
		})
	}
}

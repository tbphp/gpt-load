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
		{"noul question", `{"model":"public","input":"The mug arrived cracked.","questions":{"is_damaged":{"type":"noul","instructions":"Did the item arrive damaged?"}}}`, true},
		{"choice and extensions", `{"model":"public","input":[{"type":"text","text":"hello"}],"questions":{"tier":{"type":"choice","instructions":"Choose","criteria":{"low":"Low","high":"High"}}},"future":1.2300}`, true},
		// 输入与题目由上游校验，网关只读取 model。
		{"questions left to upstream", `{"model":"public","input":"hello","questions":{}}`, true},
		{"missing model", `{"input":"hello","questions":{"q":{"type":"noul","instructions":"Ready?"}}}`, false},
		{"stream", `{"model":"public","input":"hello","questions":{"q":{"type":"noul","instructions":"Ready?"}},"stream":true}`, false},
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
	body := []byte(`{"model":"public","input":"hello","questions":{"q":{"type":"noul","instructions":"Ready?"}},"stream":false,"api_key":"injected","fallbacks":["other"],"future":1.2300}`)
	got, err := d.RewriteRequestModel(&ParsedRequest{Method: http.MethodPost, Path: "/v1/decisions", Body: body}, "decision-deployment")
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(got.Body, &object); err != nil {
		t.Fatal(err)
	}
	if string(object["model"]) != `"decision-deployment"` || string(object["input"]) != `"hello"` ||
		string(object["questions"]) != `{"q":{"type":"noul","instructions":"Ready?"}}` || string(object["future"]) != "1.2300" {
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

	withModel := []byte(`{"id":"dec-1","model":"decision-deployment","answers":{"q":{"type":"noul","noul":0.99}}}`)
	rewritten, err := d.RewriteResponseModel(withModel, "public")
	if err != nil || !bytes.Contains(rewritten, []byte(`"model":"public"`)) {
		t.Fatalf("response with model = %s, %v", rewritten, err)
	}

	withoutModel := []byte(`{"answers":{"q":{"type":"noul","noul":0.99}}}`)
	unchanged, err := d.RewriteResponseModel(withoutModel, "public")
	if err != nil || !bytes.Equal(unchanged, withoutModel) {
		t.Fatalf("response without model = %s, %v; want unchanged", unchanged, err)
	}
}

func TestOpenAIDecisionsUsage(t *testing.T) {
	d := openAIDecisionsDialect(t).(UsageExtractor)
	for _, test := range []struct {
		body  string
		want  usage.Tokens
		state usage.State
	}{
		{`{"answers":{},"usage":{"input_tokens":100,"output_tokens":5,"total_tokens":105}}`, usage.Tokens{UncachedInput: 100, Output: 5}, usage.StateComplete},
		{`{"answers":{},"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`, usage.Tokens{UncachedInput: 12, Output: 3}, usage.StateComplete},
		{`{"usage":{"input_tokens":7}}`, usage.Tokens{UncachedInput: 7}, usage.StatePartial},
		{`{"answers":{}}`, usage.Tokens{}, usage.StateMissing},
	} {
		got, err := d.ExtractUsage([]byte(test.body))
		if err != nil || got.State != test.state || got.Tokens != test.want {
			t.Fatalf("%s: %#v %v", test.body, got, err)
		}
	}
	inconsistent, err := d.ExtractUsage([]byte(`{"usage":{"input_tokens":7,"output_tokens":1,"total_tokens":10}}`))
	if err != nil || inconsistent.State == usage.StateComplete {
		t.Fatalf("inconsistent total accepted: %#v %v", inconsistent, err)
	}
}

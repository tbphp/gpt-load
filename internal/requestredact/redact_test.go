package requestredact

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRedactionPreservesOpaqueBlocksAndSignedText(t *testing.T) {
	c, _ := Compile([]Rule{{Pattern: "private", Replacement: "[VALUE]"}})
	image := []byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"private"}}]}]}`)
	got, err := c.Apply(image)
	if err != nil || !bytes.Equal(image, got) {
		t.Fatal("binary content changed")
	}
	// 带签名的思考由上游生成，没有还原记录时原样发回，避免签名失效。
	signed := []byte(`{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"private","signature":"signed"}]}]}`)
	if got, err := c.Apply(signed); err != nil || !bytes.Equal(got, signed) {
		t.Fatalf("signed text changed: %s / %v", got, err)
	}
}

func TestRedactionBodyLimitIsRequestScoped(t *testing.T) {
	rules, err := Compile([]Rule{{Pattern: "private", Replacement: "[masked]"}})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"input":"private"}`)
	want := `{"input":"[masked]"}`
	small := rules.WithBodyLimit(len(want) - 1)
	if _, err := small.Apply(body); !errors.Is(err, ErrContent) {
		t.Fatalf("oversized JSON after redaction: %v", err)
	}
	if _, err := rules.WithBodyLimit(7).Text("private"); !errors.Is(err, ErrContent) {
		t.Fatalf("oversized text after redaction: %v", err)
	}
	for _, c := range []*Compiled{rules, rules.WithBodyLimit(len(want))} {
		if got, err := c.Apply(body); err != nil || string(got) != want {
			t.Fatalf("redacted body = %q, err = %v", got, err)
		}
	}
	if _, err := small.Apply(body); !errors.Is(err, ErrContent) {
		t.Fatalf("another request changed the limit: %v", err)
	}
}

func TestRedactionValidationAndLiteralReplacement(t *testing.T) {
	if _, err := Compile([]Rule{{Pattern: "[", Replacement: ""}}); err == nil {
		t.Fatal("invalid regex accepted")
	}
	issues := Validate([]Rule{{Pattern: ".*", Replacement: ""}, {Pattern: "[0-9]+", Replacement: "[NUMBER]"}})
	if len(issues) != 1 || issues[0].Warning != "broad_pattern" || issues[0].Error != "" {
		t.Fatalf("issues = %+v", issues)
	}
	c, err := Compile([]Rule{{Pattern: "(private)", Replacement: "$1"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.Text("private"); err != nil || got != "$1" {
		t.Fatalf("replacement is not literal: %q / %v", got, err)
	}
	c, err = Compile([]Rule{{Pattern: "x?|private", Replacement: "[VALUE]"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Text(strings.Repeat("a", 65537) + "private"); !errors.Is(err, ErrContent) {
		t.Fatal("match limit silently skipped the remaining text")
	}
}

func TestRedactionRuleModeContract(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
	}{
		{"legacy", `[{"pattern":"private","replacement":"[VALUE]"}]`},
		{"explicit replace", `[{"pattern":"private","replacement":"[VALUE]","mode":"replace"}]`},
		{"encrypt retains replacement", `[{"pattern":"private","replacement":"[VALUE]","mode":"encrypt"}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			rules, err := Decode([]byte(test.raw))
			if err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
			if issues := Validate(rules); len(issues) != 0 {
				t.Fatalf("Validate() issues = %+v", issues)
			}
			compiled, err := Compile(rules)
			if err != nil {
				t.Fatalf("Compile() error = %v", err)
			}
			got, err := json.Marshal(compiled.Rules())
			if err != nil || string(got) != test.raw {
				t.Fatalf("Rules() = %s, error = %v, want %s", got, err, test.raw)
			}
			if test.name != "encrypt retains replacement" {
				if got, err := compiled.Text("private"); err != nil || got != "[VALUE]" {
					t.Fatalf("legacy replacement = %q, error = %v", got, err)
				}
			}
		})
	}

	rules, err := Decode([]byte(`[{"pattern":"private","replacement":"[VALUE]","mode":"unknown"}]`))
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if issues := Validate(rules); len(issues) != 1 || issues[0].Error != "invalid_mode" {
		t.Fatalf("invalid mode issues = %+v", issues)
	}
	if _, err := Compile(rules); err == nil {
		t.Fatal("Compile() accepted invalid mode")
	}
}

func TestEncryptRuleCannotUseLegacyReplacementPath(t *testing.T) {
	for _, rules := range [][]Rule{
		{{Pattern: "private", Replacement: "temporary", Mode: ModeEncrypt}},
		{{Pattern: "private", Replacement: "[VALUE]"}, {Pattern: "private", Replacement: "temporary", Mode: ModeEncrypt}},
	} {
		compiled, err := Compile(rules)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := compiled.Text("public"); err != nil || got != "public" {
			t.Fatalf("unmatched text = %q, error = %v", got, err)
		}
		if _, err := compiled.Text("private"); !errors.Is(err, ErrContent) {
			t.Fatalf("Text() error = %v, want ErrContent", err)
		}
		if _, err := compiled.Apply([]byte(`{"input":"private"}`)); !errors.Is(err, ErrContent) {
			t.Fatalf("Apply() error = %v, want ErrContent", err)
		}
	}

	replace, err := Compile([]Rule{{Pattern: "private", Replacement: "[VALUE]", Mode: ModeReplace}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := replace.Text("private"); err != nil || got != "[VALUE]" {
		t.Fatalf("replace text = %q, error = %v", got, err)
	}
}

func TestRedactionPreservesMessagesAndUnmatchedWireBytes(t *testing.T) {
	c, err := Compile([]Rule{{Pattern: `secret-\d+`, Replacement: "[SECRET]"}, {Pattern: "SECRET", Replacement: "other"}})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{ "model":"secret-1", "messages":[{"role":"system","content":"secret-1"},{"role":"user","content":[{"type":"text","text":"secret-2"}]},{"role":"assistant","tool_calls":[{"id":"secret-3","type":"function","function":{"name":"secret-4","arguments":"{\"value\":\"secret-5\"}"}}]},{"role":"tool","tool_call_id":"secret-3","content":"secret-6"}], "temperature":1.00, "prompt_cache_key":"secret-7" }`)
	want := []byte(`{ "model":"secret-1", "messages":[{"role":"system","content":"[SECRET]"},{"role":"user","content":[{"type":"text","text":"[SECRET]"}]},{"role":"assistant","tool_calls":[{"id":"secret-3","type":"function","function":{"name":"secret-4","arguments":"{\"value\":\"[SECRET]\"}"}}]},{"role":"tool","tool_call_id":"secret-3","content":"[SECRET]"}], "temperature":1.00, "prompt_cache_key":"secret-7" }`)
	got, err := c.Apply(body)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("got %s, err %v", got, err)
	}
	if !bytes.Contains(body, []byte("secret-6")) {
		t.Fatal("original request mutated")
	}
}

func TestRedactionCoversNativeContentAndKeepsHistoryStable(t *testing.T) {
	c, _ := Compile([]Rule{{Pattern: "private", Replacement: "[VALUE]"}})
	for _, body := range []string{
		`{"instructions":"private","input":[{"role":"user","content":[{"type":"input_text","text":"private"}]},{"type":"function_call_output","call_id":"keep","output":"private"}]}`,
		`{"system":[{"type":"text","text":"private","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"keep","name":"keep","input":{"value":"private"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"keep","content":"private"}]}]}`,
		`{"systemInstruction":{"parts":[{"text":"private"}]},"contents":[{"role":"model","parts":[{"functionCall":{"name":"keep","args":{"value":"private"}}}]},{"role":"user","parts":[{"functionResponse":{"name":"keep","response":{"value":"private"}}}]}]}`,
		`{"messages":[{"role":"assistant","content":[{"type":"server_tool_use","id":"keep","name":"bash","input":{"command":"private"}}]}]}`,
		`{"contents":[{"role":"model","parts":[{"executableCode":{"language":"PYTHON","code":"private"}}]}]}`,
	} {
		got, err := c.Apply([]byte(body))
		if err != nil || bytes.Contains(got, []byte("private")) || !json.Valid(got) {
			t.Fatalf("got %s / %v", got, err)
		}
	}
	first := `{"messages":[{"role":"user","content":"private"}]}`
	next := `{"messages":[{"role":"user","content":"private"},{"role":"user","content":"next private"}]}`
	a, _ := c.Apply([]byte(first))
	b, _ := c.Apply([]byte(next))
	if !bytes.HasPrefix(b, a[:len(a)-2]) {
		t.Fatal("appending a message changed history")
	}
}

func TestRedactionCoversDecisionsStateWithoutChangingQuestionIdentifiers(t *testing.T) {
	c, _ := Compile([]Rule{{Pattern: "private-value", Replacement: "[VALUE]"}})
	for _, state := range []string{
		`"private-value"`,
		`{"customer":"private-value","nested":[{"note":"private-value"}]}`,
		`["private-value",{"note":"private-value"}]`,
	} {
		body := []byte(`{"model":"public","state":` + state + `,"questions":{"private-value":{"type":"choice","instructions":{"note":"private-value"},"criteria":{"private-value":"private-value"}}}}`)
		got, err := c.ApplyDecisions(body)
		if err != nil || bytes.Contains(got, []byte(`"state":`+state)) || !bytes.Contains(got, []byte(`"questions":{"private-value"`)) || !bytes.Contains(got, []byte(`"note":"[VALUE]"`)) || !bytes.Contains(got, []byte(`"private-value":"[VALUE]"`)) {
			t.Fatalf("state=%s, got=%s / %v", state, got, err)
		}
	}
}

// Google 允许题名为任意 [A-Za-z0-9_-]+，与字段名同名的题目也要按题目脱敏。
func TestRedactionCoversDecisionsQuestionsNamedLikeFields(t *testing.T) {
	cipher := syntheticRedactionCipher(t)
	replace, err := Compile([]Rule{{Pattern: "private-value", Replacement: "[VALUE]"}})
	if err != nil {
		t.Fatal(err)
	}
	encrypt, err := Compile([]Rule{{Pattern: "private-value", Mode: ModeEncrypt}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"signature", "source", "prompt", "metadata", "state", "questions"} {
		body := []byte(`{"model":"public","input":"public","questions":{"` + name + `":{"type":"choice","instructions":"private-value","criteria":{"a":"private-value","b":"public"}}}}`)
		replaced, err := replace.ApplyDecisions(body)
		if err != nil || bytes.Contains(replaced, []byte("private-value")) || !bytes.Contains(replaced, []byte(`"questions":{"`+name+`":{"type":"choice"`)) {
			t.Fatalf("replace %s: got=%s / %v", name, replaced, err)
		}
		encrypted, err := encrypt.ApplyDecisionsWithCipher(body, cipher)
		if err != nil || bytes.Contains(encrypted, []byte("private-value")) {
			t.Fatalf("encrypt %s: got=%s / %v", name, encrypted, err)
		}
	}
}

func TestOpenAIDecisionsRedactsJSONAndPreservesMedia(t *testing.T) {
	// 把正文替换成期望值，题名、选项值、JSON 键和图片地址均应保持原样。
	payload := func(text string) []byte {
		return []byte(strings.ReplaceAll(`{
			"model":"public",
			"input":[
				{"role":"user","content":[
					{"type":"input_json","data":{"private-value":"TEXT","body":["TEXT",{"type":"input_image","image_url":"TEXT","signature":"TEXT"}],"n":1.2300}},
					{"type":"input_image","image_url":"https://cdn.example.com/private-value.jpg"}
				]},
				{"type":"custom_tool_call","call_id":"call-1","name":"lookup","input":"TEXT"},
				{"type":"custom_tool_call_output","call_id":"call-1","output":[
					{"type":"input_text","text":"TEXT"},
					{"type":"input_image","image_url":"https://cdn.example.com/private-value.jpg"}
				]}
			],
			"questions":[{"type":"choice","name":"private-value","instructions":[
				{"type":"input_text","text":"TEXT"},
				{"type":"input_json","data":[{"metadata":{"role":"TEXT","id":"TEXT"}}]},
				{"type":"input_image","image_url":"https://cdn.example.com/private-value.jpg"}
			],"choices":[{"value":"private-value","description":"TEXT"},{"value":"other"}]}]
		}`, "TEXT", text))
	}
	body := payload("private-value")
	replace, err := Compile([]Rule{{Pattern: "private-value", Replacement: "[VALUE]"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := replace.ApplyDecisions(body); err != nil || !bytes.Equal(got, payload("[VALUE]")) {
		t.Errorf("replacement = %s, err = %v", got, err)
	}
	cipher := syntheticRedactionCipher(t)
	encrypt, err := Compile([]Rule{{Pattern: "private-value", Mode: ModeEncrypt}})
	if err != nil {
		t.Fatal(err)
	}
	token, err := cipher.EncryptToken("private-value")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := encrypt.ApplyDecisionsWithCipher(body, cipher); err != nil || !bytes.Equal(got, payload(token)) {
		t.Errorf("encryption = %s, err = %v", got, err)
	}
}

func TestRedactionPreservesResponsesToolOutputContentBlockMetadata(t *testing.T) {
	c, _ := Compile([]Rule{{Pattern: `private|[0-9]+|input_image|input_file`, Replacement: "[VALUE]"}})
	body := []byte(`{"input":[{"type":"function_call_output","call_id":"call-123","output":[{"type":"input_text","text":"private 123"},{"type":"input_image","file_id":"file-123","image_url":"https://example.com/private/123"},{"type":"input_file","file_id":"file-456","file_data":"private123","filename":"private123.txt"}]}]}`)
	want := []byte(`{"input":[{"type":"function_call_output","call_id":"call-123","output":[{"type":"input_text","text":"[VALUE] [VALUE]"},{"type":"input_image","file_id":"file-123","image_url":"https://example.com/private/123"},{"type":"input_file","file_id":"file-456","file_data":"private123","filename":"private123.txt"}]}]}`)
	got, err := c.Apply(body)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("got %s / %v", got, err)
	}
}

func TestRedactionLimitsTotalPatchesIncludingNestedArguments(t *testing.T) {
	c, _ := Compile([]Rule{{Pattern: "x", Replacement: "y"}})
	values := strings.Repeat(`"x",`, 65536)
	inner := `{"values":[` + values[:len(values)-1] + `]}`
	arguments, err := json.Marshal(inner)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"input":"x","arguments":` + string(arguments) + `}`)
	if _, err := c.Apply(body); !errors.Is(err, ErrContent) {
		t.Fatalf("patch budget not enforced: %v", err)
	}
}

func TestRedactionMergesOverlapsAndDoesNotRewriteReplacements(t *testing.T) {
	c, _ := Compile([]Rule{{Pattern: "abc", Replacement: "[ONE]"}, {Pattern: "bcde", Replacement: "[TWO]"}, {Pattern: "ONE", Replacement: "changed"}})
	got, err := c.Apply([]byte(`{"input":"abcde abc"}`))
	if err != nil || string(got) != `{"input":"[ONE] [ONE]"}` {
		t.Fatalf("got %s / %v", got, err)
	}
}

func TestRedactionEmptyRulesAndUnmatchedContentAreByteIdentical(t *testing.T) {
	for _, rules := range [][]Rule{nil, {{Pattern: "missing", Replacement: "x"}}} {
		c, _ := Compile(rules)
		body := []byte("{ \"messages\": [], \"unknown\":1.00 }\n")
		got, err := c.Apply(body)
		if err != nil || !bytes.Equal(got, body) {
			t.Fatal("untouched body changed")
		}
	}
}

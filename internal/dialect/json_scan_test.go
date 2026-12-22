package dialect

import (
	"bytes"
	"strings"
	"testing"
)

func TestExtractTopLevelJSONString(t *testing.T) {
	t.Parallel()

	imageData := strings.Repeat("A", 1<<20)
	payload := []byte(`{"created":1,"data":[{"b64_json":"` + imageData + `"}],"model":"gpt-\u0069mage-1"}`)

	got, present, err := ExtractTopLevelJSONString(payload, "model")
	if err != nil || !present || got != "gpt-image-1" {
		t.Fatalf("ExtractTopLevelJSONString() = (%q, %t, %v), want (gpt-image-1, true, nil)", got, present, err)
	}

	got, present, err = ExtractTopLevelJSONString([]byte(`{"model":null,"data":[]}`), "model")
	if err != nil || present || got != "" {
		t.Fatalf("ExtractTopLevelJSONString(null) = (%q, %t, %v), want ('', false, nil)", got, present, err)
	}

	if _, _, err := ExtractTopLevelJSONString([]byte(`{"model":123}`), "model"); err == nil {
		t.Fatal("ExtractTopLevelJSONString(number) error = nil, want non-string error")
	}
	if _, _, err := ExtractTopLevelJSONString([]byte(`{"model":"a"} trailing`), "model"); err == nil {
		t.Fatal("ExtractTopLevelJSONString(trailing) error = nil, want trailing error")
	}
}

func TestScanImagesJSONStrings(t *testing.T) {
	t.Parallel()

	body := []byte(`{"created":1,"model":"provider","data":[{"b64_json":"SECRET","url":"https://cdn.example/img"}]}`)
	var seen []string
	matched, valid := ScanImagesJSONStrings(body, func(v string) bool {
		seen = append(seen, v)
		return strings.Contains(v, "SECRET")
	})
	if !valid || matched {
		t.Fatalf("ScanImagesJSONStrings() = (matched=%t, valid=%t), want (false, true); seen=%v", matched, valid, seen)
	}
	if len(seen) != 2 || seen[0] != "provider" || seen[1] != "https://cdn.example/img" {
		t.Fatalf("seen strings = %v, want [provider https://cdn.example/img]", seen)
	}

	// Non-string b64_json value must still be inspected.
	nested := []byte(`{"data":[{"b64_json":{"nested":"SECRET"}}]}`)
	matched, valid = ScanImagesJSONStrings(nested, func(v string) bool {
		return strings.Contains(v, "SECRET")
	})
	if !valid || !matched {
		t.Fatalf("ScanImagesJSONStrings(nested) = (matched=%t, valid=%t), want (true, true)", matched, valid)
	}

	// Invalid JSON fails validation.
	for _, bad := range [][]byte{
		[]byte(`{"data":[{"b64_json":"bad\xescape"}]}`),
		[]byte("{\"data\":[{\"b64_json\":\"bad\nnewline\"}]}"),
		[]byte(`{"model":"ok"} extra`),
	} {
		if _, valid := ScanImagesJSONStrings(bad, nil); valid {
			t.Fatalf("ScanImagesJSONStrings(%q) valid = true, want false", bad)
		}
	}
}

func TestOpenAIImagesRewriteResponseModelLargePayload(t *testing.T) {
	t.Parallel()

	imageData := strings.Repeat("B", 1<<20)
	body := []byte(`{"created":1,"model":"upstream-img","data":[{"b64_json":"` + imageData + `"}]}`)
	rewritten, err := NewOpenAIImages().RewriteResponseModel(body, "client-img")
	if err != nil {
		t.Fatalf("RewriteResponseModel() error = %v", err)
	}
	want := []byte(`{"created":1,"model":"client-img","data":[{"b64_json":"` + imageData + `"}]}`)
	if !bytes.Equal(rewritten, want) {
		t.Fatalf("RewriteResponseModel() mismatch (len=%d, want=%d)", len(rewritten), len(want))
	}

	noModel := []byte(`{"created":1,"data":[{"b64_json":"` + imageData + `"}]}`)
	unchanged, err := NewOpenAIImages().RewriteResponseModel(noModel, "client-img")
	if err != nil {
		t.Fatalf("RewriteResponseModel(noModel) error = %v", err)
	}
	if !bytes.Equal(unchanged, noModel) {
		t.Fatalf("RewriteResponseModel(noModel) changed payload")
	}
}

func BenchmarkExtractTopLevelJSONStringLargeB64JSON(b *testing.B) {
	imageData := strings.Repeat("A", 16<<20)
	payload := []byte(`{"created":1,"data":[{"b64_json":"` + imageData + `"}],"model":"gpt-image-1"}`)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		model, ok, err := ExtractTopLevelJSONString(payload, "model")
		if err != nil || !ok || model != "gpt-image-1" {
			b.Fatalf("unexpected result: (%q, %t, %v)", model, ok, err)
		}
	}
}

func TestJSONScannerMaxNestingDepth(t *testing.T) {
	t.Parallel()

	// Exactly maxJSONNestingDepth total array containers succeeds.
	atLimitArray := []byte(strings.Repeat("[", maxJSONNestingDepth) + `"ok"` + strings.Repeat("]", maxJSONNestingDepth))
	var seen string
	matched, valid := ScanImagesJSONStrings(atLimitArray, func(s string) bool {
		seen = s
		return s == "ok"
	})
	if !valid || !matched || seen != "ok" {
		t.Fatalf("ScanImagesJSONStrings(depth=%d) = (matched=%t, valid=%t, seen=%q), want (true, true, ok)", maxJSONNestingDepth, matched, valid, seen)
	}

	// One level deeper than maxJSONNestingDepth is rejected.
	overLimitArray := []byte(strings.Repeat("[", maxJSONNestingDepth+1) + `"ok"` + strings.Repeat("]", maxJSONNestingDepth+1))
	if matched, valid := ScanImagesJSONStrings(overLimitArray, nil); valid || matched {
		t.Fatalf("ScanImagesJSONStrings(depth=%d) = (matched=%t, valid=%t), want (false, false)", maxJSONNestingDepth+1, matched, valid)
	}

	// Top-level object counts as depth 1, so maxJSONNestingDepth-1 nested arrays succeeds and maxJSONNestingDepth nested arrays fails.
	okNested := []byte(`{"a":` + strings.Repeat("[", maxJSONNestingDepth-1) + `1` + strings.Repeat("]", maxJSONNestingDepth-1) + `,"model":"gpt-image-1"}`)
	model, present, err := ExtractTopLevelJSONString(okNested, "model")
	if err != nil || !present || model != "gpt-image-1" {
		t.Fatalf("ExtractTopLevelJSONString(at limit) = (%q, %t, %v), want (gpt-image-1, true, nil)", model, present, err)
	}

	tooDeepNested := []byte(`{"a":` + strings.Repeat("[", maxJSONNestingDepth) + `1` + strings.Repeat("]", maxJSONNestingDepth) + `,"model":"gpt-image-1"}`)
	if _, _, err := ExtractTopLevelJSONString(tooDeepNested, "model"); err == nil {
		t.Fatal("ExtractTopLevelJSONString(over limit) error = nil, want error")
	}
}

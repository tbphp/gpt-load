package dialect

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"testing"
)

func TestAudioTranscriptionRequestFields(t *testing.T) {
	d := NewAudioTranscription()
	for _, tt := range []struct {
		fields [][2]string
		valid  bool
	}{
		{[][2]string{{"language", "zh"}}, false},
		{[][2]string{{"model", "asr"}, {"model", "other"}}, false},
		{[][2]string{{"model", "asr"}, {"stream", "True"}}, false},
		{[][2]string{{"model", "asr"}, {"stream", "falseX"}}, false},
		{[][2]string{{"model", "asr"}, {"stream", "False"}}, true},
		{[][2]string{{"model", "asr"}, {"stream", "false"}}, true},
		{[][2]string{{"model", "asr"}, {"stream", "0"}}, true},
	} {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		for _, f := range tt.fields {
			if err := w.WriteField(f[0], f[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		req := &ParsedRequest{Method: http.MethodPost, Path: audioTranscriptionPath, Header: http.Header{"Content-Type": {w.FormDataContentType()}}, Body: b.Bytes()}
		if _, err := d.InspectRequest(req); (err == nil) != tt.valid {
			t.Errorf("fields %v: valid=%t, err=%v", tt.fields, tt.valid, err)
		}
	}
	for _, path := range []string{"/v1/ocr", "/v1/audio/transcriptions/realtime"} {
		if _, err := d.InspectRequest(&ParsedRequest{Method: http.MethodPost, Path: path, Body: []byte("{\"model\":\"asr\"}")}); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
}

func TestAudioTranscriptionKeepsJSONAndSubtitleFormats(t *testing.T) {
	d := NewAudioTranscription()
	body := []byte("{\"model\":\"public\",\"file_id\":\"recording\"}")
	req := &ParsedRequest{Method: http.MethodPost, Path: audioTranscriptionPath, Body: body}
	rewritten, err := d.RewriteRequestModel(req, "voxtral")
	if err != nil {
		t.Fatal(err)
	}
	check := func(data []byte, model string) {
		t.Helper()
		var obj map[string]string
		if err := json.Unmarshal(data, &obj); err != nil || obj["model"] != model || obj["file_id"] != "recording" {
			t.Fatalf("model=%s data=%s error=%v", model, data, err)
		}
	}
	check(rewritten.Body, "voxtral")
	result, err := d.RewriteResponseModel(rewritten.Body, "public")
	if err != nil {
		t.Fatal(err)
	}
	check(result, "public")
	srt := []byte("1\n00:00:00,000 --> 00:00:01,000\nhello\n")
	if result, err := d.RewriteResponseModel(srt, "public"); err != nil || !bytes.Equal(result, srt) {
		t.Fatalf("subtitle response=%s error=%v", result, err)
	}
}

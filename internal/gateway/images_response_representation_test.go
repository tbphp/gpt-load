package gateway

import (
	"bytes"
	"net/http"
	"strconv"
	"testing"

	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	"gpt-load/internal/platform/redact"
	"gpt-load/internal/protocol"
)

func TestImagesSuccessRepresentationPreservesSignedURL(t *testing.T) {
	t.Parallel()

	body := []byte(`{"created":1,"data":[{"url":"https://cdn.example/image.png?signature=abc123&expires=999"}]}`)
	headers := http.Header{
		"Content-Type":   {"application/json"},
		"Content-Length": {strconv.Itoa(len(body))},
	}
	prepared, err := (&responseProcessor{redactor: redact.New()}).prepareSuccessRepresentation(
		ForwardInput{
			Dialect:         dialect.NewOpenAIResponses(),
			ClientProtocol:  protocol.Protocol("openai-images"),
			Operation:       execution.Operation("images_generate"),
			ExternalModel:   "gpt-image-2",
			UpstreamModelID: "gpt-image-2",
		},
		http.StatusOK,
		headers,
		body,
		nil,
	)
	if err != nil {
		t.Fatalf("prepareSuccessRepresentation() error = %v", err)
	}
	if !bytes.Equal(prepared.downstream, body) {
		t.Fatalf("downstream body = %s, want exact %s", prepared.downstream, body)
	}
}

func TestImagesSuccessRepresentationFailsClosedOnKnownCredential(t *testing.T) {
	t.Parallel()

	const secret = "A"
	body := []byte(`{"created":1,"data":[{"revised_prompt":"` + secret + `"}]}`)
	_, err := (&responseProcessor{redactor: redact.New()}).prepareSuccessRepresentation(
		ForwardInput{
			Dialect:         dialect.NewOpenAIResponses(),
			ClientProtocol:  protocol.Protocol("openai-images"),
			Operation:       execution.Operation("images_generate"),
			ExternalModel:   "gpt-image-2",
			UpstreamModelID: "gpt-image-2",
		},
		http.StatusOK,
		http.Header{"Content-Type": {"application/json"}},
		body,
		[]string{secret},
	)
	if err == nil {
		t.Fatal("prepareSuccessRepresentation() error = nil, want fail closed")
	}
}

func TestImagesSuccessRepresentationIgnoresCredentialCollisionInMediaAndStructure(t *testing.T) {
	t.Parallel()

	secrets := []string{"A", "data", "1"}
	body := []byte(`{"created":1,"model":"provider","data":[{"b64_json":"AAAA","url":"https://cdn.example/image"}]}`)
	prepared, err := (&responseProcessor{redactor: redact.New()}).prepareSuccessRepresentation(
		ForwardInput{
			Dialect:         dialect.NewOpenAIImages(),
			ClientProtocol:  protocol.OpenAIImages,
			Operation:       execution.OperationImagesGenerate,
			ExternalModel:   "public",
			UpstreamModelID: "provider",
		},
		http.StatusOK,
		http.Header{"Content-Type": {"application/json"}},
		body,
		secrets,
	)
	if err != nil {
		t.Fatalf("prepareSuccessRepresentation() error = %v", err)
	}
	for _, value := range [][]byte{
		[]byte(`"model":"public"`),
		[]byte(`"b64_json":"AAAA"`),
		[]byte(`"url":"https://cdn.example/image"`),
	} {
		if !bytes.Contains(prepared.downstream, value) {
			t.Fatalf("downstream body = %s, want %s", prepared.downstream, value)
		}
	}
}

func TestImagesSuccessRepresentationAllowsBodyAboveDefaultLimit(t *testing.T) {
	prefix := []byte(`{"created":1,"data":[{"b64_json":"`)
	suffix := []byte(`"}]}`)
	payloadBytes := int(execution.OpenAIImagesUnaryResponseBodyLimitBytes) - len(prefix) - len(suffix) - 1
	body := make([]byte, 0, payloadBytes+len(prefix)+len(suffix))
	body = append(body, prefix...)
	body = append(body, bytes.Repeat([]byte{'A'}, payloadBytes)...)
	body = append(body, suffix...)
	if got, want := len(body), int(execution.OpenAIImagesUnaryResponseBodyLimitBytes)-1; got != want {
		t.Fatalf("capacity fixture length = %d, want %d", got, want)
	}

	prepared, err := (&responseProcessor{redactor: redact.New()}).prepareSuccessRepresentation(
		ForwardInput{
			Dialect:         dialect.NewOpenAIImages(),
			ClientProtocol:  protocol.OpenAIImages,
			Operation:       execution.OperationImagesGenerate,
			ExternalModel:   "gpt-image-2",
			UpstreamModelID: "gpt-image-2",
		},
		http.StatusOK,
		http.Header{"Content-Type": {"application/json"}},
		body,
		[]string{"sk-capacity-secret"},
	)
	if err != nil {
		t.Fatalf("prepareSuccessRepresentation() error = %v", err)
	}
	if !bytes.Equal(prepared.downstream, body) {
		t.Fatalf("downstream body length = %d, want %d", len(prepared.downstream), len(body))
	}
}

func TestImagesSuccessRepresentationRejectsBodyAboveImagesLimit(t *testing.T) {
	body := bytes.Repeat(
		[]byte{'A'},
		int(execution.OpenAIImagesUnaryResponseBodyLimitBytes)+1,
	)
	_, err := (&responseProcessor{redactor: redact.New()}).prepareSuccessRepresentation(
		ForwardInput{
			Dialect:         dialect.NewOpenAIImages(),
			ClientProtocol:  protocol.OpenAIImages,
			Operation:       execution.OperationImagesGenerate,
			ExternalModel:   "gpt-image-2",
			UpstreamModelID: "gpt-image-2",
		},
		http.StatusOK,
		http.Header{"Content-Type": {"application/json"}},
		body,
		nil,
	)
	if err == nil {
		t.Fatal("prepareSuccessRepresentation() error = nil, want Images size rejection")
	}
}

func TestImagesSuccessRepresentationSkipsRewriteWhenModelAbsentOrMatched(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		body        []byte
		wantChanged bool
	}{
		{
			name:        "model field absent",
			body:        []byte(`{"created":1,"data":[{"b64_json":"AAAA"}]}`),
			wantChanged: true,
		},
		{
			name:        "model already matches client alias",
			body:        []byte(`{"created":1,"model":"public-img","data":[{"b64_json":"AAAA"}]}`),
			wantChanged: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prepared, err := (&responseProcessor{redactor: redact.New()}).prepareSuccessRepresentation(
				ForwardInput{
					Dialect:         dialect.NewOpenAIImages(),
					ClientProtocol:  protocol.OpenAIImages,
					Operation:       execution.OperationImagesGenerate,
					ExternalModel:   "public-img",
					UpstreamModelID: "upstream-img",
				},
				http.StatusOK,
				http.Header{"Content-Type": {"application/json"}},
				tc.body,
				[]string{"sk-secret-value"},
			)
			if err != nil {
				t.Fatalf("prepareSuccessRepresentation() error = %v", err)
			}
			if prepared.changed != tc.wantChanged {
				t.Fatalf("changed = %t, want %t", prepared.changed, tc.wantChanged)
			}
			if !bytes.Equal(prepared.downstream, tc.body) {
				t.Fatalf("downstream = %s, want %s", prepared.downstream, tc.body)
			}
		})
	}
}

func BenchmarkImagesResponseRepresentationLargeB64JSON(b *testing.B) {
	imageData := bytes.Repeat([]byte{'A'}, 16<<20)
	body := make([]byte, 0, len(imageData)+128)
	body = append(body, `{"created":1,"model":"gpt-image-2","data":[{"b64_json":"`...)
	body = append(body, imageData...)
	body = append(body, `"}]}`...)

	processor := &responseProcessor{redactor: redact.New()}
	input := ForwardInput{
		Dialect:         dialect.NewOpenAIImages(),
		ClientProtocol:  protocol.OpenAIImages,
		Operation:       execution.OperationImagesGenerate,
		ExternalModel:   "gpt-image-2",
		UpstreamModelID: "gpt-image-2",
	}
	headers := http.Header{"Content-Type": {"application/json"}}
	secrets := []string{"sk-capacity-secret", "another-upstream-secret"}

	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		prepared, err := processor.prepareSuccessRepresentation(input, http.StatusOK, headers, body, secrets)
		if err != nil {
			b.Fatalf("prepareSuccessRepresentation() error = %v", err)
		}
		if len(prepared.downstream) != len(body) {
			b.Fatalf("downstream length = %d, want %d", len(prepared.downstream), len(body))
		}
	}
}

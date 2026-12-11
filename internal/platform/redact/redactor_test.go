package redact

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactorStringCoversCredentialShapes(t *testing.T) {
	redactor := New()
	tests := []struct {
		name  string
		input string
	}{
		{name: "OpenAI key", input: `error for sk-proj-abcdefghijklmnopqrstuvwxyz`},
		{name: "AccessKey", input: `token=gl-0123456789abcdef0123456789abcdef`},
		{name: "JSON field", input: `{"api_key":"custom-secret-value"}`},
		{name: "query field", input: `url?key=custom-secret-value&model=gpt-4o`},
		{name: "full URL query", input: `request failed at https://upstream.example/v1/responses?access_token=custom-secret-value&model=gpt-4o`},
		{name: "authorization", input: `Authorization: Bearer custom-secret-value`},
		{name: "cookie", input: `Cookie: session=custom-secret-value`},
		{name: "bare bearer", input: `provider returned Bearer custom-secret-value`},
		{name: "client secret", input: `client_secret=custom-secret-value`},
		{name: "reversible redaction token", input: `upstream echoed gld1_50_Td2RZbM74JpizRwe4m_ji9Fsg5B9vD97EUK_HoAC0ce7JdwNiA`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := redactor.String(tt.input)
			if got == tt.input || !strings.Contains(got, Placeholder) ||
				strings.Contains(got, "custom-secret-value") {
				t.Fatalf("String() = %q, want redacted placeholder", got)
			}
		})
	}
}

func TestExtractErrorMessageUsesOnlySafeMessageShapes(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		want string
	}{
		{
			name: "nested JSON message",
			body: []byte(`{"error":{"message":"invalid credentials"}}`),
			want: "invalid credentials",
		},
		{
			name: "plain text message",
			body: []byte(`auth_unavailable: no auth available`),
			want: "auth_unavailable: no auth available",
		},
		{
			name: "failed response message",
			body: []byte(`{"type":"response.failed","response":{"error":{"message":"Selected model is at capacity."}}}`),
			want: "Selected model is at capacity.",
		},
		{name: "response content is not an error", body: []byte(`{"response":{"message":"do not retain"}}`)},
		{name: "unknown JSON", body: []byte(`{"debug":{"message":"do not retain"}}`)},
		{name: "HTML", body: []byte(`<html><body>do not retain</body></html>`)},
		{name: "binary", body: []byte("do not\x00retain")},
		{name: "JSON escaped control", body: []byte(`{"message":"do not\u0000retain"}`)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ExtractErrorMessage(test.body); got != test.want {
				t.Fatalf("ExtractErrorMessage() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRedactorDoesNotTreatAuthenticationTextAsCredentials(t *testing.T) {
	input := "Basic authentication failed"
	if got := New().String(input); got != input {
		t.Fatalf("String() = %q, want %q", got, input)
	}
}

func TestSanitizeErrorMessageTextPreservesDiagnosticPrefixes(t *testing.T) {
	for _, test := range []struct {
		name  string
		value string
		want  string
	}{
		{name: "redacted prefix", value: "[REDACTED] is invalid", want: "[REDACTED] is invalid"},
		{name: "provider prefix", value: "  [provider] request failed  ", want: "[provider] request failed"},
		{name: "JSON object", value: `{"message":"private diagnostic"}`},
		{name: "JSON array", value: `["private diagnostic"]`},
		{name: "HTML", value: " <html>private diagnostic</html>"},
		{name: "null byte", value: "private\x00diagnostic"},
		{name: "escape sequence", value: "private\x1b[31mdiagnostic"},
		{name: "C1 control", value: "private\u0085diagnostic"},
		{name: "invalid UTF-8", value: "private\xffdiagnostic"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := SanitizeErrorMessageText(test.value); got != test.want {
				t.Fatalf("SanitizeErrorMessageText() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRedactorStringRedactsEntireAuthorizationValue(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "double quoted JSON bearer",
			input: `{"authorization":"Bearer custom-json-secret","safe":"kept"}`,
			want:  `{"authorization":"[REDACTED]","safe":"kept"}`,
		},
		{
			name:  "double quoted JSON basic",
			input: `{"Authorization":"Basic custom-json-secret","safe":"kept"}`,
			want:  `{"Authorization":"[REDACTED]","safe":"kept"}`,
		},
		{
			name:  "single quoted value",
			input: `{'authorization':'Token custom-single-secret','safe':'kept'}`,
			want:  `{'authorization':'[REDACTED]','safe':'kept'}`,
		},
		{
			name:  "basic header",
			input: "Authorization: Basic custom-header-secret\nX-Safe: kept",
			want:  "Authorization: [REDACTED]\nX-Safe: kept",
		},
	}

	redactor := New()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := redactor.String(tt.input); got != tt.want {
				t.Fatalf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRedactorUsesExactKnownSecretForCustomPrefixes(t *testing.T) {
	const secret = "provider-secret-without-standard-prefix"
	got := New().String("upstream echoed "+secret+" twice "+secret, secret)
	if strings.Contains(got, secret) || strings.Count(got, Placeholder) != 2 {
		t.Fatalf("String() = %q, want both known-secret occurrences redacted", got)
	}
}

func TestRedactorPreservesControlledAccessKeyLocator(t *testing.T) {
	redactor := New()
	for _, locator := range []string{
		"access-key:1",
		"access-key:18446744073709551615",
		"access-key:unknown",
	} {
		if got := redactor.String(locator); got != locator {
			t.Errorf("String(%q) = %q, want controlled locator", locator, got)
		}
	}
	for _, unsafe := range []string{
		"access-key:0",
		"access-key:-1",
		"access-key:gl-client-access-secret-0002",
		"prefix access-key:1",
	} {
		if got := redactor.String(unsafe); got == unsafe ||
			!strings.Contains(got, Placeholder) {
			t.Errorf("String(%q) = %q, want redacted", unsafe, got)
		}
	}
}

func TestRedactorLeavesOrdinaryTextAndEmptySecretsAlone(t *testing.T) {
	inputs := []string{
		"model gpt-4o completed normally",
		`{"monkey":"banana","token_count":12}`,
	}
	for _, input := range inputs {
		if got := New().String(input, ""); got != input {
			t.Fatalf("String() = %q, want %q", got, input)
		}
	}
}

func TestRedactorBytesDoesNotAliasInput(t *testing.T) {
	input := []byte(`{"token":"custom-secret"}`)
	got := New().Bytes(input)
	if bytes.Equal(got, input) || !bytes.Contains(got, []byte(Placeholder)) {
		t.Fatalf("Bytes() = %q, want redacted copy", got)
	}
	if string(input) != `{"token":"custom-secret"}` {
		t.Fatalf("Bytes() mutated input: %q", input)
	}
}

// tbphp/gpt-load#1035: a one-character upstream key (common for a local
// model server) matches every occurrence of that letter in the response. In a
// non-stream body the replacement inside a model alias makes the JSON invalid,
// and the client gets a 502 protocol error for a healthy upstream.
func TestRedactorKeepsKnownSecretsTooShortToBeDistinct(t *testing.T) {
	const body = `{"model":"Alpha-7B","choices":[{"message":{"content":"a"}}]}`
	redactor := New()
	if got := redactor.String(body, "a"); got != body {
		t.Fatalf("String() = %q, want the body unchanged: a 1-char key matches every letter", got)
	}
	if !json.Valid([]byte(redactor.String(body, "a"))) {
		t.Fatal("redacting a 1-char known secret left invalid JSON")
	}
	// A key long enough to be distinct is still redacted.
	const key = "local-key-a"
	if got := redactor.String(body, key); strings.Contains(got, key) {
		t.Fatalf("String() = %q, want %q redacted", got, key)
	}
}

package channel

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestAPIKeyMetadata(t *testing.T) {
	registry := NewRegistry()
	const expected = `{"api_key":"synthetic-token","meta":{"account-id":"example-account","source":"example-source"}}`
	credential, err := registry.ValidateCredential(OpenAICompatible, json.RawMessage(`{"meta":{"source":"example-source","account-id":"example-account"},"api_key":" synthetic-token "}`))
	if err != nil {
		t.Fatal(err)
	}
	if key, ok := credential.Value("api_key"); !ok || key != "synthetic-token" {
		t.Fatal("missing primary key")
	}
	if _, ok := credential.Value("account-id"); ok {
		t.Fatal("metadata escaped its namespace")
	}
	if encoded, err := json.Marshal(credential); err != nil || string(encoded) != "{}" {
		t.Fatal("implicit serialization exposed credential")
	}
	metadata := credential.Metadata()
	metadata["source"] = "other"
	if string(credential.CanonicalJSON()) != expected {
		t.Fatal("credential did not preserve metadata")
	}
	if !slices.Contains(credential.SecretValues(), "example-account") || !slices.Contains(credential.SecretValues(), "synthetic-token") {
		t.Fatal("missing redaction literal")
	}
	for _, raw := range []string{`{"api_key":"synthetic-token"}`, `{"api_key":"synthetic-token","meta":{}}`} {
		plain, err := registry.ValidateCredential(OpenAI, json.RawMessage(raw))
		if err != nil || string(plain.CanonicalJSON()) != `{"api_key":"synthetic-token"}` {
			t.Fatal("changed old credential identity")
		}
	}
	for _, raw := range []string{
		`{"meta":{"x":"one"}}`,
		`{"api_key":"a","unexpected":"one"}`,
		`{"api_key":"a","meta":null}`,
		`{"api_key":"a","meta":{"x":3}}`,
		`{"api_key":"a","meta":{"x":" "}}`,
		`{"api_key":"a","meta":{"x":"one","x":"two"}}`,
		`{"api_key":"a","meta":{"x":"one\r\nbad"}}`,
		`{"api_key":"a","meta":{"x.y":"one"}}`,
		`{"api_key":"a","meta":{"x":{"a":"b"}}}`,
	} {
		if _, err := registry.ValidateCredential(OpenAI, json.RawMessage(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

package credentialmeta

import (
	"errors"
	"testing"
)

func TestExpand(t *testing.T) {
	key := "synthetic-key"
	fields := map[string]string{"account-id": "${API_KEY}", "source": "demo", "next": "${meta.source}"}
	for _, tt := range []struct {
		input string
		key   *string
		want  string
	}{
		{"${API_KEY}-${meta.account-id}:${meta.source}/${meta.source}", &key, "synthetic-key-${API_KEY}:demo/demo"},
		{"${other} ${meta.next} ${API_KEY}", nil, "${other} ${meta.source} ${API_KEY}"},
		{"${API_KEY}", &key, key},
	} {
		budget := 1024
		got, err := Expand(tt.input, fields, tt.key, &budget)
		if err != nil || got != tt.want {
			t.Fatalf("Expand(%q) = %q, %v", tt.input, got, err)
		}
	}
	for _, bad := range []string{"${meta.}", "${meta.a.b}", "${meta.missing"} {
		if Validate(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	budget := 7
	for _, text := range []string{"${meta.missing}", "${meta.source}${meta.source}"} {
		if _, err := Expand(text, fields, &key, &budget); !errors.Is(err, ErrUnavailable) {
			t.Error(text, err)
		}
	}
}

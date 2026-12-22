package state

import (
	"net/http"
	"strings"

	"gpt-load/internal/credentialmeta"
)

// ApplyRequest 在本次请求的副本上执行规则。只有实际使用的兜底值才需要解析。
func (rules HeaderRules) ApplyRequest(headers http.Header, apiKey string, meta map[string]string) error {
	budget := http.DefaultMaxHeaderBytes
	set := func(name, template string) error {
		value, err := credentialmeta.Expand(template, meta, &apiKey, &budget)
		if err != nil || !validHTTPHeaderValue(value) {
			return credentialmeta.ErrUnavailable
		}
		headers.Set(name, value)
		return nil
	}
	for name, template := range rules.Set {
		if err := set(name, template); err != nil {
			return err
		}
	}
	for _, name := range rules.Remove {
		headers.Del(name)
	}
defaults:
	for name, template := range rules.Default {
		for _, existing := range headers.Values(name) {
			if strings.TrimSpace(existing) != "" {
				continue defaults
			}
		}
		if err := set(name, template); err != nil {
			return err
		}
	}
	return nil
}

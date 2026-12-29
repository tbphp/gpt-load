// Package credentialmeta 只展开管理员配置的凭据变量，不扫描客户端输入。
package credentialmeta

import (
	"encoding/json"
	"errors"
	"strings"
)

const Prefix = "${meta."

// ErrUnavailable 不包含变量值，调用方可以安全地切换到下一个凭据。
var ErrUnavailable = errors.New("credential metadata unavailable")

func validName(name string) bool {
	return name != "" && strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

// Parse 接收一层字符串字典。外层凭据解析已递归检查 JSON 重复键。
func Parse(raw json.RawMessage) (map[string]string, error) {
	var fields map[string]string
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, ErrUnavailable
	}
	for name, value := range fields {
		if !validName(name) || strings.TrimSpace(value) == "" ||
			strings.IndexFunc(value, func(r rune) bool { return r < ' ' || r == 0x7f }) >= 0 {
			return nil, ErrUnavailable
		}
	}
	return fields, nil
}

// Validate 在保存规则时检查语法，不要求分组中已经存在凭据。
func Validate(text string) error {
	for {
		_, tail, found := strings.Cut(text, Prefix)
		if !found {
			return nil
		}
		name, rest, closed := strings.Cut(tail, "}")
		if !closed || !validName(name) {
			return errors.New("invalid credential metadata placeholder")
		}
		text = rest
	}
}

// Expand 只解析一次，变量内容不会被当成新模板。主密钥只允许在请求头中使用。
// budget 限制同一批配置替换产生的总字节数，避免在检查最终请求大小之前放大内存。
func Expand(text string, fields map[string]string, headerKey *string, budget *int) (string, error) {
	if !strings.Contains(text, Prefix) && (headerKey == nil || !strings.Contains(text, "${API_KEY}")) {
		return text, nil
	}
	var result strings.Builder
	for {
		start, tail, found := strings.Cut(text, "${")
		result.WriteString(start)
		if !found {
			return result.String(), nil
		}
		var value string
		switch {
		case strings.HasPrefix(tail, "meta."):
			name, rest, closed := strings.Cut(tail[len("meta."):], "}")
			if !closed || fields[name] == "" {
				return "", ErrUnavailable
			}
			value, text = fields[name], rest
		case headerKey != nil && strings.HasPrefix(tail, "API_KEY}"):
			value, text = *headerKey, tail[len("API_KEY}"):]
		default:
			result.WriteString("${")
			text = tail
			continue
		}
		if len(value) > *budget {
			return "", ErrUnavailable
		}
		*budget -= len(value)
		result.WriteString(value)
	}
}

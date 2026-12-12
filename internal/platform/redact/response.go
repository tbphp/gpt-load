package redact

import (
	"strings"

	"gpt-load/internal/platform/contentcoding"
)

// MinResponseSubstringBytes 仅用于对话成功正文和标准响应格式，日志与错误仍匹配所有已知凭据。
const MinResponseSubstringBytes = 8

// ResponseHeaderContainsSecret 仅允许短凭据碰巧出现在固定的协议值中。
// 自定义头、媒体类型和附加参数均可能包含上游回显，保留完整检查。
func ResponseHeaderContainsSecret(name, value string, secrets []string) bool {
	for _, secret := range secrets {
		if secret == "" || !strings.Contains(value, secret) {
			continue
		}
		if len(secret) >= MinResponseSubstringBytes || !standardResponseFormat(name, value) {
			return true
		}
	}
	return false
}

func standardResponseFormat(name, value string) bool {
	switch strings.ToLower(name) {
	case "content-encoding":
		_, err := contentcoding.ParseContentEncoding([]string{value})
		return err == nil
	case "content-type":
		media, params, _ := strings.Cut(strings.ToLower(value), ";")
		switch strings.TrimSpace(media) {
		case "application/json", "application/problem+json", "application/x-ndjson", "text/event-stream", "text/plain":
			switch strings.TrimSpace(params) {
			case "", "charset=utf-8", `charset="utf-8"`:
				return true
			}
		}
	}
	return false
}

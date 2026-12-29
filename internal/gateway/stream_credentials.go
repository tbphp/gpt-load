package gateway

import (
	"bytes"

	"gpt-load/internal/dialect"
	"gpt-load/internal/platform/redact"
)

// 流式成功事件只匹配长凭据。短值可能是序号、协议字段或普通文本的一部分。
type streamCredentialMask []string

func newStreamCredentialMask(secrets []string) streamCredentialMask {
	var mask streamCredentialMask
	for _, secret := range secrets {
		if len(secret) >= redact.MinResponseSubstringBytes {
			mask = append(mask, secret)
		}
	}
	return mask
}

func (mask streamCredentialMask) contains(body []byte) bool {
	for _, secret := range mask {
		if bytes.Contains(body, []byte(secret)) {
			return true
		}
	}
	return false
}

func (mask streamCredentialMask) needsCheck(body []byte) bool {
	// JSON 转义可能隐藏字面量。普通增量没有命中时保留原始字节。
	return len(mask) != 0 && (bytes.IndexByte(body, '\\') >= 0 || mask.contains(body))
}

func (mask streamCredentialMask) apply(body []byte, limit int) ([]byte, error) {
	if !mask.needsCheck(body) {
		return body, nil
	}
	safe, residual, ok := redactCredentialLiterals(body, mask, shortResponseKey{}, int64(limit))
	if !ok || residual {
		return nil, ErrUpstreamProtocol
	}
	return safe, nil
}

func (mask streamCredentialMask) event(raw []byte, limit int) ([]byte, error) {
	if !mask.needsCheck(raw) {
		return raw, nil
	}
	result, err := rewriteSSEEventWithMetadata(raw, func(event dialect.StreamEvent, _ bool) (sseEventRewriteResult, error) {
		safe, err := mask.apply(event.Payload, limit)
		return sseEventRewriteResult{body: safe}, err
	})
	if err != nil || mask.contains(result.body) {
		// 注释、事件名等非 data 字段无法安全改写，不能放行残留凭据。
		return nil, ErrUpstreamProtocol
	}
	if len(result.body) > limit {
		return nil, errSSEEventTooLarge
	}
	return result.body, nil
}

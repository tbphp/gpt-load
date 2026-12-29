package channel

import (
	"encoding/json"
	"slices"
)

// SecretValues 汇总日志与错误证据需要遮盖的认证材料和元数据。
func (credential Credential) SecretValues() []string {
	fields := []string{
		"api_key", "client_id", "client_secret", "tenant_id", "access_key", "secret_key",
		"session_token", "role_arn", "external_id", "session_name", "service_account_json",
	}
	seen := make(map[string]struct{}, len(fields))
	result := make([]string, 0, len(fields))
	appendSecret := func(value string) {
		if value == "" {
			return
		}
		if _, exists := seen[value]; exists {
			return
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	for _, field := range fields {
		value, ok := credential.Value(field)
		if !ok {
			continue
		}
		appendSecret(value)
		if field == "service_account_json" {
			var object map[string]json.RawMessage
			if json.Unmarshal([]byte(value), &object) == nil {
				for _, nestedField := range []string{"private_key", "private_key_id", "client_email"} {
					var nested string
					if json.Unmarshal(object[nestedField], &nested) == nil {
						appendSecret(nested)
					}
				}
			}
		}
	}
	for _, value := range credential.meta {
		appendSecret(value)
	}
	// 复合密钥按长值优先逐项遮盖，避免短前缀留下可见后缀。保留其他渠道既有的字段顺序。
	if len(credential.meta) != 0 {
		slices.SortStableFunc(result, func(a, b string) int { return len(b) - len(a) })
	}
	return result
}

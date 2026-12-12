package state

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/textproto"
	"strings"
	"time"

	"gpt-load/internal/health"
	"gpt-load/internal/parameteroverride"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/platform/httpheader"
)

const (
	SettingGlobalConcurrencyLimit           = "global_concurrency_limit"
	SettingDefaultAccessKeyConcurrencyLimit = "default_access_key_concurrency_limit"
	SettingDefaultGroupConcurrencyLimit     = "default_group_concurrency_limit"
	SettingConcurrencyLimit                 = "concurrency_limit"
	SettingFirstByteTimeout                 = "first_byte_timeout"
	SettingRequestTimeout                   = "request_timeout"
	SettingStreamIdleTimeout                = "stream_idle_timeout"
	SettingHeaderRules                      = "header_rules"
	SettingCORS                             = "cors"
	SettingResponseHeaderRules              = "response_header_rules"
	SettingRetryCount                       = "retry_count"
	SettingRouteStrategy                    = "route_strategy"
	SettingBlacklistThreshold               = "blacklist_threshold"
	SettingAffinityEnabled                  = "affinity_enabled"
	SettingResetCreditPolicy                = "reset_credit_policy"
	SettingCodexLiveMode                    = "codex_live_mode"
	SettingResponsesWebsocketEnabled        = "responses_websocket_enabled"
	SettingEmptyResponseRetry               = "empty_response_retry"
	SettingAffinityTTL                      = "affinity_ttl"
	SettingAffinityCapacity                 = "affinity_capacity"
	SettingValidationInterval               = "validation_interval"
	SettingRequestLogRetentionDays          = "request_log_retention_days"
	SettingModelsDevAutoSyncEnabled         = "models_dev_auto_sync_enabled"
	SettingParameterOverrides               = "parameter_overrides"
	SettingErrorRules                       = "error_rules"
)

type ResetCreditPolicy struct {
	Mode    string `json:"mode"`
	Percent int    `json:"percent"`
	Window  string `json:"window"`
	Minutes int    `json:"minutes"`
}

func defaultResetCreditPolicy() ResetCreditPolicy {
	return ResetCreditPolicy{Mode: "manual", Percent: 1, Window: "weekly", Minutes: 10}
}

func parseResetCreditPolicy(value any) (ResetCreditPolicy, error) {
	policy := defaultResetCreditPolicy()
	fields, ok := value.(map[string]any)
	if !ok || fields["mode"] == nil {
		return policy, fmt.Errorf("reset_credit_policy requires a mode")
	}
	for key, raw := range fields {
		var err error
		switch key {
		case "mode":
			policy.Mode, _ = raw.(string)
			switch policy.Mode {
			case "manual", "quota", "expiry", "either":
			default:
				return policy, fmt.Errorf("invalid reset credit mode")
			}
		case "window":
			policy.Window, _ = raw.(string)
			if policy.Window != "weekly" && policy.Window != "five_hour" && policy.Window != "both" {
				return policy, fmt.Errorf("invalid reset credit window")
			}
		case "percent":
			policy.Percent, err = wholeNumberInRange(key, raw, 0, 99)
		case "minutes":
			policy.Minutes, err = wholeNumberInRange(key, raw, 1, int(math.MaxInt64/time.Minute))
		default:
			return policy, fmt.Errorf("unknown reset credit setting %q", key)
		}
		if err != nil {
			return policy, err
		}
	}
	return policy, nil
}

type CodexLiveMode string

const (
	CodexLiveOff    CodexLiveMode = "off"
	CodexLiveDirect CodexLiveMode = "direct"
	CodexLiveRelay  CodexLiveMode = "relay"
)

type RouteStrategy string

const (
	RouteStrategyNativeFirst RouteStrategy = "native_first"
	RouteStrategyWeightedMix RouteStrategy = "weighted_mix"
)

const (
	defaultRequestLogRetentionDays = 7
	minRequestLogRetentionDays     = 1
	maxRequestLogRetentionDays     = 365
	defaultAffinityCapacity        = 10_000
	maxAffinityCapacity            = 1_000_000
	maxJSONSafeInteger             = int64(1<<53 - 1)
)

type RuntimeSettings struct {
	ErrorRules                       health.ErrorRules
	GlobalConcurrencyLimit           int64
	DefaultAccessKeyConcurrencyLimit int64
	DefaultGroupConcurrencyLimit     int64
	FirstByteTimeout                 time.Duration
	RequestTimeout                   time.Duration
	StreamIdleTimeout                time.Duration
	HeaderRules                      HeaderRules
	CORS                             CORSConfig
	ResponseHeaderRules              HeaderRules
	RetryCount                       int
	RouteStrategy                    RouteStrategy
	BlacklistThreshold               int
	AffinityEnabled                  bool
	ResetCreditPolicy                ResetCreditPolicy
	CodexLiveMode                    CodexLiveMode
	ResponsesWebsocketEnabled        bool
	EmptyResponseRetry               bool
	AffinityTTL                      time.Duration
	AffinityCapacity                 int
	ValidationInterval               time.Duration
	RequestLogRetentionDays          int
	ModelsDevAutoSyncEnabled         bool
}

type ResolvedGroupSettings struct {
	ErrorRules                health.ErrorRules
	ConcurrencyLimit          int64
	Timeouts                  TimeoutConfig
	HeaderRules               HeaderRules
	BlacklistThreshold        int
	AffinityEnabled           bool
	ResetCreditPolicy         ResetCreditPolicy
	CodexLiveMode             CodexLiveMode
	ResponsesWebsocketEnabled bool
	EmptyResponseRetry        bool
	ParameterOverrides        parameteroverride.Rules
}

func DefaultRuntimeSettings() RuntimeSettings {
	return RuntimeSettings{
		FirstByteTimeout:          120 * time.Second,
		RequestTimeout:            600 * time.Second,
		StreamIdleTimeout:         300 * time.Second,
		HeaderRules:               HeaderRules{Set: map[string]string{}},
		CORS:                      defaultCORSConfig(),
		ResponseHeaderRules:       HeaderRules{Set: map[string]string{}},
		RetryCount:                2,
		RouteStrategy:             RouteStrategyNativeFirst,
		BlacklistThreshold:        3,
		AffinityEnabled:           true,
		ResetCreditPolicy:         defaultResetCreditPolicy(),
		CodexLiveMode:             CodexLiveDirect,
		ResponsesWebsocketEnabled: true,
		EmptyResponseRetry:        false,
		AffinityTTL:               time.Hour,
		AffinityCapacity:          defaultAffinityCapacity,
		ValidationInterval:        10 * time.Minute,
		RequestLogRetentionDays:   defaultRequestLogRetentionDays,
		ModelsDevAutoSyncEnabled:  true,
	}
}

func IsRuntimeSettingKey(key string) bool {
	switch key {
	case SettingGlobalConcurrencyLimit, SettingDefaultAccessKeyConcurrencyLimit, SettingDefaultGroupConcurrencyLimit,
		SettingFirstByteTimeout,
		SettingRequestTimeout,
		SettingStreamIdleTimeout,
		SettingHeaderRules,
		SettingCORS,
		SettingResponseHeaderRules,
		SettingRetryCount,
		SettingRouteStrategy,
		SettingBlacklistThreshold,
		SettingAffinityEnabled,
		SettingResetCreditPolicy,
		SettingCodexLiveMode,
		SettingResponsesWebsocketEnabled,
		SettingEmptyResponseRetry,
		SettingAffinityTTL,
		SettingAffinityCapacity,
		SettingValidationInterval,
		SettingRequestLogRetentionDays,
		SettingModelsDevAutoSyncEnabled:
		return true
	case SettingErrorRules:
		return true
	default:
		return false
	}
}

func ResolveRuntimeSettings(settings config.Settings) (RuntimeSettings, error) {
	resolved := DefaultRuntimeSettings()
	for key, value := range settings {
		switch key {
		case SettingGlobalConcurrencyLimit, SettingDefaultAccessKeyConcurrencyLimit, SettingDefaultGroupConcurrencyLimit:
			limit, err := nonNegativeWholeNumber(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			switch key {
			case SettingGlobalConcurrencyLimit:
				resolved.GlobalConcurrencyLimit = int64(limit)
			case SettingDefaultAccessKeyConcurrencyLimit:
				resolved.DefaultAccessKeyConcurrencyLimit = int64(limit)
			case SettingDefaultGroupConcurrencyLimit:
				resolved.DefaultGroupConcurrencyLimit = int64(limit)
			}
		case SettingFirstByteTimeout:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.FirstByteTimeout = time.Duration(seconds) * time.Second
		case SettingRequestTimeout:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.RequestTimeout = time.Duration(seconds) * time.Second
		case SettingStreamIdleTimeout:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.StreamIdleTimeout = time.Duration(seconds) * time.Second
		case SettingHeaderRules:
			rules, err := parseHeaderRules(value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.HeaderRules = rules
		case SettingErrorRules:
			rules, err := health.CompileErrorRules(value, "global")
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.ErrorRules = rules
		case SettingCORS:
			cors, err := parseCORSConfig(value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.CORS = cors
		case SettingResponseHeaderRules:
			rules, err := parseResponseHeaderRules(value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.ResponseHeaderRules = rules
		case SettingRetryCount:
			count, err := nonNegativeWholeNumber(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.RetryCount = count
		case SettingRouteStrategy:
			strategy, err := parseRouteStrategy(value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.RouteStrategy = strategy
		case SettingBlacklistThreshold:
			threshold, err := nonNegativeWholeNumber(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.BlacklistThreshold = threshold
		case SettingAffinityEnabled:
			value, err := strictBoolean(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.AffinityEnabled = value
		case SettingResetCreditPolicy:
			parsed, err := parseResetCreditPolicy(value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.ResetCreditPolicy = parsed
		case SettingCodexLiveMode:
			parsed, err := parseCodexLiveMode(value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.CodexLiveMode = parsed
		case SettingResponsesWebsocketEnabled:
			value, err := strictBoolean(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.ResponsesWebsocketEnabled = value
		case SettingEmptyResponseRetry:
			value, err := strictBoolean(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.EmptyResponseRetry = value
		case SettingAffinityTTL:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.AffinityTTL = time.Duration(seconds) * time.Second
		case SettingAffinityCapacity:
			capacity, err := wholeNumberInRange(key, value, 1, maxAffinityCapacity)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.AffinityCapacity = capacity
		case SettingValidationInterval:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.ValidationInterval = time.Duration(seconds) * time.Second
		case SettingRequestLogRetentionDays:
			days, err := wholeNumberInRange(
				key,
				value,
				minRequestLogRetentionDays,
				maxRequestLogRetentionDays,
			)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.RequestLogRetentionDays = days
		case SettingModelsDevAutoSyncEnabled:
			value, err := strictBoolean(key, value)
			if err != nil {
				return RuntimeSettings{}, err
			}
			resolved.ModelsDevAutoSyncEnabled = value
		default:
			return RuntimeSettings{}, fmt.Errorf("unknown runtime setting %q", key)
		}
	}
	return resolved, nil
}

func ResolveGroupRuntimeSettings(
	base RuntimeSettings,
	settings config.Settings,
) (ResolvedGroupSettings, error) {
	resolved := ResolvedGroupSettings{
		ErrorRules:       base.ErrorRules,
		ConcurrencyLimit: base.DefaultGroupConcurrencyLimit,
		Timeouts: TimeoutConfig{
			FirstByte:  base.FirstByteTimeout,
			Request:    base.RequestTimeout,
			StreamIdle: base.StreamIdleTimeout,
		},
		HeaderRules:               cloneHeaderRules(base.HeaderRules),
		BlacklistThreshold:        base.BlacklistThreshold,
		AffinityEnabled:           base.AffinityEnabled,
		ResetCreditPolicy:         base.ResetCreditPolicy,
		CodexLiveMode:             base.CodexLiveMode,
		ResponsesWebsocketEnabled: base.ResponsesWebsocketEnabled,
		EmptyResponseRetry:        base.EmptyResponseRetry,
	}
	for key, value := range settings {
		switch key {
		case SettingConcurrencyLimit:
			limit, err := nonNegativeWholeNumber(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.ConcurrencyLimit = int64(limit)
		case SettingFirstByteTimeout:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.Timeouts.FirstByte = time.Duration(seconds) * time.Second
		case SettingRequestTimeout:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.Timeouts.Request = time.Duration(seconds) * time.Second
		case SettingStreamIdleTimeout:
			seconds, err := positiveWholeSeconds(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.Timeouts.StreamIdle = time.Duration(seconds) * time.Second
		case SettingHeaderRules:
			parsed, err := parseHeaderRules(value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.HeaderRules = parsed
		case SettingRetryCount:
			// 兼容读取历史分组配置；重试预算仅由系统设置决定。
			continue
		case SettingBlacklistThreshold:
			parsed, err := nonNegativeWholeNumber(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.BlacklistThreshold = parsed
		case SettingAffinityEnabled:
			parsed, err := strictBoolean(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.AffinityEnabled = parsed
		case SettingResetCreditPolicy:
			parsed, err := parseResetCreditPolicy(value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.ResetCreditPolicy = parsed
		case SettingCodexLiveMode:
			parsed, err := parseCodexLiveMode(value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.CodexLiveMode = parsed
		case SettingResponsesWebsocketEnabled:
			parsed, err := strictBoolean(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.ResponsesWebsocketEnabled = parsed
		case SettingEmptyResponseRetry:
			parsed, err := strictBoolean(key, value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.EmptyResponseRetry = parsed
		case SettingParameterOverrides:
			parsed, err := parameteroverride.Compile(value)
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.ParameterOverrides = parsed
		case SettingErrorRules:
			rules, err := health.CompileErrorRules(value, "group")
			if err != nil {
				return ResolvedGroupSettings{}, err
			}
			resolved.ErrorRules = rules
		default:
			return ResolvedGroupSettings{}, fmt.Errorf("unknown group setting %q", key)
		}
	}
	return resolved, nil
}

func ValidateRuntimeSetting(key string, value any) error {
	switch key {
	case SettingErrorRules:
		_, err := health.CompileErrorRules(value, "global")
		return err
	case SettingFirstByteTimeout,
		SettingRequestTimeout,
		SettingStreamIdleTimeout,
		SettingValidationInterval:
		_, err := positiveWholeSeconds(key, value)
		return err
	case SettingHeaderRules:
		_, err := parseHeaderRules(value)
		return err
	case SettingCORS:
		_, err := parseCORSConfig(value)
		return err
	case SettingResponseHeaderRules:
		_, err := parseResponseHeaderRules(value)
		return err
	case SettingGlobalConcurrencyLimit, SettingDefaultAccessKeyConcurrencyLimit, SettingDefaultGroupConcurrencyLimit, SettingRetryCount, SettingBlacklistThreshold:
		_, err := nonNegativeWholeNumber(key, value)
		return err
	case SettingResetCreditPolicy:
		_, err := parseResetCreditPolicy(value)
		return err
	case SettingCodexLiveMode:
		_, err := parseCodexLiveMode(value)
		return err
	case SettingRouteStrategy:
		_, err := parseRouteStrategy(value)
		return err
	case SettingAffinityEnabled, SettingResponsesWebsocketEnabled, SettingEmptyResponseRetry:
		_, err := strictBoolean(key, value)
		return err
	case SettingAffinityTTL:
		_, err := positiveWholeSeconds(key, value)
		return err
	case SettingAffinityCapacity:
		_, err := wholeNumberInRange(key, value, 1, maxAffinityCapacity)
		return err
	case SettingRequestLogRetentionDays:
		_, err := wholeNumberInRange(
			key,
			value,
			minRequestLogRetentionDays,
			maxRequestLogRetentionDays,
		)
		return err
	case SettingModelsDevAutoSyncEnabled:
		_, err := strictBoolean(key, value)
		return err
	default:
		return fmt.Errorf("unknown runtime setting %q", key)
	}
}

func parseRouteStrategy(value any) (RouteStrategy, error) {
	text, ok := value.(string)
	if ok {
		switch strategy := RouteStrategy(text); strategy {
		case RouteStrategyNativeFirst, RouteStrategyWeightedMix:
			return strategy, nil
		}
	}
	return "", fmt.Errorf("%s must be native_first or weighted_mix", SettingRouteStrategy)
}

func strictBoolean(path string, value any) (bool, error) {
	parsed, ok := value.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean", path)
	}
	return parsed, nil
}

func nonNegativeWholeNumber(path string, value any) (int, error) {
	var number *big.Int
	switch typed := value.(type) {
	case int:
		number = big.NewInt(int64(typed))
	case int64:
		number = big.NewInt(typed)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return 0, fmt.Errorf("%s must be a non-negative whole number", path)
		}
		parsed := new(big.Rat).SetFloat64(typed)
		if parsed == nil || !parsed.IsInt() {
			return 0, fmt.Errorf("%s must be a non-negative whole number", path)
		}
		number = parsed.Num()
	case json.Number:
		literal := typed.String()
		parsed, ok := new(big.Rat).SetString(literal)
		if !json.Valid([]byte(literal)) || !ok || !parsed.IsInt() {
			return 0, fmt.Errorf("%s must be a non-negative whole number", path)
		}
		number = parsed.Num()
	default:
		return 0, fmt.Errorf("%s must be a non-negative whole number", path)
	}
	// Settings are exposed as JSON numbers and consumed by the management UI.
	// Keep the technical boundary lossless across Go and JavaScript; there is
	// no smaller product-level limit.
	maximum := big.NewInt(maxJSONSafeInteger)
	if number.Sign() < 0 || number.Cmp(maximum) > 0 {
		return 0, fmt.Errorf("%s must be a non-negative whole number within JSON safe integer range", path)
	}
	return int(number.Int64()), nil
}

func wholeNumberInRange(path string, value any, minimum, maximum int) (int, error) {
	var number int64
	switch typed := value.(type) {
	case int:
		number = int64(typed)
	case int64:
		number = typed
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed ||
			typed < float64(minimum) || typed > float64(maximum) {
			return 0, fmt.Errorf("%s must be a whole number between %d and %d", path, minimum, maximum)
		}
		number = int64(typed)
	case json.Number:
		literal := typed.String()
		parsed, ok := new(big.Rat).SetString(literal)
		if !json.Valid([]byte(literal)) || !ok || !parsed.IsInt() || !parsed.Num().IsInt64() {
			return 0, fmt.Errorf("%s must be a whole number between %d and %d", path, minimum, maximum)
		}
		number = parsed.Num().Int64()
	default:
		return 0, fmt.Errorf("%s must be a whole number between %d and %d", path, minimum, maximum)
	}
	if number < int64(minimum) || number > int64(maximum) {
		return 0, fmt.Errorf("%s must be a whole number between %d and %d", path, minimum, maximum)
	}
	return int(number), nil
}

func positiveWholeSeconds(path string, value any) (int64, error) {
	const maxTimeoutSeconds = int64((1<<63)-1) / int64(time.Second)

	var seconds int64
	switch typed := value.(type) {
	case int:
		seconds = int64(typed)
	case int64:
		seconds = typed
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed > float64(maxTimeoutSeconds) {
			return 0, fmt.Errorf("%s must be a positive whole number", path)
		}
		seconds = int64(typed)
	case json.Number:
		literal := typed.String()
		parsed, ok := new(big.Rat).SetString(literal)
		if !json.Valid([]byte(literal)) || !ok || !parsed.IsInt() || !parsed.Num().IsInt64() {
			return 0, fmt.Errorf("%s must be a positive whole number", path)
		}
		seconds = parsed.Num().Int64()
	default:
		return 0, fmt.Errorf("%s must be a positive whole number", path)
	}
	if seconds <= 0 || seconds > maxTimeoutSeconds {
		return 0, fmt.Errorf("%s must be a positive whole number within duration range", path)
	}
	return seconds, nil
}

func parseHeaderRules(value any) (HeaderRules, error) {
	return parseHeaderRulesWithPolicy(
		value,
		SettingHeaderRules,
		func(name string) bool {
			return httpheader.IsForbiddenRequestRuleName(name) ||
				httpheader.IsCredentialName(name)
		},
	)
}

func parseResponseHeaderRules(value any) (HeaderRules, error) {
	return parseHeaderRulesWithPolicy(
		value,
		SettingResponseHeaderRules,
		httpheader.IsForbiddenResponseRuleName,
	)
}

func parseHeaderRulesWithPolicy(
	value any,
	settingName string,
	forbidden func(string) bool,
) (HeaderRules, error) {
	rules := HeaderRules{Set: make(map[string]string)}
	object, ok := value.(map[string]any)
	if !ok {
		return HeaderRules{}, fmt.Errorf("%s must be an object", settingName)
	}
	for key := range object {
		if key != "set" && key != "remove" && !(key == "default" && settingName == SettingHeaderRules) {
			return HeaderRules{}, fmt.Errorf("unknown %s field %q", settingName, key)
		}
	}
	seen := make(map[string]struct{})
	for _, action := range []string{"set", "default"} {
		if rawSet, exists := object[action]; exists {
			set, ok := rawSet.(map[string]any)
			if !ok {
				return HeaderRules{}, fmt.Errorf("%s.%s must be an object", settingName, action)
			}
			for name, rawValue := range set {
				if !validHTTPHeaderName(name) {
					return HeaderRules{}, fmt.Errorf("%s.%s contains invalid header name %q", settingName, action, name)
				}
				canonicalName := textproto.CanonicalMIMEHeaderKey(name)
				if forbidden != nil && forbidden(canonicalName) {
					return HeaderRules{}, fmt.Errorf(
						"%s.%s cannot set forbidden header %q",
						settingName,
						action,
						canonicalName,
					)
				}
				identity := strings.ToLower(name)
				if _, duplicate := seen[identity]; duplicate {
					return HeaderRules{}, fmt.Errorf(
						"%s.%s contains duplicate header %q",
						settingName,
						action,
						canonicalName,
					)
				}
				seen[identity] = struct{}{}
				text, ok := rawValue.(string)
				if !ok {
					return HeaderRules{}, fmt.Errorf("%s.%s.%s must be a string", settingName, action, name)
				}
				if !validHTTPHeaderValue(text) {
					return HeaderRules{}, fmt.Errorf("%s.%s.%s contains invalid header value", settingName, action, name)
				}
				if action == "default" {
					if rules.Default == nil {
						rules.Default = make(map[string]string)
					}
					rules.Default[canonicalName] = text
				} else {
					rules.Set[canonicalName] = text
				}
			}
		}
	}
	if rawRemove, exists := object["remove"]; exists {
		remove, ok := rawRemove.([]any)
		if !ok {
			return HeaderRules{}, fmt.Errorf("%s.remove must be an array", settingName)
		}
		rules.Remove = make([]string, 0, len(remove))
		for index, rawName := range remove {
			name, ok := rawName.(string)
			if !ok {
				return HeaderRules{}, fmt.Errorf("%s.remove[%d] must be a string", settingName, index)
			}
			if !validHTTPHeaderName(name) {
				return HeaderRules{}, fmt.Errorf(
					"%s.remove[%d] contains invalid header name %q",
					settingName,
					index,
					name,
				)
			}
			canonicalName := textproto.CanonicalMIMEHeaderKey(name)
			if forbidden != nil && forbidden(canonicalName) {
				return HeaderRules{}, fmt.Errorf(
					"%s.remove cannot remove forbidden header %q",
					settingName,
					canonicalName,
				)
			}
			identity := strings.ToLower(name)
			if _, duplicate := seen[identity]; duplicate {
				return HeaderRules{}, fmt.Errorf(
					"%s.remove contains duplicate header %q",
					settingName,
					canonicalName,
				)
			}
			seen[identity] = struct{}{}
			rules.Remove = append(rules.Remove, canonicalName)
		}
	}
	return rules, nil
}

func cloneHeaderRules(source HeaderRules) HeaderRules {
	cloned := HeaderRules{Set: make(map[string]string, len(source.Set))}
	for name, value := range source.Set {
		cloned.Set[name] = value
	}
	cloned.Remove = append([]string(nil), source.Remove...)
	if source.Default != nil {
		cloned.Default = make(map[string]string, len(source.Default))
		for name, value := range source.Default {
			cloned.Default[name] = value
		}
	}
	return cloned
}

func validHTTPHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for index := range len(name) {
		if !isHTTPTokenByte(name[index]) {
			return false
		}
	}
	return true
}

func isHTTPTokenByte(value byte) bool {
	switch {
	case value >= '0' && value <= '9':
		return true
	case value >= 'a' && value <= 'z':
		return true
	case value >= 'A' && value <= 'Z':
		return true
	default:
		return strings.IndexByte("!#$%&'*+-.^_`|~", value) >= 0
	}
}

func validHTTPHeaderValue(value string) bool {
	for index := range len(value) {
		character := value[index]
		if (character < ' ' && character != '\t') || character == 0x7f {
			return false
		}
	}
	return true
}

func parseCodexLiveMode(value any) (CodexLiveMode, error) {
	if text, ok := value.(string); ok {
		switch mode := CodexLiveMode(text); mode {
		case CodexLiveOff, CodexLiveDirect, CodexLiveRelay:
			return mode, nil
		}
	}
	return "", fmt.Errorf("%s must be off, direct or relay", SettingCodexLiveMode)
}

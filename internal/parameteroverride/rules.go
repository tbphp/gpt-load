// Package parameteroverride owns Group-scoped request-parameter override rules.
package parameteroverride

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"gpt-load/internal/credentialmeta"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

const (
	maxRules       = 100
	maxConfigBytes = 256 << 10
	maxRemovePaths = 256
	maxJSONDepth   = 64
	maxSafeInteger = int64(1<<53 - 1)
)

var forbiddenRootFields = []string{"model", "stream", "store"}

// ErrBodyTooLarge 表示覆盖后的请求超过调用方允许的大小。
var ErrBodyTooLarge = errors.New("overridden request body exceeds size limit")

type rule struct {
	compiledMatch
	usesMetadata bool
	set          map[string]any
	remove       [][]string
}

// Rules is an immutable compiled ordered rule set.
type Rules struct {
	entries []rule
}

// Compile validates and compiles one JSON-decoded parameter_overrides value.
func Compile(value any) (Rules, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return Rules{}, fmt.Errorf("encode parameter overrides: %w", err)
	}
	if len(encoded) > maxConfigBytes {
		return Rules{}, fmt.Errorf("parameter overrides exceed %d bytes", maxConfigBytes)
	}
	var rawRules []map[string]json.RawMessage
	if err := decodeJSON(encoded, &rawRules); err != nil {
		return Rules{}, fmt.Errorf("parameter overrides must be an array: %w", err)
	}
	if rawRules == nil && !bytes.Equal(bytes.TrimSpace(encoded), []byte("[]")) {
		return Rules{}, fmt.Errorf("parameter overrides must be an array")
	}
	if len(rawRules) > maxRules {
		return Rules{}, fmt.Errorf("parameter overrides exceed %d rules", maxRules)
	}

	compiled := Rules{entries: make([]rule, 0, len(rawRules))}
	totalRemovePaths := 0
	for index, raw := range rawRules {
		entry, removeCount, err := compileRule(raw)
		if err != nil {
			return Rules{}, fmt.Errorf("parameter override rule %d: %w", index+1, err)
		}
		totalRemovePaths += removeCount
		if totalRemovePaths > maxRemovePaths {
			return Rules{}, fmt.Errorf("parameter overrides exceed %d remove paths", maxRemovePaths)
		}
		compiled.entries = append(compiled.entries, entry)
	}
	return compiled, nil
}

func compileRule(raw map[string]json.RawMessage) (rule, int, error) {
	for key := range raw {
		switch key {
		case "match", "set", "remove":
		default:
			return rule{}, 0, fmt.Errorf("unknown field %q", key)
		}
	}
	entry := rule{}
	if rawMatch, exists := raw["match"]; exists {
		match, err := compileMatch(rawMatch)
		if err != nil {
			return rule{}, 0, err
		}
		entry.compiledMatch = match
	}
	if rawSet, exists := raw["set"]; exists {
		trimmed := bytes.TrimSpace(rawSet)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return rule{}, 0, fmt.Errorf("set must be a JSON object")
		}
		if err := decodeJSON(rawSet, &entry.set); err != nil || entry.set == nil {
			return rule{}, 0, fmt.Errorf("set must be a JSON object")
		}
		if err := entry.validateSetValue(entry.set, 1); err != nil {
			return rule{}, 0, err
		}
		for key := range entry.set {
			if forbiddenRootField(key) {
				return rule{}, 0, fmt.Errorf("set cannot change root field %q", key)
			}
		}
	}
	var removePaths []string
	if rawRemove, exists := raw["remove"]; exists {
		trimmed := bytes.TrimSpace(rawRemove)
		if len(trimmed) == 0 || trimmed[0] != '[' || decodeJSON(rawRemove, &removePaths) != nil || removePaths == nil {
			return rule{}, 0, fmt.Errorf("remove must be an array of JSON Pointer paths")
		}
	}
	seenRemovePaths := make(map[string]struct{}, len(removePaths))
	for _, path := range removePaths {
		if _, duplicate := seenRemovePaths[path]; duplicate {
			return rule{}, 0, fmt.Errorf("remove path %q is duplicated", path)
		}
		seenRemovePaths[path] = struct{}{}
		segments, err := parsePointer(path)
		if err != nil {
			return rule{}, 0, fmt.Errorf("remove path %q: %w", path, err)
		}
		if forbiddenRootField(segments[0]) {
			return rule{}, 0, fmt.Errorf("remove cannot change root field %q", segments[0])
		}
		entry.remove = append(entry.remove, segments)
	}
	if len(entry.set) == 0 && len(entry.remove) == 0 {
		return rule{}, 0, fmt.Errorf("at least one set field or remove path is required")
	}
	return entry, len(removePaths), nil
}

type compiledMatch struct {
	clientProtocol protocol.Protocol
	model          string
	leadingStar    bool
	trailingStar   bool
}

func compileMatch(raw json.RawMessage) (compiledMatch, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return compiledMatch{}, fmt.Errorf("match must be a JSON object")
	}
	var values map[string]json.RawMessage
	if err := decodeJSON(raw, &values); err != nil || values == nil {
		return compiledMatch{}, fmt.Errorf("match must be a JSON object")
	}
	for key := range values {
		if key != "protocol" && key != "model" {
			return compiledMatch{}, fmt.Errorf("match has unknown field %q", key)
		}
	}
	result := compiledMatch{}
	if rawProtocol, exists := values["protocol"]; exists {
		var value string
		if err := decodeJSON(rawProtocol, &value); err != nil {
			return compiledMatch{}, fmt.Errorf("match.protocol must be a string")
		}
		if value == "" || strings.TrimSpace(value) != value {
			return compiledMatch{}, fmt.Errorf("match.protocol must be omitted or contain a canonical protocol")
		}
		result.clientProtocol = protocol.Protocol(value)
		if !result.clientProtocol.Valid() {
			return compiledMatch{}, fmt.Errorf("match.protocol %q is invalid", value)
		}
	}
	if rawModel, exists := values["model"]; exists {
		var value string
		if err := decodeJSON(rawModel, &value); err != nil {
			return compiledMatch{}, fmt.Errorf("match.model must be a string")
		}
		if value == "" || strings.TrimSpace(value) != value {
			return compiledMatch{}, fmt.Errorf("match.model must be omitted or contain a non-empty model")
		}
		value, result.leadingStar = strings.CutPrefix(value, "*")
		result.model, result.trailingStar = strings.CutSuffix(value, "*")
		if result.model == "" || strings.Contains(result.model, "*") {
			return compiledMatch{}, fmt.Errorf("match.model requires a model name with at most one wildcard at each end")
		}
	}
	return result, nil
}

// Empty reports whether no rule can be applied.
func (rules Rules) Empty() bool { return len(rules.entries) == 0 }

// ConfiguredFields 返回匹配规则设置的顶层字段名；最终值始终从处理后的请求读取。
func (rules Rules) ConfiguredFields(clientProtocol protocol.Protocol, operation execution.Operation, model string) []string {
	if !supports(clientProtocol, operation) {
		return nil
	}
	fields := make(map[string]struct{})
	for _, entry := range rules.entries {
		if entry.matches(clientProtocol, model) {
			for name := range entry.set {
				fields[name] = struct{}{}
			}
		}
	}
	var names []string
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// RemovedPaths 返回命中规则的删除路径，供执行层避免用兼容默认值补回显式删除的字段。
func (rules Rules) RemovedPaths(clientProtocol protocol.Protocol, operation execution.Operation, model string) [][]string {
	if !supports(clientProtocol, operation) {
		return nil
	}
	var paths [][]string
	for _, entry := range rules.entries {
		if entry.matches(clientProtocol, model) {
			paths = append(paths, clonePointers(entry.remove)...)
		}
	}
	return paths
}

// ValidateResponsesContinuation 用于管理面保存；不改变历史配置的 Compile 行为。
func (rules Rules) ValidateResponsesContinuation() error {
	for _, entry := range rules.entries {
		if entry.clientProtocol == "" || entry.clientProtocol == protocol.OpenAIResponses {
			if err := entry.validateResponsesContinuation(nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateAudioSpeechStreaming 用于管理面保存；历史配置仍可加载并修正。
func (rules Rules) ValidateAudioSpeechStreaming() error {
	for _, entry := range rules.entries {
		if entry.clientProtocol == "" || entry.clientProtocol == protocol.AudioSpeech {
			if err := entry.validateAudioSpeechStreaming(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (entry rule) validateAudioSpeechStreaming() error {
	for key := range entry.set {
		if strings.EqualFold(key, "stream_format") {
			return fmt.Errorf("parameter overrides cannot change stream_format")
		}
	}
	for _, path := range entry.remove {
		if strings.EqualFold(path[0], "stream_format") {
			return fmt.Errorf("parameter overrides cannot change stream_format")
		}
	}
	return nil
}

func (entry rule) validateResponsesContinuation(object *requestValue) error {
	for key := range entry.set {
		if strings.EqualFold(key, "previous_response_id") {
			return fmt.Errorf("parameter overrides cannot change previous_response_id")
		}
	}
	for _, path := range entry.remove {
		if strings.EqualFold(path[0], "previous_response_id") {
			if object != nil {
				if err := object.load(); err != nil {
					return err
				}
				// 旧规则删除不存在的字段不改变路由；保存配置时仍严格拒绝。
				if object.currentField(path[0]).raw == nil {
					continue
				}
			}
			return fmt.Errorf("parameter overrides cannot change previous_response_id")
		}
	}
	return nil
}

// Clone returns an independently owned rule set.
func (rules Rules) Clone() Rules {
	cloned := Rules{entries: make([]rule, len(rules.entries))}
	for index, entry := range rules.entries {
		cloned.entries[index] = rule{
			compiledMatch: entry.compiledMatch,
			usesMetadata:  entry.usesMetadata,
			set:           cloneObject(entry.set),
			remove:        clonePointers(entry.remove),
		}
	}
	return cloned
}

// Apply applies all matching rules to one supported client request body.
func (rules Rules) Apply(
	clientProtocol protocol.Protocol,
	operation execution.Operation,
	clientModel string,
	body []byte,
) ([]byte, bool, error) {
	return rules.ApplyWithLimit(clientProtocol, operation, clientModel, body, 0)
}

// ApplyWithLimit 在分配输出前校验最终大小；maxBytes 为零表示不限制。
func (rules Rules) ApplyWithLimit(
	clientProtocol protocol.Protocol,
	operation execution.Operation,
	clientModel string,
	body []byte,
	maxBytes int64,
) ([]byte, bool, error) {
	return rules.ApplyWithMetadata(clientProtocol, operation, clientModel, body, maxBytes, nil)
}

// UsesMetadata 为真时，不能在同一分组不同凭据之间复用已生成的请求体。
func (rules Rules) UsesMetadata() bool {
	for _, entry := range rules.entries {
		if entry.usesMetadata {
			return true
		}
	}
	return false
}

// ApplyWithMetadata 只替换命中规则 set 中的字符串值，不处理请求原文、键名或删除路径。
func (rules Rules) ApplyWithMetadata(
	clientProtocol protocol.Protocol,
	operation execution.Operation,
	clientModel string,
	body []byte,
	maxBytes int64,
	meta map[string]string,
) ([]byte, bool, error) {
	if rules.Empty() || !supports(clientProtocol, operation) {
		return body, false, nil
	}
	budget := maxConfigBytes
	matched := make([]rule, 0, len(rules.entries))
	for _, entry := range rules.entries {
		if entry.matches(clientProtocol, clientModel) {
			if entry.usesMetadata {
				// 编译后的规则由并发请求共享，替换只作用于本次尝试的深拷贝。
				entry.set = cloneObject(entry.set)
				if _, err := expandSetValue(entry.set, meta, &budget); err != nil {
					return nil, false, err
				}
			}
			matched = append(matched, entry)
		}
	}
	if len(matched) == 0 {
		return body, false, nil
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] != '{' || !json.Valid(body) {
		return nil, false, fmt.Errorf("request body must be a JSON object")
	}
	object := &requestValue{raw: body}
	for _, entry := range matched {
		object.planSet(entry.set)
		for _, pointer := range entry.remove {
			object.planPath(pointer)
		}
	}
	if clientProtocol == protocol.OpenAIResponses {
		for _, entry := range matched {
			if err := entry.validateResponsesContinuation(object); err != nil {
				return nil, false, err
			}
		}
	}
	if clientProtocol == protocol.AudioSpeech {
		for _, entry := range matched {
			if err := entry.validateAudioSpeechStreaming(); err != nil {
				return nil, false, err
			}
		}
	}
	for _, entry := range matched {
		for _, pointer := range entry.remove {
			if err := object.remove(pointer); err != nil {
				return nil, false, err
			}
		}
		if err := object.merge(newRequestSet(entry.set)); err != nil {
			return nil, false, err
		}
	}
	// 先计算最终长度，再精确分配一次；不为中间规则结果保留完整请求体。
	var measured requestOutput
	if err := object.write(&measured); err != nil {
		return nil, false, fmt.Errorf("encode overridden request body: %w", err)
	}
	if maxBytes > 0 && int64(measured.size) > maxBytes {
		return nil, false, ErrBodyTooLarge
	}
	encoded := requestOutput{body: make([]byte, 0, measured.size)}
	if err := object.write(&encoded); err != nil {
		return nil, false, fmt.Errorf("encode overridden request body: %w", err)
	}
	return encoded.body, true, nil
}

func expandSetValue(value any, meta map[string]string, budget *int) (any, error) {
	switch typed := value.(type) {
	case string:
		return credentialmeta.Expand(typed, meta, nil, budget)
	case map[string]any:
		for name, item := range typed {
			expanded, err := expandSetValue(item, meta, budget)
			if err != nil {
				return nil, err
			}
			typed[name] = expanded
		}
	case []any:
		for i, item := range typed {
			expanded, err := expandSetValue(item, meta, budget)
			if err != nil {
				return nil, err
			}
			typed[i] = expanded
		}
	}
	return value, nil
}

func supports(clientProtocol protocol.Protocol, operation execution.Operation) bool {
	switch clientProtocol {
	case protocol.OpenAICompletions, protocol.Anthropic, protocol.Gemini:
		return operation == execution.OperationChatCompletion
	case protocol.OpenAIResponses:
		return operation == execution.OperationResponsesCreate
	case protocol.OpenAIImages:
		return operation == execution.OperationImagesGenerate
	case protocol.Rerank:
		return operation == execution.OperationRerank
	case protocol.Decisions, protocol.GeminiDecisions, protocol.OpenAIDecisions:
		return operation == execution.OperationDecisionsCreate
	case protocol.AudioSpeech:
		return operation == execution.OperationAudioSpeech
	case protocol.OpenAIEmbeddings, protocol.GeminiEmbeddings:
		return operation == execution.OperationEmbeddingsCreate
	default:
		return false
	}
}

func (entry compiledMatch) matches(clientProtocol protocol.Protocol, clientModel string) bool {
	if entry.clientProtocol != "" && entry.clientProtocol != clientProtocol {
		return false
	}
	if entry.model == "" {
		return true
	}
	if entry.leadingStar {
		if entry.trailingStar {
			return strings.Contains(clientModel, entry.model)
		}
		return strings.HasSuffix(clientModel, entry.model)
	}
	if entry.trailingStar {
		return strings.HasPrefix(clientModel, entry.model)
	}
	return clientModel == entry.model
}

func parsePointer(value string) ([]string, error) {
	if value == "" || value[0] != '/' {
		return nil, fmt.Errorf("must start with / and cannot target the document root")
	}
	if strings.Count(value, "/") > maxJSONDepth {
		return nil, fmt.Errorf("exceeds maximum path depth %d", maxJSONDepth)
	}
	rawSegments := strings.Split(value[1:], "/")
	segments := make([]string, len(rawSegments))
	for index, raw := range rawSegments {
		decoded, err := decodePointerSegment(raw)
		if err != nil {
			return nil, err
		}
		if decoded == "" {
			return nil, fmt.Errorf("contains an empty path segment")
		}
		segments[index] = decoded
		if decoded == "-" {
			return nil, fmt.Errorf("array element paths are not supported")
		}
		if _, err := strconv.ParseUint(decoded, 10, 64); err == nil {
			return nil, fmt.Errorf("array element paths are not supported")
		}
	}
	return segments, nil
}

func decodePointerSegment(value string) (string, error) {
	var result strings.Builder
	for index := 0; index < len(value); index++ {
		if value[index] != '~' {
			result.WriteByte(value[index])
			continue
		}
		if index+1 >= len(value) {
			return "", fmt.Errorf("contains an invalid ~ escape")
		}
		index++
		switch value[index] {
		case '0':
			result.WriteByte('~')
		case '1':
			result.WriteByte('/')
		default:
			return "", fmt.Errorf("contains an invalid ~ escape")
		}
	}
	return result.String(), nil
}

func forbiddenRootField(value string) bool {
	for _, field := range forbiddenRootFields {
		if strings.EqualFold(value, field) {
			return true
		}
	}
	return false
}

func (entry *rule) validateSetValue(value any, depth int) error {
	if depth > maxJSONDepth {
		return fmt.Errorf("set exceeds maximum JSON depth %d", maxJSONDepth)
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			if key == "" {
				return fmt.Errorf("set contains an empty object field name")
			}
			if err := entry.validateSetValue(nested, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for _, nested := range typed {
			if err := entry.validateSetValue(nested, depth+1); err != nil {
				return err
			}
		}
	case string:
		if strings.Contains(typed, credentialmeta.Prefix) {
			entry.usesMetadata = true
			return credentialmeta.Validate(typed)
		}
	case json.Number:
		if err := validateJSONNumber(typed); err != nil {
			return err
		}
	}
	return nil
}

func validateJSONNumber(value json.Number) error {
	literal := value.String()
	parsed, err := strconv.ParseFloat(literal, 64)
	if err != nil || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
		return fmt.Errorf("set contains a number outside the supported range")
	}
	if parsed == 0 && math.Signbit(parsed) {
		return fmt.Errorf("set contains a number that cannot round-trip through the management UI")
	}
	exact, ok := new(big.Rat).SetString(literal)
	if !ok {
		return fmt.Errorf("set contains an invalid number")
	}
	if exact.IsInt() {
		absolute := new(big.Int).Abs(exact.Num())
		if absolute.Cmp(big.NewInt(maxSafeInteger)) > 0 {
			return fmt.Errorf("set contains an integer outside the JSON safe range")
		}
	}
	roundTrip, ok := new(big.Rat).SetString(strconv.FormatFloat(parsed, 'g', -1, 64))
	if !ok || exact.Cmp(roundTrip) != 0 {
		return fmt.Errorf("set contains a number that cannot round-trip through the management UI")
	}
	return nil
}

func clonePointers(source [][]string) [][]string {
	cloned := make([][]string, len(source))
	for index, pointer := range source {
		cloned[index] = append([]string(nil), pointer...)
	}
	return cloned
}

func cloneObject(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	cloned := make(map[string]any, len(source))
	for key, value := range source {
		cloned[key] = cloneJSON(value)
	}
	return cloned
}

func cloneJSON(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneObject(typed)
	case []any:
		cloned := make([]any, len(typed))
		for index, nested := range typed {
			cloned[index] = cloneJSON(nested)
		}
		return cloned
	default:
		return value
	}
}

func decodeJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("multiple JSON values")
		}
		return err
	}
	return nil
}

package bifrost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/maximhq/bifrost/core/schemas"

	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
	"gpt-load/internal/usage"
)

type anthropicWireUsage struct {
	extractor dialect.UsageStreamSnapshotExtractor
	seen      bool
	invalid   bool
	lastUsage json.RawMessage
}

func captureAnthropicWireUsage(ctx *schemas.BifrostContext, prepared preparedAttempt) *anthropicWireUsage {
	if prepared.upstreamProtocol != protocol.Anthropic {
		return nil
	}
	// 只取每个事件随 SDK chunk 返回的原始响应，不缓冲整个回答。
	// 响应 hook 再启用 integration type，避免 SDK 分派时误清除兼容上游的捕获开关。
	ctx.SetValue(schemas.BifrostContextKeyAllowPerRequestRawOverride, true)
	ctx.SetValue(schemas.BifrostContextKeySendBackRawResponse, true)
	ctx.SetValue(anthropicUsageCaptureKey, true)
	return &anthropicWireUsage{extractor: dialect.NewAnthropic().NewUsageStreamSnapshotExtractor()}
}

// decodeAnthropicStreamEvents 按顺序拆出原始响应里的全部事件。Bifrost 会把没有单独产出
// chunk 的事件暂存到后续 chunk，流的最后一个 chunk 会用空行把暂存事件和自身事件拼在一起。
func decodeAnthropicStreamEvents(raw any) ([]json.RawMessage, bool) {
	body, ok := rawRequestJSON(raw)
	if !ok {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	var events []json.RawMessage
	for {
		var event json.RawMessage
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return events, len(events) > 0
		} else if err != nil {
			return nil, false
		}
		events = append(events, event)
	}
}

func (capture *anthropicWireUsage) observe(raw *any) {
	if capture == nil || raw == nil || *raw == nil {
		return
	}
	value := *raw
	*raw = nil // 原始回答不得进入后续客户端序列化或普通日志。
	capture.seen = true
	events, ok := decodeAnthropicStreamEvents(value)
	if !ok {
		capture.invalid = true
		return
	}
	for _, event := range events {
		capture.observeEvent(event)
	}
}

func (capture *anthropicWireUsage) observeEvent(body []byte) {
	if err := capture.extractor.Observe(body); err != nil {
		capture.invalid = true
	}
	// 证据只保留最后一次原始 usage 对象，不保留消息内容。
	var event struct {
		Usage   json.RawMessage `json:"usage"`
		Message struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		capture.invalid = true
		return
	}
	if len(event.Usage) > 0 && string(event.Usage) != "null" {
		capture.lastUsage = event.Usage
	} else if len(event.Message.Usage) > 0 && string(event.Message.Usage) != "null" {
		capture.lastUsage = event.Message.Usage
	}
}

func (capture *anthropicWireUsage) evidence() *execution.UsageEvidence {
	if capture == nil || !capture.seen {
		return nil
	}
	result := capture.extractor.Snapshot()
	if capture.invalid {
		result.Diagnostics.Add(usage.DiagnosticInvalidPayload)
	}
	return &execution.UsageEvidence{Normalized: result, Raw: append([]byte(nil), capture.lastUsage...)}
}

func (capture *anthropicWireUsage) discardErrorRaw(err *schemas.BifrostError) {
	if capture != nil && err != nil {
		err.ExtraFields.RawResponse = nil
	}
}

func (capture *anthropicWireUsage) applyResponses(target *schemas.ResponsesResponseUsage) error {
	evidence := capture.evidence()
	if target == nil || evidence == nil {
		return nil
	}
	tokens := evidence.Normalized.Tokens
	total, ok := usage.CheckedTotal(tokens)
	if !ok || total > int64(math.MaxInt) {
		return fmt.Errorf("Anthropic usage exceeds SDK token range")
	}
	target.InputTokens = int(total - tokens.Output)
	target.OutputTokens = int(tokens.Output)
	target.TotalTokens = int(total)
	if target.InputTokensDetails == nil {
		target.InputTokensDetails = &schemas.ResponsesResponseInputTokens{}
	}
	details := target.InputTokensDetails
	details.CachedReadTokens = int(tokens.CacheRead)
	details.CachedWriteTokens = int(tokens.CacheWrite5M + tokens.CacheWrite1H + tokens.CacheWriteUnknown)
	details.CachedWriteTokenDetails = &schemas.ChatCachedWriteTokenDetails{
		CachedWriteTokens5m: int(tokens.CacheWrite5M), CachedWriteTokens1h: int(tokens.CacheWrite1H),
	}
	return nil
}

// 在首个响应事件的同步 hook 中启用 message_delta，既保留后续用量事件，
// 又不触发 SDK 请求分派阶段按供应商名单清除 raw capture 和 URL 的行为。
// 此标记只由已确定上游协议为 Anthropic 的流式尝试设置。
type anthropicUsageContextKey struct{}

var anthropicUsageCaptureKey anthropicUsageContextKey

type anthropicUsageStreamHook struct{}

func (anthropicUsageStreamHook) GetName() string { return "gpt-load-anthropic-usage" }
func (anthropicUsageStreamHook) Cleanup() error  { return nil }
func (anthropicUsageStreamHook) PreRequestHook(_ *schemas.BifrostContext, _ *schemas.BifrostRequest) error {
	return nil
}
func (anthropicUsageStreamHook) PreLLMHook(_ *schemas.BifrostContext, req *schemas.BifrostRequest) (*schemas.BifrostRequest, *schemas.LLMPluginShortCircuit, error) {
	return req, nil, nil
}
func (anthropicUsageStreamHook) PostLLMHook(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse, err *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError, error) {
	if enabled, _ := ctx.Value(anthropicUsageCaptureKey).(bool); enabled && resp != nil && resp.ResponsesStreamResponse != nil {
		ctx.Root().SetValue(schemas.BifrostContextKeyIntegrationType, "anthropic")
	}
	return resp, err, nil
}

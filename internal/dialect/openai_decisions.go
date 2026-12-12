package dialect

import (
	"fmt"

	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
	"gpt-load/internal/usage"
)

const openAIDecisionsPath = "/v1/decisions"

// OpenAIDecisions 实现 OpenAI 兼容的 Decisions 协议（POST /v1/decisions）。
// 网关只读取并改写 model，请求体其余字段原样透传，由上游校验。
type OpenAIDecisions struct{}

var (
	_ Dialect        = (*OpenAIDecisions)(nil)
	_ ModelRewriter  = (*OpenAIDecisions)(nil)
	_ UsageExtractor = (*OpenAIDecisions)(nil)
)

func NewOpenAIDecisions() *OpenAIDecisions { return &OpenAIDecisions{} }

func (*OpenAIDecisions) Protocol() protocol.Protocol { return protocol.OpenAIDecisions }

func (d *OpenAIDecisions) InspectRequest(request *ParsedRequest) (RequestMetadata, error) {
	metadata, err := inspectDecisionsRequest(request, d.Protocol(), openAIDecisionsPath)
	if err != nil {
		return RequestMetadata{}, err
	}
	// Azure OpenAI 渠道与其他路由一致声明为转换路由，由云 provider 直接透传。
	metadata.RouteRequirement = execution.RouteRequirementAny
	return metadata, nil
}

func (d *OpenAIDecisions) RewriteRequestModel(request *ParsedRequest, model string) (*ParsedRequest, error) {
	return rewriteDecisionsRequestModel(d, request, model)
}

func (*OpenAIDecisions) RewriteResponseModel(body []byte, model string) ([]byte, error) {
	return rewriteDecisionsResponseModel(body, model)
}

func (*OpenAIDecisions) ExtractUsage(body []byte) (usage.Result, error) {
	root, err := decodeJSONObject(body)
	if err != nil {
		return usage.Result{}, fmt.Errorf("decode OpenAI Decisions usage response")
	}
	patch, _ := openAITokenUsagePatch(root, "input_tokens", "output_tokens")
	// 延续决策协议的完整性约束，计数无效或总量矛盾时不据此估价。
	if !usageIntegerUsable(patch.Diagnostics) || patch.Diagnostics.Has(usage.DiagnosticInconsistentTotal) {
		return usage.Result{State: usage.StateMissing, Diagnostics: patch.Diagnostics}, nil
	}
	patch.Final = patch.UncachedInput != nil && patch.Output != nil
	var accumulator usage.Accumulator
	if err := accumulator.ReplaceSnapshot(patch); err != nil {
		return usage.Result{}, fmt.Errorf("normalize OpenAI Decisions usage response")
	}
	result, _ := accumulator.Finalize(true)
	return result, nil
}

func (*OpenAIDecisions) NewUsageStreamExtractor() UsageStreamExtractor {
	return &decisionsUnsupportedStreamUsage{}
}

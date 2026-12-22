package bifrost

import (
	"strings"

	"github.com/maximhq/bifrost/core/schemas"
)

func init() {
	schemas.SetCapabilityResolver(resolveBuiltinModelCapabilities)
}

func resolveBuiltinModelCapabilities(provider schemas.ModelProvider, model string) *schemas.ModelCapabilities {
	if provider != schemas.Vertex && provider != schemas.Gemini {
		return nil
	}
	if !isGeminiHeliumModel(model) {
		return nil
	}
	supportsReasoning := true
	supportsBudget := false
	return &schemas.ModelCapabilities{
		SupportsReasoning:       &supportsReasoning,
		SupportsReasoningEffort: &supportsReasoning,
		SupportsReasoningBudget: &supportsBudget,
		ReasoningEffortLevels: []string{
			schemas.ReasoningEffortMinimal,
			schemas.ReasoningEffortLow,
			schemas.ReasoningEffortMedium,
			schemas.ReasoningEffortHigh,
		},
	}
}

func isGeminiHeliumModel(model string) bool {
	normalized := strings.ToLower(strings.TrimSpace(model))
	for _, prefix := range []string{
		"publishers/google/models/",
		"google/",
		"models/",
	} {
		normalized = strings.TrimPrefix(normalized, prefix)
	}
	if normalized == "gemini-helium" {
		return true
	}
	return strings.HasPrefix(normalized, "gemini-helium-") ||
		strings.HasPrefix(normalized, "gemini-helium@")
}

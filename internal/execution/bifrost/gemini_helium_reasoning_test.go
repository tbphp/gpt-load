package bifrost

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/maximhq/bifrost/core/providers/openai"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"

	"gpt-load/internal/channel"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

func TestGeminiHeliumCapabilityResolverMatchesUnversionedIDs(t *testing.T) {
	t.Parallel()

	for _, model := range []string{
		"gemini-helium",
		"google/gemini-helium",
		"publishers/google/models/gemini-helium",
		"gemini-helium@001",
	} {
		caps := schemas.ResolveModelCaps(schemas.Vertex, model)
		if !caps.SupportsReasoning(false) {
			t.Fatalf("%s: SupportsReasoning = false, want true", model)
		}
		if !caps.SupportsReasoningEffort(false) {
			t.Fatalf("%s: SupportsReasoningEffort = false, want true", model)
		}
		if caps.SupportsReasoningBudget(true) {
			t.Fatalf("%s: SupportsReasoningBudget = true, want false", model)
		}
		if got := caps.NormalizeReasoningEffort("minimal", nil); got != "minimal" {
			t.Fatalf("%s: NormalizeReasoningEffort(minimal) = %q, want minimal", model, got)
		}
	}

	if got := schemas.CapabilitiesFor(schemas.OpenAI, "gemini-helium"); got != nil {
		t.Fatalf("CapabilitiesFor(OpenAI, gemini-helium) = %#v, want nil", got)
	}
}

func TestVertexGeminiHeliumPreservesConvertedReasoningAsThinkingLevel(t *testing.T) {
	t.Parallel()

	spec := execution.AttemptSpec{
		RouteMode:      execution.RouteConverted,
		ChannelID:      string(channel.GoogleVertex),
		ClientProtocol: protocol.OpenAICompletions,
		Operation:      execution.OperationChatCompletion,
		UpstreamModel:  "gemini-helium",
		Body:           []byte(`{"model":"gemini-flash-lite-latest","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"minimal","max_tokens":1600}`),
	}

	var openAIReq openai.OpenAIChatRequest
	if err := json.Unmarshal(spec.Body, &openAIReq); err != nil {
		t.Fatal(err)
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx.Cancel()
	bifrostReq := openAIReq.ToBifrostChatRequest(ctx)
	bifrostReq.Provider = schemas.Vertex
	bifrostReq.Model = spec.UpstreamModel

	wireBody, sdkErr := providerUtils.CheckContextAndGetRequestBody(ctx, bifrostReq, func() (*gemini.GeminiGenerationRequest, error) {
		return gemini.ToGeminiChatCompletionRequestWithImageURLSchemes(ctx, bifrostReq, "http", "https", "gs")
	})
	if sdkErr != nil {
		t.Fatalf("CheckContextAndGetRequestBody() error = %v", sdkErr)
	}

	applied := inspectWireAppliedReasoning(wireBody)
	if applied == nil || applied.Effort != "minimal" || applied.BudgetTokens != nil {
		t.Fatalf("applied reasoning = %#v, want effort=minimal without budget; wire=%s", applied, wireBody)
	}

	// Responses and Anthropic converted paths must also emit thinkingLevel without thinkingBudget.
	for _, tc := range []struct {
		name     string
		protocol protocol.Protocol
		op       execution.Operation
		body     string
		want     string
	}{
		{
			name:     "openai-responses effort",
			protocol: protocol.OpenAIResponses,
			op:       execution.OperationResponsesCreate,
			body:     `{"model":"public","input":[{"role":"user","content":"hi"}],"reasoning":{"effort":"low"}}`,
			want:     "low",
		},
		{
			name:     "anthropic thinking budget converts to level",
			protocol: protocol.Anthropic,
			op:       execution.OperationChatCompletion,
			body:     `{"model":"public","max_tokens":1024,"thinking":{"type":"enabled","budget_tokens":512},"messages":[{"role":"user","content":"hi"}]}`,
			want:     "low",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req, err := buildConvertedResponsesRequest(execution.AttemptSpec{
				RouteMode:      execution.RouteConverted,
				ChannelID:      string(channel.GoogleVertex),
				ClientProtocol: tc.protocol,
				Operation:      tc.op,
				UpstreamModel:  "gemini-helium",
				Body:           []byte(tc.body),
			}, schemas.Vertex)
			if err != nil {
				t.Fatalf("buildConvertedResponsesRequest() error = %v", err)
			}
			rCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
			defer rCtx.Cancel()
			rWire, rErr := providerUtils.CheckContextAndGetRequestBody(rCtx, req, func() (*gemini.GeminiGenerationRequest, error) {
				return gemini.ToGeminiResponsesRequestWithImageURLSchemes(rCtx, req, "http", "https", "gs")
			})
			if rErr != nil {
				t.Fatalf("ToGeminiResponsesRequestWithImageURLSchemes() error = %v", rErr)
			}
			gotApplied := inspectWireAppliedReasoning(rWire)
			if gotApplied == nil || gotApplied.Effort != tc.want || gotApplied.BudgetTokens != nil {
				t.Fatalf("applied reasoning = %#v, want effort=%q without budget; wire=%s", gotApplied, tc.want, rWire)
			}
		})
	}
}

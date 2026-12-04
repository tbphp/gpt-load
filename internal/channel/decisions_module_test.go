package channel

import (
	"testing"

	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

func TestDecisionsNativeCapabilitiesAreExplicit(t *testing.T) {
	registry := NewRegistry()
	for _, channelID := range []ID{Jev, OpenRouter} {
		target, err := registry.Resolve(channelID, nil)
		if err != nil {
			t.Fatalf("Resolve(%q) error = %v", channelID, err)
		}
		for _, operation := range []execution.Operation{execution.OperationDecisionsCreate, execution.OperationProbe} {
			if mode, ok := target.Mode(protocol.Decisions, operation); !ok || mode != RouteNative {
				t.Fatalf("%s %s mode = %q, %t", channelID, operation, mode, ok)
			}
		}
	}
	jev, err := registry.Resolve(Jev, nil)
	if err != nil {
		t.Fatalf("Resolve(Jev) error = %v", err)
	}
	if mode, ok := jev.Mode(protocol.Decisions, execution.OperationListModels); !ok || mode != RouteNative {
		t.Fatalf("Jev ListModels mode = %q, %t", mode, ok)
	}
	openRouter, err := registry.Resolve(OpenRouter, nil)
	if err != nil {
		t.Fatalf("Resolve(OpenRouter) error = %v", err)
	}
	if _, ok := openRouter.Mode(protocol.Decisions, execution.OperationListModels); ok {
		t.Fatal("OpenRouter unexpectedly exposes Decisions model discovery")
	}
	descriptor, ok := registry.Get(Jev)
	if !ok || !descriptor.Capabilities.ModelDiscovery {
		t.Fatalf("Jev model discovery capability = %#v, %t", descriptor.Capabilities, ok)
	}
	baseURL, ok := registry.FixedBaseURL(Jev)
	if jev.ProviderKind != ProviderJev || !ok || baseURL != "https://api.typesafe.ai/v1" {
		t.Fatalf("Jev provider = %q base URL = %q, %t", jev.ProviderKind, baseURL, ok)
	}
}

func TestGeminiDecisionsNativeRouteIsLimitedToGemini(t *testing.T) {
	registry := NewRegistry()
	for _, descriptor := range registry.List() {
		definition, ok := registry.lookup(descriptor.ID)
		if !ok {
			t.Fatalf("lookup(%q) missing", descriptor.ID)
		}
		for _, operation := range []execution.Operation{execution.OperationDecisionsCreate, execution.OperationProbe} {
			mode, ok := definition.modes[protocol.GeminiDecisions][operation]
			if descriptor.ID == Gemini {
				if !ok || mode != RouteNative {
					t.Errorf("Gemini gemini-decisions %q route = %q, %t; want native", operation, mode, ok)
				}
				continue
			}
			if ok {
				t.Errorf("%q unexpectedly advertises gemini-decisions %q route %q", descriptor.ID, operation, mode)
			}
		}
		if _, ok := definition.modes[protocol.GeminiDecisions][execution.OperationListModels]; ok {
			t.Errorf("%q unexpectedly advertises gemini-decisions model listing", descriptor.ID)
		}
	}
	for _, operation := range []execution.Operation{execution.OperationDecisionsCreate, execution.OperationProbe} {
		if !validProtocolOperation(protocol.GeminiDecisions, operation) {
			t.Errorf("gemini-decisions/%s must be valid", operation)
		}
	}
	for _, operation := range []execution.Operation{
		execution.OperationChatCompletion,
		execution.OperationListModels,
		execution.OperationEmbeddingsCreate,
	} {
		if validProtocolOperation(protocol.GeminiDecisions, operation) {
			t.Errorf("gemini-decisions/%s must be invalid", operation)
		}
	}
	if validProtocolOperation(protocol.Gemini, execution.OperationDecisionsCreate) {
		t.Fatal("gemini accepted decisions_create")
	}
}

func TestOpenAIDecisionsRouteIsLimitedToSupportedChannels(t *testing.T) {
	registry := NewRegistry()
	for _, descriptor := range registry.List() {
		definition, ok := registry.lookup(descriptor.ID)
		if !ok {
			t.Fatalf("lookup(%q) missing", descriptor.ID)
		}
		for _, operation := range []execution.Operation{execution.OperationDecisionsCreate, execution.OperationProbe} {
			mode, ok := definition.modes[protocol.OpenAIDecisions][operation]
			switch descriptor.ID {
			case OpenAI, OpenAICompatible:
				if !ok || mode != RouteNative {
					t.Errorf("%q openai-decisions %q route = %q, %t; want native", descriptor.ID, operation, mode, ok)
				}
			case AzureOpenAI:
				// Azure 与其他路由一致经云 provider 执行，Decisions 与探测均声明为转换路由，
				// 避免原生探测抢占分组默认验证协议。
				if !ok || mode != RouteConverted {
					t.Errorf("%q openai-decisions %q route = %q, %t; want converted", descriptor.ID, operation, mode, ok)
				}
			default:
				if ok {
					t.Errorf("%q unexpectedly advertises openai-decisions %q route %q", descriptor.ID, operation, mode)
				}
			}
		}
		if _, ok := definition.modes[protocol.OpenAIDecisions][execution.OperationListModels]; ok {
			t.Errorf("%q unexpectedly advertises openai-decisions model listing", descriptor.ID)
		}
	}
	for _, operation := range []execution.Operation{execution.OperationDecisionsCreate, execution.OperationProbe} {
		if !validProtocolOperation(protocol.OpenAIDecisions, operation) {
			t.Errorf("openai-decisions/%s must be valid", operation)
		}
	}
	for _, operation := range []execution.Operation{
		execution.OperationChatCompletion,
		execution.OperationListModels,
		execution.OperationEmbeddingsCreate,
	} {
		if validProtocolOperation(protocol.OpenAIDecisions, operation) {
			t.Errorf("openai-decisions/%s must be invalid", operation)
		}
	}
	if validProtocolOperation(protocol.OpenAICompletions, execution.OperationDecisionsCreate) {
		t.Fatal("openai-completions accepted decisions_create")
	}
}

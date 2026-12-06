package channel

import (
	"encoding/json"
	"testing"

	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

func TestIteraComputePresetResolvesNativeGatewayRoutes(t *testing.T) {
	registry := NewRegistry()
	descriptor, ok := registry.Get(IteraCompute)
	if !ok {
		t.Fatal("Get(iteracompute) missing")
	}
	if descriptor.Connection.Type != "api_key" || descriptor.Connection.CredentialInput != "batch_text" {
		t.Fatalf("unexpected connection contract: %+v", descriptor.Connection)
	}
	if descriptor.Icon != "iteracompute" || descriptor.Mark != "IC" {
		t.Fatalf("unexpected branding metadata: icon=%q mark=%q", descriptor.Icon, descriptor.Mark)
	}
	for _, route := range descriptor.Routes {
		if route.RouteMode != RouteNative {
			t.Errorf("unexpected conversion route: %+v", route)
		}
	}

	for _, override := range []string{"", "https://relay.example/iteracompute"} {
		params := json.RawMessage(`{}`)
		wantURL := "https://api.iteracompute.com"
		if override != "" {
			params = json.RawMessage(`{"base_url":"` + override + `/"}`)
			wantURL = override
		}
		target, err := registry.Resolve(IteraCompute, params)
		if err != nil {
			t.Fatal(err)
		}
		if target.ProviderKind != ProviderMultiProtocolGateway || string(target.TargetConfig) != `{"base_url":"`+wantURL+`"}` {
			t.Fatalf("unexpected gateway target: %+v", target)
		}
		for _, p := range []protocol.Protocol{protocol.OpenAICompletions, protocol.OpenAIResponses, protocol.Anthropic} {
			operation := execution.OperationChatCompletion
			if p == protocol.OpenAIResponses {
				operation = execution.OperationResponsesCreate
			}
			if mode, ok := target.Mode(p, operation); !ok || mode != RouteNative {
				t.Errorf("%s must use a native route, got %s / %t", p, mode, ok)
			}
			if mode, ok := target.Mode(p, execution.OperationProbe); !ok || mode != RouteNative {
				t.Errorf("%s probe must use a native route, got %s / %t", p, mode, ok)
			}
		}
		for _, operation := range []execution.Operation{execution.OperationImagesGenerate, execution.OperationImagesEdit} {
			if mode, ok := target.Mode(protocol.OpenAIImages, operation); !ok || mode != RouteNative {
				t.Errorf("OpenAI Images %s must use a native route, got %s / %t", operation, mode, ok)
			}
		}
		if handling := target.ResponsesStoreHandling(protocol.OpenAIResponses, execution.OperationResponsesCreate); handling != ResponsesStoreHandlingStateless {
			t.Errorf("Responses store handling = %q, want stateless", handling)
		}
		if _, ok := target.Mode(protocol.Gemini, execution.OperationChatCompletion); ok {
			t.Error("Gemini must not be advertised without native Gemini path support")
		}
		if _, ok := target.Mode(protocol.OpenAIResponses, execution.OperationResponsesRetrieve); ok {
			t.Error("Responses lifecycle operations must not be advertised")
		}
		if _, ok := target.Mode(protocol.OpenAIEmbeddings, execution.OperationEmbeddingsCreate); ok {
			t.Error("Embeddings must not be advertised")
		}
	}
}

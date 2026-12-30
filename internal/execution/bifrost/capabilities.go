package bifrost

import (
	"fmt"

	"gpt-load/internal/channel"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

// ValidateRouteCapability reports whether the Bifrost-backed implementation
// can execute one fixed route shape. Channel modules choose a subset of this
// implementation bound; this method does not make product routing decisions.
func (manager *RuntimeManager) ValidateRouteCapability(
	providerKind channel.ProviderKind,
	route channel.RouteDescriptor,
) error {
	if manager == nil {
		return fmt.Errorf("runtime manager is unavailable")
	}
	if _, sdkBacked := sdkProviderSpecFor(providerKind); !sdkBacked &&
		!openAICompatibleBase(providerKind) && providerKind != channel.ProviderMultiProtocolGateway &&
		providerKind != channel.ProviderJev && providerKind != channel.ProviderCline {
		return fmt.Errorf("provider is not implemented by Bifrost")
	}
	if route.RouteMode == execution.RouteConverted {
		if convertedRouteImplemented(providerKind, route.ClientProtocol, route.Operation) {
			return nil
		}
		return fmt.Errorf("converted route is not implemented")
	}
	if route.RouteMode != execution.RouteNative || !nativeRouteImplemented(providerKind, route.ClientProtocol, route.Operation) {
		return fmt.Errorf("native route is not implemented")
	}
	return nil
}

func convertedRouteImplemented(providerKind channel.ProviderKind, clientProtocol protocol.Protocol, operation execution.Operation) bool {
	// Azure 按转换路由声明，创建和探测都由云 provider 原样转发。
	if clientProtocol == protocol.OpenAIDecisions {
		return providerKind == channel.ProviderAzureOpenAI &&
			(operation == execution.OperationDecisionsCreate || operation == execution.OperationProbe)
	}
	switch operation {
	case execution.OperationImagesGenerate:
		return providerKind == channel.ProviderGemini && clientProtocol == protocol.OpenAIImages
	case execution.OperationEmbeddingsCreate:
		// Azure 与其他路由一致经 Bifrost 云 provider 执行，请求体按 OpenAI Embeddings 原样转发。
		return (providerKind == channel.ProviderGemini || providerKind == channel.ProviderGoogleVertex ||
			providerKind == channel.ProviderAzureOpenAI) &&
			clientProtocol == protocol.OpenAIEmbeddings
	case execution.OperationListModels:
		return clientProtocol != protocol.OpenAIResponses && clientProtocol != protocol.Rerank &&
			clientProtocol != protocol.Decisions && clientProtocol.Valid()
	case execution.OperationProbe:
		return clientProtocol != protocol.Rerank && clientProtocol.Valid()
	case execution.OperationChatCompletion:
		return clientProtocol == protocol.OpenAICompletions ||
			clientProtocol == protocol.Anthropic ||
			clientProtocol == protocol.Gemini
	case execution.OperationResponsesCreate:
		return clientProtocol == protocol.OpenAIResponses
	case execution.OperationResponsesInputTokens:
		return clientProtocol == protocol.OpenAIResponses
	case execution.OperationCountTokens:
		return clientProtocol == protocol.Anthropic || clientProtocol == protocol.Gemini
	default:
		return false
	}
}

func nativeRouteImplemented(
	providerKind channel.ProviderKind,
	clientProtocol protocol.Protocol,
	operation execution.Operation,
) bool {
	if clientProtocol == protocol.AudioTranscription {
		return (providerKind == channel.ProviderOpenAI || providerKind == channel.ProviderOpenAICompatible) && operation == execution.OperationAudioTranscription
	}
	if clientProtocol == protocol.OpenAIDecisions {
		return (providerKind == channel.ProviderOpenAI || providerKind == channel.ProviderOpenAICompatible) &&
			(operation == execution.OperationDecisionsCreate || operation == execution.OperationProbe)
	}
	if clientProtocol == protocol.Decisions {
		if providerKind == channel.ProviderJev && operation == execution.OperationListModels {
			return true
		}
		return (providerKind == channel.ProviderJev || providerKind == channel.ProviderOpenRouter) &&
			(operation == execution.OperationDecisionsCreate || operation == execution.OperationProbe)
	}
	if clientProtocol == protocol.Rerank {
		return (providerKind == channel.ProviderOpenAICompatible || providerKind == channel.ProviderMultiProtocolGateway) && (operation == execution.OperationRerank || operation == execution.OperationProbe)
	}
	switch providerKind {
	case channel.ProviderCline:
		return clientProtocol == protocol.OpenAICompletions && standardProtocolOperation(clientProtocol, operation)
	case channel.ProviderOpenAI:
		if clientProtocol == protocol.AudioSpeech {
			return operation == execution.OperationAudioSpeech
		}
		if clientProtocol == protocol.OpenAIEmbeddings {
			return operation == execution.OperationEmbeddingsCreate || operation == execution.OperationProbe
		}
		if clientProtocol == protocol.OpenAIImages {
			return operation == execution.OperationImagesGenerate || operation == execution.OperationImagesEdit
		}
		return nativeOpenAIProtocolOperation(clientProtocol, operation, true)
	case channel.ProviderAnthropic:
		return clientProtocol == protocol.Anthropic && standardProtocolOperation(clientProtocol, operation)
	case channel.ProviderGemini:
		if clientProtocol == protocol.GeminiEmbeddings {
			return operation == execution.OperationEmbeddingsCreate || operation == execution.OperationProbe
		}
		if clientProtocol == protocol.GeminiDecisions {
			return operation == execution.OperationDecisionsCreate || operation == execution.OperationProbe
		}
		return clientProtocol == protocol.Gemini && standardProtocolOperation(clientProtocol, operation)
	case channel.ProviderMultiProtocolGateway:
		switch clientProtocol {
		case protocol.OpenAICompletions:
			return operation == execution.OperationChatCompletion ||
				operation == execution.OperationListModels ||
				operation == execution.OperationProbe
		case protocol.OpenAIResponses:
			return operation == execution.OperationResponsesCreate ||
				operation == execution.OperationProbe ||
				operation == execution.OperationWebSearch ||
				nativeResponsesLifecycleOperation(operation)
		case protocol.OpenAIImages:
			return operation == execution.OperationImagesGenerate ||
				operation == execution.OperationImagesEdit
		case protocol.OpenAIEmbeddings, protocol.GeminiEmbeddings:
			return operation == execution.OperationEmbeddingsCreate ||
				operation == execution.OperationProbe
		case protocol.Anthropic, protocol.Gemini:
			return operation == execution.OperationChatCompletion ||
				operation == execution.OperationProbe ||
				operation == execution.OperationCountTokens ||
				operation == execution.OperationListModels
		default:
			return false
		}
	case channel.ProviderOpenAICompatible:
		if clientProtocol == protocol.Mistral {
			return mistralNativeOperation(operation)
		}
		if clientProtocol == protocol.AudioSpeech {
			return operation == execution.OperationAudioSpeech
		}
		if clientProtocol == protocol.OpenAIEmbeddings {
			return operation == execution.OperationEmbeddingsCreate || operation == execution.OperationProbe
		}
		if clientProtocol == protocol.OpenAIImages {
			return operation == execution.OperationImagesGenerate || operation == execution.OperationImagesEdit
		}
		return clientProtocol == protocol.OpenAICompletions && standardProtocolOperation(clientProtocol, operation)
	case channel.ProviderDeepSeek, channel.ProviderAlibaba:
		switch clientProtocol {
		case protocol.OpenAICompletions, protocol.OpenAIResponses:
			return standardProtocolOperation(clientProtocol, operation)
		case protocol.Anthropic:
			return operation == execution.OperationChatCompletion || operation == execution.OperationProbe
		default:
			return false
		}
	case channel.ProviderOpenRouter:
		if clientProtocol == protocol.AudioSpeech {
			return operation == execution.OperationAudioSpeech
		}
		if clientProtocol == protocol.OpenAIEmbeddings {
			return operation == execution.OperationEmbeddingsCreate || operation == execution.OperationProbe
		}
		return nativeOpenAIProtocolOperation(clientProtocol, operation, false)
	case channel.ProviderXAI:
		return nativeOpenAIProtocolOperation(clientProtocol, operation, false)
	case channel.ProviderGroq:
		return clientProtocol == protocol.OpenAICompletions && standardProtocolOperation(clientProtocol, operation)
	case channel.ProviderGoogleVertex:
		if clientProtocol == protocol.GeminiEmbeddings {
			return operation == execution.OperationEmbeddingsCreate || operation == execution.OperationProbe
		}
		return clientProtocol == protocol.Gemini &&
			(operation == execution.OperationChatCompletion || operation == execution.OperationProbe)
	default:
		return false
	}
}

func mistralNativeOperation(operation execution.Operation) bool {
	switch operation {
	case execution.OperationMistralOCR,
		execution.OperationMistralFIM,
		execution.OperationMistralAudioTranscription,
		execution.OperationMistralModeration,
		execution.OperationMistralChatModeration,
		execution.OperationMistralClassification,
		execution.OperationMistralVoices,
		execution.OperationMistralRealtimeTranscription:
		return true
	default:
		return false
	}
}

func nativeOpenAIProtocolOperation(
	clientProtocol protocol.Protocol,
	operation execution.Operation,
	responsesLifecycle bool,
) bool {
	if standardProtocolOperation(clientProtocol, operation) {
		return clientProtocol == protocol.OpenAICompletions || clientProtocol == protocol.OpenAIResponses
	}
	return responsesLifecycle && clientProtocol == protocol.OpenAIResponses && nativeResponsesLifecycleOperation(operation)
}

func nativeResponsesLifecycleOperation(operation execution.Operation) bool {
	switch operation {
	case execution.OperationResponsesRetrieve,
		execution.OperationResponsesDelete,
		execution.OperationResponsesCancel,
		execution.OperationResponsesInputItems,
		execution.OperationResponsesCompact,
		execution.OperationResponsesInputTokens,
		execution.OperationResponsesPassthrough:
		return true
	default:
		return false
	}
}

func standardProtocolOperation(clientProtocol protocol.Protocol, operation execution.Operation) bool {
	switch clientProtocol {
	case protocol.OpenAICompletions, protocol.Anthropic, protocol.Gemini:
		return operation == execution.OperationChatCompletion ||
			((clientProtocol == protocol.Anthropic || clientProtocol == protocol.Gemini) && operation == execution.OperationCountTokens) ||
			operation == execution.OperationListModels ||
			operation == execution.OperationProbe
	case protocol.OpenAIResponses:
		return operation == execution.OperationResponsesCreate ||
			operation == execution.OperationProbe
	default:
		return false
	}
}

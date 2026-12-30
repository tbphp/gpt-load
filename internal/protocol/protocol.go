// Package protocol defines protocol identifiers shared by runtime domains.
package protocol

type Protocol string

const (
	OpenAICompletions Protocol = "openai-completions"
	OpenAIResponses   Protocol = "openai-responses"
	OpenAIImages      Protocol = "openai-images"
	OpenAIEmbeddings  Protocol = "openai-embeddings"
	// OpenAIDecisions 表示 OpenAI 兼容的 Decisions（POST /v1/decisions），
	// 仅读取并改写 model 字段，请求与响应原样透传。
	OpenAIDecisions  Protocol = "openai-decisions"
	CodexLive        Protocol = "codex-live"
	Rerank           Protocol = "rerank"
	Decisions        Protocol = "decisions"
	Anthropic        Protocol = "anthropic"
	Gemini           Protocol = "gemini"
	GeminiEmbeddings Protocol = "gemini-embeddings"
	// GeminiDecisions 表示 Google Gemini 原生 Decisions（POST /v1beta/decisions），
	// 与 Jev 格式的 Decisions 是两套请求格式。
	GeminiDecisions Protocol = "gemini-decisions"
	// AudioSpeech 表示各渠道的 POST /v1/audio/speech。网关读取模型与原生流式开关，
	// 保留渠道原生的请求和响应格式。
	AudioSpeech Protocol = "audio-speech"
	// AudioTranscription 表示兼容渠道的 POST /v1/audio/transcriptions。
	AudioTranscription Protocol = "audio-transcription"
	// Mistral is the native surface for Mistral-only HTTP APIs. Chat,
	// embeddings, and speech stay on the shared protocols.
	Mistral Protocol = "mistral"
)

func (p Protocol) Valid() bool {
	switch p {
	case OpenAICompletions, OpenAIResponses, OpenAIImages, OpenAIEmbeddings, OpenAIDecisions, CodexLive, Rerank, Decisions,
		AudioSpeech, AudioTranscription, Anthropic, Gemini, GeminiEmbeddings, GeminiDecisions, Mistral:
		return true
	default:
		return false
	}
}

func (p Protocol) DataPlaneEnabled() bool {
	switch p {
	case OpenAICompletions, OpenAIResponses, OpenAIImages, OpenAIEmbeddings, OpenAIDecisions, CodexLive, Rerank, Decisions,
		AudioSpeech, AudioTranscription, Anthropic, Gemini, GeminiEmbeddings, GeminiDecisions, Mistral:
		return true
	default:
		return false
	}
}

func (p Protocol) SupportsModelOptionalRequests() bool {
	return p == OpenAIResponses
}

func DataPlaneProtocols() []Protocol {
	return []Protocol{
		OpenAICompletions,
		OpenAIResponses,
		OpenAIImages,
		OpenAIEmbeddings,
		OpenAIDecisions,
		CodexLive,
		Rerank,
		Decisions,
		AudioSpeech,
		AudioTranscription,
		Anthropic,
		Gemini,
		GeminiEmbeddings,
		GeminiDecisions,
		Mistral,
	}
}

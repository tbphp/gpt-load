package dialect

import (
	"fmt"
	"net/http"

	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

const audioTranscriptionPath = "/v1/audio/transcriptions"

// AudioTranscription 处理一次性文件转写。实时 WebSocket 仍由 Mistral 处理。
type AudioTranscription struct{}

func NewAudioTranscription() *AudioTranscription { return &AudioTranscription{} }

func (*AudioTranscription) Protocol() protocol.Protocol { return protocol.AudioTranscription }

func (*AudioTranscription) InspectRequest(request *ParsedRequest) (RequestMetadata, error) {
	if request == nil || request.Method != http.MethodPost || request.Path != audioTranscriptionPath {
		return RequestMetadata{}, fmt.Errorf("audio transcription requires POST %s", audioTranscriptionPath)
	}
	// 与原路由共用 multipart 和 JSON 解析规则，包括 Mistral 的文件 URL 请求。
	model, stream, err := inspectMistralBody(request, execution.OperationAudioTranscription)
	if err != nil {
		return RequestMetadata{}, fmt.Errorf("decode audio transcription: %w", err)
	}
	if model == "" {
		return RequestMetadata{}, fmt.Errorf("audio transcription model is required")
	}
	if stream {
		return RequestMetadata{}, fmt.Errorf("streaming audio transcription is not supported")
	}
	return RequestMetadata{Model: &model, Operation: execution.OperationAudioTranscription, RouteRequirement: execution.RouteRequirementNative}, nil
}

func (d *AudioTranscription) RewriteRequestModel(request *ParsedRequest, model string) (*ParsedRequest, error) {
	if err := validateModelRewriteTarget(model, false); err != nil {
		return nil, err
	}
	if _, err := d.InspectRequest(request); err != nil {
		return nil, err
	}
	return rewriteMultipartOrJSONModel(request, model, d.Protocol())
}

func (*AudioTranscription) RewriteResponseModel(body []byte, model string) ([]byte, error) {
	return rewriteOptionalResponseModel(body, model)
}

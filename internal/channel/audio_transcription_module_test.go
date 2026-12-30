package channel

import (
	"testing"

	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
)

func TestTranscriptionRoutes(t *testing.T) {
	registry := NewRegistry()
	for _, ch := range registry.List() {
		definition, ok := registry.lookup(ch.ID)
		if !ok {
			t.Fatal(ch.ID)
		}
		mode, exists := definition.modes[protocol.AudioTranscription][execution.OperationAudioTranscription]
		want := ch.ID == OpenAICompatible || ch.ID == OpenAI || ch.ID == Mistral
		if exists != want || (exists && mode != RouteNative) {
			t.Errorf("%q: transcription route = %q, %t, want native: %t", ch.ID, mode, exists, want)
		}
	}
}

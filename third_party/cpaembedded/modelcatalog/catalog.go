// Package modelcatalog shares pinned Codex capabilities without exposing CPA types.
package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"slices"
)

const SourceCommit = "b30df53b3983d148b88c6cd3e35437ba1f5ea1ee"
const SHA256 = "5b43175424a94e30a9335a73b15e3c2009c2433a3c117024f92f6e121ce64138"

//go:embed codex.json
var snapshot []byte

func JSON() []byte { return append([]byte(nil), snapshot...) }

type capability struct {
	ID       string `json:"id"`
	Updates  bool   `json:"support_configuration_update"`
	Thinking struct {
		Modes []string `json:"modes"`
	} `json:"thinking"`
}

var capabilities = func() map[string]capability {
	var models []capability
	if err := json.Unmarshal(snapshot, &models); err != nil {
		panic(err)
	}
	result := make(map[string]capability, len(models))
	for _, m := range models {
		result[m.ID] = m
	}
	return result
}()

func SupportsReasoningUpdates(model string) bool { return capabilities[model].Updates }

func SupportsPersistent(model string) bool {
	return slices.Contains(capabilities[model].Thinking.Modes, "persistent")
}

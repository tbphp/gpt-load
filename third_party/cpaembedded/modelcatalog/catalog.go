// Package modelcatalog shares pinned Codex capabilities without exposing CPA types.
package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"slices"
)

const SourceCommit = "15e901d91a91cec797437f822a8383f7b53ab85d"
const SHA256 = "61306179b97b8ae5d597d991731f92c82d992b4d050d51e85df8cb1b7ac8c0e8"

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

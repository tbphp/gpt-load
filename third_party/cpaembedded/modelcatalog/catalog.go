// Package modelcatalog shares pinned Codex capabilities without exposing CPA types.
package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"slices"
)

const SourceCommit = "2261ebd4ecc24848fea201af67a76f152286f3c1"
const SHA256 = "cc785a7b4042479a4903a8d33038c836eb05141f753c7a97ff287ffa72895a73"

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

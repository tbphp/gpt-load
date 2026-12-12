package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"slices"
)

// ClientVersion identifies the official Codex contract shared by the gateway and CPA.
const ClientVersion = "0.177.3"
const ClientSHA256 = "46a084eb29fd60c0c70794695f30cf0a427f02622e5c5888001bd010de64d8cb"

// Source: openai/codex rust-v0.177.3, codex-rs/models-manager/models.json.
//
//go:embed codex_client_models_0.177.3.json
var clientSnapshot []byte

// ClientJSON returns an independent copy of the pinned client template snapshot.
func ClientJSON() []byte { return slices.Clone(clientSnapshot) }

var clientReasoningLevels = func() map[string][]string {
	var catalog struct {
		Models []struct {
			Slug   string `json:"slug"`
			Levels []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(clientSnapshot, &catalog); err != nil {
		panic(err)
	}
	result := make(map[string][]string, len(catalog.Models))
	for _, model := range catalog.Models {
		for _, level := range model.Levels {
			// Persistent 由 CPA 的 thinking.modes 校验，Responses 实际传 disabled。
			// 保留 ultra 以兼容直接设置 reasoning_effort 的 Chat 客户端。
			if level.Effort == "persistent" {
				continue
			}
			result[model.Slug] = append(result[model.Slug], level.Effort)
		}
	}
	return result
}()

// ReasoningLevels returns the wire levels registered with CPA for an exact model match.
// Unmatched models retain CPA's own level metadata.
func ReasoningLevels(model string) []string { return slices.Clone(clientReasoningLevels[model]) }

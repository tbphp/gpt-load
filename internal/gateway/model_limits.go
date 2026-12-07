package gateway

import (
	"gpt-load/internal/catalog"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

// visibleModelLimits 只展示所有可选目标都明确声明的安全下界，不推断渠道或模型身份。
func visibleModelLimits(snapshot *state.ConfigSnapshot, accessKey state.AccessKeyView, id string, generation *catalog.Snapshot) catalog.ModelLimits {
	if snapshot == nil || generation == nil {
		return catalog.ModelLimits{}
	}
	if snapshot.AutoModels.Enabled() {
		if compiled, ok := snapshot.AutoModels.Lookup(id); ok && compiled.Enabled {
			return catalog.ModelLimits{}
		}
	}
	var result catalog.ModelLimits
	seen := false
	for _, selectedProtocol := range modelListProtocols(protocol.OpenAICompletions) {
		if len(accessKey.Filters.Protocols) > 0 {
			if _, ok := accessKey.Filters.Protocols[selectedProtocol]; !ok {
				continue
			}
		}
		for _, byModel := range snapshot.ExecutionCandidates[selectedProtocol] {
			for _, target := range byModel[id] {
				if len(accessKey.Filters.Groups) > 0 {
					if _, ok := accessKey.Filters.Groups[target.GroupID]; !ok {
						continue
					}
				}
				var limits catalog.ModelLimits
				providerID := target.ResolvedTarget.CatalogProviderID
				if providerID != "" && target.UpstreamModelID != "" {
					limits = generation.Providers[providerID].Models[target.UpstreamModelID].Metadata.Limits
				}
				if !seen {
					result = catalog.ModelLimits{Context: positiveModelLimit(limits.Context), Input: positiveModelLimit(limits.Input), Output: positiveModelLimit(limits.Output)}
					seen = true
					continue
				}
				result.Context = minimumModelLimit(result.Context, limits.Context)
				result.Input = minimumModelLimit(result.Input, limits.Input)
				result.Output = minimumModelLimit(result.Output, limits.Output)
			}
		}
	}
	return result
}

// visibleModelIdentities 只收集当前响应可见且允许使用的精确目标身份。
func visibleModelIdentities(snapshot *state.ConfigSnapshot, accessKey state.AccessKeyView, ids []string) []catalog.ModelIdentity {
	identities := make(map[catalog.ModelIdentity]struct{})
	if snapshot == nil {
		return nil
	}
	for _, id := range ids {
		if snapshot.AutoModels.Enabled() {
			if compiled, ok := snapshot.AutoModels.Lookup(id); ok && compiled.Enabled {
				continue
			}
		}
		for _, selectedProtocol := range modelListProtocols(protocol.OpenAICompletions) {
			if len(accessKey.Filters.Protocols) > 0 {
				if _, ok := accessKey.Filters.Protocols[selectedProtocol]; !ok {
					continue
				}
			}
			for _, byModel := range snapshot.ExecutionCandidates[selectedProtocol] {
				for _, target := range byModel[id] {
					if len(accessKey.Filters.Groups) > 0 {
						if _, ok := accessKey.Filters.Groups[target.GroupID]; !ok {
							continue
						}
					}
					identity := catalog.ModelIdentity{ProviderID: target.ResolvedTarget.CatalogProviderID, ModelID: target.UpstreamModelID}
					if identity.ProviderID != "" && identity.ModelID != "" {
						identities[identity] = struct{}{}
					}
				}
			}
		}
	}
	result := make([]catalog.ModelIdentity, 0, len(identities))
	for identity := range identities {
		result = append(result, identity)
	}
	return result
}

func positiveModelLimit(value *int64) *int64 {
	if value == nil || *value <= 0 {
		return nil
	}
	return value
}

func minimumModelLimit(current, next *int64) *int64 {
	if current == nil || positiveModelLimit(next) == nil {
		return nil
	}
	if *next < *current {
		return next
	}
	return current
}

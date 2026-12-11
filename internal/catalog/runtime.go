package catalog

import "sync/atomic"

// Runtime publishes whole immutable catalog generations atomically. Published
// generations are never exposed or mutated; every public data-returning read
// copies only the caller-visible boundary it returns.
type Runtime struct {
	snapshot atomic.Pointer[Snapshot]
}

// Load returns a caller-owned deep clone of the current snapshot.
func (runtime *Runtime) Load() *Snapshot {
	if runtime == nil {
		return nil
	}
	return cloneSnapshot(runtime.snapshot.Load())
}

// ModelIdentity identifies one exact provider/model pair in the catalog.
type ModelIdentity struct {
	ProviderID string
	ModelID    string
}

// LimitsForModels returns a caller-owned limits-only subset from one atomic
// generation. It never scans or clones unrelated catalog models or metadata.
func (runtime *Runtime) LimitsForModels(identities []ModelIdentity) *Snapshot {
	if runtime == nil {
		return nil
	}
	generation := runtime.snapshot.Load()
	if generation == nil {
		return nil
	}
	result := &Snapshot{Providers: make(map[string]Provider)}
	for _, identity := range identities {
		if identity.ProviderID == "" || identity.ModelID == "" {
			continue
		}
		model, ok := generation.Providers[identity.ProviderID].Models[identity.ModelID]
		if !ok {
			continue
		}
		provider := result.Providers[identity.ProviderID]
		if provider.Models == nil {
			provider.Models = make(map[string]Model)
		}
		if _, exists := provider.Models[identity.ModelID]; exists {
			continue
		}
		limits := model.Metadata.Limits
		provider.Models[identity.ModelID] = Model{Metadata: ModelMetadata{Limits: ModelLimits{
			Context: cloneInt64(limits.Context), Input: cloneInt64(limits.Input), Output: cloneInt64(limits.Output),
		}}}
		result.Providers[identity.ProviderID] = provider
	}
	return result
}

// HasGeneration reports whether a catalog generation is currently published.
// It does not clone the generation and is safe because published snapshots are
// immutable inside Runtime.
func (runtime *Runtime) HasGeneration() bool {
	return runtime != nil && runtime.snapshot.Load() != nil
}

// Publish deep-clones and atomically replaces the current snapshot.
func (runtime *Runtime) Publish(snapshot *Snapshot) {
	if runtime == nil {
		return
	}
	runtime.snapshot.Store(cloneSnapshot(snapshot))
}

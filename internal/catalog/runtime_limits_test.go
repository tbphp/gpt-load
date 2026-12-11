package catalog

import (
	"sync"
	"testing"
)

func limitsGeneration(value int64) *Snapshot {
	return &Snapshot{Providers: map[string]Provider{"provider": {Name: "not returned", Models: map[string]Model{
		"one":       {Name: "not returned", Metadata: ModelMetadata{Description: "not returned", Limits: ModelLimits{Context: &value, Input: &value, Output: &value}}},
		"two":       {Metadata: ModelMetadata{Limits: ModelLimits{Context: &value}}},
		"unrelated": {Metadata: ModelMetadata{Description: "not returned"}},
	}}}}
}

func TestRuntimeLimitsForModelsClonesOnlyRequestedBoundary(t *testing.T) {
	runtime := &Runtime{}
	identities := []ModelIdentity{{ProviderID: "provider", ModelID: "one"}, {ProviderID: "provider", ModelID: "one"}, {ProviderID: "missing", ModelID: "one"}, {ProviderID: "", ModelID: "one"}}
	if got := runtime.LimitsForModels(identities); got != nil {
		t.Fatalf("unpublished = %#v", got)
	}
	if got := (*Runtime)(nil).LimitsForModels(identities); got != nil {
		t.Fatalf("nil runtime = %#v", got)
	}
	runtime.Publish(limitsGeneration(123))
	result := runtime.LimitsForModels(identities)
	if len(result.Providers) != 1 || len(result.Providers["provider"].Models) != 1 {
		t.Fatalf("not a requested subset: %#v", result)
	}
	provider := result.Providers["provider"]
	model := provider.Models["one"]
	if provider.ID != "" || provider.Name != "" || model.ID != "" || model.Name != "" || model.Metadata.Description != "" || model.Cost != nil {
		t.Fatalf("unrelated metadata exposed: %#v", model)
	}
	*model.Metadata.Limits.Context = 1
	*model.Metadata.Limits.Input = 2
	*model.Metadata.Limits.Output = 3
	delete(result.Providers, "provider")
	fresh := runtime.LimitsForModels(identities).Providers["provider"].Models["one"].Metadata.Limits
	if *fresh.Context != 123 || *fresh.Input != 123 || *fresh.Output != 123 {
		t.Fatalf("mutable runtime references escaped: %#v", fresh)
	}
	runtime.Publish(limitsGeneration(456))
	if *fresh.Context != 123 {
		t.Fatal("previous read mutated on publish")
	}
	if got := runtime.LimitsForModels(identities).Providers["provider"].Models["one"].Metadata.Limits.Context; *got != 456 {
		t.Fatalf("stale limits = %d", *got)
	}
}

func TestRuntimeLimitsForModelsUsesOneGeneration(t *testing.T) {
	runtime := &Runtime{}
	runtime.Publish(limitsGeneration(1))
	identities := []ModelIdentity{{ProviderID: "provider", ModelID: "one"}, {ProviderID: "provider", ModelID: "two"}}
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		for value := int64(1); value <= 100; value++ {
			runtime.Publish(limitsGeneration(value))
		}
	}()
	for range 100 {
		result := runtime.LimitsForModels(identities)
		models := result.Providers["provider"].Models
		one, two := models["one"].Metadata.Limits, models["two"].Metadata.Limits
		if *one.Context != *two.Context || *one.Input != *two.Context || *one.Output != *two.Context {
			t.Fatal("mixed catalog generations")
		}
	}
	workers.Wait()
}

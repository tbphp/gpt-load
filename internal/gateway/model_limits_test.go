package gateway

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"gpt-load/internal/automodel"
	"gpt-load/internal/catalog"
	"gpt-load/internal/channel"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

func limitPointer(value int64) *int64 { return &value }

func limitCatalog() *catalog.Snapshot {
	return &catalog.Snapshot{Providers: map[string]catalog.Provider{
		"first": {Models: map[string]catalog.Model{
			"upstream": {Metadata: catalog.ModelMetadata{Limits: catalog.ModelLimits{Context: limitPointer(128000), Input: limitPointer(100000), Output: limitPointer(16000)}}},
		}},
		"second": {Models: map[string]catalog.Model{
			"other": {Metadata: catalog.ModelMetadata{Limits: catalog.ModelLimits{Context: limitPointer(64000), Output: limitPointer(8000)}}},
		}},
	}}
}

func limitTarget(group uint, provider, model string) state.RouteTarget {
	return state.RouteTarget{GroupID: group, UpstreamModelID: model, ResolvedTarget: channel.ResolvedTarget{CatalogProviderID: provider}}
}

func limitSnapshot(targets ...state.RouteTarget) *state.ConfigSnapshot {
	return &state.ConfigSnapshot{ExecutionCandidates: state.ExecutionCandidateIndex{
		protocol.OpenAICompletions: {execution.OperationChatCompletion: {"alias": targets}},
	}}
}

func decodeLimitList(t *testing.T, snapshot *state.ConfigSnapshot, key state.AccessKeyView, generation *catalog.Snapshot) openAIModelList {
	t.Helper()
	body, err := buildVisibleModelListWithCatalog(snapshot, key, protocol.OpenAICompletions, 1<<20, generation)
	if err != nil {
		t.Fatal(err)
	}
	var result openAIModelList
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestModelLimitsExactIdentityAndAlias(t *testing.T) {
	snapshot := limitSnapshot(limitTarget(1, "first", "upstream"))
	result := decodeLimitList(t, snapshot, state.AccessKeyView{}, limitCatalog())
	if len(result.Data) != 1 {
		t.Fatalf("models = %#v", result.Data)
	}
	want := openAIModel{ID: "alias", Object: "model", Created: modelPlaceholderUnix, OwnedBy: "gpt-load", ContextLength: limitPointer(128000), MaxInputTokens: limitPointer(100000), MaxCompletionTokens: limitPointer(16000)}
	if !reflect.DeepEqual(result.Data[0], want) {
		t.Fatalf("model = %#v, want %#v", result.Data[0], want)
	}
	filtered := decodeLimitList(t, snapshot, state.AccessKeyView{Filters: state.FilterSet{Models: map[string]struct{}{"upstream": {}}}}, limitCatalog())
	if len(filtered.Data) != 0 {
		t.Fatalf("model filter did not exclude alias: %#v", filtered)
	}
	// 同一个模型 ID 在不同渠道下可以有不同容量；只按目标的目录渠道查找。
	generation := limitCatalog()
	generation.Providers["second"].Models["upstream"] = catalog.Model{Metadata: catalog.ModelMetadata{Limits: catalog.ModelLimits{Context: limitPointer(4096)}}}
	got := visibleModelLimits(limitSnapshot(limitTarget(2, "second", "upstream")), state.AccessKeyView{}, "alias", generation)
	if !reflect.DeepEqual(got, catalog.ModelLimits{Context: limitPointer(4096)}) {
		t.Fatalf("channel-scoped limits = %#v", got)
	}
	for _, target := range []state.RouteTarget{
		limitTarget(1, "", "upstream"), // Codex 等没有目录渠道身份的目标不能回退。
		limitTarget(1, "missing", "upstream"),
		limitTarget(1, "first", "alias"),
		limitTarget(1, "first", ""),
	} {
		got := visibleModelLimits(limitSnapshot(target), state.AccessKeyView{}, "alias", limitCatalog())
		if !reflect.DeepEqual(got, catalog.ModelLimits{}) {
			t.Fatalf("fallback limits for %#v = %#v", target, got)
		}
	}
}

func TestModelLimitsAllCandidatesAndFilters(t *testing.T) {
	first := limitTarget(1, "first", "upstream")
	second := limitTarget(2, "second", "other")
	snapshot := limitSnapshot(first)
	snapshot.ExecutionCandidates[protocol.OpenAIResponses] = map[execution.Operation]map[string][]state.RouteTarget{
		execution.OperationResponsesCreate: {"alias": {second}},
	}
	tests := []struct {
		name    string
		filters state.FilterSet
		want    catalog.ModelLimits
	}{
		{"union minimum and unknown input", state.FilterSet{}, catalog.ModelLimits{Context: limitPointer(64000), Output: limitPointer(8000)}},
		{"group filters unknown out", state.FilterSet{Groups: map[uint]struct{}{1: {}}}, catalog.ModelLimits{Context: limitPointer(128000), Input: limitPointer(100000), Output: limitPointer(16000)}},
		{"protocol filters unknown out", state.FilterSet{Protocols: map[protocol.Protocol]struct{}{protocol.OpenAICompletions: {}}}, catalog.ModelLimits{Context: limitPointer(128000), Input: limitPointer(100000), Output: limitPointer(16000)}},
		{"responses only", state.FilterSet{Protocols: map[protocol.Protocol]struct{}{protocol.OpenAIResponses: {}}}, catalog.ModelLimits{Context: limitPointer(64000), Output: limitPointer(8000)}},
		{"no group", state.FilterSet{Groups: map[uint]struct{}{99: {}}}, catalog.ModelLimits{}},
		{"unlisted protocol", state.FilterSet{Protocols: map[protocol.Protocol]struct{}{protocol.Anthropic: {}}}, catalog.ModelLimits{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := visibleModelLimits(snapshot, state.AccessKeyView{Filters: test.filters}, "alias", limitCatalog())
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("limits = %#v, want %#v", got, test.want)
			}
		})
	}
	// 一个协议内的其他操作也是可选目标，不能只考虑聊天操作。
	snapshot.ExecutionCandidates[protocol.OpenAICompletions][execution.OperationResponsesInputTokens] = map[string][]state.RouteTarget{"alias": {limitTarget(3, "missing", "upstream")}}
	got := visibleModelLimits(snapshot, state.AccessKeyView{}, "alias", limitCatalog())
	if !reflect.DeepEqual(got, catalog.ModelLimits{}) {
		t.Fatalf("unknown operation target did not poison limits: %#v", got)
	}
}

func TestModelLimitsInvalidValuesAndMissingGeneration(t *testing.T) {
	snapshot := limitSnapshot(limitTarget(1, "first", "upstream"))
	generation := limitCatalog()
	provider := generation.Providers["first"]
	model := provider.Models["upstream"]
	model.Metadata.Limits = catalog.ModelLimits{Context: limitPointer(0), Input: limitPointer(-1), Output: limitPointer(42)}
	provider.Models["upstream"] = model
	got := visibleModelLimits(snapshot, state.AccessKeyView{}, "alias", generation)
	if !reflect.DeepEqual(got, catalog.ModelLimits{Output: limitPointer(42)}) {
		t.Fatalf("invalid values retained: %#v", got)
	}
	if got := visibleModelLimits(snapshot, state.AccessKeyView{}, "alias", nil); !reflect.DeepEqual(got, catalog.ModelLimits{}) {
		t.Fatalf("nil catalog = %#v", got)
	}
	// 未知目标不能被后续已知目标重新填充（遍历顺序不影响结果）。
	for _, targets := range [][]state.RouteTarget{
		{limitTarget(2, "missing", "x"), limitTarget(1, "first", "upstream")},
		{limitTarget(1, "first", "upstream"), limitTarget(2, "missing", "x")},
	} {
		got := visibleModelLimits(limitSnapshot(targets...), state.AccessKeyView{}, "alias", limitCatalog())
		if !reflect.DeepEqual(got, catalog.ModelLimits{}) {
			t.Fatalf("mixed known/unknown = %#v", got)
		}
	}
}

func TestModelLimitsRuntimeGenerationAndByteBudget(t *testing.T) {
	snapshot := limitSnapshot(limitTarget(1, "first", "upstream"))
	runtime := &catalog.Runtime{}
	first := limitCatalog()
	runtime.Publish(first)
	before := runtime.Load()
	runtime.Publish(&catalog.Snapshot{})
	if got := decodeLimitList(t, snapshot, state.AccessKeyView{}, before).Data[0].ContextLength; got == nil || *got != 128000 {
		t.Fatalf("previous generation changed: %v", got)
	}
	if got := decodeLimitList(t, snapshot, state.AccessKeyView{}, runtime.Load()).Data[0].ContextLength; got != nil {
		t.Fatalf("stale catalog limits: %v", got)
	}
	body, err := buildVisibleModelListWithCatalog(snapshot, state.AccessKeyView{}, protocol.OpenAICompletions, 1<<20, first)
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []int64{0, 1} {
		got, err := buildVisibleModelListWithCatalog(snapshot, state.AccessKeyView{}, protocol.OpenAICompletions, int64(len(body))+extra, first)
		if err != nil || string(got) != string(body) {
			t.Fatalf("exact budget + %d = %s, %v", extra, got, err)
		}
	}
	if _, err := buildVisibleModelListWithCatalog(snapshot, state.AccessKeyView{}, protocol.OpenAICompletions, int64(len(body))-1, first); !errors.Is(err, errModelListTooLarge) {
		t.Fatalf("enriched byte budget error = %v", err)
	}
	for _, value := range []protocol.Protocol{protocol.Anthropic, protocol.Gemini, protocol.OpenAIResponses} {
		with, err := buildVisibleModelListWithCatalog(snapshot, state.AccessKeyView{}, value, 1<<20, first)
		if err != nil {
			t.Fatal(err)
		}
		without, err := buildVisibleModelList(snapshot, state.AccessKeyView{}, value, 1<<20)
		if err != nil || string(with) != string(without) {
			t.Fatalf("changed %s list: %s vs %s (%v)", value, with, without, err)
		}
	}
}

func TestModelLimitsLookupAfterVisibilityAndBudget(t *testing.T) {
	snapshot := limitSnapshot(limitTarget(1, "first", "upstream"))
	calls := 0
	lookup := func(ids []string) *catalog.Snapshot {
		calls++
		if !reflect.DeepEqual(ids, []string{"alias"}) {
			t.Fatalf("lookup ids = %#v", ids)
		}
		return limitCatalog()
	}
	if _, err := buildVisibleModelListWithLookup(snapshot, state.AccessKeyView{}, protocol.OpenAICompletions, 0, lookup); !errors.Is(err, errModelListTooLarge) {
		t.Fatalf("budget error = %v", err)
	}
	key := state.AccessKeyView{Filters: state.FilterSet{Models: map[string]struct{}{"other": {}}}}
	if _, err := buildVisibleModelListWithLookup(snapshot, key, protocol.OpenAICompletions, 1<<20, lookup); err != nil {
		t.Fatal(err)
	}
	if _, err := buildVisibleModelListWithLookup(snapshot, state.AccessKeyView{}, protocol.Anthropic, 1<<20, lookup); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("unnecessary catalog lookup calls = %d", calls)
	}
	if _, err := buildVisibleModelListWithLookup(snapshot, state.AccessKeyView{}, protocol.OpenAICompletions, 1<<20, lookup); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("catalog lookup calls = %d", calls)
	}
}

func TestModelLimitsAutomaticAliasOmitsStaticLimits(t *testing.T) {
	compiled, err := automodel.Compile(automodel.Config{
		Enabled: true, Model: "decision", TimeoutSeconds: 2,
		Models: []automodel.Entry{{ID: "auto", Name: "alias", Enabled: true, Fallback: "balanced", Presets: []automodel.Preset{{ID: "balanced", Name: "Balanced", Description: "General", Model: "ordinary", ParameterOverrides: json.RawMessage(`[]`)}}}},
	}, map[string]struct{}{"ordinary": {}}, map[string]struct{}{"decision": {}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := limitSnapshot(limitTarget(1, "first", "upstream"))
	snapshot.AutoModels = compiled
	got := decodeLimitList(t, snapshot, state.AccessKeyView{}, limitCatalog())
	if len(got.Data) != 1 || got.Data[0].ContextLength != nil || got.Data[0].MaxInputTokens != nil || got.Data[0].MaxCompletionTokens != nil {
		t.Fatalf("dynamic alias capacities = %#v", got)
	}
}

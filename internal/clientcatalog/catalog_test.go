package clientcatalog

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"gpt-load/internal/catalog"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

func TestCatalogOnlyOffersPersistentToSupportedClients(t *testing.T) {
	const model = "gpt-6.3-astra"
	snapshot := &state.ConfigSnapshot{ExecutionCandidates: state.ExecutionCandidateIndex{
		protocol.OpenAIResponses: {execution.OperationResponsesCreate: {model: {{GroupID: 1}}}},
	}}
	for _, tc := range []struct {
		version    string
		persistent bool
	}{
		{"0.176.9", false}, {"0.177.0", true}, {"0.177.3", true}, {"1.0.0", true}, {"unknown", false},
	} {
		result, err := Build(snapshot, state.AccessKeyView{}, tc.version, LimitBytes)
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Models []struct {
				Levels  []struct{ Effort string } `json:"supported_reasoning_levels"`
				Default string                    `json:"default_reasoning_level"`
			} `json:"models"`
		}
		if err := json.Unmarshal(result.Body, &wire); err != nil || len(wire.Models) != 1 {
			t.Fatalf("client %s: invalid model list: %v", tc.version, err)
		}
		var levels []string
		for _, level := range wire.Models[0].Levels {
			levels = append(levels, level.Effort)
		}
		if slices.Contains(levels, "persistent") != tc.persistent || !slices.Contains(levels, "ultra") || wire.Models[0].Default != "low" {
			t.Errorf("client %s: levels=%v default=%q", tc.version, levels, wire.Models[0].Default)
		}
	}
}

func TestCatalogBudgetCountsActualEscapedJSONAndKeepsMaximalPrefix(t *testing.T) {
	for _, version := range []string{"0.159.2", "0.154.0"} {
		t.Run(version, func(t *testing.T) {
			snapshot := &state.ConfigSnapshot{
				ExecutionCandidates:  state.ExecutionCandidateIndex{protocol.OpenAIResponses: {execution.OperationResponsesCreate: {}}},
				ClientModelOverrides: map[string]catalog.ClientModelOverrides{},
			}
			for index := range 12 {
				name := fmt.Sprintf("gpt-6-test-%02d", index)
				snapshot.ExecutionCandidates[protocol.OpenAIResponses][execution.OperationResponsesCreate][name] = []state.RouteTarget{{GroupID: 1}}
				display := "中文 <model> & \"quoted\"\n\u2028"
				snapshot.ClientModelOverrides[name] = catalog.ClientModelOverrides{DisplayName: &display}
			}
			full, err := Build(snapshot, state.AccessKeyView{}, version, LimitBytes)
			if err != nil {
				t.Fatal(err)
			}
			if full.IncludedCount != 12 || full.SelectedBytes != int64(len(full.Body)) || full.ResponseBytes != full.SelectedBytes {
				t.Fatalf("full budget = %+v", full)
			}
			var wire struct {
				Models []json.RawMessage `json:"models"`
			}
			if err := json.Unmarshal(full.Body, &wire); err != nil {
				t.Fatal(err)
			}
			for index, item := range wire.Models {
				if full.Entries[index].Bytes != int64(len(item)) {
					t.Fatalf("entry %d has incorrect UTF-8/escaping size", index)
				}
			}
			for _, adjustment := range []int64{-1, 0, 1} {
				limit := full.ResponseBytes + adjustment
				result, err := Build(snapshot, state.AccessKeyView{}, version, limit)
				want := 12
				if adjustment == -1 {
					want = 11
				}
				if err != nil || result.IncludedCount != want || int64(len(result.Body)) > limit || !json.Valid(result.Body) {
					t.Fatalf("limit %d: count=%d, err=%v", limit, result.IncludedCount, err)
				}
				if result.SelectedBytes != full.SelectedBytes {
					t.Fatal("budget lost overflowing configured entries")
				}
			}
			filtered, err := Build(snapshot, state.AccessKeyView{Filters: state.FilterSet{Groups: map[uint]struct{}{2: {}}}}, version, LimitBytes)
			if err != nil || string(filtered.Body) != `{"models":[]}` {
				t.Fatalf("permission-filtered catalog = %s, %v", filtered.Body, err)
			}
		})
	}
}

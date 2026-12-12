package catalog

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCodexModelCatalogSnapshotDigest(t *testing.T) {
	if digest := fmt.Sprintf("%x", sha256.Sum256(codexClientModelsJSON)); digest != codexModelCatalogSHA256 {
		t.Fatalf("Codex model catalog digest = %q, want %q", digest, codexModelCatalogSHA256)
	}
}

func TestCodexClientModelUsesGPT63AstraTemplate(t *testing.T) {
	model, automatic, _, err := BuildCodexClientModel("gpt-6.3-astra", 0, ClientModelOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if automatic.DisplayName != "GPT-6.3-Astra" ||
		!reflect.DeepEqual(automatic.InputModalities, []string{"text", "image", "audio"}) ||
		!reflect.DeepEqual(automatic.SupportedReasoningLevels, []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}) {
		t.Fatalf("GPT-6.3 Astra profile = %#v", automatic)
	}
	if model["supports_reasoning_effort_updates"] != false {
		t.Fatal("CPA has no configuration-update capability for GPT-6.3 Astra")
	}
	messages, _ := model["model_messages"].(map[string]any)
	instructions, _ := messages["persistent_instructions"].(string)
	budget, _ := messages["persistent_turn_budget"].(map[string]any)
	if seconds, err := codexInteger(budget["budget_seconds"]); err != nil || seconds <= 0 || instructions == "" {
		t.Fatal("Persistent requires instructions and a positive turn budget")
	}
}

func TestCodexClientModelUsesGPT61SolTemplate(t *testing.T) {
	model, automatic, _, err := BuildCodexClientModel("gpt-6.1-sol", 0, ClientModelOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if automatic.DisplayName != "GPT-6.1-Sol" ||
		!reflect.DeepEqual(automatic.SupportedReasoningLevels, []string{"low", "medium", "high", "xhigh", "max", "ultra"}) ||
		!reflect.DeepEqual(automatic.InputModalities, []string{"text", "image"}) {
		t.Fatalf("GPT-6.1 Sol profile = %#v", automatic)
	}
	if model["minimal_client_version"] != "0.153.0" || model["tool_mode"] != "code_mode_only" ||
		model["multi_agent_version"] != "v2" || model["use_responses_lite"] != true ||
		model["supports_reasoning_effort_updates"] != true || model["default_reasoning_level"] != "low" ||
		model["context_window"] != json.Number("500000") || model["max_context_window"] != json.Number("872000") {
		t.Fatal("GPT-6.1 Sol did not retain its native capabilities")
	}
	assertCodexInstructionFields(t, model)
}

func TestCodexClientModelUsesGPT61TerraTemplate(t *testing.T) {
	model, automatic, _, err := BuildCodexClientModel("gpt-6.1-terra", 0, ClientModelOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if model["context_window"] != json.Number("500000") || model["default_reasoning_level"] != "low" ||
		model["supports_reasoning_effort_updates"] != true ||
		!reflect.DeepEqual(automatic.SupportedReasoningLevels, []string{"low", "medium", "high", "xhigh", "max", "ultra"}) {
		t.Fatalf("GPT-6.1 Terra did not retain its native capabilities: context=%v, updates=%v, profile=%#v",
			model["context_window"], model["supports_reasoning_effort_updates"], automatic)
	}
}

func TestCodexClientModelUsesGPT6Templates(t *testing.T) {
	for _, test := range []struct {
		id     string
		name   string
		levels []string
	}{
		{"gpt-6-sol", "GPT-6-Sol", []string{"low", "medium", "high", "xhigh", "max", "ultra"}},
		{"gpt-6-luna", "GPT-6-Luna", []string{"low", "medium", "high", "xhigh", "max"}},
	} {
		t.Run(test.id, func(t *testing.T) {
			model, automatic, _, err := BuildCodexClientModel(test.id, 0, ClientModelOverrides{})
			if err != nil {
				t.Fatal(err)
			}
			if automatic.DisplayName != test.name ||
				!reflect.DeepEqual(automatic.SupportedReasoningLevels, test.levels) ||
				model["minimal_client_version"] != "0.155.0" ||
				model["tool_mode"] != "code_mode_only" || model["use_responses_lite"] != true {
				t.Fatalf("model %q did not use its native template: profile=%#v, minimum=%v, tool_mode=%v, responses_lite=%v",
					test.id, automatic, model["minimal_client_version"], model["tool_mode"], model["use_responses_lite"])
			}
		})
	}
}

func TestCodexClientModelUsesExactTemplateAndFourOverrides(t *testing.T) {
	contextWindow := int64(64000)
	reasoning := []string{"low", "high"}
	modalities := []string{"text"}
	overrides := ClientModelOverrides{
		DisplayName:              ptr("Custom Sol"),
		ContextWindow:            &contextWindow,
		SupportedReasoningLevels: &reasoning,
		InputModalities:          &modalities,
	}
	model, automatic, effective, err := BuildCodexClientModel("gpt-5.6-sol", 7, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if automatic.DisplayName != "GPT-5.6-Sol" || automatic.ContextWindow == nil || *automatic.ContextWindow != 272000 ||
		!reflect.DeepEqual(automatic.SupportedReasoningLevels, []string{"low", "medium", "high", "xhigh", "max", "ultra"}) ||
		!reflect.DeepEqual(automatic.InputModalities, []string{"text", "image"}) {
		t.Fatalf("automatic profile = %#v", automatic)
	}
	if effective.DisplayName != "Custom Sol" || effective.ContextWindow == nil || *effective.ContextWindow != contextWindow ||
		!reflect.DeepEqual(effective.SupportedReasoningLevels, reasoning) || !reflect.DeepEqual(effective.InputModalities, modalities) {
		t.Fatalf("effective profile = %#v", effective)
	}
	if model["slug"] != "gpt-5.6-sol" || model["display_name"] != "Custom Sol" || model["priority"] != 7 ||
		model["context_window"] != int64(64000) || model["max_context_window"] != int64(64000) ||
		model["tool_mode"] != "code_mode_only" || model["use_responses_lite"] != true {
		t.Fatalf("resolved model = %#v", model)
	}
	levels := model["supported_reasoning_levels"].([]any)
	if len(levels) != 2 || levels[0].(map[string]any)["effort"] != "low" || levels[1].(map[string]any)["effort"] != "high" {
		t.Fatalf("reasoning levels = %#v", levels)
	}
	assertCodexInstructionFields(t, model)
}

func TestCodexClientModelFallsBackToGPT55(t *testing.T) {
	model, automatic, effective, err := BuildCodexClientModel("vendor/new-model", 3, ClientModelOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if automatic.DisplayName != "vendor/new-model" || effective.DisplayName != "vendor/new-model" ||
		automatic.ContextWindow == nil || *automatic.ContextWindow != 272000 {
		t.Fatalf("fallback profile = %#v / %#v", automatic, effective)
	}
	if model["slug"] != "vendor/new-model" || model["display_name"] != "vendor/new-model" ||
		model["description"] != "vendor/new-model" || model["use_responses_lite"] != false || model["tool_mode"] != nil {
		t.Fatalf("fallback model = %#v", model)
	}
	assertCodexInstructionFields(t, model)
}

func TestCodexClientModelMakesConfiguredHiddenTemplateSelectable(t *testing.T) {
	model, _, _, err := BuildCodexClientModel("codex-auto-review", 0, ClientModelOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if model["visibility"] != "list" {
		t.Fatalf("visibility = %#v, want list", model["visibility"])
	}
}

func TestClientModelOverridesValidation(t *testing.T) {
	for _, raw := range []string{
		`{"context_window":0}`, `{"context_window":9007199254740992}`,
		`{"display_name":" "}`, `{"supported_reasoning_levels":[]}`,
		`{"supported_reasoning_levels":["future"]}`, `{"supported_reasoning_levels":["high","high"]}`,
		`{"input_modalities":[]}`, `{"input_modalities":["text","video"]}`,
		`{"auto_compact_token_limit":0}`, `{"auto_compact_token_limit":9007199254740992}`,
		`{"default_reasoning_level":""}`, `{"default_reasoning_level":"future"}`,
		`{"default_reasoning_level":"high","supported_reasoning_levels":["low"]}`,
		`{"service_tiers":["standard"]}`, `{"service_tiers":["priority","priority"]}`,
		`{"description":"` + strings.Repeat("a", 4097) + `"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var overrides ClientModelOverrides
			if err := json.Unmarshal([]byte(raw), &overrides); err != nil {
				t.Fatal(err)
			}
			if err := overrides.Validate(); err == nil {
				t.Fatal("invalid overrides accepted")
			}
		})
	}
	var overrides ClientModelOverrides
	if err := json.Unmarshal([]byte(`{"display_name":null,"supported_reasoning_levels":null}`), &overrides); err != nil {
		t.Fatal(err)
	}
	if !overrides.IsEmpty() || overrides.Validate() != nil {
		t.Fatalf("null must restore automatic values: %#v", overrides)
	}
}

func assertCodexInstructionFields(t *testing.T, model map[string]any) {
	t.Helper()
	base, ok := model["base_instructions"].(string)
	if !ok || base == "" {
		t.Fatal("base_instructions is missing")
	}
	messages, ok := model["model_messages"].(map[string]any)
	if !ok {
		t.Fatal("model_messages is missing")
	}
	template, ok := messages["instructions_template"].(string)
	if !ok || template == "" {
		t.Fatal("instructions_template is missing")
	}
	variables, _ := messages["instructions_variables"].(map[string]any)
	defaultPersonality, _ := variables["personality_default"].(string)
	if base != replacePersonality(template, defaultPersonality) {
		t.Fatal("base_instructions is not the default rendered instructions_template")
	}
}

func ptr(value string) *string { return &value }

func TestCodexClientModelPublishesEditableMetadataAndRestoresPresets(t *testing.T) {
	limit := int64(48000)
	description := "中文说明 <model> & \"quoted\"\n"
	tiers := []string{"ultrafast", "priority"}
	model, automatic, effective, err := BuildCodexClientModel("gpt-6-sol", 0, ClientModelOverrides{
		Description: &description, AutoCompactTokenLimit: &limit, ServiceTiers: &tiers,
	})
	if err != nil {
		t.Fatal(err)
	}
	if model["description"] != description || model["auto_compact_token_limit"] != limit ||
		effective.Description != description || effective.AutoCompactTokenLimit == nil || *effective.AutoCompactTokenLimit != limit {
		t.Fatalf("editable metadata was not published: %#v", effective)
	}
	wireTiers := model["service_tiers"].([]any)
	if len(wireTiers) != 2 || wireTiers[0].(map[string]any)["id"] != "ultrafast" ||
		wireTiers[0].(map[string]any)["name"] != "Ultrafast" || wireTiers[1].(map[string]any)["id"] != "priority" ||
		model["default_service_tier"] != nil || !reflect.DeepEqual(model["additional_speed_tiers"], []string{"fast"}) {
		t.Fatal("configured tiers did not retain client selection with a standard default")
	}
	restored, restoredAutomatic, _, err := BuildCodexClientModel("gpt-6-sol", 0, ClientModelOverrides{})
	if err != nil || !reflect.DeepEqual(restoredAutomatic, automatic) || restored["description"] != automatic.Description ||
		!reflect.DeepEqual(automatic.ServiceTiers, []string{"priority"}) || restored["default_service_tier"] != nil {
		t.Fatal("editing modified the preset or enabled Ultrafast by default")
	}
	noTiers := []string{}
	empty := ""
	hidden, _, cleared, err := BuildCodexClientModel("gpt-6-sol", 0, ClientModelOverrides{ServiceTiers: &noTiers, Description: &empty})
	if err != nil || len(hidden["service_tiers"].([]any)) != 0 || len(hidden["additional_speed_tiers"].([]string)) != 0 ||
		hidden["default_service_tier"] != nil || hidden["description"] != "" || cleared.Description != "" {
		t.Fatal("clearing metadata retained a preset description or accelerated tier")
	}
}

func TestCodexClientModelReasoningDefaultStaysWithinSelectedLevels(t *testing.T) {
	for _, test := range []struct {
		name   string
		levels []string
		custom *string
		want   string
	}{
		{"preset retained", []string{"low", "high"}, nil, "low"},
		{"medium fallback", []string{"high", "medium"}, nil, "medium"},
		{"first fallback", []string{"high", "xhigh"}, nil, "high"},
		{"manual default", []string{"low", "high"}, ptr("high"), "high"},
		{"skip mode fallback", []string{"ultra", "high"}, nil, "high"},
		{"legacy ultra default", []string{"low", "ultra"}, ptr("ultra"), "low"},
	} {
		t.Run(test.name, func(t *testing.T) {
			model, _, effective, err := BuildCodexClientModel("gpt-6.1-sol", 0, ClientModelOverrides{
				SupportedReasoningLevels: &test.levels, DefaultReasoningLevel: test.custom,
			})
			if err != nil || effective.DefaultReasoningLevel != test.want || model["default_reasoning_level"] != test.want {
				t.Fatalf("default reasoning = %q / %v, err=%v", effective.DefaultReasoningLevel, model["default_reasoning_level"], err)
			}
		})
	}
}

func TestCodexLegacyModeOverridesRemainReadable(t *testing.T) {
	for _, test := range []struct {
		model string
		want  []string
	}{
		{"gpt-6.3-astra", []string{"low", "ultra", "persistent"}},
		{"gpt-6.1-sol", []string{"low", "ultra"}},
	} {
		levels := []string{"ultra", "persistent"}
		overrides := ClientModelOverrides{SupportedReasoningLevels: &levels, DefaultReasoningLevel: ptr("persistent")}
		if err := overrides.Validate(); err != nil {
			t.Fatalf("previously valid stored overrides must still load: %v", err)
		}
		model, _, effective, err := BuildCodexClientModel(test.model, 0, overrides)
		if err != nil {
			t.Fatal(err)
		}
		got, err := codexReasoningEfforts(model["supported_reasoning_levels"])
		if err != nil || !reflect.DeepEqual(got, test.want) || !reflect.DeepEqual(effective.SupportedReasoningLevels, test.want) ||
			model["default_reasoning_level"] != "low" || effective.DefaultReasoningLevel != "low" {
			t.Errorf("%s: levels=%v default=%v effective=%+v", test.model, got, model["default_reasoning_level"], effective)
		}
	}
}

func TestCodexClientUpdateCapabilities(t *testing.T) {
	for _, id := range []string{"gpt-6.1-sol", "gpt-6-sol", "gpt-6-luna", "gpt-6-astra"} {
		model, _, _, err := BuildCodexClientModel(id, 0, ClientModelOverrides{})
		if err != nil || model["supports_reasoning_effort_updates"] != true {
			t.Errorf("%s capability = %v, %v", id, model["supports_reasoning_effort_updates"], err)
		}
	}
	model, _, _, _ := BuildCodexClientModel("unknown-model", 0, ClientModelOverrides{})
	if model["supports_reasoning_effort_updates"] == true {
		t.Fatal("unknown model advertises updates")
	}
}

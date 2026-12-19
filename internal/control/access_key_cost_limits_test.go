package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"gpt-load/internal/accessquota"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/storage/models"
)

func TestAccessKeyCostLimitRulesCreateAndReconcileDesiredList(t *testing.T) {
	t.Parallel()
	fixture, engine := newAccessKeyCostLimitHTTPFixture(t)
	created := serveAccessKeyCostLimitRequest(t, engine, http.MethodPost, "/api/access-keys", `{
		"name":"limited",
		"cost_limit_rules":[
			{"kind":"total","limit_usd":"100"},
			{"kind":"periodic","limit_usd":"20","period_seconds":18000},
			{"kind":"periodic","limit_usd":"30","period_seconds":86400}
		]
	}`, "00000000-0000-4000-8000-000000009001")
	if created.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", created.Code, created.Body.String())
	}

	var createdEnvelope struct {
		Data AccessKeyCreateResult `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdEnvelope); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if len(createdEnvelope.Data.CostLimitRules) != 3 {
		t.Fatalf("created rules = %#v", createdEnvelope.Data.CostLimitRules)
	}
	rules := loadAccessKeyCostLimitRules(t, fixture, createdEnvelope.Data.ID)
	if len(rules) != 3 {
		t.Fatalf("stored rules = %#v", rules)
	}
	var stateCount int64
	if err := fixture.db.Model(&models.AccessKeyCostLimitState{}).
		Where("rule_id IN ?", []uint{rules[0].ID, rules[1].ID, rules[2].ID}).
		Count(&stateCount).Error; err != nil {
		t.Fatalf("count cost limit states: %v", err)
	}
	if stateCount != 3 {
		t.Fatalf("state count = %d, want 3", stateCount)
	}

	periodic := make([]models.AccessKeyCostLimitRule, 0, 2)
	for _, rule := range rules {
		if rule.Kind == models.AccessKeyCostLimitKindPeriodic {
			periodic = append(periodic, rule)
		}
	}
	sort.Slice(periodic, func(i, j int) bool { return periodic[i].PeriodSeconds < periodic[j].PeriodSeconds })
	if err := fixture.db.Model(&models.AccessKeyCostLimitState{}).
		Where("rule_id = ?", periodic[0].ID).
		Updates(map[string]any{
			"used_nano_usd":        int64(15_000_000_000),
			"window_started_at_ms": int64(1_787_184_000_000),
			"window_ends_at_ms":    int64(1_787_202_000_000),
			"window_generation":    uint64(2),
			"snapshot_version":     uint64(4),
		}).Error; err != nil {
		t.Fatalf("seed periodic state: %v", err)
	}

	path := fmt.Sprintf("/api/access-keys/%d", createdEnvelope.Data.ID)
	updated := serveAccessKeyCostLimitRequest(t, engine, http.MethodPut, path, fmt.Sprintf(`{
		"cost_limit_rules":[
			{"id":%d,"kind":"total","limit_usd":"120"},
			{"id":%d,"kind":"periodic","limit_usd":"25","period_seconds":18000},
			{"kind":"periodic","limit_usd":"40","period_seconds":36000}
		]
	}`, rules[0].ID, periodic[0].ID), "")
	if updated.Code != http.StatusOK {
		t.Fatalf("PUT amount/delete/add = %d %s, want 200", updated.Code, updated.Body.String())
	}
	current := loadAccessKeyCostLimitRules(t, fixture, createdEnvelope.Data.ID)
	if len(current) != 3 {
		t.Fatalf("updated stored rules = %#v", current)
	}
	var preserved models.AccessKeyCostLimitState
	if err := fixture.db.First(&preserved, periodic[0].ID).Error; err != nil {
		t.Fatalf("load preserved state: %v", err)
	}
	if preserved.UsedNanoUSD != 15_000_000_000 || preserved.RuleRevision != periodic[0].RuleRevision ||
		preserved.WindowGeneration != 2 {
		t.Fatalf("amount update reset state = %#v", preserved)
	}
	var deletedCount int64
	if err := fixture.db.Model(&models.AccessKeyCostLimitRule{}).
		Where("id = ?", periodic[1].ID).Count(&deletedCount).Error; err != nil {
		t.Fatalf("count deleted rule: %v", err)
	}
	if deletedCount != 0 {
		t.Fatalf("removed desired-list rule still exists")
	}

	changedDuration := serveAccessKeyCostLimitRequest(t, engine, http.MethodPut, path, fmt.Sprintf(`{
		"cost_limit_rules":[
			{"id":%d,"kind":"total","limit_usd":"120"},
			{"id":%d,"kind":"periodic","limit_usd":"25","period_seconds":21600},
			{"id":%d,"kind":"periodic","limit_usd":"40","period_seconds":36000}
		]
	}`, current[0].ID, periodic[0].ID, current[2].ID), "")
	if changedDuration.Code != http.StatusOK {
		t.Fatalf("PUT duration = %d %s, want 200", changedDuration.Code, changedDuration.Body.String())
	}
	var reset models.AccessKeyCostLimitState
	if err := fixture.db.First(&reset, periodic[0].ID).Error; err != nil {
		t.Fatalf("load reset state: %v", err)
	}
	if reset.RuleRevision != periodic[0].RuleRevision+1 || reset.UsedNanoUSD != 0 ||
		reset.WindowStartedAtMS != nil || reset.WindowEndsAtMS != nil || reset.WindowGeneration != 0 {
		t.Fatalf("duration update state = %#v, want reset next revision", reset)
	}
}

func TestAccessKeyCostLimitRulesResetOnlySelectedRules(t *testing.T) {
	t.Parallel()
	fixture, engine := newAccessKeyCostLimitHTTPFixture(t)
	created := serveAccessKeyCostLimitRequest(t, engine, http.MethodPost, "/api/access-keys", `{
		"name":"resettable",
		"cost_limit_rules":[
			{"kind":"total","limit_usd":"100"},
			{"kind":"periodic","limit_usd":"20","period_seconds":18000},
			{"kind":"periodic","limit_usd":"30","period_seconds":86400}
		]
	}`, "00000000-0000-4000-8000-000000009004")
	if created.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", created.Code, created.Body.String())
	}
	var envelope struct {
		Data AccessKeyCreateResult `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	rules := envelope.Data.CostLimitRules
	if len(rules) != 3 {
		t.Fatalf("created rules = %#v", rules)
	}

	now := time.Unix(1_787_184_000, 0).UTC()
	ticket, decision := fixture.accessQuota.Admit(envelope.Data.ID, now)
	if !decision.Allowed {
		t.Fatalf("Admit() = %#v", decision)
	}
	fixture.accessQuota.Complete(ticket, 15_000_000_000)

	response := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		fmt.Sprintf("/api/access-keys/%d/cost-limits/reset", envelope.Data.ID),
		fmt.Sprintf(`{"rule_ids":[%d,%d]}`, rules[0].ID, rules[1].ID),
		"",
	)
	if response.Code != http.StatusOK {
		t.Fatalf("POST reset = %d %s, want 200", response.Code, response.Body.String())
	}

	view := fixture.accessQuota.Snapshot(envelope.Data.ID, now.Add(time.Minute))
	if len(view.Rules) != 3 {
		t.Fatalf("runtime rules = %#v", view.Rules)
	}
	if view.Rules[0].ID != rules[0].ID || view.Rules[0].UsedNanoUSD != 0 ||
		view.Rules[0].Status != accessquota.RuleStatusAvailable {
		t.Fatalf("reset total runtime = %#v", view.Rules[0])
	}
	if view.Rules[1].ID != rules[1].ID || view.Rules[1].UsedNanoUSD != 0 ||
		view.Rules[1].Status != accessquota.RuleStatusInactive ||
		view.Rules[1].WindowStartedAtMS != nil || view.Rules[1].WindowEndsAtMS != nil {
		t.Fatalf("reset periodic runtime = %#v", view.Rules[1])
	}
	if view.Rules[2].ID != rules[2].ID || view.Rules[2].UsedNanoUSD != 15_000_000_000 ||
		view.Rules[2].Status != accessquota.RuleStatusAvailable ||
		view.Rules[2].WindowStartedAtMS == nil || view.Rules[2].WindowEndsAtMS == nil {
		t.Fatalf("unselected periodic runtime = %#v", view.Rules[2])
	}

	stored := loadAccessKeyCostLimitRules(t, fixture, envelope.Data.ID)
	for index, rule := range stored {
		wantRevision := uint64(1)
		if index < 2 {
			wantRevision = 2
		}
		if rule.RuleRevision != wantRevision {
			t.Fatalf("rule %d revision = %d, want %d", rule.ID, rule.RuleRevision, wantRevision)
		}
		var state models.AccessKeyCostLimitState
		if err := fixture.db.First(&state, rule.ID).Error; err != nil {
			t.Fatal(err)
		}
		if index < 2 && (state.RuleRevision != 2 || state.UsedNanoUSD != 0 ||
			state.WindowStartedAtMS != nil || state.WindowEndsAtMS != nil ||
			state.WindowGeneration != 0 || state.SnapshotVersion != 1) {
			t.Fatalf("reset state for rule %d = %#v", rule.ID, state)
		}
	}
}

func TestAccessKeyCostLimitRulesResetRejectsInvalidSelection(t *testing.T) {
	t.Parallel()
	_, engine := newAccessKeyCostLimitHTTPFixture(t)
	created := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		"/api/access-keys",
		`{"name":"limited","cost_limit_rules":[{"kind":"total","limit_usd":"10"}]}`,
		"00000000-0000-4000-8000-000000009005",
	)
	if created.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", created.Code, created.Body.String())
	}
	var envelope struct {
		Data AccessKeyCreateResult `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}

	for _, body := range []string{`{"rule_ids":[]}`, `{"rule_ids":[1,1]}`, `{"rule_ids":[999999]}`} {
		response := serveAccessKeyCostLimitRequest(
			t,
			engine,
			http.MethodPost,
			fmt.Sprintf("/api/access-keys/%d/cost-limits/reset", envelope.Data.ID),
			body,
			"",
		)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("POST reset %s = %d %s, want 400", body, response.Code, response.Body.String())
		}
	}
}

func TestAccessKeyCostLimitRulesAreValidatedAndIdempotent(t *testing.T) {
	t.Parallel()
	fixture, engine := newAccessKeyCostLimitHTTPFixture(t)
	const idempotencyKey = "00000000-0000-4000-8000-000000009002"
	payload := `{"name":"idempotent","cost_limit_rules":[{"kind":"total","limit_usd":"10"}]}`
	first := serveAccessKeyCostLimitRequest(t, engine, http.MethodPost, "/api/access-keys", payload, idempotencyKey)
	second := serveAccessKeyCostLimitRequest(t, engine, http.MethodPost, "/api/access-keys", payload, idempotencyKey)
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("idempotent POST = %d/%d, bodies=%s / %s", first.Code, second.Code, first.Body.String(), second.Body.String())
	}
	var keyCount, ruleCount, stateCount int64
	if err := fixture.db.Model(&models.AccessKey{}).Count(&keyCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&models.AccessKeyCostLimitRule{}).Count(&ruleCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Model(&models.AccessKeyCostLimitState{}).Count(&stateCount).Error; err != nil {
		t.Fatal(err)
	}
	if keyCount != 1 || ruleCount != 1 || stateCount != 1 {
		t.Fatalf("idempotent counts = key:%d rule:%d state:%d", keyCount, ruleCount, stateCount)
	}

	invalid := []string{
		`{"name":"zero","cost_limit_rules":[{"kind":"total","limit_usd":"0"}]}`,
		`{"name":"duplicate","cost_limit_rules":[{"kind":"periodic","limit_usd":"1","period_seconds":300},{"kind":"periodic","limit_usd":"2","period_seconds":300}]}`,
		`{"name":"null","cost_limit_rules":null}`,
	}
	for index, body := range invalid {
		response := serveAccessKeyCostLimitRequest(
			t, engine, http.MethodPost, "/api/access-keys", body,
			fmt.Sprintf("00000000-0000-4000-8000-%012d", 9100+index),
		)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid payload %d = %d %s, want 400", index, response.Code, response.Body.String())
		}
	}
}

func TestAccessKeyCostLimitRuleKindCannotBeChangedInPlace(t *testing.T) {
	t.Parallel()
	fixture, engine := newAccessKeyCostLimitHTTPFixture(t)
	created := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		"/api/access-keys",
		`{"name":"fixed-kind","cost_limit_rules":[{"kind":"total","limit_usd":"10"}]}`,
		"00000000-0000-4000-8000-000000009003",
	)
	if created.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", created.Code, created.Body.String())
	}
	var envelope struct {
		Data AccessKeyCreateResult `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	rule := envelope.Data.CostLimitRules[0]
	updated := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPut,
		fmt.Sprintf("/api/access-keys/%d", envelope.Data.ID),
		fmt.Sprintf(
			`{"cost_limit_rules":[{"id":%d,"kind":"periodic","limit_usd":"10","period_seconds":300}]}`,
			rule.ID,
		),
		"",
	)
	if updated.Code != http.StatusBadRequest {
		t.Fatalf("PUT kind change = %d %s, want 400", updated.Code, updated.Body.String())
	}
	stored := loadAccessKeyCostLimitRules(t, fixture, envelope.Data.ID)
	if len(stored) != 1 || stored[0].ID != rule.ID || stored[0].Kind != models.AccessKeyCostLimitKindTotal ||
		stored[0].RuleRevision != 1 {
		t.Fatalf("stored rules after rejected kind change = %#v", stored)
	}
}

func TestAccessKeyCostLimitRulesAllowRetainedPeriodPermutations(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		initial []int64
		desired []int64
	}{
		{name: "two rule swap", initial: []int64{300, 600}, desired: []int64{600, 300}},
		{name: "three rule rotation", initial: []int64{300, 600, 900}, desired: []int64{600, 900, 300}},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertAccessKeyCostLimitPeriodPermutation(
				t,
				newServiceFixture(t),
				test.initial,
				test.desired,
			)
		})
	}
}

func assertAccessKeyCostLimitPeriodPermutation(
	t *testing.T,
	fixture serviceFixture,
	initial []int64,
	desired []int64,
) {
	t.Helper()
	if len(initial) == 0 || len(initial) != len(desired) {
		t.Fatalf("invalid permutation fixture: initial=%v desired=%v", initial, desired)
	}
	definitions := make([]AccessKeyCostLimitRuleRequest, 0, len(initial))
	for _, period := range initial {
		definitions = append(definitions, AccessKeyCostLimitRuleRequest{
			Kind: accessquota.KindPeriodic, LimitUSD: "10", PeriodSeconds: period,
		})
	}
	created, err := fixture.service.CreateAccessKey(t.Context(), AccessKeyCreateRequest{
		Name: "period-permutation",
		CostLimitRules: OptionalAccessKeyCostLimitRules{
			Set: true, Values: definitions,
		},
	})
	if err != nil {
		t.Fatalf("CreateAccessKey() error = %v", err)
	}
	current := loadAccessKeyCostLimitRules(t, fixture, created.ID)
	if len(current) != len(initial) {
		t.Fatalf("created rules = %#v, want %d", current, len(initial))
	}
	for index, rule := range current {
		windowStart := int64(1_000)
		windowEnd := windowStart + rule.PeriodSeconds*1_000
		if err := fixture.db.Model(&models.AccessKeyCostLimitState{}).
			Where("rule_id = ?", rule.ID).
			Updates(map[string]any{
				"used_nano_usd":        int64(index + 1),
				"window_started_at_ms": windowStart,
				"window_ends_at_ms":    windowEnd,
				"window_generation":    uint64(2),
				"snapshot_version":     uint64(3),
			}).Error; err != nil {
			t.Fatalf("seed rule %d state: %v", rule.ID, err)
		}
	}

	desiredRules := make([]AccessKeyCostLimitRuleRequest, 0, len(desired))
	for index, period := range desired {
		desiredRules = append(desiredRules, AccessKeyCostLimitRuleRequest{
			ID: current[index].ID, Kind: accessquota.KindPeriodic,
			LimitUSD: "10", PeriodSeconds: period,
		})
	}
	if _, err := fixture.service.UpdateAccessKey(t.Context(), created.ID, AccessKeyUpdateRequest{
		CostLimitRules: OptionalAccessKeyCostLimitRules{Set: true, Values: desiredRules},
	}); err != nil {
		t.Fatalf("UpdateAccessKey(period permutation) error = %v", err)
	}

	var finalRules []models.AccessKeyCostLimitRule
	if err := fixture.db.Where("access_key_id = ?", created.ID).Order("id ASC").Find(&finalRules).Error; err != nil {
		t.Fatal(err)
	}
	finalByID := make(map[uint]models.AccessKeyCostLimitRule, len(finalRules))
	for _, rule := range finalRules {
		finalByID[rule.ID] = rule
	}
	for index, original := range current {
		final, exists := finalByID[original.ID]
		if !exists || final.PeriodSeconds != desired[index] ||
			final.RuleRevision != original.RuleRevision+1 {
			t.Fatalf(
				"final rule %d = %#v, want period %d revision %d",
				original.ID,
				final,
				desired[index],
				original.RuleRevision+1,
			)
		}
		var state models.AccessKeyCostLimitState
		if err := fixture.db.First(&state, original.ID).Error; err != nil {
			t.Fatal(err)
		}
		if state.RuleRevision != original.RuleRevision+1 || state.UsedNanoUSD != 0 ||
			state.WindowStartedAtMS != nil || state.WindowEndsAtMS != nil ||
			state.WindowGeneration != 0 || state.SnapshotVersion != 1 {
			t.Fatalf("reset state for rule %d = %#v", original.ID, state)
		}
	}
}

func TestAccessKeyCostLimitAdjustmentPreservesStateAndIsIdempotent(t *testing.T) {
	t.Parallel()
	fixture, engine := newAccessKeyCostLimitHTTPFixture(t)
	created := serveAccessKeyCostLimitRequest(t, engine, http.MethodPost, "/api/access-keys", `{
		"name":"adjustable",
		"cost_limit_rules":[
			{"kind":"total","limit_usd":"100"},
			{"kind":"periodic","limit_usd":"20","period_seconds":18000}
		]
	}`, "00000000-0000-4000-8000-000000009100")
	if created.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", created.Code, created.Body.String())
	}
	var createdEnvelope struct {
		Data AccessKeyCreateResult `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdEnvelope); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if len(createdEnvelope.Data.CostLimitRules) != 2 {
		t.Fatalf("created rules = %#v", createdEnvelope.Data.CostLimitRules)
	}
	totalRule := createdEnvelope.Data.CostLimitRules[0]
	periodicRule := createdEnvelope.Data.CostLimitRules[1]

	now := time.Unix(1_787_184_000, 0).UTC()
	fixture.service.now = func() time.Time { return now }
	ticket, decision := fixture.accessQuota.Admit(createdEnvelope.Data.ID, now)
	if !decision.Allowed {
		t.Fatalf("Admit() = %#v", decision)
	}
	fixture.accessQuota.Complete(ticket, 15_000_000_000)
	before := fixture.accessQuota.Snapshot(createdEnvelope.Data.ID, now)
	if len(before.Rules) != 2 || before.Rules[1].WindowStartedAtMS == nil ||
		before.Rules[1].WindowEndsAtMS == nil {
		t.Fatalf("runtime before adjustment = %#v", before)
	}
	const seededSnapshotVersion = uint64(9)
	if err := fixture.db.Model(&models.AccessKeyCostLimitState{}).
		Where("rule_id = ?", totalRule.ID).
		Updates(map[string]any{
			"used_nano_usd":    int64(15_000_000_000),
			"snapshot_version": seededSnapshotVersion,
		}).Error; err != nil {
		t.Fatalf("seed total state: %v", err)
	}
	if err := fixture.db.Model(&models.AccessKeyCostLimitState{}).
		Where("rule_id = ?", periodicRule.ID).
		Updates(map[string]any{
			"used_nano_usd":        int64(15_000_000_000),
			"window_started_at_ms": *before.Rules[1].WindowStartedAtMS,
			"window_ends_at_ms":    *before.Rules[1].WindowEndsAtMS,
			"window_generation":    before.Rules[1].WindowGeneration,
			"snapshot_version":     seededSnapshotVersion,
		}).Error; err != nil {
		t.Fatalf("seed periodic state: %v", err)
	}

	adjustPath := fmt.Sprintf("/api/access-keys/%d/cost-limits/adjust", createdEnvelope.Data.ID)
	increaseBody := fmt.Sprintf(
		`{"rule_id":%d,"direction":"increase","amount_usd":"10"}`,
		totalRule.ID,
	)
	const increaseKey = "00000000-0000-4000-8000-000000009101"
	increased := serveAccessKeyCostLimitRequest(t, engine, http.MethodPost, adjustPath, increaseBody, increaseKey)
	if increased.Code != http.StatusOK {
		t.Fatalf("POST adjust increase = %d %s, want 200", increased.Code, increased.Body.String())
	}
	var increasedEnvelope struct {
		Data AccessKeyCostLimitAdjustResult `json:"data"`
	}
	if err := json.Unmarshal(increased.Body.Bytes(), &increasedEnvelope); err != nil {
		t.Fatalf("decode adjust response: %v", err)
	}
	adjusted := increasedEnvelope.Data
	if adjusted.Replayed || adjusted.Rule.ID != totalRule.ID || adjusted.Rule.Kind != accessquota.KindTotal ||
		adjusted.Rule.LimitUSD != "110" || adjusted.Rule.PeriodSeconds != 0 {
		t.Fatalf("adjust response rule = %#v replayed=%v", adjusted.Rule, adjusted.Replayed)
	}
	if adjusted.CostLimitStatus == nil || !adjusted.CostLimitStatus.Allowed ||
		!adjusted.CostLimitStatus.Recoverable || len(adjusted.CostLimitStatus.Rules) != 2 {
		t.Fatalf("adjust response status = %#v", adjusted.CostLimitStatus)
	}
	totalStatus := findCostLimitRuleStatus(t, *adjusted.CostLimitStatus, totalRule.ID)
	if totalStatus.LimitUSD != "110" || totalStatus.UsedUSD != "15" ||
		totalStatus.RemainingUSD != "95" || totalStatus.Status != accessquota.RuleStatusAvailable {
		t.Fatalf("adjusted total status = %#v", totalStatus)
	}
	periodicStatus := findCostLimitRuleStatus(t, *adjusted.CostLimitStatus, periodicRule.ID)
	if periodicStatus.LimitUSD != "20" || periodicStatus.UsedUSD != "15" ||
		periodicStatus.RemainingUSD != "5" ||
		periodicStatus.WindowStartedAtMS == nil || periodicStatus.WindowEndsAtMS == nil ||
		*periodicStatus.WindowStartedAtMS != *before.Rules[1].WindowStartedAtMS ||
		*periodicStatus.WindowEndsAtMS != *before.Rules[1].WindowEndsAtMS {
		t.Fatalf("adjusted periodic status = %#v", periodicStatus)
	}
	stored := loadAccessKeyCostLimitRules(t, fixture, createdEnvelope.Data.ID)
	if stored[0].ID != totalRule.ID || stored[0].LimitNanoUSD != 110_000_000_000 ||
		stored[0].RuleRevision != 1 {
		t.Fatalf("stored total rule = %#v", stored[0])
	}
	var totalState models.AccessKeyCostLimitState
	if err := fixture.db.First(&totalState, totalRule.ID).Error; err != nil {
		t.Fatalf("load total state: %v", err)
	}
	if totalState.UsedNanoUSD != 15_000_000_000 || totalState.RuleRevision != 1 ||
		totalState.WindowStartedAtMS != nil || totalState.WindowEndsAtMS != nil ||
		totalState.WindowGeneration != 0 || totalState.SnapshotVersion != seededSnapshotVersion {
		t.Fatalf("total state after adjustment = %#v", totalState)
	}

	replayed := serveAccessKeyCostLimitRequest(t, engine, http.MethodPost, adjustPath, increaseBody, increaseKey)
	if replayed.Code != http.StatusOK {
		t.Fatalf("POST adjust replay = %d %s, want 200", replayed.Code, replayed.Body.String())
	}
	var replayedEnvelope struct {
		Data AccessKeyCostLimitAdjustResult `json:"data"`
	}
	if err := json.Unmarshal(replayed.Body.Bytes(), &replayedEnvelope); err != nil {
		t.Fatalf("decode replay response: %v", err)
	}
	if !replayedEnvelope.Data.Replayed || replayedEnvelope.Data.Rule.LimitUSD != "110" {
		t.Fatalf("replay data = %#v", replayedEnvelope.Data)
	}
	stored = loadAccessKeyCostLimitRules(t, fixture, createdEnvelope.Data.ID)
	if stored[0].LimitNanoUSD != 110_000_000_000 {
		t.Fatalf("idempotent replay changed limit = %#v", stored[0])
	}

	periodicIncrease := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		adjustPath,
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"5"}`, periodicRule.ID),
		"00000000-0000-4000-8000-000000009102",
	)
	if periodicIncrease.Code != http.StatusOK {
		t.Fatalf("POST adjust periodic = %d %s, want 200", periodicIncrease.Code, periodicIncrease.Body.String())
	}
	var periodicEnvelope struct {
		Data AccessKeyCostLimitAdjustResult `json:"data"`
	}
	if err := json.Unmarshal(periodicIncrease.Body.Bytes(), &periodicEnvelope); err != nil {
		t.Fatalf("decode periodic adjust: %v", err)
	}
	periodicAdjusted := findCostLimitRuleStatus(t, *periodicEnvelope.Data.CostLimitStatus, periodicRule.ID)
	if periodicAdjusted.LimitUSD != "25" || periodicAdjusted.UsedUSD != "15" ||
		periodicAdjusted.RemainingUSD != "10" ||
		periodicAdjusted.WindowStartedAtMS == nil || periodicAdjusted.WindowEndsAtMS == nil ||
		*periodicAdjusted.WindowStartedAtMS != *before.Rules[1].WindowStartedAtMS ||
		*periodicAdjusted.WindowEndsAtMS != *before.Rules[1].WindowEndsAtMS {
		t.Fatalf("periodic adjusted status = %#v", periodicAdjusted)
	}
	var periodicState models.AccessKeyCostLimitState
	if err := fixture.db.First(&periodicState, periodicRule.ID).Error; err != nil {
		t.Fatalf("load periodic state: %v", err)
	}
	if periodicState.UsedNanoUSD != 15_000_000_000 || periodicState.RuleRevision != 1 ||
		periodicState.WindowGeneration != before.Rules[1].WindowGeneration ||
		periodicState.WindowStartedAtMS == nil || periodicState.WindowEndsAtMS == nil ||
		*periodicState.WindowStartedAtMS != *before.Rules[1].WindowStartedAtMS ||
		*periodicState.WindowEndsAtMS != *before.Rules[1].WindowEndsAtMS ||
		periodicState.SnapshotVersion != seededSnapshotVersion {
		t.Fatalf("periodic state after adjustment = %#v", periodicState)
	}

	decreased := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		adjustPath,
		fmt.Sprintf(`{"rule_id":%d,"direction":"decrease","amount_usd":"96"}`, totalRule.ID),
		"00000000-0000-4000-8000-000000009103",
	)
	if decreased.Code != http.StatusOK {
		t.Fatalf("POST adjust decrease below used = %d %s, want 200", decreased.Code, decreased.Body.String())
	}
	var decreasedEnvelope struct {
		Data AccessKeyCostLimitAdjustResult `json:"data"`
	}
	if err := json.Unmarshal(decreased.Body.Bytes(), &decreasedEnvelope); err != nil {
		t.Fatalf("decode decrease response: %v", err)
	}
	decreasedData := decreasedEnvelope.Data
	if decreasedData.Rule.LimitUSD != "14" || decreasedData.CostLimitStatus == nil ||
		decreasedData.CostLimitStatus.Allowed || decreasedData.CostLimitStatus.Recoverable ||
		decreasedData.CostLimitStatus.NextAvailableAtMS != nil {
		t.Fatalf("decreased response = %#v", decreasedData)
	}
	exhaustedTotal := findCostLimitRuleStatus(t, *decreasedData.CostLimitStatus, totalRule.ID)
	if exhaustedTotal.LimitUSD != "14" || exhaustedTotal.UsedUSD != "15" ||
		exhaustedTotal.RemainingUSD != "0" || exhaustedTotal.Status != accessquota.RuleStatusExhausted {
		t.Fatalf("decreased total status = %#v", exhaustedTotal)
	}
	stored = loadAccessKeyCostLimitRules(t, fixture, createdEnvelope.Data.ID)
	if stored[0].LimitNanoUSD != 14_000_000_000 || stored[0].RuleRevision != 1 {
		t.Fatalf("decreased stored total rule = %#v", stored[0])
	}
	if err := fixture.db.First(&totalState, totalRule.ID).Error; err != nil {
		t.Fatalf("reload total state: %v", err)
	}
	if totalState.UsedNanoUSD != 15_000_000_000 || totalState.RuleRevision != 1 ||
		totalState.WindowStartedAtMS != nil || totalState.WindowEndsAtMS != nil ||
		totalState.WindowGeneration != 0 || totalState.SnapshotVersion != seededSnapshotVersion {
		t.Fatalf("total state changed by decrease = %#v", totalState)
	}
}

func TestAccessKeyCostLimitAdjustmentRejectsInvalidRequests(t *testing.T) {
	t.Parallel()
	fixture, engine := newAccessKeyCostLimitHTTPFixture(t)
	nextSeed := byte(0x21)
	createKey := func(name, limit, key string) AccessKeyCreateResult {
		t.Helper()
		fixture.service.random = bytes.NewReader(bytes.Repeat([]byte{nextSeed}, 16))
		nextSeed++
		response := serveAccessKeyCostLimitRequest(
			t,
			engine,
			http.MethodPost,
			"/api/access-keys",
			fmt.Sprintf(`{"name":%q,"cost_limit_rules":[{"kind":"total","limit_usd":%q}]}`, name, limit),
			key,
		)
		if response.Code != http.StatusOK {
			t.Fatalf("POST create %s = %d %s", name, response.Code, response.Body.String())
		}
		var envelope struct {
			Data AccessKeyCreateResult `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode create %s: %v", name, err)
		}
		return envelope.Data
	}
	first := createKey("first", "10", "00000000-0000-4000-8000-000000009200")
	second := createKey("second", "5", "00000000-0000-4000-8000-000000009201")
	maxed := createKey("maxed", "9223372036.854775807", "00000000-0000-4000-8000-000000009202")
	firstRule := first.CostLimitRules[0]
	secondRule := second.CostLimitRules[0]
	maxedRule := maxed.CostLimitRules[0]
	path := fmt.Sprintf("/api/access-keys/%d/cost-limits/adjust", first.ID)

	invalidBodies := []string{
		`{"rule_id":0,"direction":"increase","amount_usd":"1"}`,
		fmt.Sprintf(`{"rule_id":%d,"direction":"up","amount_usd":"1"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"","amount_usd":"1"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"0"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"-1"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1.0000000001"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":""}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"abc"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":" 1"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"decrease","amount_usd":"10"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"decrease","amount_usd":"11"}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1"}`, secondRule.ID),
		`{"rule_id":999999,"direction":"increase","amount_usd":"1"}`,
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1","extra":true}`, firstRule.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1"} trailing`, firstRule.ID),
	}
	for index, body := range invalidBodies {
		response := serveAccessKeyCostLimitRequest(
			t,
			engine,
			http.MethodPost,
			path,
			body,
			fmt.Sprintf("00000000-0000-4000-8000-%012d", 9210+index),
		)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("adjust body %d = %d %s, want 400", index, response.Code, response.Body.String())
		}
	}
	overflow := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		fmt.Sprintf("/api/access-keys/%d/cost-limits/adjust", maxed.ID),
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"0.000000001"}`, maxedRule.ID),
		"00000000-0000-4000-8000-000000009230",
	)
	if overflow.Code != http.StatusBadRequest {
		t.Fatalf("adjust overflow = %d %s, want 400", overflow.Code, overflow.Body.String())
	}
	missingKey := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		"/api/access-keys/999999/cost-limits/adjust",
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1"}`, firstRule.ID),
		"00000000-0000-4000-8000-000000009231",
	)
	if missingKey.Code != http.StatusNotFound {
		t.Fatalf("adjust missing key = %d %s, want 404", missingKey.Code, missingKey.Body.String())
	}
	missingIdempotency := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		path,
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1"}`, firstRule.ID),
		"",
	)
	if missingIdempotency.Code != http.StatusPreconditionRequired {
		t.Fatalf("adjust missing idempotency key = %d %s, want 412", missingIdempotency.Code, missingIdempotency.Body.String())
	}
	invalidIdempotency := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		path,
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1"}`, firstRule.ID),
		"not-a-uuid",
	)
	if invalidIdempotency.Code != http.StatusBadRequest {
		t.Fatalf("adjust invalid idempotency key = %d %s, want 400", invalidIdempotency.Code, invalidIdempotency.Body.String())
	}
	stored := loadAccessKeyCostLimitRules(t, fixture, first.ID)
	if len(stored) != 1 || stored[0].LimitNanoUSD != 10_000_000_000 || stored[0].RuleRevision != 1 {
		t.Fatalf("invalid adjustments modified stored rule = %#v", stored)
	}
}

func TestAccessKeyCostLimitAdjustmentIdempotencyKeyReuseConflict(t *testing.T) {
	t.Parallel()
	fixture, engine := newAccessKeyCostLimitHTTPFixture(t)
	created := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		"/api/access-keys",
		`{"name":"conflict","cost_limit_rules":[{"kind":"total","limit_usd":"10"}]}`,
		"00000000-0000-4000-8000-000000009300",
	)
	if created.Code != http.StatusOK {
		t.Fatalf("POST = %d %s, want 200", created.Code, created.Body.String())
	}
	var createdEnvelope struct {
		Data AccessKeyCreateResult `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdEnvelope); err != nil {
		t.Fatal(err)
	}
	rule := createdEnvelope.Data.CostLimitRules[0]
	path := fmt.Sprintf("/api/access-keys/%d/cost-limits/adjust", createdEnvelope.Data.ID)
	const key = "00000000-0000-4000-8000-000000009301"
	first := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		path,
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"1"}`, rule.ID),
		key,
	)
	if first.Code != http.StatusOK {
		t.Fatalf("first adjust = %d %s, want 200", first.Code, first.Body.String())
	}
	conflict := serveAccessKeyCostLimitRequest(
		t,
		engine,
		http.MethodPost,
		path,
		fmt.Sprintf(`{"rule_id":%d,"direction":"increase","amount_usd":"2"}`, rule.ID),
		key,
	)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("reused key = %d %s, want 409", conflict.Code, conflict.Body.String())
	}
	var errorEnvelope struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(conflict.Body.Bytes(), &errorEnvelope); err != nil {
		t.Fatal(err)
	}
	if errorEnvelope.Code != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("reused key error code = %q", errorEnvelope.Code)
	}
	stored := loadAccessKeyCostLimitRules(t, fixture, createdEnvelope.Data.ID)
	if len(stored) != 1 || stored[0].LimitNanoUSD != 11_000_000_000 {
		t.Fatalf("stored rule after conflict = %#v", stored)
	}
	var operation models.ControlOperation
	if err := fixture.db.Where("idempotency_key = ?", key).Take(&operation).Error; err != nil {
		t.Fatalf("load control operation: %v", err)
	}
	if operation.OperationKind != string(operationKindAccessKeyCostLimitAdjust) ||
		operation.ResourceIdentity != fmt.Sprintf("access-key:%d", createdEnvelope.Data.ID) {
		t.Fatalf("control operation = %#v", operation)
	}
}

func findCostLimitRuleStatus(
	t *testing.T,
	status AccessKeyCostLimitStatus,
	ruleID uint,
) AccessKeyCostLimitRuleStatus {
	t.Helper()
	for _, rule := range status.Rules {
		if rule.ID == ruleID {
			return rule
		}
	}
	t.Fatalf("cost limit status missing rule %d: %#v", ruleID, status.Rules)
	return AccessKeyCostLimitRuleStatus{}
}

func newAccessKeyCostLimitHTTPFixture(t *testing.T) (serviceFixture, *gin.Engine) {
	t.Helper()
	initControlI18n(t)
	fixture := newServiceFixture(t)
	fixture.service.random = bytes.NewReader(bytes.Repeat([]byte{0x11}, 64))
	engine := gin.New()
	NewServer(&config.Config{AuthKey: "test-auth-key"}, fixture.service).RegisterRoutes(engine)
	return fixture, engine
}

func serveAccessKeyCostLimitRequest(
	t *testing.T,
	engine *gin.Engine,
	method, path, payload, idempotencyKey string,
) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, bytes.NewBufferString(payload))
	request.Header.Set("Authorization", "Bearer test-auth-key")
	request.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	engine.ServeHTTP(response, request)
	return response
}

func loadAccessKeyCostLimitRules(
	t *testing.T,
	fixture serviceFixture,
	accessKeyID uint,
) []models.AccessKeyCostLimitRule {
	t.Helper()
	var rules []models.AccessKeyCostLimitRule
	if err := fixture.db.Where("access_key_id = ?", accessKeyID).
		Order("CASE WHEN kind = 'total' THEN 0 ELSE 1 END ASC, period_seconds ASC, id ASC").Find(&rules).Error; err != nil {
		t.Fatalf("load cost limit rules: %v", err)
	}
	return rules
}

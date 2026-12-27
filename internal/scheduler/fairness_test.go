package scheduler

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"gpt-load/internal/channel"
	"gpt-load/internal/execution"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

func TestIteratorSharesProgressAcrossRequestsAndCandidateSets(t *testing.T) {
	registry := state.NewCredentialRegistry()
	entries := make([]state.CredentialEntry, 0, 3)
	for _, id := range []uint{11, 12, 13} {
		entries = append(entries, state.CredentialEntry{
			ID: id, GroupID: 1, Version: 1, IdentityGeneration: 1,
			Status: state.CredentialStatusActive, Fingerprint: "fixture", EncryptedValue: "cipher",
		})
	}
	if err := registry.ReplaceCredentials(entries); err != nil {
		t.Fatal(err)
	}
	snapshot := schedulerSnapshot()
	counts := make(map[uint]int)
	for request := range 600 {
		allowed := map[uint]struct{}{11: {}, 12: {}}
		if request%2 != 0 {
			allowed = map[uint]struct{}{12: {}, 13: {}}
		}
		iterator := New(snapshot, registry, Query{
			ClientProtocol: protocol.OpenAICompletions, Operation: execution.OperationChatCompletion,
			ExternalModel: modelPointer("gpt-4o"), AllowedCredentialIDs: allowed,
		})
		selected, err := iterator.Next()
		if err != nil {
			t.Fatal(err)
		}
		counts[selected.CredentialID]++
	}
	for _, id := range []uint{11, 12, 13} {
		if counts[id] != 200 {
			t.Fatalf("shared distribution = %v, want 200 allocations per credential", counts)
		}
	}
}

func newFairnessRegistry(t *testing.T) *state.CredentialRegistry {
	t.Helper()
	r := state.NewCredentialRegistry()
	for _, id := range []uint{11, 12} {
		if err := r.ApplyCredentialImport(1, []state.CredentialEntry{{
			ID: id, GroupID: 1, Version: 1, IdentityGeneration: 1,
			Status: state.CredentialStatusActive, Fingerprint: "fixture", EncryptedValue: "cipher",
		}}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func fairnessQuery(preferred uint) Query {
	return Query{ClientProtocol: protocol.OpenAICompletions, Operation: execution.OperationChatCompletion,
		ExternalModel: modelPointer("gpt-4o"), PreferredCredentialID: preferred}
}

func fairnessPick(t *testing.T, snapshot *state.ConfigSnapshot, registry *state.CredentialRegistry, preferred uint) uint {
	t.Helper()
	selection, err := New(snapshot, registry, fairnessQuery(preferred)).Next()
	if err != nil {
		t.Fatal(err)
	}
	return selection.CredentialID
}

func TestFairnessLimitsContinuousAllocationsWithoutDiscardingHistory(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	for range 1000 {
		if got := fairnessPick(t, snapshot, r, 11); got != 11 {
			t.Fatalf("affinity selected %d", got)
		}
	}
	for range 100 {
		if got := fairnessPick(t, snapshot, r, 0); got != 12 {
			t.Fatalf("catchup selected %d", got)
		}
	}
	if got := fairnessPick(t, snapshot, r, 0); got != 11 {
		t.Fatalf("continuous limit selected %d, want temporary alternative", got)
	}
	if got := fairnessPick(t, snapshot, r, 0); got != 12 {
		t.Fatalf("normal selection resumed with %d, want lagging member", got)
	}
	r.SchedulingState().WithLock(func(d *state.SchedulingLedger) {
		if d.Sequence != 1102 || d.Members[11].Progress.Compare(d.Members[12].Progress) <= 0 {
			t.Fatalf("history discarded or allocation missed: sequence=%d", d.Sequence)
		}
	})
}

func TestFairnessLifecycleRetainsOrCalibratesProgress(t *testing.T) {
	for _, test := range []struct {
		name      string
		change    func(*testing.T, *state.CredentialRegistry)
		calibrate bool
	}{
		{"normal refresh", func(t *testing.T, r *state.CredentialRegistry) {
			r.SetCredentialAuthState(12, state.CredentialAuthStateRefreshing)
			r.SetCredentialAuthState(12, state.CredentialAuthStateReady)
			if !r.ReplaceCredentialSecretIfMatch(12, 1, 2, "refreshed", "cipher-new") {
				t.Fatal("refresh failed")
			}
		}, false},
		{"disable and enable", func(t *testing.T, r *state.CredentialRegistry) {
			if err := r.SetCredentialStatus(12, state.CredentialStatusDisabled); err != nil {
				t.Fatal(err)
			}
			if err := r.SetCredentialStatus(12, state.CredentialStatusActive); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"zero weight", func(t *testing.T, r *state.CredentialRegistry) {
			zero := 0
			if err := r.UpdateCredentialConfig(12, state.CredentialStatusActive, &zero); err != nil {
				t.Fatal(err)
			}
			if err := r.UpdateCredentialConfig(12, state.CredentialStatusActive, nil); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"blacklist", func(_ *testing.T, r *state.CredentialRegistry) { r.SetBlacklisted(12); r.Recover(12) }, true},
		{"cooldown", func(t *testing.T, r *state.CredentialRegistry) {
			until := time.Now().Add(time.Hour)
			r.SetCooldown(12, until)
			if !r.ClearCooldownIfMatch(12, until) {
				t.Fatal("clear cooldown failed")
			}
		}, true},
		{"model cooldown expiry", func(t *testing.T, r *state.CredentialRegistry) {
			ref, _ := r.CredentialRef(12)
			past := time.Now().Add(-time.Hour)
			if _, changed := r.SetModelCooldown(ref, "gpt-4o", past.Add(time.Minute), past); !changed {
				t.Fatal("model cooldown not recorded")
			}
		}, true},
		{"quota model cooldown expiry", func(t *testing.T, r *state.CredentialRegistry) {
			ref, _ := r.CredentialRef(12)
			past := time.Now().Add(-time.Hour)
			if _, changed := r.SetQuotaCooldown(ref, "gpt-4o", past.Add(time.Minute), past); !changed {
				t.Fatal("quota model cooldown not recorded")
			}
		}, true},
		{"identity replacement", func(t *testing.T, r *state.CredentialRegistry) {
			if err := r.ApplyCredentialImport(1, []state.CredentialEntry{{ID: 12, GroupID: 1, Version: 2, IdentityGeneration: 2,
				Status: state.CredentialStatusActive, Fingerprint: "new-account", EncryptedValue: "cipher-new"}}); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newFairnessRegistry(t)
			snapshot := schedulerSnapshot()
			for range 1000 {
				fairnessPick(t, snapshot, r, 11)
			}
			test.change(t, r)
			if got := fairnessPick(t, snapshot, r, 0); got != 12 {
				t.Fatalf("first=%d", got)
			}
			want := uint(12)
			if test.calibrate {
				want = 11
			}
			if got := fairnessPick(t, snapshot, r, 0); got != want {
				t.Fatalf("second=%d want=%d", got, want)
			}
		})
	}
}

func TestFairnessDoesNotRestoreDeletedIdentityFromOldRequest(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	ref, _ := r.CredentialRef(12)
	query := fairnessQuery(0)
	query.AllowedCredentialRefs = map[uint]state.CredentialRef{12: ref}
	iterator := New(snapshot, r, query)
	r.RemoveCredential(12)
	if err := r.ApplyCredentialImport(1, []state.CredentialEntry{{ID: 12, GroupID: 1, Version: 2, IdentityGeneration: 2,
		Status: state.CredentialStatusActive, Fingerprint: "new-account", EncryptedValue: "cipher-new"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := iterator.Next(); !errors.Is(err, ErrExhausted) {
		t.Fatalf("old identity selected: %v", err)
	}
	r.SchedulingState().WithLock(func(d *state.SchedulingLedger) {
		if d.Sequence != 0 || d.Members[12].IdentityGeneration != 2 {
			t.Fatal("old request modified new member")
		}
	})
}

func TestFairnessConcurrentAllocationsAreAtomic(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	results := make(chan uint, 600)
	var workers sync.WaitGroup
	for range 12 {
		workers.Go(func() {
			for range 50 {
				selection, err := New(snapshot, r, fairnessQuery(0)).Next()
				if err != nil {
					t.Error(err)
					return
				}
				results <- selection.CredentialID
			}
		})
	}
	workers.Wait()
	close(results)
	counts := map[uint]int{}
	for id := range results {
		counts[id]++
	}
	if counts[11] != 300 || counts[12] != 300 {
		t.Fatalf("concurrent distribution=%v", counts)
	}
}

// 模型级冷却的凭据仍可服务其他模型，新成员的入场前沿必须继续包含它。
func TestFairnessModelCooldownKeepsNewMemberFrontier(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	for range 1000 {
		fairnessPick(t, snapshot, r, 11)
	}
	ref, _ := r.CredentialRef(11)
	now := time.Now()
	if _, changed := r.SetModelCooldown(ref, "gpt-4o", now.Add(time.Hour), now); !changed {
		t.Fatal("model cooldown not recorded")
	}
	if err := r.ApplyCredentialImport(1, []state.CredentialEntry{{ID: 13, GroupID: 1, Version: 1, IdentityGeneration: 1,
		Status: state.CredentialStatusActive, Fingerprint: "fixture", EncryptedValue: "cipher"}}); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		if got := fairnessPick(t, snapshot, r, 0); got != 12 {
			t.Fatalf("pick %d selected %d, want lagging member 12", i, got)
		}
	}
}

// 冷却期间其他模型的请求不得提前用掉校准标记；校准只发生一次，且不影响其他模型的排序。
func TestFairnessModelCooldownRealignsOnlyRecoveredModel(t *testing.T) {
	snapshot, err := state.Compile(state.CompileInput{ChannelRegistry: channel.NewRegistry(), Groups: []state.GroupConfig{{
		ConnectionType: "api_key", ID: 1, Name: "one", ChannelID: channel.OpenAI, Params: json.RawMessage(`{}`), Enabled: true,
		Models: []state.ModelConfig{{ID: "a", Alias: "a"}, {ID: "b", Alias: "b"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	r := newFairnessRegistry(t)
	start := time.Now()
	pick := func(model string, preferred uint, at time.Time) uint {
		t.Helper()
		query := fairnessQuery(preferred)
		query.ExternalModel = modelPointer(model)
		iterator := New(snapshot, r, query)
		iterator.now = func() time.Time { return at }
		selection, err := iterator.Next()
		if err != nil {
			t.Fatal(err)
		}
		return selection.CredentialID
	}
	share := func(model string, n int, at time.Time) int {
		count := 0
		for range n {
			if pick(model, 0, at) == 12 {
				count++
			}
		}
		return count
	}
	ref, _ := r.CredentialRef(12)
	if _, changed := r.SetModelCooldown(ref, "a", start.Add(time.Hour), start); !changed {
		t.Fatal("model cooldown not recorded")
	}
	for i := range 1000 {
		if pick("a", 0, start) != 11 {
			t.Fatal("cooled credential selected")
		}
		// 落后凭据连续承接 b；若 b 的请求触发了校准，第二次会选中 11。
		if i == 500 && (pick("b", 0, start) != 12 || pick("b", 0, start) != 12) {
			t.Fatal("cooldown of a changed the order for b")
		}
	}
	recovered := start.Add(2 * time.Hour)
	if got := share("a", 100, recovered); got < 49 || got > 51 {
		t.Fatalf("recovered credential took %d of 100", got)
	}
	// 标记已用掉：之后因亲和产生的正常欠额仍需补回。
	for range 50 {
		pick("a", 11, recovered)
	}
	if got := share("a", 40, recovered); got != 40 {
		t.Fatalf("lag after recovery was discarded: %d of 40", got)
	}
}

// 计数等请求不受模型级冷却限制，不能在冷却期间用掉该模型的校准标记。
func TestRecoveredModelKeepsMarkWhileCooling(t *testing.T) {
	now := time.Now()
	member := &state.SchedulingMember{Realign: map[string]struct{}{"a": {}}}
	meta := state.CredentialMeta{ModelCooldowns: map[string]time.Time{"a": now.Add(time.Minute)}}
	models := func(state.CredentialMeta) []string { return []string{"a"} }
	if recoveredModel(member, meta, models, now) || len(member.Realign) != 1 {
		t.Fatal("mark consumed during cooldown")
	}
	if !recoveredModel(member, meta, models, now.Add(time.Hour)) || len(member.Realign) != 0 {
		t.Fatal("mark not consumed after recovery")
	}
}

// 持有旧配置的请求可以记账，但不能用掉校准标记。
func TestFairnessStaleSnapshotKeepsRealignMark(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	r.SchedulingState().SyncGroups(snapshot)
	ref, _ := r.CredentialRef(12)
	past := time.Now().Add(-time.Hour)
	if _, changed := r.SetModelCooldown(ref, "gpt-4o", past.Add(time.Minute), past); !changed {
		t.Fatal("model cooldown not recorded")
	}
	marks := func(revision uint64) (count int) {
		r.SchedulingState().WithLock(func(d *state.SchedulingLedger) { d.GroupRevision = revision })
		fairnessPick(t, snapshot, r, 0)
		r.SchedulingState().WithLock(func(d *state.SchedulingLedger) { count = len(d.Members[12].Realign) })
		return count
	}
	if got := marks(snapshot.Revision + 1); got != 1 {
		t.Fatalf("stale request left %d marks", got)
	}
	if got := marks(snapshot.Revision); got != 0 {
		t.Fatalf("current request left %d marks", got)
	}
}

// 重启不能丢失模型级冷却留下的校准标记，否则凭据恢复后仍会追赶旧欠额。
func TestFairnessModelCooldownRealignSurvivesCheckpoint(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	for range 1000 {
		fairnessPick(t, snapshot, r, 11)
	}
	ref, _ := r.CredentialRef(12)
	past := time.Now().Add(-time.Hour)
	if _, changed := r.SetModelCooldown(ref, "gpt-4o", past.Add(time.Minute), past); !changed {
		t.Fatal("model cooldown not recorded")
	}
	restarted := newFairnessRegistry(t)
	if got := restarted.SchedulingState().RestoreCheckpoint(r.SchedulingState().CaptureCheckpoint()); got != 2 {
		t.Fatalf("restored=%d", got)
	}
	for _, want := range []uint{12, 11} {
		if got := fairnessPick(t, snapshot, restarted, 0); got != want {
			t.Fatalf("selected %d, want %d", got, want)
		}
	}
}

func TestFairnessNewBatchUsesOneExistingBaseline(t *testing.T) {
	r := newFairnessRegistry(t)
	r.RemoveCredential(12)
	snapshot := schedulerSnapshot()
	for range 1000 {
		fairnessPick(t, snapshot, r, 0)
	}
	for _, id := range []uint{12, 13} {
		if err := r.ApplyCredentialImport(1, []state.CredentialEntry{{ID: id, GroupID: 1, Version: 1, IdentityGeneration: 1,
			Status: state.CredentialStatusActive, Fingerprint: "fixture", EncryptedValue: "cipher"}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []uint{12, 13, 11} {
		if got := fairnessPick(t, snapshot, r, 0); got != want {
			t.Fatalf("batch join selected %d, want %d", got, want)
		}
	}
	var watermark state.SchedulingProgress
	r.SchedulingState().WithLock(func(d *state.SchedulingLedger) { watermark = d.Watermark })
	for _, id := range []uint{11, 12, 13} {
		r.RemoveCredential(id)
	}
	if err := r.ApplyCredentialImport(1, []state.CredentialEntry{{ID: 14, GroupID: 1, Version: 1, IdentityGeneration: 1,
		Status: state.CredentialStatusActive, Fingerprint: "fixture", EncryptedValue: "cipher"}}); err != nil {
		t.Fatal(err)
	}
	fairnessPick(t, snapshot, r, 0)
	r.SchedulingState().WithLock(func(d *state.SchedulingLedger) {
		if d.Members[14].Progress.Compare(watermark) <= 0 {
			t.Fatal("all-new pool fell back to zero")
		}
	})
}

func TestFairnessNewMemberDoesNotInheritExistingCatchupDebt(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	for range 1000 {
		fairnessPick(t, snapshot, r, 11)
	}
	if err := r.ApplyCredentialImport(1, []state.CredentialEntry{{ID: 13, GroupID: 1, Version: 1, IdentityGeneration: 1,
		Status: state.CredentialStatusActive, Fingerprint: "new-member", EncryptedValue: "cipher"}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := fairnessPick(t, snapshot, r, 0); got != 12 {
			t.Fatalf("new member inherited old catchup debt: selected %d, want existing lagging member 12", got)
		}
	}
	r.SchedulingState().WithLock(func(d *state.SchedulingLedger) {
		if d.Members[13].Progress != d.Members[11].Progress {
			t.Fatal("new member did not join at the existing frontier")
		}
	})
}

func TestFairnessGroupToggleIsObservedBetweenRequests(t *testing.T) {
	r := newFairnessRegistry(t)
	manager := state.NewManager()
	manager.SetSchedulingState(r.SchedulingState())
	publish := func(enabled bool) *state.ConfigSnapshot {
		snapshot, err := manager.Publish(state.CompileInput{ChannelRegistry: channel.NewRegistry(), Groups: []state.GroupConfig{{
			ID: 1, Name: "fixture", ChannelID: channel.OpenAI, ConnectionType: "api_key", Enabled: enabled,
			Models: []state.ModelConfig{{ID: "gpt-4o"}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	snapshot := publish(true)
	for range 1000 {
		fairnessPick(t, snapshot, r, 11)
	}
	publish(false)
	snapshot = publish(true)
	for _, want := range []uint{12, 11} {
		if got := fairnessPick(t, snapshot, r, 0); got != want {
			t.Fatalf("group recovery selected %d want %d", got, want)
		}
	}
}

func TestFairnessInitiallyDisabledGroupJoinsCurrentProgress(t *testing.T) {
	registry := state.NewCredentialRegistry()
	manager := state.NewManager()
	manager.SetSchedulingState(registry.SchedulingState())
	publish := func(enabled bool) *state.ConfigSnapshot {
		snapshot, err := manager.Publish(state.CompileInput{ChannelRegistry: channel.NewRegistry(), Groups: []state.GroupConfig{
			{ID: 1, Name: "active", ChannelID: channel.OpenAI, ConnectionType: "api_key", Enabled: true,
				Models: []state.ModelConfig{{ID: "gpt-4o"}}},
			{ID: 2, Name: "initially-disabled", ChannelID: channel.OpenAI, ConnectionType: "api_key", Enabled: enabled,
				Models: []state.ModelConfig{{ID: "gpt-4o"}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	// 与启动加载顺序一致：先发布分组，再加载凭据。
	snapshot := publish(false)
	if err := registry.ReplaceCredentials([]state.CredentialEntry{
		{ID: 11, GroupID: 1, Version: 1, IdentityGeneration: 1, Status: state.CredentialStatusActive,
			Fingerprint: "fixture-1", EncryptedValue: "cipher"},
		{ID: 12, GroupID: 2, Version: 1, IdentityGeneration: 1, Status: state.CredentialStatusActive,
			Fingerprint: "fixture-2", EncryptedValue: "cipher"},
	}); err != nil {
		t.Fatal(err)
	}
	for range 1000 {
		fairnessPick(t, snapshot, registry, 0)
	}
	snapshot = publish(true)
	counts := map[uint]int{}
	for range 101 {
		counts[fairnessPick(t, snapshot, registry, 0)]++
	}
	if counts[11] != 50 || counts[12] != 51 {
		t.Fatalf("group activation distribution = %v, want 50/51 without historical catchup", counts)
	}
}

func TestFairnessHeavyWeightIsNotLimitedToOneHundred(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	heavy, light := 100, 1
	group := snapshot.Groups[1]
	group.WeightManual = &heavy
	snapshot.Groups[1] = group
	group = snapshot.Groups[2]
	group.WeightManual = &light
	snapshot.Groups[2] = group
	if err := r.UpdateCredentialConfig(11, state.CredentialStatusActive, &heavy); err != nil {
		t.Fatal(err)
	}
	r.RemoveCredential(12)
	if err := r.ApplyCredentialImport(2, []state.CredentialEntry{{ID: 12, GroupID: 2, Version: 1, IdentityGeneration: 1,
		Status: state.CredentialStatusActive, WeightManual: &light, Fingerprint: "fixture", EncryptedValue: "cipher"}}); err != nil {
		t.Fatal(err)
	}
	counts := map[uint]int{}
	for range 20002 {
		counts[fairnessPick(t, snapshot, r, 0)]++
	}
	if counts[12] < 1 || counts[12] > 3 {
		t.Fatalf("10000:1 weights distorted by streak limit: %v", counts)
	}
}

func TestFairnessChargesRetriesButKeepsTriedRequestLocal(t *testing.T) {
	r := newFairnessRegistry(t)
	snapshot := schedulerSnapshot()
	// 模拟首个候选失败、第二个成功，且健康机制未触发跨请求暂退。
	for range 10 {
		iterator := New(snapshot, r, fairnessQuery(0))
		for _, want := range []uint{11, 12} {
			selection, err := iterator.Next()
			if err != nil || selection.CredentialID != want {
				t.Fatalf("retry selection=%d err=%v, want=%d", selection.CredentialID, err, want)
			}
		}
		if _, err := iterator.Next(); !errors.Is(err, ErrExhausted) {
			t.Fatalf("same request retried a credential again: %v", err)
		}
	}
	r.SchedulingState().WithLock(func(d *state.SchedulingLedger) {
		if d.Sequence != 20 || d.Members[11].Progress != d.Members[12].Progress {
			t.Fatal("attempt accounting lost retries")
		}
	})
}

// 分组 1、2 共享 shared，各有独占模型；分组 3 只有独占模型，用于推高全局水位。
func admissionFixture(t *testing.T, credentials ...state.CredentialEntry) (*state.ConfigSnapshot, *state.CredentialRegistry) {
	t.Helper()
	snapshot, err := state.Compile(state.CompileInput{ChannelRegistry: channel.NewRegistry(), Groups: []state.GroupConfig{
		{ID: 1, Name: "one", ChannelID: channel.OpenAI, ConnectionType: "api_key", Enabled: true,
			Models: []state.ModelConfig{{ID: "shared"}, {ID: "only-one"}}},
		{ID: 2, Name: "two", ChannelID: channel.OpenAI, ConnectionType: "api_key", Enabled: true,
			Models: []state.ModelConfig{{ID: "shared"}, {ID: "only-two"}}},
		{ID: 3, Name: "three", ChannelID: channel.OpenAI, ConnectionType: "api_key", Enabled: true,
			Models: []state.ModelConfig{{ID: "only-three"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	registry := state.NewCredentialRegistry()
	if err := registry.ReplaceCredentials(credentials); err != nil {
		t.Fatal(err)
	}
	return snapshot, registry
}

func admissionEntry(id, groupID uint) state.CredentialEntry {
	return state.CredentialEntry{ID: id, GroupID: groupID, Version: 1, IdentityGeneration: 1,
		Status: state.CredentialStatusActive, Fingerprint: "fixture", EncryptedValue: "cipher"}
}

func admissionPick(t *testing.T, snapshot *state.ConfigSnapshot, registry *state.CredentialRegistry, model string) uint {
	t.Helper()
	selection, err := New(snapshot, registry, Query{ClientProtocol: protocol.OpenAICompletions,
		Operation: execution.OperationChatCompletion, ExternalModel: modelPointer(model)}).Next()
	if err != nil {
		t.Fatal(err)
	}
	return selection.CredentialID
}

func admissionDistribution(t *testing.T, snapshot *state.ConfigSnapshot, registry *state.CredentialRegistry, model string, requests int) map[uint]int {
	t.Helper()
	counts := make(map[uint]int)
	for range requests {
		counts[admissionPick(t, snapshot, registry, model)]++
	}
	return counts
}

func TestFairnessAdmissionIgnoresOtherGroupsProgress(t *testing.T) {
	snapshot, registry := admissionFixture(t, admissionEntry(11, 1), admissionEntry(12, 1), admissionEntry(21, 2))
	admissionDistribution(t, snapshot, registry, "only-two", 1000)
	admissionDistribution(t, snapshot, registry, "only-one", 100)
	if err := registry.ApplyCredentialImport(1, []state.CredentialEntry{admissionEntry(13, 1)}); err != nil {
		t.Fatal(err)
	}
	// 新凭据首次出现在跨分组候选池，不能继承分组 2 更靠前的进度。
	admissionPick(t, snapshot, registry, "shared")
	counts := admissionDistribution(t, snapshot, registry, "only-one", 300)
	if counts[11] != 100 || counts[12] != 100 || counts[13] != 100 {
		t.Fatalf("group-only distribution = %v, want 100 each", counts)
	}
}

func TestFairnessAdmissionUsesGroupFrontierWhenPeersAreAbsent(t *testing.T) {
	snapshot, registry := admissionFixture(t, admissionEntry(11, 1), admissionEntry(21, 2), admissionEntry(31, 3))
	admissionDistribution(t, snapshot, registry, "only-three", 1000)
	admissionDistribution(t, snapshot, registry, "only-two", 500)
	admissionDistribution(t, snapshot, registry, "only-one", 100)
	// 11 只对 shared 冷却，仍在分组 1 轮转，但不在下一次 shared 候选池里。
	now := time.Now()
	ref, ok := registry.CredentialRef(11)
	if !ok {
		t.Fatal("credential 11 missing")
	}
	if accepted, _ := registry.SetModelCooldown(ref, "shared", now.Add(time.Hour), now); !accepted {
		t.Fatal("model cooldown rejected")
	}
	if err := registry.ApplyCredentialImport(1, []state.CredentialEntry{admissionEntry(13, 1)}); err != nil {
		t.Fatal(err)
	}
	if got := admissionPick(t, snapshot, registry, "shared"); got != 13 && got != 21 {
		t.Fatalf("shared selected %d, want a credential outside the cooldown", got)
	}
	counts := admissionDistribution(t, snapshot, registry, "only-one", 200)
	if counts[11] != 100 || counts[13] != 100 {
		t.Fatalf("group-only distribution = %v, want 100 each", counts)
	}
}

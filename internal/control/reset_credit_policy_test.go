package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"gpt-load/internal/channel"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/state"
	"gpt-load/internal/storage/models"
	subscriptionruntime "gpt-load/internal/subscription/runtime"
)

func TestAutomaticResetCredit(t *testing.T) {
	fixture, groupID, credentialID := newClaudeResetCreditFixture(t)
	s := fixture.service
	calls, observations := 0, 0
	expiry := s.now().Add(5 * time.Minute).UnixMilli()
	s.observeSubscriptionAccount = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target) (subscriptionruntime.Observation, error) {
		observations++
		payload := fmt.Sprintf(`{"quota_windows":[{"scope":"account","unit":"percent","window_seconds":604800,"remaining":1}],"reset_credits_available":2,"reset_credits":[{"expires_at_ms":%d}]}`, expiry)
		return subscriptionruntime.Observation{QuotaObserved: true, Payload: []byte(payload)}, nil
	}
	s.prepareSubscriptionResetCredit = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target) (json.RawMessage, error) {
		return json.RawMessage(`{"organization_id":"org-one","grant_id":"one"}`), nil
	}
	s.consumeSubscriptionResetCredit = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target, subscriptionruntime.ResetCreditRequest) (subscriptionruntime.ResetCreditResult, error) {
		calls++
		return subscriptionruntime.ResetCreditResult{Status: "succeeded", WindowsReset: 2}, nil
	}
	s.sweepResetCredits(t.Context())
	if observations != 0 {
		t.Fatal("manual default queried upstream")
	}
	settings, err := s.UpdateSettings(t.Context(), SettingsUpdateRequest{Settings: map[string]json.RawMessage{state.SettingResetCreditPolicy: json.RawMessage(`{"mode":"either"}`)}})
	if err != nil || settings.Values.ResetCreditPolicy != (state.ResetCreditPolicy{Mode: "either", Window: "weekly", Percent: 1, Minutes: 10}) {
		t.Fatalf("settings = %+v, %v", settings.Values.ResetCreditPolicy, err)
	}
	override := func(values config.Settings) {
		t.Helper()
		if _, err := s.UpdateGroupSettings(t.Context(), groupID, GroupSettingsUpdateRequest{Overrides: optionalField[config.Settings]{Set: true, Value: values}}); err != nil {
			t.Fatal(err)
		}
	}
	override(config.Settings{state.SettingResetCreditPolicy: map[string]any{"mode": "manual"}})
	s.sweepResetCredits(t.Context())
	if observations != 0 {
		t.Fatal("manual override queried upstream")
	}
	fresh, err := s.RefreshCredentialObservation(t.Context(), groupID, credentialID)
	if err != nil {
		t.Fatal(err)
	}
	var credential models.Credential
	if err := fixture.db.Take(&credential, credentialID).Error; err != nil {
		t.Fatal(err)
	}
	digest := resetCreditRequestDigest(groupID, credentialID, credential.IdentityFingerprint, "")
	key := automaticResetKey(digest, settings.Values.ResetCreditPolicy, fresh, s.now())
	if _, err := s.consumeCredentialResetCredit(t.Context(), groupID, credentialID, key, &fresh); err == nil || calls != 0 {
		t.Fatal("a stale automatic decision bypassed the manual override")
	}
	override(config.Settings{})
	s.sweepResetCredits(t.Context())
	s.sweepResetCredits(t.Context())
	if calls != 1 {
		t.Fatalf("expected one redemption, got %d after %d observations", calls, observations)
	}
}

func TestResetCreditTrigger(t *testing.T) {
	now := time.Now()
	count, seconds, expiry := int64(1), int64(18000), now.Add(10*time.Minute).UnixMilli()
	remaining := 1.0
	snapshot := &CredentialObservationSnapshot{
		ResetCreditsAvailable: &count,
		ResetCredits:          []ObservationResetCredit{{ExpiresAtMS: &expiry}},
		QuotaWindows: []ObservationQuotaWindow{{
			Scope: "account", Unit: "percent", WindowSeconds: &seconds, Remaining: &remaining,
		}},
	}
	observation := CredentialObservationResponse{State: string(models.CredentialObservationFresh), Snapshot: snapshot}
	policy := state.ResetCreditPolicy{Mode: "quota", Percent: 1, Window: "weekly", Minutes: 10}
	check := func(want bool) {
		t.Helper()
		if got := resetCreditTrigger(policy, observation, now); (got != "") != want {
			t.Fatalf("trigger = %q, want active = %v", got, want)
		}
	}
	check(false)
	policy.Window = "five_hour"
	check(true)
	policy.Window = "both"
	check(true)
	remaining = 1.1
	check(false)
	policy.Mode = "expiry"
	check(true)
	policy.Mode = "either"
	check(true) // 只有到期条件命中
	expiry++
	check(false)
	remaining = 1
	check(true) // 只有额度条件命中
	policy.Mode = "expiry"
	check(false)
	expiry = now.UnixMilli()
	check(false)
	expiry++
	count = 0
	check(false)
}

func TestAutomaticResetRecoversOriginalRequestBeforeCheckingQuota(t *testing.T) {
	fixture, groupID, credentialID := newClaudeResetCreditFixture(t)
	s := fixture.service
	if _, err := s.UpdateSettings(t.Context(), SettingsUpdateRequest{Settings: map[string]json.RawMessage{
		state.SettingResetCreditPolicy: json.RawMessage(`{"mode":"quota"}`),
	}}); err != nil {
		t.Fatal(err)
	}
	payload := `{"quota_windows":[{"scope":"account","unit":"percent","window_seconds":604800,"remaining":0}],"reset_credits_available":2}`
	s.observeSubscriptionAccount = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target) (subscriptionruntime.Observation, error) {
		return subscriptionruntime.Observation{QuotaObserved: true, Payload: []byte(payload)}, nil
	}
	const grant = `{"organization_id":"org-one","grant_id":"original"}`
	preparations := 0
	s.prepareSubscriptionResetCredit = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target) (json.RawMessage, error) {
		preparations++
		return json.RawMessage(grant), nil
	}
	var ids []string
	s.consumeSubscriptionResetCredit = func(_ context.Context, _ channel.ID, _ subscriptionruntime.Credential, _ subscriptionruntime.Target, request subscriptionruntime.ResetCreditRequest) (subscriptionruntime.ResetCreditResult, error) {
		ids = append(ids, request.ID)
		if string(request.Data) != grant {
			t.Fatalf("selection changed: %s", request.Data)
		}
		if len(ids) == 1 {
			return subscriptionruntime.ResetCreditResult{}, context.DeadlineExceeded
		}
		return subscriptionruntime.ResetCreditResult{Status: "succeeded", WindowsReset: 1}, nil
	}
	s.sweepResetCredits(t.Context())
	payload = `{"quota_windows":[],"reset_credits_available":1}`
	if _, err := s.RefreshCredentialObservation(t.Context(), groupID, credentialID); err != nil {
		t.Fatal(err)
	}
	s.sweepResetCredits(t.Context())
	s.sweepResetCredits(t.Context())
	if preparations != 1 || len(ids) != 2 || ids[0] != ids[1] {
		t.Fatalf("preparations=%d, request IDs=%v", preparations, ids)
	}
	var op models.CredentialResetOperation
	if err := fixture.db.Take(&op, "idempotency_key = ?", ids[0]).Error; err != nil || op.State != models.CredentialResetOperationSucceeded {
		t.Fatalf("recovered state=%s, err=%v", op.State, err)
	}
}

func setExpiringResetCredit(t *testing.T, s *Service, now time.Time) {
	t.Helper()
	if _, err := s.UpdateSettings(t.Context(), SettingsUpdateRequest{Settings: map[string]json.RawMessage{
		state.SettingResetCreditPolicy: json.RawMessage(`{"mode":"expiry"}`),
	}}); err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"quota_windows":[],"reset_credits_available":1,"reset_credits":[{"expires_at_ms":%d}]}`, now.Add(9*time.Minute).UnixMilli())
	s.observeSubscriptionAccount = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target) (subscriptionruntime.Observation, error) {
		return subscriptionruntime.Observation{QuotaObserved: true, Payload: []byte(payload)}, nil
	}
}

func TestAutomaticResetCooldownAndTargetIdentity(t *testing.T) {
	fixture, groupID, _ := newSubscriptionCredentialFixture(t)
	s := fixture.service
	now := time.Now()
	s.now = func() time.Time { return now }
	setSubscriptionTestTarget(t, fixture, groupID, "https://relay.example/team")
	setExpiringResetCredit(t, s, now)
	var ids []string
	s.consumeSubscriptionResetCredit = func(_ context.Context, _ channel.ID, _ subscriptionruntime.Credential, _ subscriptionruntime.Target, request subscriptionruntime.ResetCreditRequest) (subscriptionruntime.ResetCreditResult, error) {
		ids = append(ids, request.ID)
		switch len(ids) {
		case 1:
			return subscriptionruntime.ResetCreditResult{}, &subscriptionruntime.UpstreamHTTPError{StatusCode: http.StatusTooManyRequests}
		case 2:
			return subscriptionruntime.ResetCreditResult{}, &subscriptionruntime.UpstreamHTTPError{StatusCode: http.StatusBadRequest}
		default:
			return subscriptionruntime.ResetCreditResult{Status: "succeeded", WindowsReset: 1}, nil
		}
	}
	s.sweepResetCredits(t.Context())
	now = now.Add(time.Minute - time.Millisecond)
	s.sweepResetCredits(t.Context())
	if len(ids) != 1 {
		t.Fatalf("retried before cooldown: %v", ids)
	}
	now = now.Add(time.Millisecond)
	s.sweepResetCredits(t.Context())
	now = now.Add(time.Minute)
	setSubscriptionTestTarget(t, fixture, groupID, " HTTPS://RELAY.EXAMPLE:443/team/ ")
	s.sweepResetCredits(t.Context())
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("expected one new attempt after cooldown: %v", ids)
	}
	setSubscriptionTestTarget(t, fixture, groupID, "https://relay.example/other")
	s.sweepResetCredits(t.Context())
	now = now.Add(time.Minute)
	s.sweepResetCredits(t.Context())
	if len(ids) != 3 || ids[2] == ids[0] || ids[2] == ids[1] {
		t.Fatalf("new target must redeem exactly once: %v", ids)
	}
}

func TestAutomaticResetWaitsForClaudeCooldown(t *testing.T) {
	fixture, _, _ := newClaudeResetCreditFixture(t)
	s := fixture.service
	now := time.Now()
	s.now = func() time.Time { return now }
	setExpiringResetCredit(t, s, now)
	preparations, calls := 0, 0
	s.prepareSubscriptionResetCredit = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target) (json.RawMessage, error) {
		preparations++
		if preparations == 2 {
			return nil, &subscriptionruntime.UpstreamHTTPError{StatusCode: http.StatusConflict}
		}
		return json.RawMessage(`{"grant_id":"one","organization_id":"org-one"}`), nil
	}
	s.consumeSubscriptionResetCredit = func(context.Context, channel.ID, subscriptionruntime.Credential, subscriptionruntime.Target, subscriptionruntime.ResetCreditRequest) (subscriptionruntime.ResetCreditResult, error) {
		calls++
		if calls == 1 {
			return subscriptionruntime.ResetCreditResult{}, &subscriptionruntime.UpstreamHTTPError{StatusCode: http.StatusTooManyRequests}
		}
		return subscriptionruntime.ResetCreditResult{Status: "succeeded", WindowsReset: 1}, nil
	}
	for range 4 {
		s.sweepResetCredits(t.Context())
		now = now.Add(time.Minute)
	}
	if preparations != 3 || calls != 2 {
		t.Fatalf("preparations=%d, calls=%d", preparations, calls)
	}
}

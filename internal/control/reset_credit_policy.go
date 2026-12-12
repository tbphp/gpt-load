package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sirupsen/logrus"

	"gpt-load/internal/state"
	"gpt-load/internal/storage/models"
)

func resetCreditTrigger(policy state.ResetCreditPolicy, observation CredentialObservationResponse, now time.Time) string {
	snapshot := observation.Snapshot
	if observation.State != string(models.CredentialObservationFresh) || observation.LastErrorCode != "" ||
		snapshot == nil || snapshot.ResetCreditsAvailable == nil || *snapshot.ResetCreditsAvailable <= 0 {
		return ""
	}
	if policy.Mode == "expiry" || policy.Mode == "either" {
		var nearest int64
		for _, card := range snapshot.ResetCredits {
			if card.ExpiresAtMS != nil && *card.ExpiresAtMS > now.UnixMilli() && (nearest == 0 || *card.ExpiresAtMS < nearest) {
				nearest = *card.ExpiresAtMS
			}
		}
		if nearest != 0 && nearest <= now.Add(time.Duration(policy.Minutes)*time.Minute).UnixMilli() {
			return fmt.Sprintf("expiry:%d", nearest)
		}
	}
	if policy.Mode == "quota" || policy.Mode == "either" {
		for _, window := range snapshot.QuotaWindows {
			if window.Scope != "account" || window.Remaining == nil || window.Unit != "percent" || *window.Remaining > float64(policy.Percent) {
				continue
			}
			var period string
			if window.WindowSeconds != nil {
				switch *window.WindowSeconds {
				case 5 * 60 * 60:
					period = "five_hour"
				case 7 * 24 * 60 * 60:
					period = "weekly"
				}
			} else {
				switch window.LabelKey {
				case "session":
					period = "five_hour"
				case "weekly":
					period = "weekly"
				}
			}
			if period == "" || (policy.Window != "both" && policy.Window != period) {
				continue
			}
			var reset int64
			if window.ResetAtMS != nil {
				reset = *window.ResetAtMS
				if reset <= now.UnixMilli() {
					continue
				}
			}
			return fmt.Sprintf("quota:%s:%d", period, reset)
		}
	}
	return ""
}

func (s *Service) runResetCreditPolicies(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.sweepResetCredits(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) sweepResetCredits(ctx context.Context) {
	snapshot := s.manager.Current()
	if snapshot == nil {
		return
	}
	for id, group := range snapshot.Groups {
		policy := group.ResetCreditPolicy
		if policy.Mode == "manual" || policy.Mode == "" {
			continue
		}
		if _, ok := s.subscriptions.ResetCreditAction(group.ChannelID); !ok || group.ConnectionType != string(models.ConnectionTypeSubscription) {
			continue
		}
		baseURL, err := subscriptionTargetFromResolved(group.ResolvedTarget).BaseURL()
		if err != nil {
			continue
		}
		var rows []struct {
			models.CredentialObservation
			Pending models.CredentialResetOperation `gorm:"embedded;embeddedPrefix:pending_"`
		}
		err = s.db.WithContext(ctx).Model(&models.Credential{}).
			Select(`credentials.id AS credential_id, credentials.identity_fingerprint,
                o.snapshot_json, o.state, o.last_attempt_at_ms, o.last_error_code,
                r.idempotency_key AS pending_idempotency_key, r.result_json AS pending_result_json,
                r.state AS pending_state, r.updated_at_ms AS pending_updated_at_ms`).
			Joins(`LEFT JOIN credential_reset_operations r ON r.group_id = credentials.group_id
                AND r.credential_id = credentials.id AND r.state IN ?`, []models.CredentialResetOperationState{
				models.CredentialResetOperationPrepared, models.CredentialResetOperationOutcomeUnknown,
			}).
			Joins("LEFT JOIN credential_observations o ON o.credential_id = credentials.id").
			Where("credentials.group_id = ? AND credentials.status = ? AND credentials.auth_state = ?", id, models.CredentialStatusActive, models.CredentialAuthStateReady).Scan(&rows).Error
		if err != nil {
			logrus.WithError(err).Warn("Cannot load reset credit observations")
			continue
		}
		for _, row := range rows {
			if ctx.Err() != nil {
				return
			}
			if s.manager.Current().Groups[id].ResetCreditPolicy != policy {
				break
			}
			now := s.now()
			if row.Pending.IdempotencyKey != "" {
				// 余额和额度可能已因上次兑换而变化，先用原 UUID 和选卡参数确认结果。
				var stored storedResetCreditRequest
				if !resetCreditOperationCanRetry(row.Pending, now.UnixMilli(), true) ||
					json.Unmarshal(row.Pending.ResultJSON, &stored) != nil || !stored.Automatic {
					continue
				}
				if _, err := s.ConsumeCredentialResetCredit(ctx, id, row.CredentialID, row.Pending.IdempotencyKey); err != nil {
					logrus.WithError(err).WithField("credential_id", row.CredentialID).Warn("Automatic reset credit recovery failed")
				}
				continue
			}
			// 被动额度更新和到期倒计时每分钟检查，定期补齐缺失或过时的卡信息。
			recent := row.LastAttemptAtMS != nil && *row.LastAttemptAtMS > now.Add(-10*time.Minute).UnixMilli()
			if recent && resetCreditTrigger(policy, mapCredentialObservation(row.CredentialObservation), now) == "" {
				continue
			}
			fresh, err := s.RefreshCredentialObservation(ctx, id, row.CredentialID)
			if err != nil {
				continue
			}
			digest := resetCreditRequestDigest(id, row.CredentialID, row.IdentityFingerprint, baseURL)
			key := automaticResetKey(digest, policy, fresh, s.now())
			if key == "" {
				continue
			}
			if _, err := s.consumeCredentialResetCredit(ctx, id, row.CredentialID, key, &fresh); err != nil {
				logrus.WithError(err).WithField("credential_id", row.CredentialID).Warn("Automatic reset credit redemption failed")
			}
		}
	}
}

// 同一触发窗口和卡余额复用持久化操作，避免重复扫描或重启后再次兑换。
func automaticResetKey(requestDigest [sha256.Size]byte, policy state.ResetCreditPolicy, observation CredentialObservationResponse, now time.Time) string {
	trigger := resetCreditTrigger(policy, observation, now)
	if trigger == "" {
		return ""
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "%x:%s:%d", requestDigest, trigger, *observation.Snapshot.ResetCreditsAvailable))
	key, _ := newOperationID(bytes.NewReader(digest[:]))
	return key
}

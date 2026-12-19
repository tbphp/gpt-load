package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"

	"gorm.io/gorm"

	"gpt-load/internal/accessquota"
	"gpt-load/internal/platform/canonicaljson"
	app_errors "gpt-load/internal/platform/errors"
	"gpt-load/internal/pricing"
	"gpt-load/internal/storage/models"
)

type normalizedAccessKeyCostLimitRule struct {
	ID            uint
	Kind          accessquota.Kind
	LimitNanoUSD  int64
	PeriodSeconds int64
}

type accessKeyCostLimitPeriodMove struct {
	RuleID          uint
	TemporaryPeriod int64
}

func normalizeAccessKeyCostLimitRules(
	field OptionalAccessKeyCostLimitRules,
	allowExistingIDs bool,
) ([]normalizedAccessKeyCostLimitRule, error) {
	if !field.Set {
		return []normalizedAccessKeyCostLimitRule{}, nil
	}
	result := make([]normalizedAccessKeyCostLimitRule, 0, len(field.Values))
	totalCount := 0
	periods := make(map[int64]struct{})
	ids := make(map[uint]struct{})
	for _, input := range field.Values {
		if input.ID != 0 && !allowExistingIDs {
			return nil, app_errors.ErrValidation
		}
		if input.ID != 0 {
			if _, duplicate := ids[input.ID]; duplicate {
				return nil, app_errors.ErrValidation
			}
			ids[input.ID] = struct{}{}
		}
		parsed, err := pricing.ParseUSD(input.LimitUSD)
		if err != nil || parsed <= 0 {
			return nil, app_errors.ErrValidation
		}
		rule := normalizedAccessKeyCostLimitRule{
			ID: input.ID, Kind: input.Kind, LimitNanoUSD: int64(parsed),
			PeriodSeconds: input.PeriodSeconds,
		}
		switch rule.Kind {
		case accessquota.KindTotal:
			totalCount++
			if totalCount > 1 || rule.PeriodSeconds != 0 {
				return nil, app_errors.ErrValidation
			}
		case accessquota.KindPeriodic:
			if rule.PeriodSeconds < accessquota.MinPeriodSeconds ||
				rule.PeriodSeconds > accessquota.MaxPeriodSeconds {
				return nil, app_errors.ErrValidation
			}
			if _, duplicate := periods[rule.PeriodSeconds]; duplicate {
				return nil, app_errors.ErrValidation
			}
			periods[rule.PeriodSeconds] = struct{}{}
		default:
			return nil, app_errors.ErrValidation
		}
		result = append(result, rule)
	}
	if len(periods) > accessquota.MaxPeriodicRules {
		return nil, app_errors.ErrValidation
	}
	sortNormalizedAccessKeyCostLimitRules(result)
	return result, nil
}

func sortNormalizedAccessKeyCostLimitRules(rules []normalizedAccessKeyCostLimitRule) {
	sort.Slice(rules, func(i, j int) bool {
		left, right := rules[i], rules[j]
		if left.Kind != right.Kind {
			return left.Kind == accessquota.KindTotal
		}
		if left.PeriodSeconds != right.PeriodSeconds {
			return left.PeriodSeconds < right.PeriodSeconds
		}
		return left.ID < right.ID
	})
}

func createAccessKeyCostLimitRules(
	tx *gorm.DB,
	accessKeyID uint,
	rules []normalizedAccessKeyCostLimitRule,
) ([]models.AccessKeyCostLimitRule, error) {
	created := make([]models.AccessKeyCostLimitRule, 0, len(rules))
	for _, definition := range rules {
		if definition.ID != 0 {
			return nil, app_errors.ErrValidation
		}
		rule := models.AccessKeyCostLimitRule{
			AccessKeyID: accessKeyID, Kind: models.AccessKeyCostLimitKind(definition.Kind),
			LimitNanoUSD: definition.LimitNanoUSD, PeriodSeconds: definition.PeriodSeconds,
			RuleRevision: 1,
		}
		if err := tx.Create(&rule).Error; err != nil {
			return nil, app_errors.ParseDBError(err)
		}
		state := models.AccessKeyCostLimitState{
			RuleID: rule.ID, RuleRevision: rule.RuleRevision, SnapshotVersion: 1,
		}
		if err := tx.Create(&state).Error; err != nil {
			return nil, app_errors.ParseDBError(err)
		}
		created = append(created, rule)
	}
	return created, nil
}

func reconcileAccessKeyCostLimitRules(
	tx *gorm.DB,
	accessKeyID uint,
	desired []normalizedAccessKeyCostLimitRule,
) ([]models.AccessKeyCostLimitRule, error) {
	var current []models.AccessKeyCostLimitRule
	if err := tx.Where("access_key_id = ?", accessKeyID).Order("id ASC").Find(&current).Error; err != nil {
		return nil, app_errors.ParseDBError(err)
	}
	currentByID := make(map[uint]models.AccessKeyCostLimitRule, len(current))
	for _, rule := range current {
		currentByID[rule.ID] = rule
	}
	desiredIDs := make(map[uint]struct{}, len(desired))
	for _, definition := range desired {
		if definition.ID == 0 {
			continue
		}
		currentRule, exists := currentByID[definition.ID]
		if !exists || accessquota.Kind(currentRule.Kind) != definition.Kind {
			return nil, app_errors.ErrValidation
		}
		desiredIDs[definition.ID] = struct{}{}
	}
	for _, rule := range current {
		if _, retained := desiredIDs[rule.ID]; retained {
			continue
		}
		if err := tx.Delete(&models.AccessKeyCostLimitRule{}, rule.ID).Error; err != nil {
			return nil, app_errors.ParseDBError(err)
		}
	}
	periodMoves, err := planAccessKeyCostLimitPeriodMoves(current, desired)
	if err != nil {
		return nil, err
	}
	for _, move := range periodMoves {
		result := tx.Model(&models.AccessKeyCostLimitRule{}).
			Where("id = ? AND access_key_id = ?", move.RuleID, accessKeyID).
			Update("period_seconds", move.TemporaryPeriod)
		if result.Error != nil {
			return nil, app_errors.ParseDBError(result.Error)
		}
		if result.RowsAffected != 1 {
			return nil, fmt.Errorf(
				"temporarily move access key cost limit rule %d: %w",
				move.RuleID,
				app_errors.ErrInternalServer,
			)
		}
	}

	for _, definition := range desired {
		if definition.ID == 0 {
			if _, err := createAccessKeyCostLimitRules(
				tx, accessKeyID, []normalizedAccessKeyCostLimitRule{definition},
			); err != nil {
				return nil, err
			}
			continue
		}
		currentRule := currentByID[definition.ID]
		semanticsChanged := currentRule.PeriodSeconds != definition.PeriodSeconds
		updates := map[string]any{"limit_nano_usd": definition.LimitNanoUSD}
		if semanticsChanged {
			if currentRule.RuleRevision == ^uint64(0) {
				return nil, fmt.Errorf("advance access key cost limit rule %d revision: %w", definition.ID, app_errors.ErrInternalServer)
			}
			updates["kind"] = string(definition.Kind)
			updates["period_seconds"] = definition.PeriodSeconds
			updates["rule_revision"] = currentRule.RuleRevision + 1
		}
		if err := tx.Model(&models.AccessKeyCostLimitRule{}).
			Where("id = ? AND access_key_id = ?", definition.ID, accessKeyID).
			Updates(updates).Error; err != nil {
			return nil, app_errors.ParseDBError(err)
		}
		if semanticsChanged {
			if err := resetAccessKeyCostLimitRuleState(
				tx,
				definition.ID,
				currentRule.RuleRevision,
				currentRule.RuleRevision+1,
			); err != nil {
				return nil, err
			}
		}
	}
	return loadAccessKeyCostLimitRuleRows(tx, accessKeyID)
}

type normalizedAccessKeyCostLimitAdjust struct {
	RuleID        uint
	Direction     AccessKeyCostLimitAdjustDirection
	AmountNanoUSD int64
}

func normalizeAccessKeyCostLimitAdjust(
	request AccessKeyCostLimitAdjustRequest,
) (normalizedAccessKeyCostLimitAdjust, error) {
	if request.RuleID == 0 {
		return normalizedAccessKeyCostLimitAdjust{}, app_errors.ErrValidation
	}
	switch request.Direction {
	case AccessKeyCostLimitAdjustIncrease, AccessKeyCostLimitAdjustDecrease:
	default:
		return normalizedAccessKeyCostLimitAdjust{}, app_errors.ErrValidation
	}
	amount, err := pricing.ParseUSD(request.AmountUSD)
	if err != nil || amount <= 0 {
		return normalizedAccessKeyCostLimitAdjust{}, app_errors.ErrValidation
	}
	return normalizedAccessKeyCostLimitAdjust{
		RuleID:        request.RuleID,
		Direction:     request.Direction,
		AmountNanoUSD: int64(amount),
	}, nil
}

func adjustedAccessKeyCostLimit(
	currentNanoUSD int64,
	adjustment normalizedAccessKeyCostLimitAdjust,
) (int64, error) {
	switch adjustment.Direction {
	case AccessKeyCostLimitAdjustIncrease:
		if adjustment.AmountNanoUSD > math.MaxInt64-currentNanoUSD {
			return 0, app_errors.ErrValidation
		}
		return currentNanoUSD + adjustment.AmountNanoUSD, nil
	case AccessKeyCostLimitAdjustDecrease:
		if adjustment.AmountNanoUSD >= currentNanoUSD {
			return 0, app_errors.ErrValidation
		}
		return currentNanoUSD - adjustment.AmountNanoUSD, nil
	default:
		return 0, app_errors.ErrValidation
	}
}

// AdjustAccessKeyCostLimitRuleIdempotent 在现有额度上原子增减金额，保留规则修订号与已用量。
func (s *Service) AdjustAccessKeyCostLimitRuleIdempotent(
	ctx context.Context,
	idempotencyKey string,
	accessKeyID uint,
	request AccessKeyCostLimitAdjustRequest,
) (AccessKeyCostLimitAdjustResult, error) {
	if accessKeyID == 0 {
		return AccessKeyCostLimitAdjustResult{}, app_errors.ErrBadRequest
	}
	adjustment, err := normalizeAccessKeyCostLimitAdjust(request)
	if err != nil {
		return AccessKeyCostLimitAdjustResult{}, err
	}
	canonicalBody, err := canonicalIdempotencyBody(struct {
		RuleID    uint                              `json:"rule_id"`
		Direction AccessKeyCostLimitAdjustDirection `json:"direction"`
		AmountUSD string                            `json:"amount_usd"`
	}{
		RuleID:    adjustment.RuleID,
		Direction: adjustment.Direction,
		AmountUSD: pricing.FormatUSD(pricing.NanoUSD(adjustment.AmountNanoUSD)),
	})
	if err != nil {
		return AccessKeyCostLimitAdjustResult{}, app_errors.ErrInternalServer
	}
	identity := fmt.Sprintf("access-key:%d", accessKeyID)
	digest, err := buildIdempotencyDigest(idempotencyDigestInput{
		Version:         1,
		Method:          "POST",
		OperationKind:   operationKindAccessKeyCostLimitAdjust,
		PathTemplate:    "/api/access-keys/:id/cost-limits/adjust",
		ResourceLocator: identity,
		AuthScopeID:     idempotencyAuthScopeID,
		CanonicalBody:   canonicalBody,
	})
	if err != nil {
		return AccessKeyCostLimitAdjustResult{}, app_errors.ErrInternalServer
	}

	operation, err := s.executeIdempotentOperation(ctx, idempotentOperationInput{
		IdempotencyKey: idempotencyKey,
		DigestVersion:  1,
		RequestDigest:  digest.Digest,
		Kind:           operationKindAccessKeyCostLimitAdjust,
		Mutate: func(tx *gorm.DB) (idempotentMutationResult, error) {
			var accessKey models.AccessKey
			if err := tx.Select("id").First(&accessKey, accessKeyID).Error; err != nil {
				return idempotentMutationResult{}, app_errors.ParseDBError(err)
			}
			var rule models.AccessKeyCostLimitRule
			if err := tx.Where("id = ? AND access_key_id = ?", adjustment.RuleID, accessKeyID).
				Take(&rule).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return idempotentMutationResult{}, app_errors.ErrValidation
				}
				return idempotentMutationResult{}, app_errors.ParseDBError(err)
			}
			nextLimit, err := adjustedAccessKeyCostLimit(rule.LimitNanoUSD, adjustment)
			if err != nil {
				return idempotentMutationResult{}, err
			}
			result := tx.Model(&models.AccessKeyCostLimitRule{}).
				Where("id = ? AND access_key_id = ?", rule.ID, accessKeyID).
				Update("limit_nano_usd", nextLimit)
			if result.Error != nil {
				return idempotentMutationResult{}, app_errors.ParseDBError(result.Error)
			}
			if result.RowsAffected != 1 {
				return idempotentMutationResult{}, fmt.Errorf(
					"adjust access key cost limit rule %d: %w",
					rule.ID,
					app_errors.ErrInternalServer,
				)
			}
			rule.LimitNanoUSD = nextLimit
			encoded, err := canonicaljson.Marshal(mapAccessKeyCostLimitRule(rule))
			if err != nil {
				return idempotentMutationResult{}, app_errors.ErrInternalServer
			}
			return idempotentMutationResult{
				ResourceIdentity: identity,
				CanonicalResult:  encoded,
			}, nil
		},
	})
	if err != nil {
		return AccessKeyCostLimitAdjustResult{}, err
	}
	var adjustedRule AccessKeyCostLimitRule
	if err := json.Unmarshal(operation.CanonicalResult, &adjustedRule); err != nil {
		return AccessKeyCostLimitAdjustResult{}, app_errors.ErrInternalServer
	}
	response := AccessKeyCostLimitAdjustResult{
		Rule:     adjustedRule,
		Replayed: operation.Replayed,
	}
	if s.accessQuota != nil {
		status := mapAccessKeyCostLimitStatus(s.accessQuota.Snapshot(accessKeyID, s.now()))
		for _, rule := range status.Rules {
			if rule.ID == adjustedRule.ID {
				response.CostLimitStatus = &status
				break
			}
		}
	}
	return response, nil
}

func (s *Service) ResetAccessKeyCostLimitRules(
	ctx context.Context,
	accessKeyID uint,
	ruleIDs []uint,
) error {
	if accessKeyID == 0 || len(ruleIDs) == 0 || len(ruleIDs) > accessquota.MaxPeriodicRules+1 {
		return app_errors.ErrBadRequest
	}
	seen := make(map[uint]struct{}, len(ruleIDs))
	for _, ruleID := range ruleIDs {
		if ruleID == 0 {
			return app_errors.ErrValidation
		}
		if _, duplicate := seen[ruleID]; duplicate {
			return app_errors.ErrValidation
		}
		seen[ruleID] = struct{}{}
	}

	_, err := s.writeConfig(ctx, func(tx *gorm.DB) error {
		var accessKey models.AccessKey
		if err := tx.Select("id").First(&accessKey, accessKeyID).Error; err != nil {
			return app_errors.ParseDBError(err)
		}
		var rules []models.AccessKeyCostLimitRule
		if err := tx.Where("access_key_id = ? AND id IN ?", accessKeyID, ruleIDs).
			Order("id ASC").Find(&rules).Error; err != nil {
			return app_errors.ParseDBError(err)
		}
		if len(rules) != len(ruleIDs) {
			return app_errors.ErrValidation
		}
		for _, rule := range rules {
			if rule.RuleRevision == ^uint64(0) {
				return fmt.Errorf(
					"advance access key cost limit rule %d revision: %w",
					rule.ID,
					app_errors.ErrInternalServer,
				)
			}
			nextRevision := rule.RuleRevision + 1
			result := tx.Model(&models.AccessKeyCostLimitRule{}).
				Where("id = ? AND access_key_id = ? AND rule_revision = ?", rule.ID, accessKeyID, rule.RuleRevision).
				Update("rule_revision", nextRevision)
			if result.Error != nil {
				return app_errors.ParseDBError(result.Error)
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("reset access key cost limit rule %d: %w", rule.ID, app_errors.ErrInternalServer)
			}
			if err := resetAccessKeyCostLimitRuleState(
				tx,
				rule.ID,
				rule.RuleRevision,
				nextRevision,
			); err != nil {
				return err
			}
		}
		return nil
	}, nil)
	return err
}

func resetAccessKeyCostLimitRuleState(
	tx *gorm.DB,
	ruleID uint,
	currentRevision uint64,
	nextRevision uint64,
) error {
	result := tx.Model(&models.AccessKeyCostLimitState{}).
		Where("rule_id = ? AND rule_revision = ?", ruleID, currentRevision).
		Updates(map[string]any{
			"rule_revision":        nextRevision,
			"used_nano_usd":        int64(0),
			"window_started_at_ms": nil,
			"window_ends_at_ms":    nil,
			"window_generation":    uint64(0),
			"snapshot_version":     uint64(1),
		})
	if result.Error != nil {
		return app_errors.ParseDBError(result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("reset access key cost limit rule %d state: %w", ruleID, app_errors.ErrInternalServer)
	}
	return nil
}

func planAccessKeyCostLimitPeriodMoves(
	current []models.AccessKeyCostLimitRule,
	desired []normalizedAccessKeyCostLimitRule,
) ([]accessKeyCostLimitPeriodMove, error) {
	currentByID := make(map[uint]models.AccessKeyCostLimitRule, len(current))
	reserved := make(map[int64]struct{}, len(current)+len(desired))
	for _, rule := range current {
		currentByID[rule.ID] = rule
		if rule.Kind == models.AccessKeyCostLimitKindPeriodic {
			reserved[rule.PeriodSeconds] = struct{}{}
		}
	}
	changedIDs := make([]uint, 0)
	for _, definition := range desired {
		if definition.Kind == accessquota.KindPeriodic {
			reserved[definition.PeriodSeconds] = struct{}{}
		}
		if definition.ID == 0 {
			continue
		}
		currentRule := currentByID[definition.ID]
		if currentRule.PeriodSeconds == definition.PeriodSeconds {
			continue
		}
		if currentRule.RuleRevision == ^uint64(0) {
			return nil, fmt.Errorf(
				"advance access key cost limit rule %d revision: %w",
				definition.ID,
				app_errors.ErrInternalServer,
			)
		}
		changedIDs = append(changedIDs, definition.ID)
	}
	sort.Slice(changedIDs, func(i, j int) bool { return changedIDs[i] < changedIDs[j] })
	moves := make([]accessKeyCostLimitPeriodMove, 0, len(changedIDs))
	candidate := accessquota.MaxPeriodSeconds
	for _, ruleID := range changedIDs {
		for candidate >= accessquota.MinPeriodSeconds {
			if _, exists := reserved[candidate]; !exists {
				break
			}
			candidate--
		}
		if candidate < accessquota.MinPeriodSeconds {
			return nil, fmt.Errorf(
				"plan temporary access key cost limit periods: %w",
				app_errors.ErrInternalServer,
			)
		}
		moves = append(moves, accessKeyCostLimitPeriodMove{
			RuleID: ruleID, TemporaryPeriod: candidate,
		})
		reserved[candidate] = struct{}{}
		candidate--
	}
	return moves, nil
}

func loadAccessKeyCostLimitRuleRows(
	db *gorm.DB,
	accessKeyID uint,
) ([]models.AccessKeyCostLimitRule, error) {
	var rows []models.AccessKeyCostLimitRule
	if err := db.Where("access_key_id = ?", accessKeyID).
		Order("CASE WHEN kind = 'total' THEN 0 ELSE 1 END ASC, period_seconds ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, app_errors.ParseDBError(err)
	}
	return rows, nil
}

func mapAccessKeyCostLimitRule(row models.AccessKeyCostLimitRule) AccessKeyCostLimitRule {
	return AccessKeyCostLimitRule{
		ID: row.ID, Kind: accessquota.Kind(row.Kind),
		LimitUSD:      pricing.FormatUSD(pricing.NanoUSD(row.LimitNanoUSD)),
		PeriodSeconds: row.PeriodSeconds,
	}
}

func mapAccessKeyCostLimitRules(rows []models.AccessKeyCostLimitRule) []AccessKeyCostLimitRule {
	result := make([]AccessKeyCostLimitRule, 0, len(rows))
	for _, row := range rows {
		result = append(result, mapAccessKeyCostLimitRule(row))
	}
	return result
}

func costLimitRuleRequestsForDigest(
	rules []normalizedAccessKeyCostLimitRule,
) []AccessKeyCostLimitRuleRequest {
	result := make([]AccessKeyCostLimitRuleRequest, 0, len(rules))
	for _, rule := range rules {
		result = append(result, AccessKeyCostLimitRuleRequest{
			Kind: rule.Kind, LimitUSD: pricing.FormatUSD(pricing.NanoUSD(rule.LimitNanoUSD)),
			PeriodSeconds: rule.PeriodSeconds,
		})
	}
	return result
}

func mapAccessKeyCostLimitStatus(view accessquota.View) AccessKeyCostLimitStatus {
	result := AccessKeyCostLimitStatus{
		ObservedAtMS:      view.ObservedAtMS,
		Allowed:           view.Allowed,
		Recoverable:       view.Recoverable,
		NextAvailableAtMS: cloneCostLimitMilliseconds(view.NextAvailableAtMS),
		Rules:             make([]AccessKeyCostLimitRuleStatus, 0, len(view.Rules)),
	}
	for _, rule := range view.Rules {
		result.Rules = append(result.Rules, AccessKeyCostLimitRuleStatus{
			ID: rule.ID, Kind: rule.Kind,
			LimitUSD:     pricing.FormatUSD(pricing.NanoUSD(rule.LimitNanoUSD)),
			UsedUSD:      pricing.FormatUSD(pricing.NanoUSD(rule.UsedNanoUSD)),
			RemainingUSD: pricing.FormatUSD(pricing.NanoUSD(rule.RemainingNanoUSD)),
			Status:       rule.Status, PeriodSeconds: rule.PeriodSeconds,
			WindowStartedAtMS: cloneCostLimitMilliseconds(rule.WindowStartedAtMS),
			WindowEndsAtMS:    cloneCostLimitMilliseconds(rule.WindowEndsAtMS),
		})
	}
	return result
}

func costLimitDefinitionsFromStatus(status AccessKeyCostLimitStatus) []AccessKeyCostLimitRule {
	rules := make([]AccessKeyCostLimitRule, 0, len(status.Rules))
	for _, rule := range status.Rules {
		rules = append(rules, AccessKeyCostLimitRule{
			ID: rule.ID, Kind: rule.Kind, LimitUSD: rule.LimitUSD,
			PeriodSeconds: rule.PeriodSeconds,
		})
	}
	return rules
}

func blockingCostLimitRuleStatuses(status AccessKeyCostLimitStatus) []AccessKeyCostLimitRuleStatus {
	result := make([]AccessKeyCostLimitRuleStatus, 0)
	for _, rule := range status.Rules {
		if rule.Status == accessquota.RuleStatusExhausted {
			result = append(result, rule)
		}
	}
	return result
}

func cloneCostLimitMilliseconds(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

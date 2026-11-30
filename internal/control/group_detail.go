package control

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"

	"gpt-load/internal/channel"
	"gpt-load/internal/health"
	"gpt-load/internal/platform/config"
	app_errors "gpt-load/internal/platform/errors"
	"gpt-load/internal/state"
	"gpt-load/internal/storage/models"
)

type GroupEffectiveConfigResponse struct {
	ErrorRules                []health.ErrorRule  `json:"error_rules"`
	ConcurrencyLimit          int64               `json:"concurrency_limit"`
	FirstByteTimeout          int64               `json:"first_byte_timeout"`
	RequestTimeout            int64               `json:"request_timeout"`
	StreamIdleTimeout         int64               `json:"stream_idle_timeout"`
	HeaderRules               HeaderRulesResponse `json:"header_rules"`
	BlacklistThreshold        int                 `json:"blacklist_threshold"`
	AffinityEnabled           bool                `json:"affinity_enabled"`
	CodexLiveMode             state.CodexLiveMode `json:"codex_live_mode"`
	ResponsesWebsocketEnabled bool                `json:"responses_websocket_enabled"`
	EmptyResponseRetry        bool                `json:"empty_response_retry"`
	ImageServerErrorRetry     bool                `json:"image_server_error_retry"`
}

// GroupSummaryResponse contains the group fields required by the detail page header.
// It deliberately excludes models and configuration that are loaded through focused
// resources.
type GroupSummaryResponse struct {
	PriceMultiplier     string                  `json:"price_multiplier"`
	ID                  uint                    `json:"id"`
	Name                string                  `json:"name"`
	ChannelID           channel.ID              `json:"channel_id"`
	ConnectionType      models.ConnectionType   `json:"connection_type"`
	Params              json.RawMessage         `json:"params"`
	ServiceStatus       GroupCollectionStatus   `json:"service_status"`
	ServiceStatusReason *GroupUnavailableReason `json:"service_status_reason"`
	CredentialCount     int64                   `json:"credential_count"`
	ModelCount          int                     `json:"model_count"`
}

func (s *Service) GetGroupSummary(ctx context.Context, groupID uint) (GroupSummaryResponse, error) {
	if groupID == 0 {
		return GroupSummaryResponse{}, app_errors.ErrBadRequest
	}
	_, records, err := s.captureGroupCollectionRecords(ctx, false)
	if err != nil {
		return GroupSummaryResponse{}, err
	}
	for _, record := range records {
		if record.ID != groupID {
			continue
		}
		return GroupSummaryResponse{
			PriceMultiplier: record.PriceMultiplier,
			ID:              record.ID, Name: record.Name,
			ChannelID: record.ChannelID, Params: append(json.RawMessage(nil), record.Params...),
			ConnectionType:      record.ConnectionType,
			ServiceStatus:       record.Status,
			ServiceStatusReason: record.UnavailableReason,
			CredentialCount:     record.CredentialCounts.Total,
			ModelCount:          int(record.ModelCount),
		}, nil
	}
	return GroupSummaryResponse{}, app_errors.ErrResourceNotFound
}

func effectiveGroupConfig(
	system state.RuntimeSettings,
	overrides config.Settings,
) (GroupEffectiveConfigResponse, error) {
	resolved, err := state.ResolveGroupRuntimeSettings(system, overrides)
	if err != nil {
		return GroupEffectiveConfigResponse{}, err
	}
	set := make(map[string]string, len(resolved.HeaderRules.Set))
	var defaults map[string]string
	if len(resolved.HeaderRules.Default) > 0 {
		defaults = make(map[string]string, len(resolved.HeaderRules.Default))
		for name, value := range resolved.HeaderRules.Default {
			defaults[name] = value
		}
	}
	for name, value := range resolved.HeaderRules.Set {
		set[name] = value
	}
	return GroupEffectiveConfigResponse{
		ErrorRules:        resolved.ErrorRules.Rules(),
		FirstByteTimeout:  durationSeconds(resolved.Timeouts.FirstByte),
		RequestTimeout:    durationSeconds(resolved.Timeouts.Request),
		StreamIdleTimeout: durationSeconds(resolved.Timeouts.StreamIdle),
		HeaderRules: HeaderRulesResponse{
			Set:     set,
			Default: defaults,
			Remove:  append([]string{}, resolved.HeaderRules.Remove...),
		},
		BlacklistThreshold:        resolved.BlacklistThreshold,
		AffinityEnabled:           resolved.AffinityEnabled,
		CodexLiveMode:             resolved.CodexLiveMode,
		ResponsesWebsocketEnabled: resolved.ResponsesWebsocketEnabled,
		EmptyResponseRetry:        resolved.EmptyResponseRetry,
		ImageServerErrorRetry:     resolved.ImageServerErrorRetry,
		ConcurrencyLimit:          resolved.ConcurrencyLimit,
	}, nil
}

func loadGroupRow(db *gorm.DB, groupID uint) (models.Group, error) {
	var group models.Group
	if err := db.Where("id = ?", groupID).Take(&group).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.Group{}, groupNotFoundError()
		}
		return models.Group{}, app_errors.ParseDBError(err)
	}
	return group, nil
}

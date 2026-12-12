package control

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gpt-load/internal/catalog"
	"gpt-load/internal/platform/canonicaljson"
	app_errors "gpt-load/internal/platform/errors"
	"gpt-load/internal/state"
	"gpt-load/internal/storage/models"
)

type ClientModelProfileDTO struct {
	ClientModel  string                       `json:"client_model"`
	Automatic    catalog.ClientModelProfile   `json:"automatic"`
	Overrides    catalog.ClientModelOverrides `json:"overrides"`
	Effective    catalog.ClientModelProfile   `json:"effective"`
	HasOverrides bool                         `json:"has_overrides"`
}

type ClientModelProfileUpdateRequest struct {
	ClientModel string                        `json:"client_model"`
	Overrides   *catalog.ClientModelOverrides `json:"overrides"`
}

func (s *Service) GetClientModelProfile(ctx context.Context, model string) (ClientModelProfileDTO, error) {
	if err := validateClientModelName(model); err != nil {
		return ClientModelProfileDTO{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ClientModelProfileDTO{}, err
	}

	s.writeMu.RLock()
	defer s.writeMu.RUnlock()
	configured, err := clientModelIsConfigured(ctx, s.db, model)
	if err != nil {
		return ClientModelProfileDTO{}, err
	}
	if !configured {
		return ClientModelProfileDTO{}, app_errors.ErrResourceNotFound
	}
	var snapshot *state.ConfigSnapshot
	if s.manager != nil {
		snapshot = s.manager.Current()
	}
	return clientModelProfile(snapshot, model)
}

func (s *Service) UpdateClientModelProfile(
	ctx context.Context,
	request ClientModelProfileUpdateRequest,
) (ClientModelProfileDTO, error) {
	if err := validateClientModelName(request.ClientModel); err != nil {
		return ClientModelProfileDTO{}, err
	}
	if request.Overrides == nil {
		return ClientModelProfileDTO{}, app_errors.ErrValidation
	}
	if request.Overrides.CatalogEnabled != nil || request.Overrides.CatalogOrder != nil {
		return ClientModelProfileDTO{}, app_errors.ErrValidation
	}
	metadata := request.Overrides.Metadata()
	if err := metadata.Validate(); err != nil {
		return ClientModelProfileDTO{}, app_errors.ErrValidation
	}
	_, err := s.writeConfig(ctx, func(tx *gorm.DB) error {
		configured, err := clientModelIsConfigured(ctx, tx, request.ClientModel)
		if err != nil {
			return err
		}
		if !configured {
			return app_errors.ErrResourceNotFound
		}
		if err := validateClientModelReasoning(s.manager.Current(), request.ClientModel, metadata); err != nil {
			return err
		}
		existing := s.manager.Current().ClientModelOverrides[request.ClientModel]
		metadata.CatalogEnabled, metadata.CatalogOrder = existing.CatalogEnabled, existing.CatalogOrder
		return saveClientModelOverrides(tx, request.ClientModel, metadata)
	}, nil)
	if err != nil {
		return ClientModelProfileDTO{}, err
	}
	return s.GetClientModelProfile(ctx, request.ClientModel)
}

func validateClientModelReasoning(snapshot *state.ConfigSnapshot, model string, overrides catalog.ClientModelOverrides) error {
	if overrides.DefaultReasoningLevel == nil && overrides.SupportedReasoningLevels == nil {
		return nil
	}
	fallback := false
	if snapshot != nil && snapshot.AutoModels != nil {
		_, fallback = snapshot.AutoModels.Lookup(model)
	}
	_, _, effective, err := catalog.BuildCodexCatalogModel(model, 0, overrides, fallback)
	if err != nil {
		return err
	}
	// 旧配置读取时可回退，新写入的等级与默认值必须能按原样生效。
	if overrides.DefaultReasoningLevel != nil && *overrides.DefaultReasoningLevel != effective.DefaultReasoningLevel ||
		overrides.SupportedReasoningLevels != nil && !slices.Equal(*overrides.SupportedReasoningLevels, effective.SupportedReasoningLevels) {
		return app_errors.ErrValidation
	}
	return nil
}

func validateClientModelName(model string) error {
	if model == "" || !utf8.ValidString(model) || strings.TrimSpace(model) != model {
		return app_errors.ErrValidation
	}
	return nil
}

func clientModelIsConfigured(ctx context.Context, db *gorm.DB, model string) (bool, error) {
	var groups []models.Group
	if err := db.WithContext(ctx).Select("id", "models").Order("id ASC").Find(&groups).Error; err != nil {
		return false, fmt.Errorf("load configured client models: %w", app_errors.ParseDBError(err))
	}
	for _, group := range groups {
		var configured []GroupModel
		if err := decodeGroupDiscoveryJSON(group.Models, &configured); err != nil {
			return false, fmt.Errorf("decode group %d models: %w", group.ID, app_errors.ErrInternalServer)
		}
		for _, configuredModel := range configured {
			clientModel := strings.TrimSpace(configuredModel.ID)
			if alias := strings.TrimSpace(configuredModel.Alias); alias != "" {
				clientModel = alias
			}
			if clientModel == model {
				return true, nil
			}
		}
	}
	return false, nil
}

func clientModelProfile(snapshot *state.ConfigSnapshot, model string) (ClientModelProfileDTO, error) {
	overrides := catalog.ClientModelOverrides{}
	fallback := false
	if snapshot != nil {
		overrides = snapshot.ClientModelOverrides[model].Metadata()
		if snapshot.AutoModels != nil {
			_, fallback = snapshot.AutoModels.Lookup(model)
		}
	}
	_, automatic, effective, err := catalog.BuildCodexCatalogModel(model, 0, overrides, fallback)
	if err != nil {
		return ClientModelProfileDTO{}, err
	}
	return ClientModelProfileDTO{ClientModel: model, Automatic: automatic, Overrides: overrides, Effective: effective, HasOverrides: !overrides.IsEmpty()}, nil
}

func saveClientModelOverrides(tx *gorm.DB, model string, overrides catalog.ClientModelOverrides) error {
	hash := models.ClientModelHash(model)
	if overrides.IsEmpty() {
		if err := tx.Where("model_hash = ?", hash).Delete(&models.ClientModelOverride{}).Error; err != nil {
			return app_errors.ParseDBError(err)
		}
		return nil
	}
	encoded, err := canonicaljson.Marshal(overrides)
	if err != nil {
		return fmt.Errorf("encode client model overrides: %w", err)
	}
	row := models.ClientModelOverride{ModelHash: hash, ClientModel: model, Overrides: models.JSON(encoded)}
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "model_hash"}}, DoUpdates: clause.AssignmentColumns([]string{"client_model", "overrides"}),
	}).Create(&row).Error; err != nil {
		return app_errors.ParseDBError(err)
	}
	return nil
}

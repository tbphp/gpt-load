package control

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpt-load/internal/channel"
	"gpt-load/internal/outboundproxy"
	app_errors "gpt-load/internal/platform/errors"
	"gpt-load/internal/storage/models"
)

func TestDraftNetworkContextRejectsUnavailableManagedProxy(t *testing.T) {
	t.Parallel()
	fixture := newServiceFixture(t)
	item, err := fixture.service.SaveProxy(t.Context(), 0, ProxySaveRequest{Name: "draft", URL: "http://draft-proxy.example:8080"})
	if err != nil {
		t.Fatal(err)
	}
	selected := &outboundproxy.Config{Mode: outboundproxy.ModeCustom, ProxyID: item.ID}
	network, err := fixture.service.draftNetworkContext(t.Context(), selected)
	if err != nil || network.Proxy.Config.URL != "http://draft-proxy.example:8080" {
		t.Fatalf("enabled selection: proxy=%#v err=%v", network.Proxy, err)
	}
	for _, action := range []string{"disable", "delete"} {
		t.Run(action, func(t *testing.T) {
			if err := fixture.service.BatchProxies(t.Context(), ProxyBatchRequest{IDs: []uint{item.ID}, Action: action}); err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.service.draftNetworkContext(t.Context(), selected); !errors.Is(err, app_errors.ErrValidation) {
				t.Fatalf("unavailable draft selection: err=%v, want validation failure", err)
			}
		})
	}
}

func TestGroupAndCredentialProxyUseFinalPrecedenceAndEncryptedStorage(t *testing.T) {
	t.Parallel()
	fixture := newServiceFixture(t)
	runtime := &recordingCredentialRuntimeExecutor{}
	fixture.service.executor = runtime
	groupID := createGroupWithCredentials(t, fixture, "sk-proxy-test")

	if _, err := fixture.service.UpdateSettings(t.Context(), SettingsUpdateRequest{
		Settings: map[string]json.RawMessage{outboundproxy.SystemSettingKey: json.RawMessage(
			`{"mode":"custom","url":"http://global-user:global-password@global-proxy.example.com:8080"}`,
		)},
	}); err != nil {
		t.Fatalf("set global proxy: %v", err)
	}
	group, err := fixture.service.GetGroupSettings(t.Context(), groupID)
	if err != nil {
		t.Fatal(err)
	}
	if group.Proxy.ConfiguredMode != outboundproxy.ModeInherit || group.Proxy.EffectiveSource != outboundproxy.SourceGlobal {
		t.Fatalf("inherited group proxy = %#v", group.Proxy)
	}

	group, err = fixture.service.UpdateGroupSettings(t.Context(), groupID, GroupSettingsUpdateRequest{
		Proxy: optionalField[outboundproxy.Config]{Set: true, Value: outboundproxy.Config{
			Mode: outboundproxy.ModeCustom,
			URL:  "socks5://group-user:group-password@group-proxy.example.com:1080",
		}},
	})
	if err != nil {
		t.Fatalf("UpdateGroupSettings(proxy) error = %v", err)
	}
	if group.Proxy.EffectiveSource != outboundproxy.SourceGroup ||
		group.Proxy.DisplayURL != "socks5://group-user:******@group-proxy.example.com:1080" {
		t.Fatalf("group proxy = %#v", group.Proxy)
	}

	credentials, err := fixture.service.ListGroupCredentials(t.Context(), groupID, CredentialCollectionQuery{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(credentials.Items) != 1 || credentials.Items[0].Proxy.EffectiveSource != outboundproxy.SourceGroup {
		t.Fatalf("inherited credential proxy = %#v", credentials.Items)
	}
	credentialID := credentials.Items[0].CredentialID
	secretVersion := credentials.Items[0].SecretVersion

	updated, err := fixture.service.UpdateGroupCredential(t.Context(), groupID, credentialID, CredentialUpdateRequest{
		Proxy: optionalField[outboundproxy.Config]{Set: true, Value: outboundproxy.Config{Mode: outboundproxy.ModeDirect}},
	})
	if err != nil {
		t.Fatalf("UpdateGroupCredential(proxy) error = %v", err)
	}
	if updated.Proxy.ConfiguredMode != outboundproxy.ModeDirect ||
		updated.Proxy.EffectiveMode != outboundproxy.ModeDirect ||
		updated.Proxy.EffectiveSource != outboundproxy.SourceCredential {
		t.Fatalf("credential proxy = %#v", updated.Proxy)
	}
	if updated.SecretVersion != secretVersion {
		t.Fatalf("proxy update changed secret version %d -> %d", secretVersion, updated.SecretVersion)
	}
	if got := runtime.retiredCredentialIDs(); len(got) != 1 || got[0] != credentialID {
		t.Fatalf("retired credential runtimes = %v, want [%d]", got, credentialID)
	}
	ref, ok := fixture.registry.CredentialRef(credentialID)
	if !ok || ref.EncryptedProxy == "" || ref.ProxyFingerprint == "" {
		t.Fatalf("credential registry proxy identity = %#v, %t", ref, ok)
	}

	var groupRow models.Group
	if err := fixture.db.Take(&groupRow, groupID).Error; err != nil {
		t.Fatal(err)
	}
	var credentialRow models.Credential
	if err := fixture.db.Take(&credentialRow, credentialID).Error; err != nil {
		t.Fatal(err)
	}
	for name, ciphertext := range map[string]*string{
		"group": groupRow.ProxyConfig, "credential": credentialRow.ProxyConfig,
	} {
		if ciphertext == nil || strings.Contains(*ciphertext, "password") || strings.Contains(*ciphertext, "proxy.example.com") {
			t.Fatalf("%s proxy is not encrypted: %v", name, ciphertext)
		}
	}

	reset, err := fixture.service.UpdateGroupCredential(t.Context(), groupID, credentialID, CredentialUpdateRequest{
		Proxy: optionalField[outboundproxy.Config]{Set: true, Null: true},
	})
	if err != nil {
		t.Fatalf("reset credential proxy: %v", err)
	}
	if reset.Proxy.ConfiguredMode != outboundproxy.ModeInherit || reset.Proxy.EffectiveSource != outboundproxy.SourceGroup {
		t.Fatalf("reset credential proxy = %#v", reset.Proxy)
	}
	ref, ok = fixture.registry.CredentialRef(credentialID)
	if !ok || ref.EncryptedProxy != "" || ref.ProxyFingerprint != "" {
		t.Fatalf("reset credential registry proxy identity = %#v, %t", ref, ok)
	}
}

func TestGroupSettingsLoadsManagedProxyPoolView(t *testing.T) {
	t.Parallel()
	fixture := newServiceFixture(t)
	groupID := createGroupWithCredentials(t, fixture, "sk-proxy-pool-view-test")
	first, err := fixture.service.SaveProxy(t.Context(), 0, ProxySaveRequest{Name: "first", URL: "http://first-proxy.example:8080"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := fixture.service.SaveProxy(t.Context(), 0, ProxySaveRequest{Name: "second", URL: "http://second-proxy.example:8080"})
	if err != nil {
		t.Fatal(err)
	}
	pool := outboundproxy.Config{Mode: outboundproxy.ModeCustom, ProxyIDs: []uint{first.ID, second.ID}, Strategy: outboundproxy.StrategyRoundRobin}
	updated, err := fixture.service.UpdateGroupSettings(t.Context(), groupID, GroupSettingsUpdateRequest{
		Proxy: optionalField[outboundproxy.Config]{Set: true, Value: pool},
	})
	if err != nil {
		t.Fatalf("save group proxy pool: %v", err)
	}
	if len(updated.Proxy.ProxyIDs) != 2 || updated.Proxy.ProxyIDs[0] != first.ID || updated.Proxy.ProxyIDs[1] != second.ID {
		t.Fatalf("saved pool view = %#v", updated.Proxy)
	}
	loaded, err := fixture.service.GetGroupSettings(t.Context(), groupID)
	if err != nil {
		t.Fatalf("load group settings with proxy pool: %v", err)
	}
	if loaded.Proxy.ConfiguredMode != outboundproxy.ModeCustom || len(loaded.Proxy.ProxyIDs) != 2 ||
		loaded.Proxy.ProxyIDs[0] != first.ID || loaded.Proxy.ProxyIDs[1] != second.ID ||
		loaded.Proxy.ProxyName != "first" || loaded.Proxy.ReferenceState != "enabled" ||
		loaded.Proxy.DisplayURL != "http://first-proxy.example:8080" {
		t.Fatalf("loaded pool view = %#v", loaded.Proxy)
	}
}

func TestCredentialProxyUpdateRetiresRuntimeAfterCommittedRegistryRecovery(t *testing.T) {
	t.Parallel()
	fixture := newServiceFixture(t)
	runtime := &recordingCredentialRuntimeExecutor{}
	fixture.service.executor = runtime
	groupID := createGroupWithCredentials(t, fixture, "sk-proxy-recovery-test")
	credentials, err := fixture.service.ListGroupCredentials(
		t.Context(),
		groupID,
		CredentialCollectionQuery{Page: 1, PageSize: 20},
	)
	if err != nil || len(credentials.Items) != 1 {
		t.Fatalf("ListGroupCredentials() = %#v, %v", credentials, err)
	}
	credentialID := credentials.Items[0].CredentialID

	const callbackName = "test:remove_registry_entry_after_credential_update"
	removed := false
	if err := fixture.db.Callback().Update().After("gorm:update").Register(
		callbackName,
		func(*gorm.DB) {
			if !removed {
				removed = fixture.registry.RemoveCredential(credentialID)
			}
		},
	); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = fixture.db.Callback().Update().Remove(callbackName)
	})

	_, err = fixture.service.UpdateGroupCredential(
		t.Context(),
		groupID,
		credentialID,
		CredentialUpdateRequest{Proxy: optionalField[outboundproxy.Config]{
			Set: true,
			Value: outboundproxy.Config{
				Mode: outboundproxy.ModeCustom,
				URL:  "http://recovered-proxy.example.com:8080",
			},
		}},
	)
	var operationErr *controlOperationError
	if !errors.As(err, &operationErr) || operationErr.stage != stageApplyCommittedRegistryMutation {
		t.Fatalf("UpdateGroupCredential() error = %#v, want committed Registry recovery", err)
	}
	if !removed {
		t.Fatal("test did not remove the Registry entry after the database update")
	}
	ref, ok := fixture.registry.CredentialRef(credentialID)
	if !ok || ref.EncryptedProxy == "" || ref.ProxyFingerprint == "" {
		t.Fatalf("recovered credential Registry proxy = %#v, %t", ref, ok)
	}
	if got := runtime.retiredCredentialIDs(); len(got) != 1 || got[0] != credentialID {
		t.Fatalf("retired credential runtimes = %v, want [%d]", got, credentialID)
	}
}

func TestGroupAndCredentialProxyRejectInvalidConfigWithoutMutation(t *testing.T) {
	t.Parallel()
	fixture := newServiceFixture(t)
	groupID := createGroupWithCredentials(t, fixture, "sk-invalid-proxy-test")
	credentials, err := fixture.service.ListGroupCredentials(t.Context(), groupID, CredentialCollectionQuery{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatal(err)
	}
	credentialID := credentials.Items[0].CredentialID

	if _, err := fixture.service.UpdateGroupSettings(t.Context(), groupID, GroupSettingsUpdateRequest{
		Proxy: optionalField[outboundproxy.Config]{Set: true, Value: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "ftp://proxy.example.com"}},
	}); err == nil {
		t.Fatal("UpdateGroupSettings accepted invalid proxy")
	}
	if _, err := fixture.service.UpdateGroupCredential(t.Context(), groupID, credentialID, CredentialUpdateRequest{
		Proxy: optionalField[outboundproxy.Config]{Set: true, Value: outboundproxy.Config{Mode: outboundproxy.ModeInherit}},
	}); err == nil {
		t.Fatal("UpdateGroupCredential accepted inherit object")
	}

	var groupRow models.Group
	if err := fixture.db.Take(&groupRow, groupID).Error; err != nil {
		t.Fatal(err)
	}
	var credentialRow models.Credential
	if err := fixture.db.Take(&credentialRow, credentialID).Error; err != nil {
		t.Fatal(err)
	}
	if groupRow.ProxyConfig != nil || credentialRow.ProxyConfig != nil {
		t.Fatalf("invalid proxy mutated rows: %v/%v", groupRow.ProxyConfig, credentialRow.ProxyConfig)
	}
}

func TestUnsupportedChannelRejectsManagedGroupAndCredentialProxy(t *testing.T) {
	t.Parallel()
	fixture := newServiceFixture(t)
	name := "azure-without-managed-proxy"
	created, err := fixture.service.CreateGroup(t.Context(), GroupCreateRequest{
		Name: &name, ChannelID: channel.AzureOpenAI,
		ConnectionType: models.ConnectionTypeAPIKey,
		Params:         json.RawMessage(`{"endpoint":"https://resource.openai.azure.com"}`),
		Models:         optionalGroupModels{Set: true, Values: []GroupModel{{ID: "gpt-4o"}}},
		Credentials:    "azure-key",
	})
	if err != nil {
		t.Fatalf("CreateGroup() error = %v", err)
	}

	proxy := optionalField[outboundproxy.Config]{Set: true, Value: outboundproxy.Config{
		Mode: outboundproxy.ModeCustom,
		URL:  "http://proxy.example.com:8080",
	}}
	if _, err := fixture.service.UpdateGroupSettings(t.Context(), created.GroupID, GroupSettingsUpdateRequest{
		Proxy: proxy,
	}); !errors.Is(err, app_errors.ErrValidation) {
		t.Fatalf("UpdateGroupSettings() error = %v, want ErrValidation", err)
	}
	credentials, err := fixture.service.ListGroupCredentials(
		t.Context(), created.GroupID, CredentialCollectionQuery{Page: 1, PageSize: 20},
	)
	if err != nil || len(credentials.Items) != 1 {
		t.Fatalf("ListGroupCredentials() = %#v, %v", credentials, err)
	}
	if _, err := fixture.service.UpdateGroupCredential(
		t.Context(), created.GroupID, credentials.Items[0].CredentialID,
		CredentialUpdateRequest{Proxy: proxy},
	); !errors.Is(err, app_errors.ErrValidation) {
		t.Fatalf("UpdateGroupCredential() error = %v, want ErrValidation", err)
	}

	withProxy := GroupCreateRequest{
		Name: new(string), ChannelID: channel.AzureOpenAI,
		ConnectionType: models.ConnectionTypeAPIKey,
		Params:         json.RawMessage(`{"endpoint":"https://another.openai.azure.com"}`),
		Models:         optionalGroupModels{Set: true, Values: []GroupModel{{ID: "gpt-4o"}}},
		Credentials:    "another-azure-key",
		Proxy:          proxy,
	}
	*withProxy.Name = "azure-with-managed-proxy"
	if _, err := fixture.service.CreateGroup(t.Context(), withProxy); !errors.Is(err, app_errors.ErrValidation) {
		t.Fatalf("CreateGroup(proxy) error = %v, want ErrValidation", err)
	}
}

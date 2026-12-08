package loader_test

import (
	"testing"

	"gpt-load/internal/channel"
	"gpt-load/internal/outboundproxy"
	"gpt-load/internal/platform/encryption"
	"gpt-load/internal/state"
	"gpt-load/internal/state/loader"
	"gpt-load/internal/storage/models"
)

func TestGroupProxyPoolManagedReferencesCompileAndRoundRobin(t *testing.T) {
	db := openMigratedDatabase(t)
	crypto, err := encryption.NewService("managed-proxy-pool-loader-test-key")
	if err != nil {
		t.Fatal(err)
	}
	var ids []uint
	for _, endpoint := range []string{"http://first.example:8080", "http://second.example:8080", "http://third.example:8080"} {
		config := outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: endpoint}
		raw, err := outboundproxy.Encode(config)
		if err != nil {
			t.Fatal(err)
		}
		identity, err := outboundproxy.CanonicalConnection(config)
		if err != nil {
			t.Fatal(err)
		}
		canonical, err := outboundproxy.Encode(identity)
		if err != nil {
			t.Fatal(err)
		}
		ciphertext, err := crypto.Encrypt(raw)
		if err != nil {
			t.Fatal(err)
		}
		proxy := models.Proxy{Name: endpoint, Config: ciphertext, Fingerprint: crypto.Hash(canonical), Enabled: true}
		mustCreate(t, db, &proxy)
		ids = append(ids, proxy.ID)
	}
	reference, err := outboundproxy.Encode(outboundproxy.Config{Mode: outboundproxy.ModeCustom, ProxyIDs: ids, Strategy: outboundproxy.StrategyRoundRobin})
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := crypto.Encrypt(reference)
	if err != nil {
		t.Fatal(err)
	}
	group := models.Group{Name: "pooled", ChannelID: string(channel.OpenAI), Params: models.JSON("{}"), Models: models.JSON("[]"), Overrides: models.JSON("{}"), ProxyConfig: &ciphertext, Enabled: true}
	mustCreate(t, db, &group)
	globalDirect, err := outboundproxy.Encode(outboundproxy.Config{Mode: outboundproxy.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	globalCiphertext, err := crypto.Encrypt(globalDirect)
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, db, &models.SystemSetting{Key: outboundproxy.SystemSettingKey, Value: globalCiphertext})

	input, err := loader.BuildCompileInputWithProxy(t.Context(), db, crypto, nil, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := state.Compile(input)
	if err != nil {
		t.Fatalf("compile proxy pool: %v", err)
	}
	selector := snapshot.Groups[group.ID].ProxySelector
	if selector == nil || selector.Len() != 3 {
		t.Fatalf("group proxy selector = %#v", selector)
	}
	for index, want := range []string{"http://first.example:8080", "http://second.example:8080", "http://third.example:8080", "http://first.example:8080"} {
		got, ok := selector.Next()
		if !ok || got.Config.URL != want || got.Config.ProxyID != 0 {
			t.Fatalf("selection %d = %#v, %v; want standalone endpoint %q", index, got, ok, want)
		}
	}
}

func TestGlobalProxyPoolManagedReferencesCompileAndInherit(t *testing.T) {
	db := openMigratedDatabase(t)
	crypto, err := encryption.NewService("global-managed-proxy-pool-loader-test-key")
	if err != nil {
		t.Fatal(err)
	}
	var ids []uint
	for _, endpoint := range []string{"http://global-first.example:8080", "http://global-second.example:8080", "http://global-third.example:8080"} {
		config := outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: endpoint}
		raw, err := outboundproxy.Encode(config)
		if err != nil {
			t.Fatal(err)
		}
		identity, err := outboundproxy.CanonicalConnection(config)
		if err != nil {
			t.Fatal(err)
		}
		canonical, err := outboundproxy.Encode(identity)
		if err != nil {
			t.Fatal(err)
		}
		ciphertext, err := crypto.Encrypt(raw)
		if err != nil {
			t.Fatal(err)
		}
		proxy := models.Proxy{Name: endpoint, Config: ciphertext, Fingerprint: crypto.Hash(canonical), Enabled: true}
		mustCreate(t, db, &proxy)
		ids = append(ids, proxy.ID)
	}
	reference, err := outboundproxy.Encode(outboundproxy.Config{Mode: outboundproxy.ModeCustom, ProxyIDs: ids, Strategy: outboundproxy.StrategyRoundRobin})
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := crypto.Encrypt(reference)
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, db, &models.SystemSetting{Key: outboundproxy.SystemSettingKey, Value: ciphertext})
	group := models.Group{Name: "inherits global pool", ChannelID: string(channel.OpenAI), Params: models.JSON("{}"), Models: models.JSON("[]"), Overrides: models.JSON("{}"), Enabled: true}
	mustCreate(t, db, &group)

	input, err := loader.BuildCompileInputWithProxy(t.Context(), db, crypto, nil, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := state.Compile(input)
	if err != nil {
		t.Fatalf("compile inherited global proxy pool: %v", err)
	}
	selector := snapshot.Groups[group.ID].ProxySelector
	if selector == nil || selector.Len() != 3 {
		t.Fatalf("inherited proxy selector = %#v", selector)
	}
	for index, want := range []string{"http://global-first.example:8080", "http://global-second.example:8080", "http://global-third.example:8080", "http://global-first.example:8080"} {
		got, ok := selector.Next()
		if !ok || got.Config.URL != want || got.Config.ProxyID != 0 {
			t.Fatalf("selection %d = %#v, %v; want standalone endpoint %q", index, got, ok, want)
		}
	}
}

func TestProxyReferencesResolveBeforeRuntimeCompilation(t *testing.T) {
	db := openMigratedDatabase(t)
	crypto, err := encryption.NewService("managed-proxy-loader-test-key")
	if err != nil {
		t.Fatal(err)
	}
	encode := func(raw string) string {
		t.Helper()
		result, err := crypto.Encrypt(raw)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	raw := `{"mode":"custom","url":"socks5://proxy.example:1080"}`
	proxy := models.Proxy{Name: "shared", Config: encode(raw), Fingerprint: crypto.Hash(raw), Enabled: true}
	mustCreate(t, db, &proxy)
	reference, err := outboundproxy.Encode(outboundproxy.Config{Mode: outboundproxy.ModeCustom, ProxyID: proxy.ID})
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, db, &models.SystemSetting{Key: outboundproxy.SystemSettingKey, Value: encode(reference)})
	for _, phase := range []string{"enabled", "disabled", "enabled_again", "deleted"} {
		switch phase {
		case "disabled":
			if err := db.Model(&proxy).Update("enabled", false).Error; err != nil {
				t.Fatal(err)
			}
		case "enabled_again":
			if err := db.Model(&proxy).Update("enabled", true).Error; err != nil {
				t.Fatal(err)
			}
		case "deleted":
			if err := db.Delete(&proxy).Error; err != nil {
				t.Fatal(err)
			}
		}
		input, err := loader.BuildCompileInputWithProxy(t.Context(), db, crypto, nil, channel.NewRegistry())
		if err != nil {
			t.Fatalf("%s: %v", phase, err)
		}
		snapshot, err := state.Compile(input)
		if err != nil {
			t.Fatalf("%s: %v", phase, err)
		}
		if phase == "enabled" || phase == "enabled_again" {
			if snapshot.GlobalProxy.Config.URL != "socks5://proxy.example:1080" {
				t.Fatalf("%s did not resolve proxy", phase)
			}
		} else if snapshot.GlobalProxy.Config.Mode != outboundproxy.ModeDirect {
			t.Fatalf("%s did not inherit", phase)
		}
	}
}

func TestLoaderMigratesAndDeduplicatesLegacyProxyOverrides(t *testing.T) {
	db := openMigratedDatabase(t)
	crypto, err := encryption.NewService("managed-proxy-migration-test-key")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := crypto.Encrypt(`{"mode":"custom","url":"http://same.example:8080"}`)
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, db, &models.SystemSetting{Key: outboundproxy.SystemSettingKey, Value: encoded})
	for _, name := range []string{"first", "second"} {
		mustCreate(t, db, &models.Group{Name: name, ChannelID: string(channel.OpenAI), Params: models.JSON(`{}`), Models: models.JSON(`[]`), Overrides: models.JSON(`{}`), ProxyConfig: &encoded, Enabled: true})
	}
	value := loader.NewWithCredentialValidation(db, state.NewManager(), state.NewCredentialRegistry(), channel.NewRegistry(), nil, crypto)
	for range 2 {
		if err := value.Load(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var proxies []models.Proxy
	if err := db.Find(&proxies).Error; err != nil {
		t.Fatal(err)
	}
	if len(proxies) != 1 {
		t.Fatalf("got %d proxies, want one deduplicated proxy", len(proxies))
	}
	var groups []models.Group
	if err := db.Find(&groups).Error; err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		plaintext, err := crypto.Decrypt(*group.ProxyConfig)
		if err != nil {
			t.Fatal(err)
		}
		config, err := outboundproxy.Decode(plaintext)
		if err != nil || config.ProxyID != proxies[0].ID || config.URL != "" {
			t.Fatal("legacy override was not replaced by shared reference")
		}
	}
}

func TestLoaderRepairsAccidentalUnnamedPoolProxy(t *testing.T) {
	db := openMigratedDatabase(t)
	crypto, err := encryption.NewService("unnamed-pool-repair-test-key")
	if err != nil {
		t.Fatal(err)
	}
	encrypt := func(config outboundproxy.Config) string {
		t.Helper()
		raw, encodeErr := outboundproxy.Encode(config)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		ciphertext, encryptErr := crypto.Encrypt(raw)
		if encryptErr != nil {
			t.Fatal(encryptErr)
		}
		return ciphertext
	}
	first := models.Proxy{Name: "first", Config: encrypt(outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "http://first.example:8080"}), Enabled: true}
	second := models.Proxy{Name: "second", Config: encrypt(outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "http://second.example:8080"}), Enabled: true}
	for _, proxy := range []*models.Proxy{&first, &second} {
		plaintext, decryptErr := crypto.Decrypt(proxy.Config)
		if decryptErr != nil {
			t.Fatal(decryptErr)
		}
		identity, canonicalErr := outboundproxy.CanonicalConnection(mustDecodeProxy(t, plaintext))
		if canonicalErr != nil {
			t.Fatal(canonicalErr)
		}
		canonical, encodeErr := outboundproxy.Encode(identity)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		proxy.Fingerprint = crypto.Hash(canonical)
		mustCreate(t, db, proxy)
	}
	poolConfig := outboundproxy.Config{Mode: outboundproxy.ModeCustom, ProxyIDs: []uint{first.ID, second.ID}, Strategy: outboundproxy.StrategyRoundRobin}
	badProxy := models.Proxy{Name: "", Config: encrypt(poolConfig), Fingerprint: "legacy-pool-wrapper", Enabled: true}
	mustCreate(t, db, &badProxy)
	groupProxy := encrypt(outboundproxy.Config{Mode: outboundproxy.ModeCustom, ProxyID: badProxy.ID})
	group := models.Group{Name: "pool owner", ChannelID: string(channel.OpenAI), Params: models.JSON(`{}`), Models: models.JSON(`[]`), Overrides: models.JSON(`{}`), ProxyConfig: &groupProxy, Enabled: true}
	mustCreate(t, db, &group)

	if err := loader.MigrateLegacyProxyOverrides(t.Context(), db, crypto); err != nil {
		t.Fatal(err)
	}
	var stored models.Group
	if err := db.Take(&stored, group.ID).Error; err != nil {
		t.Fatal(err)
	}
	plaintext, err := crypto.Decrypt(*stored.ProxyConfig)
	if err != nil {
		t.Fatal(err)
	}
	repaired, err := outboundproxy.Decode(plaintext)
	if err != nil || len(repaired.ProxyIDs) != 2 || repaired.ProxyIDs[0] != first.ID || repaired.ProxyIDs[1] != second.ID {
		t.Fatalf("repaired group proxy = %#v, err=%v", repaired, err)
	}
	var count int64
	if err := db.Model(&models.Proxy{}).Where("id = ?", badProxy.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("accidental unnamed pool proxy was not removed")
	}
}

func mustDecodeProxy(t *testing.T, raw string) outboundproxy.Config {
	t.Helper()
	config, err := outboundproxy.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return config
}

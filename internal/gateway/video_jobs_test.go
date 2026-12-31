package gateway

import (
	"context"
	"testing"
	"time"

	"gpt-load/internal/health"
	"gpt-load/internal/httplifecycle"
	"gpt-load/internal/state"
)

type videoTestError int

func (e videoTestError) StatusCode() int { return int(e) }
func (e videoTestError) Error() string   { return "poll failed" }
func TestVideoHooksLifecycle(t *testing.T) {
	registry := state.NewCredentialRegistry()
	if err := registry.ReplaceCredentials([]state.CredentialEntry{{ID: 1, GroupID: 1, Version: 1, IdentityGeneration: 1, Fingerprint: "test", Status: state.CredentialStatusActive, EncryptedValue: "cipher"}}); err != nil {
		t.Fatal(err)
	}
	ref, _ := registry.CredentialRef(1)
	h := &Handler{registry: registry, stats: health.NewStatsStore(), now: time.Now, lifecycle: httplifecycle.NewCoordinator()}
	hooks := h.videoHooks(ref, state.GroupView{}, "video", health.DecisionContext{})
	ctx, release := hooks.Bind()
	defer release()
	if !hooks.Active() {
		t.Fatal("credential missing")
	}
	hooks.Finish(videoTestError(401))
	if h.stats.Snapshot(1, time.Now()).LastStatusCode != 401 {
		t.Fatal("missing poll auth failure")
	}
	if err := registry.ReplaceCredentials(nil); err != nil {
		t.Fatal(err)
	}
	if hooks.Active() {
		t.Fatal("revoked credential still active")
	}
	h.lifecycle.BeginShutdown()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("worker not cancelled")
	}
	release()
	wait, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := h.lifecycle.Wait(wait); err != nil {
		t.Fatal(err)
	}
}

package gateway

import (
	"context"
	"errors"
	"net/http"

	"gpt-load/internal/execution"
	"gpt-load/internal/health"
	"gpt-load/internal/state"
	subscriptionruntime "gpt-load/internal/subscription/runtime"
	"gpt-load/internal/videojobs"
)

// A submission acknowledgement is not a successful video. Only a terminal
// result from the original active account is allowed to change its health.
func (h *Handler) videoHooks(ref state.CredentialRef, group state.GroupView, model string, policy health.DecisionContext) videojobs.Hooks {
	return videojobs.Hooks{
		Bind: func() (context.Context, func()) {
			if h.lifecycle == nil {
				return context.Background(), func() {}
			}
			ctx, release, _ := h.lifecycle.BindData(&http.Request{})
			return ctx, release
		},
		Active: func() bool {
			current, ok := h.registry.CredentialRef(ref.ID)
			if !ok || current.GroupID != ref.GroupID || current.IdentityGeneration != ref.IdentityGeneration {
				return false
			}
			_, ok = h.registry.ActiveEncryptedCredentialDataIfMatch(current)
			return ok
		},
		Finish: func(err error) {
			at := h.now()
			if err == nil {
				h.recordCredentialSuccess(ref, at)
				return
			}
			var statusErr interface{ StatusCode() int }
			if !errors.As(err, &statusErr) {
				return
			}
			status := statusErr.StatusCode()
			evidence := &execution.ErrorEvidence{Kind: execution.ErrorKindHTTP, StatusCode: status, OriginHint: execution.ErrorOriginUpstream, ReplaySafety: execution.ReplaySafetyAccepted}
			switch status {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
				// Do not penalize a replacement token for a failure of an older poll.
				d := health.Decision{Category: health.FailureCategoryAuthenticationRequired, Effect: health.EffectCooldownCredential, CooldownUntil: at.Add(subscriptionruntime.DefaultRefreshFailureCooldown)}
				h.applyGroupDecisionEffect(group, ref, ref.Version, d, status, at, model)
				return
			case http.StatusTooManyRequests:
				evidence.Hint = execution.FailureHintRateLimited
			default:
				return
			}
			d := health.JudgeExecution(health.ExecutionAttempt{DispatchState: execution.DispatchMaybeSent, StatusCode: status, Evidence: evidence, Now: at}, policy)
			h.applyGroupDecisionEffect(group, ref, ref.Version, d, status, at, model)
		},
	}
}

package health

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"gpt-load/internal/execution"
)

// ExecutionAttempt is the provider-neutral evidence used for one health and
// retry decision after an executor call.
type ExecutionAttempt struct {
	DispatchState       execution.DispatchState
	StatusCode          int
	Header              http.Header
	Evidence            *execution.ErrorEvidence
	DownstreamCommitted bool
	DownstreamErr       error
	Now                 time.Time
}

// JudgeExecution decides the complete GPT-Load retry and runtime effect for one
// executor result.
func JudgeExecution(attempt ExecutionAttempt, decisionContext DecisionContext) Decision {
	decisionContext = normalizeDecisionContext(decisionContext)
	if errors.Is(attempt.DownstreamErr, context.Canceled) ||
		errors.Is(attempt.DownstreamErr, context.DeadlineExceeded) {
		if result, ok := canceledModelCooldown(attempt, decisionContext); ok {
			return result
		}
		return decision(
			FailureCategoryDownstreamCancel,
			execution.ErrorOriginDownstream,
			execution.ErrorScopeRequest,
			RetryNone,
			EffectNone,
			"safety.downstream_cancel",
		)
	}
	if attempt.DownstreamErr != nil {
		if result, ok := canceledModelCooldown(attempt, decisionContext); ok {
			return result
		}
		return decision(
			FailureCategoryAmbiguous,
			execution.ErrorOriginDownstream,
			execution.ErrorScopeRequest,
			RetryNone,
			EffectNone,
			"safety.downstream_write_failed",
		)
	}
	if attempt.DownstreamCommitted && attempt.Evidence == nil && isSuccessStatus(attempt.StatusCode) {
		return decision(
			FailureCategoryOK,
			execution.ErrorOriginUpstream,
			"",
			RetryNone,
			EffectNone,
			"success.committed_stream",
		)
	}

	if attempt.Evidence == nil {
		if attempt.DispatchState.Valid() && isSuccessStatus(attempt.StatusCode) {
			return decision(
				FailureCategoryOK,
				execution.ErrorOriginUpstream,
				"",
				RetryNone,
				EffectNone,
				"success.upstream_response",
			)
		}
		return decision(
			FailureCategoryAmbiguous,
			originForDispatch(attempt.DispatchState),
			"",
			RetryNone,
			EffectNone,
			"fallback.missing_evidence",
		)
	}

	if attempt.Evidence.Kind == execution.ErrorKindCanceled {
		return decision(
			FailureCategoryDownstreamCancel,
			execution.ErrorOriginDownstream,
			execution.ErrorScopeRequest,
			RetryNone,
			EffectNone,
			"safety.execution_canceled",
		)
	}
	if attempt.Evidence.Code == EmptyResponseCode {
		// 上游正常完成了一次请求，只是没有产出内容。换下一个候选值得一试，
		// 但这不是凭据故障：不冷却、不拉黑，也不计入失败统计。
		return constrainCommittedDecision(decision(
			FailureCategoryAmbiguous,
			execution.ErrorOriginUpstream,
			execution.ErrorScopeRequest,
			RetryNextCandidate,
			EffectNone,
			"content.empty_response",
		), attempt)
	}
	if attempt.DispatchState == execution.DispatchNotSent {
		if result, ok := candidatePreparationDecision(attempt.Evidence); ok {
			return result
		}
		if attempt.Evidence.Hint == execution.FailureHintRefreshRequired {
			return authenticationDecision(attempt, decisionContext)
		}
		if attempt.Evidence.Hint == execution.FailureHintRefreshUnavailable {
			return refreshTemporarilyUnavailableDecision(attempt, decisionContext)
		}
		if attempt.Evidence.Hint == execution.FailureHintReauthorizationRequired {
			return decision(
				FailureCategoryAuthenticationRequired,
				execution.ErrorOriginUpstream,
				execution.ErrorScopeCredential,
				RetryNextCandidate,
				EffectNone,
				"auth.reauthorization_required",
			)
		}
		switch attempt.Evidence.Kind {
		case execution.ErrorKindHTTP:
			if originForEvidence(attempt.Evidence) == execution.ErrorOriginUpstream &&
				attempt.Evidence.StatusCode >= http.StatusBadRequest && attempt.Evidence.StatusCode <= 599 {
				// 握手可返回 HTTP 拒绝，但业务请求尚未发送。保留发送证据，复用既有健康规则。
				evidence := attempt.Evidence.Clone()
				evidence.ReplaySafety = execution.ReplaySafetyRejectedBeforeProcessing
				attempt.Evidence = &evidence
				category := classifyExecutionEvidence(attempt)
				result := decisionForExecutionCategory(category, attempt, decisionContext)
				result = decisionContext.ErrorRules.apply(result, attempt, decisionContext)
				return constrainCommittedDecision(result, attempt)
			}
			return decision(FailureCategoryAmbiguous, originForEvidence(attempt.Evidence), attempt.Evidence.ScopeHint,
				RetryNone, EffectNone, "fallback.not_sent")
		case execution.ErrorKindTransport, execution.ErrorKindTimeout:
			return decision(
				FailureCategoryUpstreamHostError,
				execution.ErrorOriginUpstream,
				execution.ErrorScopeGroup,
				RetryNextCandidate,
				EffectSkipGroup,
				"transport.not_sent",
			)
		case execution.ErrorKindConversionUnsupported:
			return decision(
				FailureCategoryConversionUnsupported,
				execution.ErrorOriginInternal,
				execution.ErrorScopeGroup,
				RetryNextCandidate,
				EffectSkipGroup,
				"conversion.not_sent",
			)
		case execution.ErrorKindInvalidRequest:
			return decision(
				FailureCategoryClientError,
				originForEvidence(attempt.Evidence),
				scopeOrDefault(attempt.Evidence.ScopeHint, execution.ErrorScopeRequest),
				RetryNone,
				EffectNone,
				"request.invalid_before_dispatch",
			)
		default:
			return decision(
				FailureCategoryAmbiguous,
				originForEvidence(attempt.Evidence),
				attempt.Evidence.ScopeHint,
				RetryNone,
				EffectNone,
				"fallback.not_sent",
			)
		}
	}
	if attempt.DispatchState != execution.DispatchMaybeSent {
		return decision(
			FailureCategoryAmbiguous,
			originForEvidence(attempt.Evidence),
			attempt.Evidence.ScopeHint,
			RetryNone,
			EffectNone,
			"fallback.invalid_dispatch_state",
		)
	}
	if !attempt.ResponseStarted() &&
		(attempt.Evidence.Kind == execution.ErrorKindTransport || attempt.Evidence.Kind == execution.ErrorKindTimeout) {
		return decision(
			FailureCategoryAmbiguous,
			execution.ErrorOriginUpstream,
			attempt.Evidence.ScopeHint,
			RetryNone,
			EffectNone,
			"transport.outcome_unknown",
		)
	}

	if attempt.StatusCode >= http.StatusContinue && attempt.StatusCode < http.StatusOK {
		return decision(
			FailureCategoryAmbiguous,
			execution.ErrorOriginUpstream,
			execution.ErrorScopeRequest,
			RetryNone,
			EffectNone,
			"safety.final_informational_response",
		)
	}
	category := classifyExecutionEvidence(attempt)
	result := decisionForExecutionCategory(category, attempt, decisionContext)
	result = decisionContext.ErrorRules.apply(result, attempt, decisionContext)
	if attempt.Evidence.ReplaySafety == execution.ReplaySafetyUnknown &&
		result.RuleID == "fallback.ambiguous" {
		result.RuleID = "safety.replay_unknown"
	}
	result = constrainOperationReplay(result, attempt, decisionContext)
	return constrainCommittedDecision(result, attempt)
}

func canceledModelCooldown(attempt ExecutionAttempt, decisionContext DecisionContext) (Decision, bool) {
	if attempt.DispatchState != execution.DispatchMaybeSent || !decisionContext.Operation.UsesModelCooldown() ||
		attempt.Evidence == nil || attempt.Evidence.Hint != execution.FailureHintRateLimited ||
		(attempt.Evidence.Kind != execution.ErrorKindHTTP && attempt.Evidence.Kind != execution.ErrorKindProvider) ||
		(attempt.Evidence.ScopeHint != "" && attempt.Evidence.ScopeHint != execution.ErrorScopeModel) ||
		(attempt.Evidence.OriginHint != "" && attempt.Evidence.OriginHint != execution.ErrorOriginUpstream) {
		return Decision{}, false
	}
	result := decisionForExecutionCategory(FailureCategoryRateLimited, attempt, decisionContext)
	result.Retry = RetryNone
	return result, result.Effect == EffectCooldownModel
}

func refreshTemporarilyUnavailableDecision(attempt ExecutionAttempt, decisionContext DecisionContext) Decision {
	category := FailureCategoryUpstreamHostError
	ruleID := RuleID("auth.refresh_temporarily_unavailable")
	if attempt.Evidence.StatusCode == http.StatusTooManyRequests {
		category = FailureCategoryRateLimited
		ruleID = "auth.refresh_rate_limited"
	}
	cooldown := decisionContext.DefaultRateLimitCooldown
	if cooldown <= 0 {
		cooldown = time.Minute
	}
	if attempt.Evidence.RetryAfter > 0 {
		cooldown = attempt.Evidence.RetryAfter
	}
	result := decision(
		category,
		execution.ErrorOriginUpstream,
		execution.ErrorScopeCredential,
		RetryNextCandidate,
		EffectCooldownCredential,
		ruleID,
	)
	result.CooldownUntil = attempt.Now.Add(cooldown)
	return result
}

func candidatePreparationDecision(evidence *execution.ErrorEvidence) (Decision, bool) {
	if evidence == nil || evidence.OriginHint != execution.ErrorOriginInternal {
		return Decision{}, false
	}
	effect := EffectNone
	switch evidence.Code {
	case "credential_decrypt_failed",
		"credential_normalization_failed",
		"credential_proxy_prepare_failed":
		if evidence.ScopeHint != execution.ErrorScopeCredential {
			return Decision{}, false
		}
	case "group_proxy_prepare_failed":
		if evidence.ScopeHint != execution.ErrorScopeGroup {
			return Decision{}, false
		}
		effect = EffectSkipGroup
	default:
		return Decision{}, false
	}
	return decision(
		FailureCategoryAmbiguous,
		execution.ErrorOriginInternal,
		evidence.ScopeHint,
		RetryNextCandidate,
		effect,
		RuleID("candidate.")+RuleID(evidence.Code),
	), true
}

func (attempt ExecutionAttempt) ResponseStarted() bool {
	return attempt.StatusCode != 0 || attempt.Evidence != nil && attempt.Evidence.StatusCode != 0
}

func classifyExecutionEvidence(attempt ExecutionAttempt) FailureCategory {
	statusCode := attempt.StatusCode
	if statusCode == 0 && attempt.Evidence != nil {
		statusCode = attempt.Evidence.StatusCode
	}
	markers := ""
	if attempt.Evidence != nil {
		if statusCode == http.StatusUnauthorized && attempt.Evidence.ReplaySafety == execution.ReplaySafetyUnknown &&
			attempt.Evidence.Hint == "" {
			return FailureCategoryAmbiguous
		}
		switch attempt.Evidence.Hint {
		case execution.FailureHintInvalidCredential:
			return FailureCategoryInvalidKey
		case execution.FailureHintRefreshRequired,
			execution.FailureHintReauthorizationRequired:
			return FailureCategoryAuthenticationRequired
		case execution.FailureHintRateLimited:
			return FailureCategoryRateLimited
		case execution.FailureHintRequestRejected:
			return FailureCategoryClientError
		case execution.FailureHintCandidateUnavailable:
			return FailureCategoryModelUnavailable
		case execution.FailureHintModelUnavailable:
			return FailureCategoryModelUnavailable
		case execution.FailureHintHostError:
			return FailureCategoryUpstreamHostError
		}
		if execution.ExplicitRequestRejection(attempt.Evidence.Type, attempt.Evidence.Code, attempt.Evidence.Summary) {
			return FailureCategoryClientError
		}
		markers = strings.ToLower(strings.Join([]string{
			attempt.Evidence.Type,
			attempt.Evidence.Code,
			attempt.Evidence.Summary,
		}, " "))
	}

	switch {
	case statusCode == http.StatusTooManyRequests || containsAny(markers,
		"rate_limit", "rate limit", "too_many_requests", "quota_exceeded",
		"resource_exhausted", "throttl"):
		return FailureCategoryRateLimited
	case statusCode == http.StatusUnauthorized:
		return FailureCategoryInvalidKey
	case containsAny(markers,
		"model_not_found", "model not found", "model_not_available",
		"model unavailable", "deployment_not_found", "unsupported_model"):
		return FailureCategoryModelUnavailable
	case containsAny(markers,
		"invalid_api_key", "api_key_invalid", "authentication_error",
		"authentication failed", "invalid credential", "api key not valid"):
		return FailureCategoryInvalidKey
	case statusCode >= http.StatusInternalServerError && statusCode <= 599:
		return FailureCategoryUpstreamHostError
	case attempt.Evidence != nil && attempt.Evidence.Kind == execution.ErrorKindConversionUnsupported:
		return FailureCategoryConversionUnsupported
	case attempt.Evidence != nil && attempt.Evidence.Kind == execution.ErrorKindInvalidRequest:
		return FailureCategoryClientError
	default:
		return FailureCategoryAmbiguous
	}
}

func decisionForExecutionCategory(
	category FailureCategory,
	attempt ExecutionAttempt,
	decisionContext DecisionContext,
) Decision {
	if transientCapacity, ok := transientCapacityDecision(attempt); ok {
		return transientCapacity
	}
	origin := originForEvidence(attempt.Evidence)
	scope := attempt.Evidence.ScopeHint
	if category == FailureCategoryModelUnavailable {
		switch decisionContext.Operation {
		case execution.OperationResponsesRetrieve, execution.OperationResponsesDelete,
			execution.OperationResponsesCancel, execution.OperationResponsesInputItems,
			execution.OperationResponsesPassthrough:
			// 资源请求不通过切换模型候选恢复，也不能影响整份凭据。
			return decision(category, origin, scope, RetryNone, EffectNone, "model.resource_unavailable")
		}
	}
	if attempt.Evidence != nil && attempt.Evidence.Hint == execution.FailureHintCandidateUnavailable {
		if attempt.Evidence.ReplaySafety == execution.ReplaySafetyUnknown {
			return decision(category, origin, scope, RetryNone, EffectNone, "safety.replay_unknown")
		}
		return decision(
			category,
			origin,
			scopeOrDefault(scope, execution.ErrorScopeModel),
			RetryNextCandidate,
			EffectNone,
			"candidate.unavailable",
		)
	}
	switch category {
	case FailureCategoryRateLimited:
		return rateLimitDecision(attempt, decisionContext)
	case FailureCategoryModelUnavailable:
		retry := retryUnlessExplicitlyUnknown(attempt.Evidence)
		if decisionContext.Operation.ReplayPolicy() == execution.ReplayPolicyRequireRejectedBeforeProcessing {
			ruleID := RuleID("images.model_unavailable")
			if decisionContext.Operation == execution.OperationEmbeddingsCreate {
				ruleID = "embeddings.model_unavailable"
			}
			if decisionContext.Operation == execution.OperationRerank {
				ruleID = "rerank.model_unavailable"
			}
			if decisionContext.Operation == execution.OperationDecisionsCreate {
				ruleID = "decisions.model_unavailable"
			}
			return decision(
				category,
				origin,
				scopeOrDefault(scope, execution.ErrorScopeModel),
				retry,
				EffectNone,
				ruleID,
			)
		}
		return decision(
			category,
			origin,
			scopeOrDefault(scope, execution.ErrorScopeModel),
			retry,
			EffectNone,
			"model.unavailable",
		)
	case FailureCategoryInvalidKey:
		return decision(
			category,
			origin,
			scopeOrDefault(scope, execution.ErrorScopeCredential),
			retryUnlessExplicitlyUnknown(attempt.Evidence),
			EffectRecordCredentialFailure,
			"auth.invalid_credential",
		)
	case FailureCategoryAuthenticationRequired:
		return authenticationDecision(attempt, decisionContext)
	case FailureCategoryUpstreamHostError:
		retry := RetryNone
		ruleID := RuleID("upstream.host_error.replay_unsafe")
		if attempt.Evidence.ReplaySafety == execution.ReplaySafetyRejectedBeforeProcessing {
			retry = RetryNextCandidate
			ruleID = "upstream.host_error.rejected_before_processing"
		} else if retryableUpstreamResponse(attempt) &&
			requestMayReplayAfterResponse(decisionContext) {
			retry = RetryNextCandidate
			ruleID = "upstream.host_error.response_retry"
		} else if imageServerErrorRetryEligible(attempt, decisionContext) {
			retry = RetryNextCandidate
			ruleID = "upstream.host_error.image_server_error_retry"
		}
		return decision(
			category,
			origin,
			scopeOrDefault(scope, execution.ErrorScopeGroup),
			retry,
			EffectSkipGroup,
			ruleID,
		)
	case FailureCategoryConversionUnsupported:
		return decision(
			category,
			execution.ErrorOriginInternal,
			scopeOrDefault(scope, execution.ErrorScopeGroup),
			RetryNone,
			EffectSkipGroup,
			"conversion.unsupported",
		)
	case FailureCategoryClientError:
		return decision(
			category,
			origin,
			scopeOrDefault(scope, execution.ErrorScopeRequest),
			RetryNone,
			EffectNone,
			"fallback.http_client_error",
		)
	case FailureCategoryOK:
		return decision(category, origin, scope, RetryNone, EffectNone, "success.upstream_response")
	default:
		ruleID := ambiguousRuleID(attempt.Evidence)
		if retryableUpstreamResponse(attempt) {
			if !requestMayReplayAfterResponse(decisionContext) &&
				attempt.Evidence.ReplaySafety != execution.ReplaySafetyRejectedBeforeProcessing {
				return decision(category, origin, scope, RetryNone, EffectNone, "safety.operation_replay_unsafe")
			}
			if ruleID == "fallback.ambiguous" {
				ruleID = "fallback.upstream_response"
			}
			return decision(category, origin, scope, RetryNextCandidate, EffectNone, ruleID)
		}
		return decision(category, origin, scope, RetryNone, EffectNone, ruleID)
	}
}

// retryableUpstreamResponse 区分已收到的错误响应与超时、断流等执行结果未知的失败。
func retryableUpstreamResponse(attempt ExecutionAttempt) bool {
	evidence := attempt.Evidence
	if evidence == nil || originForEvidence(evidence) != execution.ErrorOriginUpstream ||
		evidence.ReplaySafety == execution.ReplaySafetyUnknown {
		return false
	}
	switch evidence.Kind {
	case execution.ErrorKindHTTP:
		status := attempt.StatusCode
		if status == 0 {
			status = evidence.StatusCode
		}
		// 流建立后仍保留外层 2xx，流内 HTTP 错误由 Kind/Hint 承载。
		return isSuccessStatus(status) || status >= http.StatusBadRequest && status <= 599
	case execution.ErrorKindProvider:
		switch evidence.Code {
		case "upstream_protocol_error", "upstream_response_incomplete":
			return false
		}
		return attempt.ResponseStarted()
	default:
		return false
	}
}

func transientCapacityDecision(attempt ExecutionAttempt) (Decision, bool) {
	evidence := attempt.Evidence
	if attempt.DispatchState != execution.DispatchMaybeSent || evidence == nil || evidence.ReplaySafety != execution.ReplaySafetyRejectedBeforeProcessing ||
		originForEvidence(evidence) != execution.ErrorOriginUpstream ||
		(evidence.Kind != execution.ErrorKindHTTP && evidence.Kind != execution.ErrorKindProvider) {
		return Decision{}, false
	}
	codeValue := strings.ToLower(strings.TrimSpace(evidence.Code))
	overloaded := codeValue == "server_is_overloaded"
	rateLimited := codeValue == "rate_limit_exceeded"
	if overloaded == rateLimited {
		return Decision{}, false
	}
	category := FailureCategoryUpstreamHostError
	if rateLimited {
		category = FailureCategoryRateLimited
	}
	return decision(
		category,
		execution.ErrorOriginUpstream,
		evidence.ScopeHint,
		RetryNextCandidate,
		EffectNone,
		"candidate.transient_capacity",
	), true
}

func constrainOperationReplay(
	result Decision,
	attempt ExecutionAttempt,
	decisionContext DecisionContext,
) Decision {
	if result.Retry == RetryNone ||
		attempt.DispatchState != execution.DispatchMaybeSent ||
		decisionContext.Operation.ReplayPolicy() != execution.ReplayPolicyRequireRejectedBeforeProcessing {
		return result
	}
	if attempt.Evidence != nil &&
		attempt.Evidence.ReplaySafety == execution.ReplaySafetyRejectedBeforeProcessing {
		return result
	}
	if result.Category == FailureCategoryUpstreamHostError &&
		imageServerErrorRetryEligible(attempt, decisionContext) {
		return result
	}
	result.Retry = RetryNone
	result.RuleID = "safety.operation_replay_unsafe"
	return result
}

// imageServerErrorRetryEligible 仅在显式开启开关时，允许生图请求在收到上游明确
// 5xx HTTP 响应且尚未向下游提交响应前切换下一个候选重试。
func imageServerErrorRetryEligible(
	attempt ExecutionAttempt,
	decisionContext DecisionContext,
) bool {
	if !decisionContext.ImageServerErrorRetry ||
		attempt.DispatchState != execution.DispatchMaybeSent ||
		attempt.DownstreamCommitted ||
		attempt.Evidence == nil {
		return false
	}
	switch decisionContext.Operation {
	case execution.OperationImagesGenerate, execution.OperationImagesEdit:
	default:
		return false
	}
	if attempt.Evidence.Kind != execution.ErrorKindHTTP ||
		originForEvidence(attempt.Evidence) != execution.ErrorOriginUpstream {
		return false
	}
	status := attempt.StatusCode
	if status == 0 {
		status = attempt.Evidence.StatusCode
	}
	return status >= http.StatusInternalServerError && status <= 599
}

func ambiguousRuleID(evidence *execution.ErrorEvidence) RuleID {
	if evidence == nil {
		return "fallback.ambiguous"
	}
	switch evidence.Code {
	case "upstream_sse_error":
		return "stream.provider_error"
	case "upstream_stream_terminated":
		return "stream.upstream_terminated"
	case "upstream_protocol_error":
		return "stream.protocol_error"
	case "upstream_stream_idle_timeout":
		return "stream.idle_timeout"
	case "upstream_response_incomplete":
		return "stream.provider_incomplete"
	default:
		return "fallback.ambiguous"
	}
}

func normalizeDecisionContext(value DecisionContext) DecisionContext {
	if value.DefaultRateLimitCooldown <= 0 {
		value.DefaultRateLimitCooldown = time.Minute
	}
	return value
}

func decision(
	category FailureCategory,
	origin execution.ErrorOrigin,
	scope execution.ErrorScope,
	retry RetryDirective,
	effect Effect,
	ruleID RuleID,
) Decision {
	return Decision{
		Category: category,
		Origin:   origin,
		Scope:    scope,
		Retry:    retry,
		Effect:   effect,
		RuleID:   ruleID,
	}
}

func rateLimitDecision(attempt ExecutionAttempt, decisionContext DecisionContext) Decision {
	scope := attempt.Evidence.ScopeHint
	retry := retryUnlessExplicitlyUnknown(attempt.Evidence)
	modelScoped := decisionContext.Operation.UsesModelCooldown() && (scope == "" || scope == execution.ErrorScopeModel)
	if scope == "" && decisionContext.Operation.Valid() && !decisionContext.Operation.UsesModelCooldown() {
		return decision(FailureCategoryRateLimited, originForEvidence(attempt.Evidence), execution.ErrorScopeRequest,
			retry, EffectNone, "rate_limit.operation_no_cooldown")
	}
	if scope == execution.ErrorScopeRequest || scope == execution.ErrorScopeModel && !modelScoped {
		return decision(
			FailureCategoryRateLimited,
			originForEvidence(attempt.Evidence),
			scope,
			RetryNone,
			EffectNone,
			"rate_limit.scoped",
		)
	}
	effect := EffectCooldownCredential
	ruleID := RuleID("legacy.http_429_credential_cooldown")
	if scope == execution.ErrorScopeCredential {
		ruleID = "rate_limit.credential.default_cooldown"
	}
	if modelScoped {
		scope, effect, ruleID = execution.ErrorScopeModel, EffectCooldownModel, "rate_limit.model.default_cooldown"
	}
	result := decision(
		FailureCategoryRateLimited,
		originForEvidence(attempt.Evidence),
		scope,
		retry,
		effect,
		ruleID,
	)
	result.QuotaCooldown = true
	if attempt.Evidence.RetryAfter > 0 {
		result.CooldownUntil = attempt.Now.Add(attempt.Evidence.RetryAfter)
		result.RuleID = "rate_limit.retry_after"
		return result
	}
	header := attempt.Header
	if len(header) == 0 {
		header = attempt.Evidence.Header
	}
	if modelScoped {
		if until, ok := ParseExplicitRetryAfter(header, attempt.Now); ok {
			result.CooldownUntil, result.RuleID = until, "rate_limit.retry_after"
			return result
		}
	} else if until, ok := ParseRateLimitReset(header, attempt.Now); ok {
		result.CooldownUntil = until
		result.RuleID = "rate_limit.reset_header"
		return result
	}
	result.CooldownUntil = attempt.Now.Add(decisionContext.DefaultRateLimitCooldown)
	return result
}

func authenticationDecision(attempt ExecutionAttempt, decisionContext DecisionContext) Decision {
	hint := attempt.Evidence.Hint
	if attempt.DispatchState == execution.DispatchMaybeSent &&
		attempt.Evidence.ReplaySafety != execution.ReplaySafetyRejectedBeforeProcessing {
		return decision(
			FailureCategoryAuthenticationRequired,
			execution.ErrorOriginUpstream,
			execution.ErrorScopeCredential,
			RetryNone,
			EffectNone,
			"auth.replay_unsafe",
		)
	}
	if hint == execution.FailureHintRefreshRequired {
		if decisionContext.CredentialRefreshable &&
			attempt.Evidence.ReplaySafety == execution.ReplaySafetyRejectedBeforeProcessing {
			return decision(
				FailureCategoryAuthenticationRequired,
				execution.ErrorOriginUpstream,
				execution.ErrorScopeCredential,
				RetryRefreshCredential,
				EffectNone,
				"auth.refresh_required",
			)
		}
		return decision(
			FailureCategoryAuthenticationRequired,
			execution.ErrorOriginUpstream,
			execution.ErrorScopeCredential,
			RetryNextCandidate,
			EffectNone,
			"auth.refresh_unavailable",
		)
	}
	return decision(
		FailureCategoryAuthenticationRequired,
		execution.ErrorOriginUpstream,
		execution.ErrorScopeCredential,
		RetryNextCandidate,
		EffectNone,
		"auth.reauthorization_required",
	)
}

func constrainCommittedDecision(result Decision, attempt ExecutionAttempt) Decision {
	if !attempt.DownstreamCommitted {
		return result
	}
	originalRetry := result.Retry
	originalEffect := result.Effect
	result.Retry = RetryNone
	switch result.Effect {
	case EffectCooldownModel:
		if attempt.Evidence == nil || attempt.Evidence.Hint != execution.FailureHintRateLimited ||
			attempt.Evidence.OriginHint == execution.ErrorOriginInternal || attempt.Evidence.OriginHint == execution.ErrorOriginDownstream {
			result.Effect, result.CooldownUntil = EffectNone, time.Time{}
		}
	case EffectCooldownCredential, EffectRecordCredentialFailure:
		if !trustedCommittedCredentialEffect(result, attempt.Evidence) {
			result.Effect = EffectNone
			result.CooldownUntil = time.Time{}
		}
	default:
		result.Effect = EffectNone
		result.CooldownUntil = time.Time{}
	}
	if result.Category == FailureCategoryRateLimited && result.Effect == EffectCooldownCredential {
		result.RuleID = "rate_limit.credential.committed"
	} else if originalRetry != result.Retry || originalEffect != result.Effect {
		result.RuleID = "safety.committed"
	}
	if result.Effect != EffectCooldownCredential && result.Effect != EffectCooldownModel {
		result.QuotaCooldown = false
	}
	return result
}

func trustedCommittedCredentialEffect(
	result Decision,
	evidence *execution.ErrorEvidence,
) bool {
	if evidence == nil || result.Scope != execution.ErrorScopeCredential {
		return false
	}
	if evidence.ScopeHint == execution.ErrorScopeCredential {
		return true
	}
	return result.Effect == EffectRecordCredentialFailure &&
		evidence.Hint == execution.FailureHintInvalidCredential
}

func retryUnlessExplicitlyUnknown(evidence *execution.ErrorEvidence) RetryDirective {
	if evidence != nil && evidence.ReplaySafety == execution.ReplaySafetyUnknown {
		return RetryNone
	}
	return RetryNextCandidate
}

func requestMayReplayAfterResponse(value DecisionContext) bool {
	if strings.EqualFold(value.Method, http.MethodGet) || strings.EqualFold(value.Method, http.MethodHead) {
		return true
	}
	switch value.Operation {
	case execution.OperationChatCompletion,
		execution.OperationResponsesCreate,
		execution.OperationResponsesCompact,
		execution.OperationResponsesRetrieve,
		execution.OperationResponsesInputItems,
		execution.OperationResponsesInputTokens,
		execution.OperationCountTokens,
		execution.OperationListModels:
		return true
	default:
		return false
	}
}

func originForEvidence(evidence *execution.ErrorEvidence) execution.ErrorOrigin {
	if evidence == nil {
		return ""
	}
	if evidence.OriginHint != "" {
		return evidence.OriginHint
	}
	switch evidence.Kind {
	case execution.ErrorKindTransport,
		execution.ErrorKindTimeout,
		execution.ErrorKindHTTP,
		execution.ErrorKindProvider:
		return execution.ErrorOriginUpstream
	case execution.ErrorKindCanceled:
		return execution.ErrorOriginDownstream
	case execution.ErrorKindConversionUnsupported,
		execution.ErrorKindInternal:
		return execution.ErrorOriginInternal
	case execution.ErrorKindInvalidRequest:
		return execution.ErrorOriginClient
	default:
		return ""
	}
}

func originForDispatch(dispatch execution.DispatchState) execution.ErrorOrigin {
	if dispatch == execution.DispatchLocal {
		return execution.ErrorOriginInternal
	}
	if dispatch == execution.DispatchMaybeSent || dispatch == execution.DispatchNotSent {
		return execution.ErrorOriginUpstream
	}
	return ""
}

func scopeOrDefault(value, fallback execution.ErrorScope) execution.ErrorScope {
	if value != "" {
		return value
	}
	return fallback
}

func isSuccessStatus(statusCode int) bool {
	return statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices
}

func containsAny(value string, markers ...string) bool {
	for _, marker := range markers {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

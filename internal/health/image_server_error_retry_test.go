package health

import (
	"net/http"
	"testing"
	"time"

	"gpt-load/internal/execution"
)

func imageHTTPErrorAttempt(status int, replay execution.ReplaySafety) ExecutionAttempt {
	return ExecutionAttempt{
		DispatchState: execution.DispatchMaybeSent,
		StatusCode:    status,
		Now:           time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC),
		Evidence: &execution.ErrorEvidence{
			Kind:         execution.ErrorKindHTTP,
			OriginHint:   execution.ErrorOriginUpstream,
			StatusCode:   status,
			Summary:      "The upstream service returned a server error.",
			ReplaySafety: replay,
		},
	}
}

// TestJudgeExecutionImageServerErrorRetryOptIn 验证生图 5xx 重试默认关闭，
// 显式开启后对 images_generate / images_edit 的上游明确 5xx 放行跨分组重试。
func TestJudgeExecutionImageServerErrorRetryOptIn(t *testing.T) {
	t.Parallel()

	for _, operation := range []execution.Operation{
		execution.OperationImagesGenerate,
		execution.OperationImagesEdit,
	} {
		for _, status := range []int{
			http.StatusInternalServerError,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout,
		} {
			for _, replay := range []execution.ReplaySafety{"", execution.ReplaySafetyUnknown} {
				attempt := imageHTTPErrorAttempt(status, replay)

				off := JudgeExecution(attempt, DecisionContext{
					Method:                http.MethodPost,
					Operation:             operation,
					ImageServerErrorRetry: false,
				})
				if off.Category != FailureCategoryUpstreamHostError ||
					off.Retry != RetryNone ||
					off.Effect != EffectSkipGroup ||
					off.RuleID != "upstream.host_error.replay_unsafe" {
					t.Fatalf("off op=%s status=%d replay=%q decision=%#v", operation, status, replay, off)
				}

				on := JudgeExecution(attempt, DecisionContext{
					Method:                http.MethodPost,
					Operation:             operation,
					ImageServerErrorRetry: true,
				})
				if err := on.Validate(); err != nil {
					t.Fatalf("Validate() error = %v", err)
				}
				if on.Category != FailureCategoryUpstreamHostError ||
					on.Retry != RetryNextCandidate ||
					on.Effect != EffectSkipGroup ||
					on.RuleID != "upstream.host_error.image_server_error_retry" {
					t.Fatalf("on op=%s status=%d replay=%q decision=%#v", operation, status, replay, on)
				}
			}
		}
	}
}

// TestJudgeExecutionImageServerErrorRetryKeepsSafetyBoundaries 确保开启生图 5xx
// 重试后，仍严守已提交响应、超时断连、非 5xx、内部错误及其他受限操作的安全边界。
func TestJudgeExecutionImageServerErrorRetryKeepsSafetyBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		operation execution.Operation
		attempt   ExecutionAttempt
		wantRule  RuleID
	}{
		{
			name:      "committed 503 never retries",
			operation: execution.OperationImagesEdit,
			attempt: func() ExecutionAttempt {
				a := imageHTTPErrorAttempt(http.StatusServiceUnavailable, execution.ReplaySafetyUnknown)
				a.DownstreamCommitted = true
				return a
			}(),
			wantRule: "safety.committed",
		},
		{
			name:      "in-stream 200 host error never retries",
			operation: execution.OperationImagesGenerate,
			attempt: ExecutionAttempt{
				DispatchState: execution.DispatchMaybeSent,
				StatusCode:    http.StatusOK,
				Evidence: &execution.ErrorEvidence{
					Kind:         execution.ErrorKindHTTP,
					Hint:         execution.FailureHintHostError,
					OriginHint:   execution.ErrorOriginUpstream,
					StatusCode:   http.StatusOK,
					ReplaySafety: execution.ReplaySafetyUnknown,
				},
			},
			wantRule: "upstream.host_error.replay_unsafe",
		},
		{
			name:      "timeout before headers never retries",
			operation: execution.OperationImagesEdit,
			attempt: ExecutionAttempt{
				DispatchState: execution.DispatchMaybeSent,
				Evidence: &execution.ErrorEvidence{
					Kind:         execution.ErrorKindTimeout,
					OriginHint:   execution.ErrorOriginUpstream,
					ReplaySafety: execution.ReplaySafetyUnknown,
				},
			},
			wantRule: "transport.outcome_unknown",
		},
		{
			name:      "transport error after 503 headers never retries",
			operation: execution.OperationImagesEdit,
			attempt: ExecutionAttempt{
				DispatchState: execution.DispatchMaybeSent,
				StatusCode:    http.StatusServiceUnavailable,
				Evidence: &execution.ErrorEvidence{
					Kind:         execution.ErrorKindTransport,
					OriginHint:   execution.ErrorOriginUpstream,
					StatusCode:   http.StatusServiceUnavailable,
					ReplaySafety: execution.ReplaySafetyUnknown,
				},
			},
			wantRule: "upstream.host_error.replay_unsafe",
		},
		{
			name:      "internal error with 502 status never retries",
			operation: execution.OperationImagesGenerate,
			attempt: ExecutionAttempt{
				DispatchState: execution.DispatchMaybeSent,
				StatusCode:    http.StatusBadGateway,
				Evidence: &execution.ErrorEvidence{
					Kind:         execution.ErrorKindInternal,
					OriginHint:   execution.ErrorOriginInternal,
					StatusCode:   http.StatusBadGateway,
					ReplaySafety: execution.ReplaySafetyUnknown,
				},
			},
			wantRule: "upstream.host_error.replay_unsafe",
		},
		{
			name:      "converted empty image provider error never retries",
			operation: execution.OperationImagesGenerate,
			attempt: ExecutionAttempt{
				DispatchState: execution.DispatchMaybeSent,
				StatusCode:    http.StatusBadGateway,
				Evidence: &execution.ErrorEvidence{
					Kind:         execution.ErrorKindProvider,
					Hint:         execution.FailureHintRequestRejected,
					OriginHint:   execution.ErrorOriginUpstream,
					ScopeHint:    execution.ErrorScopeRequest,
					StatusCode:   http.StatusBadGateway,
					Code:         "invalid_image_response",
					ReplaySafety: execution.ReplaySafetyUnknown,
				},
			},
			wantRule: "fallback.http_client_error",
		},
		{
			name:      "429 rate limit still does not retry",
			operation: execution.OperationImagesEdit,
			attempt:   imageHTTPErrorAttempt(http.StatusTooManyRequests, execution.ReplaySafetyUnknown),
		},
		{
			name:      "403 forbidden still does not retry",
			operation: execution.OperationImagesEdit,
			attempt:   imageHTTPErrorAttempt(http.StatusForbidden, execution.ReplaySafetyUnknown),
		},
		{
			name:      "embeddings 503 stays restricted",
			operation: execution.OperationEmbeddingsCreate,
			attempt:   imageHTTPErrorAttempt(http.StatusServiceUnavailable, execution.ReplaySafetyUnknown),
			wantRule:  "upstream.host_error.replay_unsafe",
		},
		{
			name:      "rerank 503 stays restricted",
			operation: execution.OperationRerank,
			attempt:   imageHTTPErrorAttempt(http.StatusServiceUnavailable, execution.ReplaySafetyUnknown),
			wantRule:  "upstream.host_error.replay_unsafe",
		},
		{
			name:      "responses cancel 503 stays restricted",
			operation: execution.OperationResponsesCancel,
			attempt:   imageHTTPErrorAttempt(http.StatusServiceUnavailable, execution.ReplaySafetyUnknown),
			wantRule:  "upstream.host_error.replay_unsafe",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := JudgeExecution(test.attempt, DecisionContext{
				Method:                http.MethodPost,
				Operation:             test.operation,
				ImageServerErrorRetry: true,
			})
			if got.Retry != RetryNone {
				t.Fatalf("decision = %#v, want RetryNone", got)
			}
			if test.wantRule != "" && got.RuleID != test.wantRule {
				t.Fatalf("rule = %q, want %q (decision=%#v)", got.RuleID, test.wantRule, got)
			}
		})
	}
}

// TestJudgeExecutionImageServerErrorRetryWithCustomErrorRules 验证开启开关后，
// 自定义错误规则对生图 5xx 的重试与动作都能按预期生效，对非 5xx 仍保持拦截。
func TestJudgeExecutionImageServerErrorRetryWithCustomErrorRules(t *testing.T) {
	t.Parallel()

	rules := mustCompileErrorRules(t, []ErrorRule{
		{
			StatusCodes:     []int{http.StatusServiceUnavailable},
			Retry:           RetryNextCandidate,
			Effect:          EffectCooldownCredential,
			CooldownSeconds: 45,
		},
		{
			StatusCodes: []int{http.StatusBadGateway},
			Retry:       RetryNone,
			Effect:      EffectNone,
		},
		{
			StatusCodes: []int{http.StatusForbidden},
			Retry:       RetryNextCandidate,
			Effect:      EffectRecordCredentialFailure,
		},
	}, "group")

	// 开启开关时，503 自定义规则允许保留 next_candidate 并套用冷却动作。
	attempt503 := imageHTTPErrorAttempt(http.StatusServiceUnavailable, execution.ReplaySafetyUnknown)
	got503 := JudgeExecution(attempt503, DecisionContext{
		ErrorRules:            rules,
		Method:                http.MethodPost,
		Operation:             execution.OperationImagesEdit,
		ImageServerErrorRetry: true,
	})
	if got503.Retry != RetryNextCandidate ||
		got503.Effect != EffectCooldownCredential ||
		got503.RuleID != "custom.group.1" ||
		!got503.CooldownUntil.Equal(attempt503.Now.Add(45*time.Second)) {
		t.Fatalf("503 custom rule with opt-in = %#v", got503)
	}

	// 开启开关时，用户规则显式指定 502 不重试则尊重规则。
	got502 := JudgeExecution(imageHTTPErrorAttempt(http.StatusBadGateway, execution.ReplaySafetyUnknown), DecisionContext{
		ErrorRules:            rules,
		Method:                http.MethodPost,
		Operation:             execution.OperationImagesEdit,
		ImageServerErrorRetry: true,
	})
	if got502.Retry != RetryNone || got502.Effect != EffectNone || got502.RuleID != "custom.group.2" {
		t.Fatalf("502 custom none rule = %#v", got502)
	}

	// 开启开关时，非 5xx（如 403）仍不允许通过自定义规则绕过生图重放限制。
	got403 := JudgeExecution(imageHTTPErrorAttempt(http.StatusForbidden, execution.ReplaySafetyUnknown), DecisionContext{
		ErrorRules:            rules,
		Method:                http.MethodPost,
		Operation:             execution.OperationImagesEdit,
		ImageServerErrorRetry: true,
	})
	if got403.Retry != RetryNone || got403.Effect != EffectRecordCredentialFailure {
		t.Fatalf("403 custom rule must not retry = %#v", got403)
	}

	// 关闭开关时，503 自定义规则仍被安全边界压回 RetryNone。
	gotOff := JudgeExecution(attempt503, DecisionContext{
		ErrorRules:            rules,
		Method:                http.MethodPost,
		Operation:             execution.OperationImagesEdit,
		ImageServerErrorRetry: false,
	})
	if gotOff.Retry != RetryNone || gotOff.Effect != EffectCooldownCredential {
		t.Fatalf("503 custom rule when opt-in disabled = %#v", gotOff)
	}
}

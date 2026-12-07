package health

import (
	"net/http"
	"testing"
	"time"

	"gpt-load/internal/execution"
)

func TestModelRejectionRetriesWithoutCredentialPenalty(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound} {
		result := JudgeExecution(ExecutionAttempt{
			DispatchState: execution.DispatchMaybeSent, StatusCode: status, Now: time.Now(),
			Evidence: &execution.ErrorEvidence{
				Kind: execution.ErrorKindHTTP, Hint: execution.FailureHintModelUnavailable,
				OriginHint: execution.ErrorOriginUpstream, ScopeHint: execution.ErrorScopeModel,
				StatusCode: status, Code: "unsupported_model", Summary: "selected model is unavailable",
			},
		}, DecisionContext{Method: http.MethodPost, Operation: execution.OperationChatCompletion})
		if result.Category != FailureCategoryModelUnavailable || result.Retry != RetryNextCandidate ||
			result.Effect != EffectNone || !result.CooldownUntil.IsZero() {
			t.Errorf("status %d decision = %#v, want retry without credential penalty", status, result)
		}
	}
}

func TestModelRejectionKeepsResourceAndReplayBoundaries(t *testing.T) {
	for _, test := range []struct {
		name      string
		operation execution.Operation
		committed bool
		replay    execution.ReplaySafety
	}{
		{name: "unknown execution", operation: execution.OperationChatCompletion, replay: execution.ReplaySafetyUnknown},
		{name: "committed", operation: execution.OperationChatCompletion, committed: true},
		{name: "image without rejection proof", operation: execution.OperationImagesGenerate},
		{name: "embeddings without rejection proof", operation: execution.OperationEmbeddingsCreate},
		{name: "retrieve resource", operation: execution.OperationResponsesRetrieve},
		{name: "delete resource", operation: execution.OperationResponsesDelete},
		{name: "cancel resource", operation: execution.OperationResponsesCancel},
		{name: "resource input items", operation: execution.OperationResponsesInputItems},
		{name: "unknown responses path", operation: execution.OperationResponsesPassthrough},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := JudgeExecution(ExecutionAttempt{
				DispatchState: execution.DispatchMaybeSent, StatusCode: http.StatusNotFound,
				DownstreamCommitted: test.committed, Now: time.Now(),
				Evidence: &execution.ErrorEvidence{
					Kind: execution.ErrorKindHTTP, Hint: execution.FailureHintModelUnavailable,
					OriginHint: execution.ErrorOriginUpstream, ScopeHint: execution.ErrorScopeModel,
					Code: "model_not_found", ReplaySafety: test.replay,
				},
			}, DecisionContext{Method: http.MethodPost, Operation: test.operation})
			if result.Retry != RetryNone || result.Effect != EffectNone {
				t.Fatalf("decision = %#v, want no replay and no credential penalty", result)
			}
		})
	}
}

// 上游以 5xx 报告模型不可用（如 New API 在模型已配置但没有可用渠道时返回 503 model_not_found）
// 说明整个上游暂时无法提供该模型，换候选时跳过当前分组；能否重放仍按操作边界判断。
func TestServerModelUnavailableSkipsGroup(t *testing.T) {
	for _, test := range []struct {
		name            string
		operation       execution.Operation
		status          int
		replay          execution.ReplaySafety
		statusRejection bool
		retry           RetryDirective
		rule            RuleID
	}{
		{name: "chat 503", operation: execution.OperationChatCompletion, status: http.StatusServiceUnavailable,
			retry: RetryNextCandidate, rule: "model.unavailable"},
		{name: "chat 500", operation: execution.OperationChatCompletion, status: http.StatusInternalServerError,
			retry: RetryNextCandidate, rule: "model.unavailable"},
		{name: "image 503 rejected by status", operation: execution.OperationImagesGenerate, status: http.StatusServiceUnavailable,
			replay: execution.ReplaySafetyRejectedBeforeProcessing, statusRejection: true,
			retry: RetryNextCandidate, rule: "images.model_unavailable"},
		{name: "image 500 without rejection proof", operation: execution.OperationImagesGenerate, status: http.StatusInternalServerError,
			replay: execution.ReplaySafetyUnknown, retry: RetryNone, rule: "images.model_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := JudgeExecution(ExecutionAttempt{
				DispatchState: execution.DispatchMaybeSent, StatusCode: test.status, Now: time.Now(),
				Evidence: &execution.ErrorEvidence{
					Kind: execution.ErrorKindHTTP, Hint: execution.FailureHintModelUnavailable,
					OriginHint: execution.ErrorOriginUpstream, ScopeHint: execution.ErrorScopeModel,
					StatusCode: test.status, Type: "new_api_error", Code: "model_not_found",
					ReplaySafety: test.replay, StatusRejection: test.statusRejection,
				},
			}, DecisionContext{Method: http.MethodPost, Operation: test.operation})
			if result.Category != FailureCategoryModelUnavailable || result.Retry != test.retry ||
				result.Effect != EffectSkipGroup || result.Scope != execution.ErrorScopeGroup || result.RuleID != test.rule {
				t.Fatalf("decision = %#v, want %s with %s and group skip", result, test.rule, test.retry)
			}
		})
	}
}

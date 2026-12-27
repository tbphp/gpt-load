// Package cpa adapts the execution-only CPA bridge to GPT-Load's neutral
// executor contract. GPT-Load remains the owner of selection, retry and health.
package cpa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gpt-load/internal/channel"
	"gpt-load/internal/codexrecovery"
	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	"gpt-load/internal/execution/responsealias"
	"gpt-load/internal/execution/responsemodel"
	"gpt-load/internal/outboundproxy"
	platformredact "gpt-load/internal/platform/redact"
	"gpt-load/internal/protocol"
	"gpt-load/internal/reasoning"
	"gpt-load/internal/subscription"
	subscriptionproviders "gpt-load/internal/subscription/providers"
	providerobservation "gpt-load/internal/subscription/providers/observation"
	subscriptionruntime "gpt-load/internal/subscription/runtime"
	"gpt-load/internal/usage"
)

var subscriptionResponseHeaderNames = [...]string{
	"Request-Id",
	"X-Request-Id",
	"Openai-Request-Id",
	"X-Oai-Request-Id",
	"Anthropic-Request-Id",
	"X-Goog-Request-Id",
	"X-Amzn-Requestid",
	"Retry-After",
}

type Adapter struct {
	credentials credentialPreparer
	channels    *channel.Registry
	providers   map[channel.ProviderKind]providerBridge
}

type credentialPreparer interface {
	Prepare(context.Context, channel.ID, execution.CredentialSnapshot, bool) (subscriptionruntime.Credential, *execution.ErrorEvidence)
	RecordPassiveQuotaObservation(credentialID uint, identityGeneration uint64, observedAtMS int64, windows []providerobservation.QuotaWindow, credits ...*providerobservation.CreditSummary)
	RecordPassiveQuotaPair(credentialID uint, identityGeneration uint64, preceding, latest subscription.PassiveQuotaSample)
}

// recordPassiveQuotaObservation forwards one execution's passive quota
// windows and credits, if any, to the credential's pending observation.
func (a *Adapter) recordPassiveQuotaObservation(
	spec execution.AttemptSpec,
	observedAt time.Time,
	windows []providerobservation.QuotaWindow,
	credits *providerobservation.CreditSummary,
) {
	if a == nil || a.credentials == nil || (len(windows) == 0 && credits == nil) {
		return
	}
	a.credentials.RecordPassiveQuotaObservation(
		spec.Credential.ID,
		spec.Credential.IdentityGeneration,
		observedAt.UnixMilli(),
		windows,
		credits,
	)
}

// NewAdapter creates the shared CPA subscription execution adapter.
func NewAdapter(credentials *subscription.CredentialManager, channels *channel.Registry) *Adapter {
	return &Adapter{
		credentials: credentials,
		channels:    channels,
		providers: indexProviderBridges(
			newCodexProviderBridge(),
			newClaudeProviderBridge(),
			newAntigravityProviderBridge(),
			newGrokProviderBridge(),
			newMuseProviderBridge(),
			newDevinProviderBridge(),
		),
	}
}

// ValidateRouteCapability delegates the implementation bound to ProviderKind.
// Channel modules remain the product-level authors of the enabled subset.
func (a *Adapter) ValidateRouteCapability(
	providerKind channel.ProviderKind,
	route channel.RouteDescriptor,
) error {
	if a == nil {
		return fmt.Errorf("CPA adapter is unavailable")
	}
	provider, ok := a.providers[providerKind]
	if !ok || provider == nil {
		return fmt.Errorf("provider %q is not implemented by CPA", providerKind)
	}
	return provider.ValidateRouteCapability(route)
}

// Execute validates and dispatches one unary subscription attempt through the
// provider bridge selected by the compiled channel definition.
func (a *Adapter) Execute(ctx context.Context, spec execution.AttemptSpec) (result execution.AttemptResult) {
	spec = execution.NewAttemptSpec(spec)
	defer func() {
		normalizeCPAImagesAttemptResult(spec, &result)
	}()
	provider, baseURL, err := a.validateSpec(spec)
	if err != nil {
		return unaryNotSent(execution.ErrorKindInvalidRequest, "unsupported subscription request", "", err)
	}
	spec, fidelityFailure := prepareConvertedFidelity(spec, provider.ProviderKind())
	if fidelityFailure != nil {
		return execution.AttemptResult{DispatchState: execution.DispatchNotSent, Error: fidelityFailure}
	}
	proxySettings, err := proxySettingsForAttempt(spec.Proxy)
	if err != nil {
		return unaryNotSent(
			execution.ErrorKindInternal,
			"initialize subscription proxy",
			"subscription_proxy_prepare_failed",
			nil,
		)
	}
	if spec.Proxy.Config.Mode != "" {
		ctx = subscriptionruntime.WithNetworkContext(ctx, subscriptionruntime.NetworkContext{
			Proxy: spec.Proxy, Fingerprint: spec.ProxyFingerprint,
		})
	}
	request, err := bridgeRequest(spec, proxySettings, baseURL, false)
	if err != nil {
		return unaryNotSent(
			execution.ErrorKindInvalidRequest,
			"subscription request input is not supported",
			"unsupported_subscription_input",
			err,
		)
	}
	if validator, ok := provider.(providerRequestValidator); ok {
		if err := validator.ValidateRequest(request); err != nil {
			return execution.AttemptResult{DispatchState: execution.DispatchNotSent, Error: requestValidationEvidence(err)}
		}
	}
	if countTokensOperation(spec.Operation) {
		if local, ok := provider.(providerLocalTokenCounter); ok {
			if err := local.ValidateLocalTokenCount(request); err != nil {
				return unaryNotSent(
					execution.ErrorKindInvalidRequest,
					"local token count supports only stateless text input",
					"local_token_count_unsupported_input",
					err,
				)
			}
			execCtx, cancel := withRequestTimeout(ctx, spec.Timeouts.Request)
			defer cancel()
			response, err := local.CountTokensLocal(execCtx, request)
			if err != nil {
				return unaryNotSent(
					execution.ErrorKindInternal,
					"local token count failed",
					"local_token_count_failed",
					err,
				)
			}
			response.Local = true
			return unaryProviderSuccess(provider, spec, response)
		}
		if _, ok := provider.(providerTokenCounter); !ok {
			return unaryNotSent(
				execution.ErrorKindInvalidRequest,
				"subscription provider does not support token counting",
				"",
				nil,
			)
		}
	}
	preparedCredential, evidence := a.credentials.Prepare(ctx, channel.ID(spec.ChannelID), spec.Credential, spec.ForceCredentialRefresh)
	if evidence != nil {
		return execution.AttemptResult{
			DispatchState: execution.DispatchNotSent,
			Error:         modelAttemptPreparationEvidence(evidence),
		}
	}
	canonical := preparedCredential.Canonical()
	credential, err := provider.ParseCredential(canonical)
	clear(canonical)
	if err != nil {
		return unaryNotSent(execution.ErrorKindInternal, "subscription credential adapter mismatch", "", err)
	}
	execCtx, cancel := withRequestTimeout(ctx, spec.Timeouts.Request)
	defer cancel()
	var response providerResponse
	if countTokensOperation(spec.Operation) {
		counter := provider.(providerTokenCounter)
		response, err = counter.CountTokens(
			execCtx,
			strconv.FormatUint(uint64(spec.Credential.ID), 10),
			credential,
			request,
		)
	} else {
		response, err = provider.Execute(
			execCtx,
			strconv.FormatUint(uint64(spec.Credential.ID), 10),
			credential,
			request,
		)
		a.recordPassiveQuotaObservation(spec, response.QuotaObservedAt, response.QuotaWindows, response.Credits)
	}
	if err != nil {
		result := unaryExecutionError(execCtx, provider, err, credential)
		if spec.Operation == execution.OperationWebSearch && response.StatusCode != 0 && !result.ResponseStarted {
			// 成功状态下读体失败仍是执行错误，保留已收到的元数据但不提供可重放证据。
			result.DispatchState = execution.DispatchMaybeSent
			result.StatusCode = response.StatusCode
			result.ResponseStarted = true
			result.Error.StatusCode = response.StatusCode
			result.Error.ReplaySafety = execution.ReplaySafetyUnknown
		}
		if result.ResponseStarted {
			result.Header = subscriptionResponseHeaders(response.Headers, "application/json")
			if spec.Operation == execution.OperationWebSearch {
				result.Body = append([]byte(nil), response.Payload...)
			}
		}
		if result.Error != nil && execution.UpstreamCountTokensUnsupported(
			spec.Operation,
			result.Error.StatusCode,
			result.Error.Type,
			result.Error.Code,
		) {
			result.Error.Hint = execution.FailureHintRequestRejected
		}
		result.UpstreamProtocol = effectiveUpstreamProtocol(provider, response.UpstreamProtocol)
		result.AppliedReasoning = appliedReasoning(response.AppliedReasoningEffort, response.AppliedReasoningMode, response.AppliedReasoningBudgetTokens)
		return result
	}
	return unaryProviderSuccess(provider, spec, response)
}

func unaryProviderSuccess(
	provider providerBridge,
	spec execution.AttemptSpec,
	response providerResponse,
) execution.AttemptResult {
	body := append([]byte(nil), response.Payload...)
	headers := subscriptionResponseHeaders(response.Headers, "application/json")
	if response.Local {
		headers.Set(localTokenCountHeader, "local-estimate")
		return execution.AttemptResult{
			DispatchState: execution.DispatchLocal, ResponseStarted: true,
			StatusCode: http.StatusOK, Header: headers, Body: body,
		}
	}
	observedUsage := responseUsage(spec, body)
	if response.Usage != nil {
		cloned := response.Usage.Clone()
		observedUsage = &cloned
	}
	statusCode := response.StatusCode
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	model := responseModel(body, spec.UpstreamModel)
	if responsemodel.IsConversation(spec.ClientProtocol, spec.Operation) {
		model = responseModel(body, "")
	}
	return execution.AttemptResult{
		DispatchState: execution.DispatchMaybeSent, ResponseStarted: true,
		UpstreamProtocol: effectiveUpstreamProtocol(provider, response.UpstreamProtocol), AppliedReasoning: appliedReasoning(response.AppliedReasoningEffort, response.AppliedReasoningMode, response.AppliedReasoningBudgetTokens), StatusCode: statusCode,
		Header: headers, Body: body, Model: model,
		UpstreamRequestID: upstreamRequestID(headers), Usage: observedUsage,
	}
}

func effectiveUpstreamProtocol(provider providerBridge, observed protocol.Protocol) protocol.Protocol {
	if observed != "" {
		return observed
	}
	return provider.UpstreamProtocol()
}

// ExecuteStream validates and dispatches one streaming subscription attempt,
// forwarding provider chunks and normalized completion evidence to the sink.
func (a *Adapter) ExecuteStream(
	ctx context.Context,
	spec execution.AttemptSpec,
	sink execution.StreamSink,
) (result execution.StreamResult) {
	spec = execution.NewAttemptSpec(spec)
	defer func() {
		normalizeCPAImagesStreamResult(spec, &result)
	}()
	if sink == nil {
		return streamNotSent(execution.ErrorKindInvalidRequest, "stream sink is required", "")
	}
	provider, baseURL, err := a.validateSpec(spec)
	if err != nil {
		return streamNotSent(execution.ErrorKindInvalidRequest, "unsupported subscription request", "")
	}
	if countTokensOperation(spec.Operation) {
		return streamNotSent(execution.ErrorKindInvalidRequest, "count tokens does not support streaming", "")
	}
	spec, fidelityFailure := prepareConvertedFidelity(spec, provider.ProviderKind())
	if fidelityFailure != nil {
		return execution.StreamResult{DispatchState: execution.DispatchNotSent, Error: fidelityFailure}
	}
	proxySettings, err := proxySettingsForAttempt(spec.Proxy)
	if err != nil {
		return streamNotSent(
			execution.ErrorKindInternal,
			"initialize subscription proxy",
			"subscription_proxy_prepare_failed",
		)
	}
	if spec.Proxy.Config.Mode != "" {
		ctx = subscriptionruntime.WithNetworkContext(ctx, subscriptionruntime.NetworkContext{
			Proxy: spec.Proxy, Fingerprint: spec.ProxyFingerprint,
		})
	}
	request, err := bridgeRequest(spec, proxySettings, baseURL, true)
	if err != nil {
		return streamNotSent(
			execution.ErrorKindInvalidRequest,
			"subscription request input is not supported",
			"unsupported_subscription_input",
		)
	}
	if validator, ok := provider.(providerRequestValidator); ok {
		if err := validator.ValidateRequest(request); err != nil {
			return execution.StreamResult{DispatchState: execution.DispatchNotSent, Error: requestValidationEvidence(err)}
		}
	}
	preparedCredential, evidence := a.credentials.Prepare(ctx, channel.ID(spec.ChannelID), spec.Credential, spec.ForceCredentialRefresh)
	if evidence != nil {
		return execution.StreamResult{
			DispatchState: execution.DispatchNotSent,
			Error:         modelAttemptPreparationEvidence(evidence),
		}
	}
	canonical := preparedCredential.Canonical()
	credential, err := provider.ParseCredential(canonical)
	clear(canonical)
	if err != nil {
		return streamNotSent(execution.ErrorKindInternal, "subscription credential adapter mismatch", "")
	}
	execCtx, cancel := withRequestTimeout(ctx, spec.Timeouts.Request)
	defer cancel()
	streamCtx, cancelStream := context.WithCancelCause(execCtx)
	defer cancelStream(context.Canceled)
	firstByte := startFirstByteGate(spec.Timeouts.FirstByte, cancelStream)
	defer firstByte.stop()
	streamCtx = subscriptionproviders.WithStreamBodyObserver(streamCtx, func(body io.ReadCloser, header http.Header) io.ReadCloser {
		if observer, ok := provider.(providerStreamBodyObserver); ok {
			return observer.ObserveStreamBody(streamCtx, body, header)
		}
		return observeStreamBody(streamCtx, body, header.Get("Content-Encoding"))
	})
	response, err := provider.ExecuteStream(streamCtx, strconv.FormatUint(uint64(spec.Credential.ID), 10), credential, request)
	upstreamProtocol := provider.UpstreamProtocol()
	if response != nil {
		upstreamProtocol = effectiveUpstreamProtocol(provider, response.UpstreamProtocol)
		a.recordPassiveQuotaObservation(spec, response.QuotaObservedAt, response.QuotaWindows, response.Credits)
	}
	if err != nil {
		result := unaryExecutionError(streamCtx, provider, err, credential)
		if response != nil && result.ResponseStarted {
			result.Header = subscriptionResponseHeaders(response.Headers, "application/json")
		}
		var applied *reasoning.Config
		if response != nil {
			applied = appliedReasoning(response.AppliedReasoningEffort, response.AppliedReasoningMode, response.AppliedReasoningBudgetTokens)
		}
		return execution.StreamResult{
			DispatchState: result.DispatchState, ResponseStarted: result.ResponseStarted,
			UpstreamProtocol: upstreamProtocol, AppliedReasoning: applied,
			StatusCode: result.StatusCode, Header: result.Header,
			UpstreamRequestID: result.UpstreamRequestID, Error: result.Error,
		}
	}
	applied := appliedReasoning(response.AppliedReasoningEffort, response.AppliedReasoningMode, response.AppliedReasoningBudgetTokens)
	headers := subscriptionResponseHeaders(response.Headers, "text/event-stream")
	sequence := uint64(1)
	ready := false
	upstreamStarted := false
	modelObserver := responsemodel.New(spec.ClientProtocol, spec.UpstreamModel)
	openAIDone := false
	geminiTerminal := false
	incomplete := false
	var nativeResponsesAssembler *nativeResponsesSSEAssembler
	var codexImagesAssembler *codexImagesSSEAssembler
	if spec.ClientProtocol == protocol.OpenAIImages && upstreamProtocol == protocol.OpenAIImages &&
		provider.ProviderKind() == channel.ProviderCodex {
		codexImagesAssembler = &codexImagesSSEAssembler{}
	}
	var codexBootstrap *codexBootstrapBuffer
	if spec.ClientProtocol == protocol.OpenAIResponses && spec.RouteMode == execution.RouteNative {
		nativeResponsesAssembler = &nativeResponsesSSEAssembler{}
		if provider.ProviderKind() == channel.ProviderCodex {
			codexBootstrap = &codexBootstrapBuffer{}
		}
	}
	emitPayloads := func(payloads [][]byte) *execution.StreamResult {
		for _, unframed := range payloads {
			payload := unframed
			if codexImagesAssembler == nil {
				payload = frameSSE(spec.ClientProtocol, unframed)
			}
			if spec.ClientProtocol == protocol.Anthropic && spec.RouteMode == execution.RouteConverted {
				payload, err = normalizeConvertedAnthropicStartUsage(payload)
				if err != nil {
					failure := streamInternalError(upstreamProtocol, headers, applied, "normalize converted Anthropic usage", ready)
					return &failure
				}
			}
			modelObserver.ObserveSSE(payload)
			payload, rewriteErr := rewriteStreamModelAlias(spec, payload)
			if rewriteErr != nil {
				failure := streamInternalError(upstreamProtocol, headers, applied, "rewrite subscription response model", ready)
				return &failure
			}
			if spec.ClientProtocol == protocol.OpenAICompletions && isOpenAIDone(payload) {
				openAIDone = true
			}
			if spec.ClientProtocol == protocol.Gemini && isGeminiTerminal(payload) {
				geminiTerminal = true
			}
			if !ready {
				if err := sink(execution.StreamEvent{Kind: execution.StreamEventReady, Sequence: sequence, StatusCode: http.StatusOK, Header: headers}); err != nil {
					failure := streamConsumerStopped(upstreamProtocol, headers, applied, false)
					return &failure
				}
				ready = true
			}
			sequence++
			if err := sink(execution.StreamEvent{Kind: execution.StreamEventData, Sequence: sequence, Data: payload}); err != nil {
				failure := streamConsumerStopped(upstreamProtocol, headers, applied, ready)
				return &failure
			}
		}
		return nil
	}
	for {
		idleTimeout := spec.Timeouts.StreamIdle
		if !ready && !upstreamStarted {
			idleTimeout = 0
		}
		chunk, ok, idleErr := nextChunk(streamCtx, response.Chunks, idleTimeout)
		if idleErr != nil {
			if failure := emitPayloads(codexBootstrap.flush()); failure != nil {
				return *failure
			}
			return streamExecutionError(streamCtx, provider, upstreamProtocol, headers, idleErr, credential, applied, ready)
		}
		if !ok {
			if err := context.Cause(streamCtx); err != nil {
				return streamExecutionError(streamCtx, provider, upstreamProtocol, headers, err, credential, applied, ready)
			}
			if failure := emitPayloads(codexBootstrap.flush()); failure != nil {
				return *failure
			}
			if nativeResponsesAssembler != nil {
				payloads, finishErr := nativeResponsesAssembler.finish()
				if finishErr != nil {
					return streamInternalError(upstreamProtocol, headers, applied, "invalid subscription SSE stream", ready)
				}
				if failure := emitPayloads(payloads); failure != nil {
					return *failure
				}
			}
			if codexImagesAssembler != nil {
				payloads, finishErr := codexImagesAssembler.push(nil, true)
				if finishErr != nil {
					return streamInternalError(upstreamProtocol, headers, applied, "invalid Codex Images SSE stream", upstreamStarted)
				}
				if failure := emitPayloads(payloads); failure != nil {
					return *failure
				}
			}
			if !ready {
				return streamInternalError(upstreamProtocol, headers, applied, "subscription upstream stream ended without data", false)
			}
			if spec.ClientProtocol == protocol.OpenAICompletions && !openAIDone {
				sequence++
				if err := sink(execution.StreamEvent{Kind: execution.StreamEventData, Sequence: sequence, Data: []byte("data: [DONE]\n\n")}); err != nil {
					return streamConsumerStopped(upstreamProtocol, headers, applied, ready)
				}
			}
			if spec.ClientProtocol == protocol.Gemini && !geminiTerminal {
				sequence++
				if err := sink(execution.StreamEvent{Kind: execution.StreamEventData, Sequence: sequence, Data: []byte("data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n")}); err != nil {
					return streamConsumerStopped(upstreamProtocol, headers, applied, ready)
				}
			}
			modelObserver.FinishSSE()
			result := successfulStreamTerminal(upstreamProtocol, modelObserver.Model, headers, applied)
			result.Incomplete = incomplete
			return result
		}
		if chunk.Err != nil {
			if codexBootstrap != nil && !codexBootstrap.released && len(chunk.Payload) == 0 &&
				len(bytes.TrimSpace(nativeResponsesAssembler.pending)) == 0 {
				if codexBootstrapCapacityRejection(chunk.Err) {
					return streamExecutionError(streamCtx, provider, upstreamProtocol, headers,
						&codexBootstrapRejectionError{cause: chunk.Err, inStream: true}, credential, applied, false)
				}
				// 历史续接状态被拒时丢弃前导，与没有前导的拒绝一致，交给网关清理后重放。
				if codexrecovery.Classify(chunk.Err.Error()) != "" {
					return streamExecutionError(streamCtx, provider, upstreamProtocol, headers, chunk.Err, credential, applied, false)
				}
			}
			if failure := emitPayloads(codexBootstrap.flush()); failure != nil {
				return *failure
			}
			return streamExecutionError(streamCtx, provider, upstreamProtocol, headers, chunk.Err, credential, applied, ready)
		}
		incomplete = incomplete || chunk.Incomplete
		if len(chunk.Payload) == 0 && nativeResponsesAssembler == nil {
			continue
		}
		if len(chunk.Payload) > 0 {
			firstByte.stop()
			upstreamStarted = true
		}
		if err := context.Cause(streamCtx); err != nil {
			return streamExecutionError(streamCtx, provider, upstreamProtocol, headers, err, credential, applied, false)
		}
		if codexBootstrap.observeChunk() {
			if failure := emitPayloads(codexBootstrap.flush()); failure != nil {
				return *failure
			}
		}
		payloads := [][]byte{chunk.Payload}
		if nativeResponsesAssembler != nil {
			payloads, err = nativeResponsesAssembler.push(chunk.Payload)
			if err != nil {
				return streamInternalError(upstreamProtocol, headers, applied, "invalid subscription SSE stream", ready)
			}
		}
		if codexImagesAssembler != nil {
			payloads, err = codexImagesAssembler.push(chunk.Payload, false)
			if err != nil {
				return streamInternalError(upstreamProtocol, headers, applied, "invalid Codex Images SSE stream", upstreamStarted)
			}
		}
		if failure := emitPayloads(codexBootstrap.filter(payloads)); failure != nil {
			return *failure
		}
	}
}

func countTokensOperation(operation execution.Operation) bool {
	return operation == execution.OperationCountTokens ||
		operation == execution.OperationResponsesInputTokens
}

func responseUsage(spec execution.AttemptSpec, body []byte) *execution.UsageEvidence {
	if countTokensOperation(spec.Operation) || spec.Operation == execution.OperationWebSearch || spec.ClientProtocol == protocol.OpenAIImages {
		return nil
	}
	return usageEvidence(spec.ClientProtocol, body)
}

// validateSpec verifies that an attempt matches its declared channel provider,
// route, request shape, and resolved execution target.
func (a *Adapter) validateSpec(spec execution.AttemptSpec) (providerBridge, string, error) {
	if a == nil || a.credentials == nil || a.channels == nil || len(a.providers) == 0 {
		return nil, "", fmt.Errorf("subscription executor is unavailable")
	}
	if err := spec.Validate(); err != nil {
		return nil, "", err
	}
	channelID := channel.ID(spec.ChannelID)
	providerKind, ok := a.channels.ProviderKind(channelID)
	if !ok {
		return nil, "", fmt.Errorf("subscription target has no provider binding")
	}
	provider, ok := a.providers[providerKind]
	if !ok || provider == nil {
		return nil, "", fmt.Errorf("subscription target is not bound to this adapter")
	}
	target, err := a.channels.ResolveExecutionTarget(channelID, spec.TargetConfig)
	if err != nil {
		return nil, "", fmt.Errorf("resolve subscription target: %w", err)
	}
	if target.ProviderKind != providerKind {
		return nil, "", fmt.Errorf("subscription target provider binding changed")
	}
	mode, ok := target.ModeForModel(spec.ClientProtocol, spec.Operation, spec.UpstreamModel)
	if !ok || execution.RouteMode(mode) != spec.RouteMode {
		return nil, "", fmt.Errorf("subscription route is not declared by the channel")
	}
	if spec.ClientProtocol == protocol.OpenAIImages {
		if _, err := canonicalCPAImagesRequestPath(spec); err != nil {
			return nil, "", err
		}
		if _, err := dialect.NewOpenAIImages().InspectRequest(&dialect.ParsedRequest{
			Method: spec.Method, Path: spec.Path, RawQuery: spec.RawQuery,
			Header: spec.Header.Clone(), Body: append([]byte(nil), spec.Body...),
		}); err != nil {
			return nil, "", fmt.Errorf("invalid Images request: %w", err)
		}
	} else if !json.Valid(spec.Body) {
		return nil, "", fmt.Errorf("subscription request body must be JSON")
	}
	baseURL, err := resolvedTargetBaseURL(target.TargetConfig)
	if err != nil {
		return nil, "", fmt.Errorf("resolve subscription base URL: %w", err)
	}
	return provider, baseURL, nil
}

// resolvedTargetBaseURL 提取编译目标中的可选订阅 API 代理根地址。
func resolvedTargetBaseURL(raw json.RawMessage) (string, error) {
	return (subscriptionruntime.Target{Config: raw}).BaseURL()
}

// bridgeRequest copies an attempt into the provider-neutral CPA request shape
// and performs the additional Images request normalization when required.
func bridgeRequest(
	spec execution.AttemptSpec,
	proxySettings cpaProxySettings,
	baseURL string,
	stream bool,
) (providerRequest, error) {
	payload := append([]byte(nil), spec.Body...)
	headers := spec.Header.Clone()
	requestPath := ""
	if spec.Operation == execution.OperationWebSearch {
		if spec.Method != http.MethodPost || spec.Path != "/v1/alpha/search" || stream {
			return providerRequest{}, fmt.Errorf("unsupported Codex search request")
		}
		requestPath = spec.Path
		if spec.ClientModel != spec.UpstreamModel {
			rewritten, err := dialect.NewOpenAIResponses().RewriteRequestModel(&dialect.ParsedRequest{
				Method: spec.Method, Path: spec.Path, Header: headers, Body: payload,
			}, spec.UpstreamModel)
			if err != nil {
				return providerRequest{}, err
			}
			payload = rewritten.Body
		}
	}
	if spec.ClientProtocol == protocol.OpenAIImages {
		var err error
		requestPath, err = canonicalCPAImagesRequestPath(spec)
		if err != nil {
			return providerRequest{}, err
		}
		rebuilt, err := dialect.NewOpenAIImages().SanitizeRequestForAttempt(&dialect.ParsedRequest{
			Method: spec.Method, Path: spec.Path, RawQuery: spec.RawQuery,
			Header: headers, Body: payload,
		}, spec.UpstreamModel, stream)
		if err != nil {
			return providerRequest{}, err
		}
		payload = append([]byte(nil), rebuilt.Body...)
		headers = rebuilt.Header.Clone()
	}
	return providerRequest{
		AttemptID: spec.AttemptID, Model: spec.UpstreamModel, Payload: payload,
		Format: formatFor(spec.ClientProtocol), RequestPath: requestPath, Headers: headers,
		ConfiguredHeaders:    append([]string(nil), spec.ConfiguredHeaders...),
		OriginalRequest:      append([]byte(nil), payload...),
		ContinuityKey:        spec.ContinuityKey,
		BaseURL:              baseURL,
		ProxyURL:             proxySettings.URL,
		ProxyFromEnvironment: proxySettings.FromEnvironment,
	}, nil
}

func formatFor(clientProtocol protocol.Protocol) string {
	switch clientProtocol {
	case protocol.OpenAIResponses:
		return "openai-response"
	case protocol.OpenAIImages:
		return "openai-image"
	case protocol.Anthropic:
		return "claude"
	case protocol.Gemini:
		return "gemini"
	default:
		return "openai"
	}
}

func canonicalCPAImagesRequestPath(spec execution.AttemptSpec) (string, error) {
	convertedGeneration := spec.RouteMode == execution.RouteConverted && spec.Operation == execution.OperationImagesGenerate
	if spec.ClientProtocol != protocol.OpenAIImages || (spec.RouteMode != execution.RouteNative && !convertedGeneration) ||
		spec.Method != http.MethodPost {
		return "", fmt.Errorf("unsupported Images route tuple")
	}
	expected := ""
	switch spec.Operation {
	case execution.OperationVideosGenerate:
		expected = "/v1/videos/generations"
	case execution.OperationImagesGenerate:
		expected = "/v1/images/generations"
	case execution.OperationImagesEdit:
		expected = "/v1/images/edits"
	default:
		return "", fmt.Errorf("unsupported Images operation")
	}
	if spec.Path != expected {
		return "", fmt.Errorf("Images path does not match operation")
	}
	return expected, nil
}

func normalizeCPAImagesAttemptResult(spec execution.AttemptSpec, result *execution.AttemptResult) {
	if result == nil || spec.ClientProtocol != protocol.OpenAIImages {
		return
	}
	if spec.RouteMode != execution.RouteConverted {
		result.Usage = nil
	}
	if responseModel(result.Body, "") == "" {
		result.Model = ""
	}
	if result.Error != nil && result.Error.ReplaySafety == "" {
		result.Error.ReplaySafety = execution.ReplaySafetyUnknown
	}
}

func normalizeCPAImagesStreamResult(spec execution.AttemptSpec, result *execution.StreamResult) {
	if result == nil || spec.ClientProtocol != protocol.OpenAIImages {
		return
	}
	result.Usage = nil
	result.Model = ""
	if result.Error != nil && result.Error.ReplaySafety == "" {
		result.Error.ReplaySafety = execution.ReplaySafetyUnknown
	}
}

func subscriptionResponseHeaders(source http.Header, contentType string) http.Header {
	headers := make(http.Header)
	for actualName, values := range source {
		allowed := false
		for _, name := range subscriptionResponseHeaderNames {
			if strings.EqualFold(actualName, name) {
				allowed = true
				break
			}
		}
		if !allowed {
			continue
		}
		for _, value := range values {
			headers.Add(actualName, value)
		}
	}
	headers.Set("Content-Type", contentType)
	if contentType == "text/event-stream" {
		headers.Set("Cache-Control", "no-cache")
	}
	if headers.Get("X-Request-Id") == "" {
		if requestID := upstreamRequestID(headers); requestID != "" {
			headers.Set("X-Request-Id", requestID)
		}
	}
	return headers
}

func unaryExecutionError(
	ctx context.Context,
	provider providerBridge,
	err error,
	credential providerCredential,
) execution.AttemptResult {
	status, evidence := provider.ClassifyError(ctx, err, credential)
	dispatchState := execution.DispatchMaybeSent
	if status == 0 && (evidence == nil || (evidence.StatusCode == 0 && evidence.ReplaySafety != execution.ReplaySafetyAccepted)) &&
		definitelyNotSentNetworkError(err) {
		dispatchState = execution.DispatchNotSent
	}
	return execution.AttemptResult{
		DispatchState: dispatchState, ResponseStarted: status != 0,
		StatusCode: status, Error: evidence,
	}
}

func definitelyNotSentNetworkError(err error) bool {
	if err == nil {
		return false
	}
	var operationError *net.OpError
	if errors.As(err, &operationError) && operationError != nil {
		return strings.EqualFold(strings.TrimSpace(operationError.Op), "dial")
	}
	var dnsError *net.DNSError
	return errors.As(err, &dnsError) && dnsError != nil
}

func streamExecutionError(
	ctx context.Context,
	provider providerBridge,
	upstreamProtocol protocol.Protocol,
	headers http.Header,
	err error,
	credential providerCredential,
	applied *reasoning.Config,
	responseStarted bool,
) execution.StreamResult {
	status, evidence := provider.ClassifyError(ctx, err, credential)
	responseStarted = responseStarted || status != 0
	if responseStarted && status == 0 {
		status = http.StatusOK
	}
	return execution.StreamResult{
		DispatchState: execution.DispatchMaybeSent, ResponseStarted: responseStarted,
		UpstreamProtocol: upstreamProtocol, AppliedReasoning: applied, StatusCode: status,
		Header: headers, UpstreamRequestID: upstreamRequestID(headers), Error: evidence,
	}
}

func streamInternalError(
	upstreamProtocol protocol.Protocol,
	headers http.Header,
	applied *reasoning.Config,
	summary string,
	responseStarted bool,
) execution.StreamResult {
	status := 0
	if responseStarted {
		status = http.StatusOK
	}
	return execution.StreamResult{
		DispatchState: execution.DispatchMaybeSent, ResponseStarted: responseStarted,
		UpstreamProtocol: upstreamProtocol, AppliedReasoning: applied, StatusCode: status,
		Header: headers.Clone(), UpstreamRequestID: upstreamRequestID(headers),
		Error: &execution.ErrorEvidence{Kind: execution.ErrorKindInternal, Summary: summary},
	}
}

func streamConsumerStopped(
	upstreamProtocol protocol.Protocol,
	headers http.Header,
	applied *reasoning.Config,
	responseStarted bool,
) execution.StreamResult {
	status := 0
	if responseStarted {
		status = http.StatusOK
	}
	return execution.StreamResult{
		DispatchState: execution.DispatchMaybeSent, ResponseStarted: responseStarted,
		UpstreamProtocol: upstreamProtocol, AppliedReasoning: applied, StatusCode: status,
		Header: headers.Clone(), UpstreamRequestID: upstreamRequestID(headers),
		Error: &execution.ErrorEvidence{Kind: execution.ErrorKindCanceled, Summary: "stream consumer stopped"},
	}
}

func safeErrorSummary(ctx context.Context, err error, status int, redactionValues []string) string {
	fallback := "subscription upstream request failed"
	if err == nil {
		return fallback
	}
	message := err.Error()
	if status == 0 {
		if network, ok := subscriptionruntime.NetworkFromContext(ctx); ok {
			message = outboundproxy.RedactHTTPSProxyError(network.Proxy, message)
		}
	}
	summary := platformredact.ExtractErrorMessage([]byte(message))
	if summary == "" {
		summary = message
	}
	summary = platformredact.New().String(summary, redactionValues...)
	summary = strings.Join(strings.Fields(strings.ToValidUTF8(summary, "\uFFFD")), " ")
	if summary == "" {
		summary = fallback
	}
	if utf8.RuneCountInString(summary) > execution.MaxErrorSummaryLength {
		summary = string([]rune(summary)[:execution.MaxErrorSummaryLength])
	}
	return summary
}

func errorTypeCode(value string) (string, string) {
	var payload struct {
		Error struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(value), &payload) != nil {
		return "", ""
	}
	return safeScalar(payload.Error.Type), safeScalar(payload.Error.Code)
}

func safeScalar(value string) string {
	value = strings.TrimSpace(value)
	if strings.ContainsAny(value, "\r\n\x00") || len(value) > 128 {
		return ""
	}
	return value
}

func unaryNotSent(kind execution.ErrorKind, summary, code string, _ error) execution.AttemptResult {
	evidence := notSentEvidence(kind, summary, code)
	return execution.AttemptResult{DispatchState: execution.DispatchNotSent, Error: evidence}
}

func streamNotSent(kind execution.ErrorKind, summary, code string) execution.StreamResult {
	evidence := notSentEvidence(kind, summary, code)
	return execution.StreamResult{DispatchState: execution.DispatchNotSent, Error: evidence}
}

// modelAttemptPreparationEvidence removes nested HTTP response metadata before
// the evidence enters a model attempt that was never dispatched.
func modelAttemptPreparationEvidence(evidence *execution.ErrorEvidence) *execution.ErrorEvidence {
	if evidence == nil {
		return nil
	}
	projected := evidence.Clone()
	projected.StatusCode = 0
	return &projected
}

func requestValidationEvidence(err error) *execution.ErrorEvidence {
	var classified interface{ ConversionCode() string }
	if errors.As(err, &classified) {
		return notSentEvidence(execution.ErrorKindConversionUnsupported, "subscription request conversion is not supported", classified.ConversionCode())
	}
	return notSentEvidence(execution.ErrorKindInvalidRequest, "subscription request input is not supported", "unsupported_subscription_input")
}

func notSentEvidence(kind execution.ErrorKind, summary, code string) *execution.ErrorEvidence {
	evidence := &execution.ErrorEvidence{Kind: kind, Code: code, Summary: summary}
	switch kind {
	case execution.ErrorKindTransport, execution.ErrorKindTimeout:
		evidence.OriginHint = execution.ErrorOriginUpstream
		evidence.ScopeHint = execution.ErrorScopeGroup
	case execution.ErrorKindCanceled:
		evidence.OriginHint = execution.ErrorOriginDownstream
		evidence.ScopeHint = execution.ErrorScopeRequest
	case execution.ErrorKindInvalidRequest:
		evidence.OriginHint = execution.ErrorOriginClient
		evidence.ScopeHint = execution.ErrorScopeRequest
	case execution.ErrorKindConversionUnsupported:
		evidence.OriginHint = execution.ErrorOriginInternal
		evidence.ScopeHint = execution.ErrorScopeGroup
	case execution.ErrorKindInternal:
		evidence.OriginHint = execution.ErrorOriginInternal
	}
	return evidence
}

func successfulStreamTerminal(
	upstreamProtocol protocol.Protocol,
	model string,
	headers http.Header,
	applied *reasoning.Config,
) execution.StreamResult {
	return execution.StreamResult{
		DispatchState: execution.DispatchMaybeSent, ResponseStarted: true,
		UpstreamProtocol: upstreamProtocol, AppliedReasoning: applied, StatusCode: http.StatusOK,
		Header: headers, UpstreamRequestID: upstreamRequestID(headers), Model: model,
	}
}

func appliedReasoning(effort, mode string, budget *int64) *reasoning.Config {
	config := reasoning.Config{
		Effort: appliedReasoningValue(effort), Mode: appliedReasoningValue(mode), BudgetTokens: budget,
	}.Clone()
	if !config.Present() {
		return nil
	}
	return &config
}

func appliedReasoningValue(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) > 64 {
		return ""
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && character != '-' && character != '_' {
			return ""
		}
	}
	return value
}

func nextChunk(ctx context.Context, chunks <-chan providerStreamChunk, timeout time.Duration) (providerStreamChunk, bool, error) {
	if timeout <= 0 {
		select {
		case chunk, ok := <-chunks:
			return chunk, ok, nil
		case <-ctx.Done():
			return providerStreamChunk{}, false, context.Cause(ctx)
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case chunk, ok := <-chunks:
		return chunk, ok, nil
	case <-ctx.Done():
		return providerStreamChunk{}, false, context.Cause(ctx)
	case <-timer.C:
		return providerStreamChunk{}, false, context.DeadlineExceeded
	}
}

type firstByteGate struct {
	stopOnce sync.Once
	stopOne  chan struct{}
	done     chan struct{}
}

func startFirstByteGate(budget time.Duration, cancel context.CancelCauseFunc) *firstByteGate {
	gate := &firstByteGate{stopOne: make(chan struct{}), done: make(chan struct{})}
	if budget <= 0 {
		close(gate.done)
		return gate
	}
	go func() {
		defer close(gate.done)
		timer := time.NewTimer(budget)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel(context.DeadlineExceeded)
		case <-gate.stopOne:
		}
	}()
	return gate
}

func (g *firstByteGate) stop() {
	if g == nil {
		return
	}
	g.stopOnce.Do(func() { close(g.stopOne) })
	<-g.done
}

func frameSSE(clientProtocol protocol.Protocol, payload []byte) []byte {
	payload = bytes.TrimRight(payload, "\r\n")
	if (clientProtocol == protocol.OpenAICompletions || clientProtocol == protocol.Gemini) &&
		!bytes.HasPrefix(payload, []byte("data:")) && !bytes.HasPrefix(payload, []byte("event:")) {
		payload = append([]byte("data: "), payload...)
	}
	return append(append([]byte(nil), payload...), '\n', '\n')
}

func rewriteStreamModelAlias(spec execution.AttemptSpec, payload []byte) ([]byte, error) {
	if !responsealias.Needs(spec.ClientModel, spec.UpstreamModel) {
		return bytes.Clone(payload), nil
	}
	return responsealias.RewriteSSE(spec.ClientProtocol, payload, spec.ClientModel)
}

func isOpenAIDone(payload []byte) bool {
	payload = bytes.TrimSpace(payload)
	payload = bytes.TrimSpace(bytes.TrimPrefix(payload, []byte("data:")))
	return bytes.Equal(payload, []byte("[DONE]"))
}

func isGeminiTerminal(payload []byte) bool {
	payload = bytes.TrimSpace(payload)
	payload = bytes.TrimSpace(bytes.TrimPrefix(payload, []byte("data:")))
	var value struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if json.Unmarshal(payload, &value) != nil {
		return false
	}
	if value.PromptFeedback.BlockReason != "" {
		return true
	}
	for _, candidate := range value.Candidates {
		if candidate.FinishReason != "" {
			return true
		}
	}
	return false
}

func responseModel(body []byte, fallback string) string {
	var value struct {
		Model        string `json:"model"`
		ModelVersion string `json:"modelVersion"`
		Response     struct {
			Model string `json:"model"`
		} `json:"response"`
	}
	if json.Unmarshal(body, &value) == nil {
		if strings.TrimSpace(value.Model) != "" {
			return strings.TrimSpace(value.Model)
		}
		if strings.TrimSpace(value.Response.Model) != "" {
			return strings.TrimSpace(value.Response.Model)
		}
		if strings.TrimSpace(value.ModelVersion) != "" {
			return strings.TrimSpace(value.ModelVersion)
		}
	}
	return fallback
}

func usageEvidence(clientProtocol protocol.Protocol, body []byte) *execution.UsageEvidence {
	var extractor dialect.UsageExtractor
	usageField := "usage"
	switch clientProtocol {
	case protocol.OpenAIResponses:
		extractor = dialect.NewOpenAIResponses()
	case protocol.Anthropic:
		extractor = dialect.NewAnthropic()
	case protocol.Gemini:
		extractor = dialect.NewGemini()
		usageField = "usageMetadata"
	default:
		extractor = dialect.NewOpenAI()
	}
	result, err := extractor.ExtractUsage(body)
	if err != nil || result.State == usage.StateMissing || result.State == usage.StateNotApplicable {
		return nil
	}
	var root map[string]json.RawMessage
	_ = json.Unmarshal(body, &root)
	raw := append([]byte(nil), root[usageField]...)
	return &execution.UsageEvidence{Normalized: result, Raw: raw}
}

func upstreamRequestID(headers http.Header) string {
	for _, name := range []string{
		"X-Request-Id",
		"Request-Id",
		"Openai-Request-Id",
		"X-Oai-Request-Id",
		"Anthropic-Request-Id",
		"X-Goog-Request-Id",
		"X-Amzn-Requestid",
	} {
		if value := headers.Get(name); value != "" {
			return value
		}
	}
	return ""
}

func withRequestTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

var _ execution.Executor = (*Adapter)(nil)

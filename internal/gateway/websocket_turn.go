package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"

	"gpt-load/internal/accessquota"
	"gpt-load/internal/automodel"
	"gpt-load/internal/codexrecovery"
	"gpt-load/internal/credentialmeta"
	"gpt-load/internal/dialect"
	"gpt-load/internal/execution"
	"gpt-load/internal/execution/responsealias"
	"gpt-load/internal/health"
	"gpt-load/internal/protocol"
	"gpt-load/internal/scheduler"
	"gpt-load/internal/state"
	"gpt-load/internal/telemetry"
)

var reasonWebsocketCapability = reason{400, "websocket_capability_unavailable", "The selected upstream does not support this WebSocket capability."}

const maxWebsocketPayloadBytes = 10 << 20

func websocketFailureReason(result UpstreamResult) reason {
	if result.Stream.EndReason == StreamEndRedactionFailed {
		return reasonResponseRedactionFailed
	}
	if result.ExecutionError != nil && result.ExecutionError.Kind == execution.ErrorKindHTTP && result.ExecutionError.StatusCode >= 400 {
		return reason{result.ExecutionError.StatusCode, result.ExecutionError.Code, "Upstream WebSocket request failed."}
	}
	return transportReason(result)
}

type websocketRequest struct {
	fields   map[string]json.RawMessage
	metadata dialect.RequestMetadata
	required execution.WebsocketCapabilities
	previous string
	lane     string
}

func inspectWebsocketRequest(body []byte) (websocketRequest, error) {
	value := websocketRequest{}
	if json.Unmarshal(body, &value.fields) != nil || value.fields == nil {
		return value, ErrUpstreamProtocol
	}
	var kind string
	if json.Unmarshal(value.fields["type"], &kind) != nil || kind != "response.create" {
		return value, ErrUpstreamProtocol
	}
	if raw, exists := value.fields["stream_id"]; exists {
		if json.Unmarshal(raw, &value.lane) != nil || !validWebsocketLane(value.lane) {
			return value, ErrUpstreamProtocol
		}
		value.required.Multiplex = true
	}
	for _, key := range []string{"store", "generate", "background"} {
		raw, exists := value.fields[key]
		if !exists {
			continue
		}
		var flag bool
		if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &flag) != nil {
			return value, ErrUpstreamProtocol
		}
		switch key {
		case "store":
			value.required.StoredResponses = flag
		case "generate":
			value.required.Prewarm = !flag
		case "background":
			if flag {
				return value, ErrUpstreamProtocol
			}
		}
	}
	if raw, exists := value.fields["previous_response_id"]; exists && !bytes.Equal(raw, []byte("null")) {
		if json.Unmarshal(raw, &value.previous) != nil || value.previous == "" || len(value.previous) > 4096 {
			return value, ErrUpstreamProtocol
		}
		value.required.Continuation = true
	}
	metadata, err := dialect.NewOpenAIResponses().InspectRequest(&dialect.ParsedRequest{Method: http.MethodPost, Path: "/v1/responses", Body: body})
	if err != nil || metadata.Model == nil || *metadata.Model == "" || len(*metadata.Model) > maxDataPlaneModelBytes {
		return value, ErrUpstreamProtocol
	}
	metadata.Stream = true
	metadata.RouteRequirement = execution.RouteRequirementNative
	metadata.ResponsesStorePreference = execution.ResponsesStorePreferenceNone
	if value.required.StoredResponses {
		metadata.ResponsesStorePreference = execution.ResponsesStorePreferenceRequireStored
	}
	value.metadata = metadata
	return value, nil
}

func (s *websocketConnection) newTurnRecorder(turn websocketTurn) *requestRecorder {
	h := s.handler
	requestID, err := h.newRequestID()
	if err != nil {
		requestID = ""
	}
	recorder := newRequestRecorder(h.requestLogSink, requestID, turn.started, s.keyID, protocol.OpenAIResponses, h.requestNow)
	recorder.clientIP = requestPeerIP(s.request)
	recorder.setOperation(execution.OperationResponsesCreate)
	recorder.setStream(true)
	recorder.setClientModel(turn.model)
	return recorder
}

func (s *websocketConnection) executeTurn(turn websocketTurn) {
	var releaseRequest func()
	defer func() {
		if releaseRequest != nil {
			releaseRequest()
		}
	}()
	h := s.handler
	recorder := s.newTurnRecorder(turn)
	requestID := recorder.requestID
	admission := requestAccessQuotaAdmission{accessKeyID: s.keyID}
	var finishOnce sync.Once
	finish := func() {
		finishOnce.Do(func() {
			if admission.admitted && h.accessQuota != nil {
				h.logAccessQuotaCompletionFault(s.keyID, h.accessQuota.Complete(admission.ticket, recorder.estimatedCostNanoUSD()))
			}
			recorder.emit()
		})
	}
	defer finish()
	reject := func(value reason) { recorder.completeReason(value); s.emitReason(turn.lane, value) }
	if s.ctx.Err() != nil {
		recorder.completeCanceled(s.ctx, 0, -1)
		return
	}
	// 首次绑定期间其余流只等待，不提前冻结配置或取得额度 Ticket。
	select {
	case s.bind <- struct{}{}:
	case <-s.ctx.Done():
		recorder.completeCanceled(s.ctx, 0, -1)
		return
	}
	var unlockOnce sync.Once
	unlock := func() { unlockOnce.Do(func() { <-s.bind }) }
	defer unlock()
	if s.ctx.Err() != nil {
		recorder.completeCanceled(s.ctx, 0, -1)
		return
	}
	snapshot := h.manager.Current()
	key, authorized := s.authorized(snapshot)
	if !authorized {
		reject(reasonInvalidAccessKey)
		s.cancel()
		return
	}
	recorder.recordRequestBody(key, turn.body)
	releaseRequest, failure := h.acquireRequestConcurrency(key.ID)
	if failure != nil {
		reject(*failure)
		return
	}
	recorder.accessKeyMultiplier = key.PriceMultiplier
	if h.accessQuota != nil {
		decision, current := h.checkAccessQuotaForSnapshot(snapshot, key.ID, h.quotaNow())
		if !current {
			reject(reasonConfigurationChanged)
			return
		}
		if !decision.Allowed {
			recorder.completeReason(reasonAccessKeyCostLimitExceeded)
			s.emitAccessQuotaReason(turn.lane, decision)
			return
		}
	}
	if !h.limiter.Allow(key.ID, key.RPMLimit).Allowed {
		reject(reasonAccessKeyRateLimited)
		return
	}
	original, err := inspectWebsocketRequest(turn.body)
	if err != nil {
		reject(reasonInvalidProtocolRequest)
		return
	}
	model := *original.metadata.Model
	recorder.setClientModel(model)
	recorder.startTiming()
	s.mu.Lock()
	binding := s.binding
	parent, parentFound := s.parents[original.previous]
	s.mu.Unlock()
	startedBound := binding != nil
	var boundAuto *automodel.Selection
	if binding != nil {
		boundAuto = binding.autoSelection
	}
	if binding != nil {
		currentRef, exists := h.registry.CredentialRef(binding.ref.ID)
		_, ready := h.registry.ActiveEncryptedCredentialDataIfMatch(currentRef)
		group, groupExists := snapshot.Groups[binding.ref.GroupID]
		if groupExists && !group.ResponsesWebsocketEnabled {
			reject(reasonWebsocketDisabled)
			s.cancel()
			return
		}
		_, groupAllowed := key.Filters.Groups[binding.ref.GroupID]
		_, protocolAllowed := key.Filters.Protocols[protocol.OpenAIResponses]
		if !exists || !ready || !sameWebsocketIdentity(binding.ref, currentRef) || !groupExists ||
			string(group.ChannelID) != binding.channel ||
			string(group.ResolvedTarget.TargetConfig) != binding.target ||
			(len(key.Filters.Groups) > 0 && !groupAllowed) || (len(key.Filters.Protocols) > 0 && !protocolAllowed) {
			reject(reasonConfigurationChanged)
			s.cancel()
			return
		}
	}
	if binding != nil && !binding.capabilities.Supports(original.required) {
		reject(reasonWebsocketCapability)
		return
	}
	var requiredRef *state.CredentialRef
	if binding != nil {
		requiredRef = &binding.ref
	}
	if original.previous != "" {
		if parentFound {
			if !parent.complete {
				reject(reasonResponseBindingNotFound)
				return
			}
			boundAuto = parent.autoSelection
		} else {
			stored, found := h.responseBindings.Lookup(key.ID, original.previous)
			if !found {
				reject(reasonResponseBindingNotFound)
				return
			}
			if boundAuto == nil {
				boundAuto = stored.AutoSelection
			}
			ref := state.CredentialRef{ID: stored.CredentialID, GroupID: stored.GroupID, IdentityGeneration: stored.IdentityGeneration}
			if requiredRef != nil && !sameWebsocketIdentity(*requiredRef, ref) {
				reject(reasonResponseBindingNotFound)
				return
			}
			requiredRef = &ref
			original.required.StoredResponses = true
		}
	}
	requestCtx := s.ctx
	if _, automatic := snapshot.AutoModels.Lookup(model); automatic {
		autoQuery := scheduler.Query{ClientProtocol: protocol.OpenAIResponses, ResponsesWebsocket: &original.required}
		if requiredRef != nil {
			autoQuery.AllowedCredentialRefs = map[uint]state.CredentialRef{requiredRef.ID: *requiredRef}
		}
		parsed := &dialect.ParsedRequest{Method: http.MethodPost, Path: "/v1/responses", Body: turn.body}
		var failure *reason
		parsed, _, recorder.autoDecision, failure = h.prepareAutoModel(requestCtx, snapshot, key, dialect.NewOpenAIResponses(), parsed, original.metadata, boundAuto, func() *reason {
			return h.admitAutoQuota(snapshot, &admission)
		}, autoQuery)
		if failure != nil {
			reject(*failure)
			return
		}
		if requestCtx.Err() != nil {
			recorder.completeCanceled(requestCtx, 0, -1)
			return
		}
		turn.body = parsed.Body
		effective, inspectErr := inspectWebsocketRequest(turn.body)
		if inspectErr != nil || validateWebsocketControlMutation(original, effective) != nil {
			reject(reasonParameterOverrideUnavailable)
			return
		}
		original = effective
	}
	query := scheduler.Query{ClientProtocol: protocol.OpenAIResponses, Operation: execution.OperationResponsesCreate, RouteRequirement: execution.RouteRequirementNative, ResponsesStorePreference: original.metadata.ResponsesStorePreference, ExternalModel: original.metadata.Model, AccessKey: key, AllowedCredentialIDs: make(map[uint]struct{}), AllowedCredentialRefs: make(map[uint]state.CredentialRef)}
	query.ResponsesWebsocket = &original.required
	groups := scheduler.CandidateGroupIDsForQuery(snapshot, query)
	for _, ref := range h.registry.CaptureActiveCredentialRefs(groups) {
		group := snapshot.Groups[ref.GroupID]
		if !group.ResolvedTarget.ResponsesWebsocket.Supports(original.required) || (requiredRef != nil && !sameWebsocketIdentity(*requiredRef, ref)) {
			continue
		}
		query.AllowedCredentialIDs[ref.ID] = struct{}{}
		query.AllowedCredentialRefs[ref.ID] = ref
	}
	if len(query.AllowedCredentialIDs) == 0 {
		value := reasonNoCandidate
		if binding == nil {
			// 只有存在匹配模型和访问范围的候选，却缺少所需 WS 能力时才报能力错误。
			capabilityQuery := query
			capabilityQuery.ResponsesWebsocket = nil
			capabilityQuery.RouteRequirement = execution.RouteRequirementAny
			capabilityQuery.ResponsesStorePreference = execution.ResponsesStorePreferenceNone
			for _, ref := range h.registry.CaptureActiveCredentialRefs(scheduler.CandidateGroupIDsForQuery(snapshot, capabilityQuery)) {
				group := snapshot.Groups[ref.GroupID]
				if group.ResponsesWebsocketEnabled && (requiredRef == nil || sameWebsocketIdentity(*requiredRef, ref)) &&
					!group.ResolvedTarget.ResponsesWebsocket.Supports(original.required) {
					value = reasonWebsocketCapability
					break
				}
			}
		}
		reject(value)
		return
	}
	affinity := h.resolveRequestAffinity(snapshot, key.ID, protocol.OpenAIResponses, original.metadata.AffinityPrefix, query.AllowedCredentialRefs, original.metadata.PromptCacheKey)
	lineageSession := h.invalidLineageKey(key.ID, protocol.OpenAIResponses, original.metadata)
	if requiredRef == nil {
		query.PreferredCredentialID = affinity.preferredCredentialID
	}
	iterator := scheduler.New(snapshot, h.registry, query)
	redactionCipher, err := h.encryption.NewRedactionCipher(key.ID)
	if err != nil {
		reject(reasonRedactionFailed)
		return
	}
	defer h.logUnrestoredRedactionTokens(redactionCipher, requestID)
	limit := retryAttemptLimit(snapshot.Settings.RetryCount)
	var refreshSelection *scheduler.Selection
	var refreshRef state.CredentialRef
	authRefreshUsed := false
	// 与 HTTP 一致：上游拒绝续接内容后，在同一凭据上重放一次清理后的请求。
	var encryptedRetry *encryptedContentRecoveryRetry
	encryptedReplayUsed := false
	var finishRejectedAttempt func()
	var finishFailedAttempt func()
	var parameterOverrideFailure *reason
	recordPreparationFailure := func(selection scheduler.Selection, ref state.CredentialRef, code, summary string, scope execution.ErrorScope) bool {
		started := recorder.beforeForward()
		result := UpstreamResult{DispatchState: execution.DispatchNotSent,
			Err: fmt.Errorf("%w: candidate preparation failed", ErrUpstreamProtocol), ErrorSummary: summary,
			ExecutionError: &execution.ErrorEvidence{Kind: execution.ErrorKindInternal, OriginHint: execution.ErrorOriginInternal,
				ScopeHint: scope, Code: code, Summary: summary}}
		decision := judgeUpstreamResult(result, h.now(), health.DecisionContext{ErrorRules: selection.Group.ErrorRules, Operation: execution.OperationResponsesCreate, Method: http.MethodPost})
		index := recorder.recordAttempt(selection, nil, result, decision, started, recorder.now())
		h.applyGroupDecisionEffect(selection.Group, ref, 0, decision, 0, h.now(), optionalModelValue(selection.UpstreamModelID))
		if decision.Effect == health.EffectSkipGroup {
			iterator.SkipGroup(selection.GroupID)
		}
		finishFailedAttempt = func() {
			value := transportReason(result)
			recorder.completeTransport(value, optionalModelValue(selection.UpstreamModelID), index)
			s.emitReason(turn.lane, value)
		}
		if binding == nil && requiredRef == nil && decision.Retry != health.RetryNone {
			recorder.retryIfAnotherForward(index)
			return true
		}
		finishFailedAttempt()
		return false
	}
	for forwardAttempts := 0; forwardAttempts < limit; {
		if s.ctx.Err() != nil {
			recorder.completeCanceled(s.ctx, 0, -1)
			return
		}
		var selection scheduler.Selection
		var ref state.CredentialRef
		forceCredentialRefresh := false
		if refreshSelection != nil {
			selection = *refreshSelection
			currentRef, exists := h.registry.CredentialRef(selection.CredentialID)
			if !exists || !sameWebsocketIdentity(currentRef, refreshRef) ||
				currentRef.EncryptedProxy != refreshRef.EncryptedProxy || currentRef.ProxyFingerprint != refreshRef.ProxyFingerprint {
				reject(reasonConfigurationChanged)
				return
			}
			if !iterator.ChargeReplay(selection, currentRef) {
				reject(reasonNoCandidate)
				return
			}
			ref = currentRef
			forceCredentialRefresh = currentRef.Version <= refreshRef.Version
			authRefreshUsed = true
			refreshSelection = nil
		} else if encryptedRetry != nil {
			// 与 HTTP 一致按当前引用重放：上一轮期间凭据可能已刷新，只要求仍是同一身份。
			selection = encryptedRetry.selection
			currentRef, exists := h.registry.CredentialRef(selection.CredentialID)
			if !exists || !sameWebsocketIdentity(currentRef, encryptedRetry.ref) {
				encryptedRetry = nil
				continue
			}
			ref = currentRef
		} else {
			selection, err = iterator.Next()
			if err != nil {
				if finishRejectedAttempt != nil {
					finishRejectedAttempt()
					return
				}
				if finishFailedAttempt != nil {
					finishFailedAttempt()
					return
				}
				if parameterOverrideFailure != nil {
					reject(*parameterOverrideFailure)
					return
				}
				if until, limited := iterator.CooldownUntil(); limited {
					recorder.completeReason(reasonUpstreamRateLimited)
					s.emitReasonUntil(turn.lane, reasonUpstreamRateLimited, until)
					return
				}
				reject(reasonNoCandidate)
				return
			}
			ref = query.AllowedCredentialRefs[selection.CredentialID]
		}
		encrypted, ok := h.registry.ActiveEncryptedCredentialDataIfMatch(ref)
		if !ok {
			encryptedRetry = nil
			if binding == nil && requiredRef == nil {
				continue
			}
			reject(reasonConfigurationChanged)
			return
		}
		plain, err := h.encryption.Decrypt(encrypted)
		if err != nil {
			encryptedRetry = nil
			if recordPreparationFailure(selection, ref, "credential_decrypt_failed", "Stored credential could not be decrypted.", execution.ErrorScopeCredential) {
				continue
			}
			return
		}
		credential, err := normalizeChannelCredential(h.channels, h.subscriptions, selection.ChannelID, selection.Group.ConnectionType, plain)
		if err != nil {
			encryptedRetry = nil
			if recordPreparationFailure(selection, ref, "credential_normalization_failed", "Stored credential could not be prepared.", execution.ErrorScopeCredential) {
				continue
			}
			return
		}
		payload := turn.body
		if recorder.hasDeferredPreset() {
			preset, presetErr := recorder.applyDeferredPreset(
				&dialect.ParsedRequest{Method: http.MethodPost, Path: "/v1/responses", Body: turn.body},
				dialect.NewOpenAIResponses(), execution.OperationResponsesCreate, maxWebsocketPayloadBytes, credential.meta,
			)
			payload, err = preset.Body, presetErr
		}
		var effective websocketRequest
		if err == nil {
			payload, effective, err = prepareWebsocketPayload(payload, original, selection, credential.meta)
		}
		var upstreamHeaders http.Header
		// Origin 已在客户端握手时校验，显式上游规则随后照常应用。
		clientHeaders := s.request.Header.Clone()
		clientHeaders.Del("Origin")
		if err == nil {
			upstreamHeaders, err = credential.requestHeaders(clientHeaders, selection.Group.HeaderRules)
		}
		if errors.Is(err, credentialmeta.ErrUnavailable) {
			encryptedRetry = nil
			if recordPreparationFailure(selection, ref, "credential_metadata_unavailable", "Credential metadata is missing or invalid.", execution.ErrorScopeCredential) {
				continue
			}
			return
		}
		if err != nil {
			if binding != nil || requiredRef != nil {
				reject(reasonParameterOverrideUnavailable)
				return
			}
			parameterOverrideFailure = &reasonParameterOverrideUnavailable
			iterator.SkipGroup(selection.GroupID)
			continue
		}
		if redactionCipher != nil {
			payload, err = snapshot.RequestRedaction.ApplyWithCipher(payload, redactionCipher)
		} else {
			payload, err = snapshot.RequestRedaction.Apply(payload)
		}
		if err != nil || len(payload) > maxWebsocketPayloadBytes {
			reject(reasonRedactionFailed)
			return
		}
		lineageKey := codexrecovery.InvalidLineageKey(ref.ID, ref.IdentityGeneration, lineageSession)
		if encryptedRetry != nil {
			payload, encryptedRetry = encryptedRetry.body, nil
		} else if encryptedReplayUsed {
			// 重放后换号的候选沿用清理后的历史，不再带回已被拒的内容。
			if cleaned, _, ok := codexrecovery.Sanitize(payload); ok {
				payload = cleaned
			}
		} else {
			// 发往该凭据前移除本会话已被它拒绝的密文和条目 ID；没有记录时请求体不变。
			if stripped, _, ok := codexrecovery.StripEncryptedContentDigests(payload, h.invalidLineage.Lookup(lineageKey, h.invalidLineageNow())); ok {
				payload = stripped
			}
			if stripped, _, ok := codexrecovery.StripHistoryItemIDs(payload, h.invalidLineage.LookupItemIDs(lineageKey, h.invalidLineageNow())); ok {
				payload = stripped
			}
		}
		extraBytes := max(0, len(payload)-len(turn.body))
		if !s.reserveInput(extraBytes) {
			reject(reason{503, "websocket_input_limit", "WebSocket input limit reached."})
			return
		}
		var releaseOnce sync.Once
		releaseInput := func() { releaseOnce.Do(func() { s.reserveInput(-extraBytes) }) }
		defer releaseInput()
		if !selection.ResolvedTarget.ResponsesWebsocket.Supports(effective.required) {
			reject(reasonWebsocketCapability)
			return
		}
		proxy, fingerprint, err := resolveAttemptProxy(h.encryption, selection.Group.Proxy, ref)
		if err != nil {
			code, summary, scope := "group_proxy_prepare_failed", "Group proxy configuration could not be prepared.", execution.ErrorScopeGroup
			if ref.EncryptedProxy != "" || ref.ProxyFingerprint != "" {
				code, summary, scope = "credential_proxy_prepare_failed", "Credential proxy configuration could not be prepared.", execution.ErrorScopeCredential
			}
			if recordPreparationFailure(selection, ref, code, summary, scope) {
				releaseInput()
				continue
			}
			return
		}
		sequence := len(recorder.attempts) + 1
		id := requestID
		if id == "" {
			id = "untracked"
		}
		parsed := &dialect.ParsedRequest{Method: http.MethodPost, Path: "/v1/responses", RawQuery: s.request.URL.RawQuery, Header: clientHeaders, Body: payload}
		input := ForwardInput{
			upstreamHeaders: upstreamHeaders, credentialMeta: credential.meta,
			Dialect: dialect.NewOpenAIResponses(), ObserveUsage: effective.metadata.ObserveUsage,
			Group: selection.Group, APIKey: credential.apiKey, CredentialSecrets: credential.secrets,
			Request: parsed, ExternalModel: model, UpstreamModelID: optionalModelValue(selection.UpstreamModelID),
			RequestID: id, AttemptID: id + ":" + strconv.Itoa(sequence), AttemptSequence: uint32(sequence),
			ClientProtocol: protocol.OpenAIResponses, Operation: execution.OperationResponsesCreate, RouteRequirement: execution.RouteRequirementNative,
			ResponsesStorePreference: original.metadata.ResponsesStorePreference,
			ChannelID:                string(selection.ChannelID), RouteMode: execution.RouteNative, TargetConfig: selection.ResolvedTarget.TargetConfig,
			Credential: execution.NewCredentialSnapshot(ref.ID, ref.Version, ref.IdentityGeneration, credential.payload),
			Proxy:      proxy, ProxyFingerprint: fingerprint,
		}
		if redactionMayRestore(parsed, snapshot.RequestRedaction.Reversible()) {
			input.RedactionCipher = redactionCipher
		}
		input.ForceCredentialRefresh = forceCredentialRefresh
		spec, err := newExecutionAttemptSpec(input)
		if err != nil {
			reject(reasonInvalidProtocolRequest)
			return
		}
		headerBytes, err := json.Marshal(spec.Header)
		if err != nil {
			reject(reasonInvalidProtocolRequest)
			return
		}
		headerHash := h.encryption.Hash(string(headerBytes))
		if binding != nil && (binding.target != string(spec.TargetConfig) || binding.proxy != fingerprint || binding.headers != headerHash || !sameWebsocketIdentity(binding.ref, ref)) {
			reject(reasonConfigurationChanged)
			s.cancel()
			return
		}
		if !admission.admitted && h.accessQuota != nil {
			var decision accessquota.Decision
			var current bool
			admission.ticket, decision, current = h.admitAccessQuotaForSnapshot(snapshot, key.ID, h.quotaNow())
			if !current {
				reject(reasonConfigurationChanged)
				return
			}
			if !decision.Allowed {
				recorder.completeReason(reasonAccessKeyCostLimitExceeded)
				s.emitAccessQuotaReason(turn.lane, decision)
				return
			}
			admission.admitted = true
		}
		if failure := h.checkRequestAudit(requestCtx, snapshot, key, payload, recorder, func() *reason { return h.admitAutoQuota(snapshot, &admission) }); failure != nil {
			reject(*failure)
			return
		}
		if requestCtx.Err() != nil {
			recorder.completeCanceled(requestCtx, 0, -1)
			return
		}
		recorder.setReasoning(effective.metadata.Reasoning)
		recorder.setUsageApplicable(effective.metadata.ObserveUsage)
		recorder.setPricingMode(effective.metadata.PricingMode)
		recorder.setUsageDiagnostics(effective.metadata.UsageDiagnostics)
		recorder.freezeNextAttemptPricing(h.freezeAttemptPricing(selection, effective.metadata, true, key.PriceMultiplier))
		if sequence == 1 {
			kind := affinity.kind
			if requiredRef != nil {
				kind = telemetry.AffinityResponseContinuity
			}
			recorder.setAffinityHit(requiredRef != nil || selection.CredentialID == affinity.preferredCredentialID, kind)
		}
		releaseGroup, failure := h.acquireGroupConcurrency(selection.GroupID)
		if failure != nil {
			reject(*failure)
			return
		}
		defer releaseGroup()
		started := recorder.beforeForward()
		forwardAttempts++
		ctx, cancel := context.WithTimeout(requestCtx, selection.Group.Timeouts.Request)
		var firstByteDeadline time.Time
		if selection.Group.Timeouts.FirstByte > 0 {
			firstByteDeadline = time.Now().Add(selection.Group.Timeouts.FirstByte)
		}
		var wsResult execution.WebsocketResult
		newBinding := binding == nil
		if binding == nil {
			opener, ok := h.forwarder.(interface {
				OpenWebsocket(context.Context, ForwardInput) (execution.WebsocketSession, execution.WebsocketResult)
			})
			if !ok {
				cancel()
				reject(reasonWebsocketCapability)
				return
			}
			var session execution.WebsocketSession
			// 准入完成后才结束首轮等待；拨号至首事件共用同一首字节期限。
			s.firstRequest.Stop()
			openCtx := ctx
			var openCancel context.CancelFunc
			if !firstByteDeadline.IsZero() {
				openCtx, openCancel = context.WithDeadline(ctx, firstByteDeadline)
			}
			session, wsResult = opener.OpenWebsocket(openCtx, input)
			if openCancel != nil {
				openCancel()
			}
			if session != nil {
				binding = &websocketBinding{autoSelection: recorder.autoSelection(), session: session, ref: ref, channel: string(selection.ChannelID), target: string(spec.TargetConfig), proxy: fingerprint, headers: headerHash, capabilities: selection.ResolvedTarget.ResponsesWebsocket}
				s.mu.Lock()
				s.binding = binding
				s.mu.Unlock()
				latest := h.manager.Current()
				currentKey, authorized := s.authorized(latest)
				if !authorized || !websocketGroupEnabled(latest, currentKey, binding.ref.GroupID) {
					s.closeWith(websocket.ClosePolicyViolation, reasonWebsocketDisabled.Message)
				}
				if binding.capabilities.Multiplex {
					unlock()
				}
			} else if wsResult.Error == nil {
				wsResult.Error = &execution.ErrorEvidence{Kind: execution.ErrorKindInternal, OriginHint: execution.ErrorOriginInternal, Code: "websocket_session_missing", Summary: "Upstream WebSocket session is unavailable."}
			}
		} else {
			unlock()
		}
		result := UpstreamResult{DispatchState: wsResult.DispatchState, Header: wsResult.Header, ExecutionError: wsResult.Error, UpstreamProtocol: protocol.OpenAIResponses}
		if s.ctx.Err() != nil {
			result.Err = s.ctx.Err()
			result.ExecutionError = &execution.ErrorEvidence{Kind: execution.ErrorKindCanceled, OriginHint: execution.ErrorOriginDownstream, Code: "websocket_canceled"}
		} else if binding != nil {
			bufferFirstError := startedBound || (newBinding && requiredRef == nil && !binding.capabilities.Multiplex)
			// 共享连接不换号，只压住可在同一凭据上清理后重放的拒绝。
			bufferRecoverableError := newBinding && requiredRef == nil
			result = s.runWebsocketAttempt(ctx, cancel, binding, turn.lane, selection, ref, input, recorder, unlock, firstByteDeadline, bufferFirstError, bufferRecoverableError)
		} else {
			result.Err = executionFailureError(ctx, wsResult.Error)
			result.StatusCode = wsResult.Error.StatusCode
			result.ErrorSummary = wsResult.Error.Summary
		}
		if result.Stream.EndReason == StreamEndNone && result.ExecutionError != nil && result.ExecutionError.Kind == execution.ErrorKindHTTP && s.ctx.Err() == nil {
			// 握手已收到明确 HTTP 拒绝，沿用 HTTP 响应的分类和日志，不能误记为连接失败。
			result.Err = nil
		}
		cancel()
		releaseInput()
		releaseGroup()
		for _, name := range []string{"X-Request-Id", "Request-Id", "Openai-Request-Id", "X-Oai-Request-Id"} {
			if value := result.Header.Get(name); value != "" && len(value) <= 1024 {
				result.UpstreamRequestID = recorder.redactor.String(value, credential.secrets...)
				break
			}
		}
		decision := judgeUpstreamResult(result, h.now(), health.DecisionContext{ErrorRules: selection.Group.ErrorRules, DefaultRateLimitCooldown: fixedCooldown, CredentialRefreshable: selection.Group.ConnectionType == "subscription", Method: http.MethodPost, Operation: execution.OperationResponsesCreate})
		var index int
		if result.Stream.EndReason == StreamEndNone {
			index = recorder.recordAttempt(selection, credential.secrets, result, decision, started, recorder.now())
		} else {
			index = recorder.recordStreamAttempt(selection, credential.secrets, result, decision, started, recorder.now())
		}
		h.applyGroupDecisionEffect(selection.Group, ref, 0, decision, result.StatusCode, h.now(), input.UpstreamModelID)
		if decision.Effect == health.EffectSkipGroup {
			iterator.SkipGroup(selection.GroupID)
		}
		finishFailedAttempt = func() {
			if len(result.Body) > 0 {
				unlock()
				if err := s.emit(s.ctx, result.Body); err != nil {
					recorder.completeCanceled(s.ctx, result.StatusCode, index)
					return
				}
				recorder.completeStream(result, input.UpstreamModelID, index)
				return
			}
			value := websocketFailureReason(result)
			recorder.completeTransport(value, input.UpstreamModelID, index)
			s.emitReasonUntil(turn.lane, value, decision.CooldownUntil)
		}
		if len(result.Body) > 0 || (result.ExecutionError != nil && result.ExecutionError.Kind == execution.ErrorKindHTTP) {
			finishRejectedAttempt = finishFailedAttempt
		}
		if result.Stream.EndReason == StreamEndCleanEOF {
			h.recordCredentialSuccess(ref, h.now())
			if requiredRef == nil {
				h.recordAffinitySuccess(affinity, selection, ref)
			}
		}
		// 未绑定的串行首轮允许重试未发送失败或尚未交付的上游错误事件。
		// 是否可重放仍由错误规则决定；续接和共享连接不能随某一轮切换身份。
		retryableTurn := result.DispatchState == execution.DispatchNotSent ||
			(len(result.Body) > 0 && result.Stream.EndReason == StreamEndSSEError)
		signal := encryptedContentRecoverySignal(result)
		if signal == "" {
			signal = codexrecovery.Classify(string(result.Body))
		}
		if signal != "" && !result.Committed {
			if codexrecovery.InvalidEncryptedContentSignal(signal) {
				h.invalidLineage.Mark(lineageKey, codexrecovery.EncryptedContentDigests(payload), h.invalidLineageNow())
			}
			if codexrecovery.InvalidItemIDSignal(signal) {
				// 条目 ID 报错只说明 ID 不可用，不能据此判定同一请求里的密文失效。
				h.invalidLineage.MarkItemIDs(lineageKey, codexrecovery.HistoryItemIDs(payload), h.invalidLineageNow())
			}
			// 新连接首轮在同一凭据上清理后重放一次；已绑定连接只记录拒绝，沿用下方的重连。
			// 重放遵守错误规则、重试次数与凭据冷却，不满足时按原流程换号或交付错误。
			if !encryptedReplayUsed && retryableTurn && newBinding && requiredRef == nil &&
				decision.Retry != health.RetryNone && decision.Effect != health.EffectSkipGroup &&
				forwardAttempts < limit && s.ctx.Err() == nil {
				if sanitized, _, ok := codexrecovery.Sanitize(payload); ok && iterator.ChargeReplay(selection, ref) {
					encryptedRetry = &encryptedContentRecoveryRetry{selection: selection, ref: ref, body: sanitized}
					encryptedReplayUsed = true
					// 串行连接与换号一样重新建连（Codex 等上游出错后即关闭会话）；共享连接沿用当前会话。
					if binding != nil && !binding.capabilities.Multiplex {
						_ = binding.session.Close()
						s.mu.Lock()
						s.binding = nil
						s.mu.Unlock()
						binding = nil
					}
					recorder.retryIfAnotherForward(index)
					continue
				}
			}
		}
		if retryableTurn && !result.Committed && newBinding &&
			(binding == nil || !binding.capabilities.Multiplex) && decision.Retry != health.RetryNone &&
			forwardAttempts < limit && requiredRef == nil && s.ctx.Err() == nil {
			iterator.AdvancePriority(selection)
			if decision.Retry == health.RetryRefreshCredential && !authRefreshUsed {
				refreshSelection, refreshRef = &selection, ref
			}
			if binding != nil {
				_ = binding.session.Close()
				s.mu.Lock()
				s.binding = nil
				s.mu.Unlock()
				binding = nil
			}
			recorder.retryIfAnotherForward(index)
			continue
		}
		if retryableTurn && !result.Committed && startedBound && decision.Retry != health.RetryNone &&
			s.ctx.Err() == nil && s.reserveReconnect() {
			unlock()
			if result.Stream.EndReason == StreamEndNone {
				recorder.completeTransport(websocketFailureReason(result), input.UpstreamModelID, index)
			} else {
				recorder.completeStream(result, input.UpstreamModelID, index)
			}
			finish()
			s.requestClientReconnect(requestID, string(decision.RuleID), string(decision.Retry))
			return
		}
		if result.Committed {
			recorder.completeStream(result, input.UpstreamModelID, index)
		} else if s.ctx.Err() != nil {
			recorder.completeCanceled(s.ctx, result.StatusCode, index)
		} else if result.DispatchState == execution.DispatchNotSent && decision.Retry != health.RetryNone && finishRejectedAttempt != nil {
			// 预算耗尽与候选耗尽保持相同优先级，未发送的可重试失败不覆盖上游拒绝。
			finishRejectedAttempt()
		} else {
			finishFailedAttempt()
		}
		if binding != nil {
			s.watchBinding(binding)
			unlock()
			if result.DispatchState == execution.DispatchMaybeSent && result.Stream.EndReason != StreamEndCleanEOF && result.Stream.EndReason != StreamEndSSEError && result.Stream.EndReason != StreamEndProviderIncomplete {
				s.cancel()
			}
			select {
			case <-binding.session.Done():
				s.cancel()
			default:
			}
		}
		return
	}
}

func sameWebsocketIdentity(a, b state.CredentialRef) bool {
	return a.ID == b.ID && a.GroupID == b.GroupID && a.IdentityGeneration == b.IdentityGeneration
}

func prepareWebsocketPayload(body []byte, original websocketRequest, selection scheduler.Selection, meta map[string]string) ([]byte, websocketRequest, error) {
	effectiveBody, _, err := selection.Group.ParameterOverrides.ApplyWithMetadata(protocol.OpenAIResponses, execution.OperationResponsesCreate, *original.metadata.Model, body, maxWebsocketPayloadBytes, meta)
	if err != nil {
		return nil, original, err
	}
	effective, err := inspectWebsocketRequest(effectiveBody)
	if err != nil || validateWebsocketControlMutation(original, effective) != nil {
		return nil, original, ErrUpstreamProtocol
	}
	model, _ := json.Marshal(optionalModelValue(selection.UpstreamModelID))
	effective.fields["model"] = model
	delete(effective.fields, "type")   // Session 接收 Create 参数，传输层生成原生事件封套。
	delete(effective.fields, "stream") // WS 固定返回事件流，兼容客户端复用的 HTTP 布尔参数。
	for key := range effective.fields {
		switch strings.ReplaceAll(strings.ToLower(key), "-", "_") {
		case "provider", "fallback", "fallbacks", "authorization", "proxy_authorization", "api_key", "apikey", "x_api_key", "x_goog_api_key":
			delete(effective.fields, key)
		}
	}
	payload, err := json.Marshal(effective.fields)
	if len(payload) > maxWebsocketPayloadBytes {
		return nil, original, ErrUpstreamProtocol
	}
	return payload, effective, err
}

func validateWebsocketControlMutation(original, effective websocketRequest) error {
	if effective.previous != original.previous || effective.lane != original.lane {
		return ErrUpstreamProtocol
	}
	for _, key := range []string{"store", "generate"} {
		oldRaw, oldExists := original.fields[key]
		newRaw, newExists := effective.fields[key]
		if oldExists != newExists {
			return ErrUpstreamProtocol
		}
		if !oldExists {
			continue
		}
		var oldValue, newValue bool
		if json.Unmarshal(oldRaw, &oldValue) != nil || json.Unmarshal(newRaw, &newValue) != nil || oldValue != newValue {
			return ErrUpstreamProtocol
		}
	}
	return nil
}

type websocketCancelCloser struct {
	cancel   context.CancelFunc
	timedOut *atomic.Bool
}

func (c websocketCancelCloser) Close() error { c.timedOut.Store(true); c.cancel(); return nil }

// Each WebSocket turn has its own Responses restoration state. Pending frames
// are retained only for their original bytes; the SSE helper owns parsing and
// in-order release of deltas, documents and terminal snapshots.
type websocketRedactionOutput struct {
	stream       *redactionRestoreSSE
	pending      [][]byte
	pendingBytes int
	failed       bool
}

const websocketRedactionSSEFramingBytes = len("data: \n\n")
const websocketRedactionDoneTypeGrowth = len("response.incomplete") - len("response.done")

func newWebsocketRedactionOutput(restore func(string) (string, error), structured bool) *websocketRedactionOutput {
	return &websocketRedactionOutput{stream: newRedactionRestoreSSEWithLimit(
		protocol.OpenAIResponses, restore, structured,
		maxRedactionStreamDocument+websocketRedactionSSEFramingBytes+websocketRedactionDoneTypeGrowth,
	)}
}

func rewriteWebsocketEventType(body []byte, kind string) ([]byte, error) {
	field := gjson.GetBytes(body, "type")
	if field.Type != gjson.String || field.Index < 0 || field.Index+len(field.Raw) > len(body) {
		return nil, errRedactionStream
	}
	encoded, _ := json.Marshal(kind)
	result := make([]byte, 0, len(body)-len(field.Raw)+len(encoded))
	result = append(result, body[:field.Index]...)
	result = append(result, encoded...)
	result = append(result, body[field.Index+len(field.Raw):]...)
	return result, nil
}

func websocketRedactionDoneType(body []byte) string {
	if gjson.GetBytes(body, "type").Str != "response.done" {
		return ""
	}
	switch gjson.GetBytes(body, "response.status").Str {
	case "completed":
		return "response.completed"
	case "incomplete":
		return "response.incomplete"
	default:
		return "response.failed"
	}
}

func (output *websocketRedactionOutput) Push(body []byte) ([][]byte, error) {
	if output == nil || output.failed || output.stream == nil ||
		len(body) > maxRedactionStreamDocument ||
		output.pendingBytes > maxRedactionStreamPendingBytes/2-len(body) {
		return nil, errRedactionStream
	}
	var compact bytes.Buffer
	if json.Compact(&compact, body) != nil {
		return nil, errRedactionStream
	}
	payload := compact.Bytes()
	if normalizedType := websocketRedactionDoneType(payload); normalizedType != "" {
		var err error
		payload, err = rewriteWebsocketEventType(payload, normalizedType)
		if err != nil {
			return nil, err
		}
	}
	frame := make([]byte, 0, len(payload)+websocketRedactionSSEFramingBytes)
	frame = append(frame, "data: "...)
	frame = append(frame, payload...)
	frame = append(frame, '\n', '\n')
	output.pending = append(output.pending, bytes.Clone(body))
	output.pendingBytes += len(body)
	released, err := output.stream.Push(frame)
	if err != nil {
		output.failed = true
		return nil, err
	}
	return output.unpack(released)
}

func (output *websocketRedactionOutput) Finish() ([][]byte, error) {
	if output == nil || output.failed || output.stream == nil {
		return nil, errRedactionStream
	}
	released, err := output.stream.Finish()
	if err != nil {
		output.failed = true
		return nil, err
	}
	frames, err := output.unpack(released)
	if err != nil || len(output.pending) != 0 {
		output.failed = true
		return nil, errRedactionStream
	}
	return frames, nil
}

func (output *websocketRedactionOutput) unpack(released []byte) ([][]byte, error) {
	frames := make([][]byte, 0)
	for len(released) > 0 {
		end := bytes.Index(released, []byte("\n\n"))
		if end < 0 || len(output.pending) == 0 || !bytes.HasPrefix(released[:end], []byte("data: ")) {
			output.failed = true
			return nil, errRedactionStream
		}
		payload := released[len("data: "):end]
		if !json.Valid(payload) {
			output.failed = true
			return nil, errRedactionStream
		}
		original := output.pending[0]
		output.pending[0] = nil
		output.pending = output.pending[1:]
		output.pendingBytes -= len(original)
		var compact bytes.Buffer
		if json.Compact(&compact, original) != nil {
			output.failed = true
			return nil, errRedactionStream
		}
		canonical := compact.Bytes()
		if normalizedType := websocketRedactionDoneType(canonical); normalizedType != "" {
			var err error
			canonical, err = rewriteWebsocketEventType(canonical, normalizedType)
			if err != nil {
				output.failed = true
				return nil, err
			}
			if !bytes.Equal(payload, canonical) {
				payload, err = rewriteWebsocketEventType(payload, "response.done")
				if err != nil {
					output.failed = true
					return nil, err
				}
			}
		}
		if bytes.Equal(payload, canonical) {
			payload = original
		}
		if len(payload) > maxRedactionStreamDocument {
			output.failed = true
			return nil, errRedactionStream
		}
		frames = append(frames, payload)
		released = released[end+2:]
	}
	return frames, nil
}

func (s *websocketConnection) runWebsocketAttempt(ctx context.Context, cancel context.CancelFunc, binding *websocketBinding, lane string, selection scheduler.Selection, ref state.CredentialRef, input ForwardInput, recorder *requestRecorder, unlock func(), firstByteDeadline time.Time, bufferFirstError, bufferRecoverableError bool) UpstreamResult {
	observer := newStreamEventObserver(input.Dialect, newUsageCaptureBoundary().newStreamForRequest(input.Dialect, input.ObserveUsage))
	result := UpstreamResult{UpstreamProtocol: protocol.OpenAIResponses}
	var responseID string
	var confirmedInterrupt *websocketInterrupt
	var timedOut atomic.Bool
	first := newStreamWatchdog(websocketCancelCloser{cancel, &timedOut}, time.Until(firstByteDeadline))
	if !firstByteDeadline.IsZero() {
		if time.Until(firstByteDeadline) <= 0 {
			first.interrupt(errStreamIdleTimeout)
		} else {
			first.reset()
		}
	}
	defer first.stop()
	var idle *streamWatchdog
	defer func() {
		if idle != nil {
			idle.stop()
		}
	}()
	mask := newStreamCredentialMask(input.responseSecrets(true))
	var restored *websocketRedactionOutput
	if input.RedactionCipher != nil {
		restored = newWebsocketRedactionOutput(credentialSafeRestore(input.RedactionCipher.RestoreText, restorationCredentialSecrets(input)), requestDeclaresJSONOutput(protocol.OpenAIResponses, input.Request.Body))
		restored.stream.signer = newRedactionSigner(input.RedactionCipher)
	}
	var restoreFailure error
	var eventProtocolFailure bool
	firstOutput := dialect.FirstOutputObserver{Protocol: protocol.OpenAIResponses}
	emitRestored := func(ctx context.Context, frames [][]byte) error {
		if len(frames) == 0 {
			return nil
		}
		unlock()
		for _, frame := range frames {
			if len(frame) > s.handler.websocketLimits.message {
				restoreFailure = errRedactionStream
				return ErrUpstreamProtocol
			}
			if err := s.emit(ctx, frame); err != nil {
				return err
			}
			if recorder.autoDecision != nil && firstOutput.Observe(dialect.StreamEvent{Payload: frame}) {
				recorder.recordFirstOutput()
			}
			result.Committed = true
			result.ResponseStarted = true
		}
		if observer.sawTerminal &&
			(restored == nil || (restored.stream.TerminalReleased() && len(restored.pending) == 0)) {
			observer.markTerminalForwarded()
		}
		return nil
	}
	onResponse := s.handler.responseBindingObserver(s.keyID, selection, ref, input.Request, recorder.autoSelection())
	wsResult := binding.session.ExecuteTurn(ctx, input.Request.Body, func(ctx context.Context, body []byte) (eventErr error) {
		recorder.recordFirstResponse()
		defer func() {
			if errors.Is(eventErr, ErrUpstreamProtocol) {
				eventProtocolFailure = true
			}
		}()
		var event struct {
			Type       string          `json:"type"`
			StreamID   json.RawMessage `json:"stream_id"`
			ResponseID string          `json:"response_id"`
			Response   json.RawMessage `json:"response"`
		}
		if len(body) > s.handler.websocketLimits.message || json.Unmarshal(body, &event) != nil || observer.sawTerminal {
			return ErrUpstreamProtocol
		}
		var eventLane string
		if len(event.StreamID) > 0 && (json.Unmarshal(event.StreamID, &eventLane) != nil || !validWebsocketLane(eventLane)) {
			return ErrUpstreamProtocol
		}
		if eventLane != lane {
			return ErrUpstreamProtocol
		}
		var response struct {
			ID                string `json:"id"`
			Object            string `json:"object"`
			Model             string `json:"model"`
			Status            string `json:"status"`
			IncompleteDetails struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		}
		if len(event.Response) > 0 && json.Unmarshal(event.Response, &response) != nil {
			return ErrUpstreamProtocol
		}
		id := response.ID
		if id == "" {
			id = event.ResponseID
		}
		if len(id) > 4096 || (responseID != "" && id != "" && responseID != id) ||
			(response.ID != "" && event.ResponseID != "" && response.ID != event.ResponseID) {
			return ErrUpstreamProtocol
		}
		if id != "" {
			responseID = id
		}
		if event.Type == "response.completed" || (event.Type == "response.done" && response.Status == "completed") {
			if response.ID == "" || response.Object != "response" || (response.Status != "" && response.Status != "completed") {
				return ErrUpstreamProtocol
			}
		}
		first.stop()
		if idle == nil {
			idle = newStreamWatchdog(websocketCancelCloser{cancel, &timedOut}, selection.Group.Timeouts.StreamIdle)
		}
		if selection.Group.Timeouts.StreamIdle > 0 {
			idle.reset()
		}
		observation := dialect.StreamEvent{Name: event.Type, Payload: body}
		if event.Type == "response.done" {
			// done 按真实 status 进入既有 usage/终态解析；下游仍收到原始事件。
			observation.Name = "response.failed"
			if response.Status == "completed" {
				observation.Name = "response.completed"
			}
			if response.Status == "incomplete" {
				observation.Name = "response.incomplete"
			}
			var fields map[string]json.RawMessage
			if json.Unmarshal(body, &fields) != nil {
				return ErrUpstreamProtocol
			}
			fields["type"], _ = json.Marshal(observation.Name)
			observation.Payload, _ = json.Marshal(fields)
		}
		providerError, err := observer.classify(observation, event.Type == "error")
		if err != nil {
			return err
		}
		observer.observeUsageEvent(observation)
		if observer.sawTerminal && !providerError {
			recorder.finishTiming()
		}
		originalBody := body
		if providerError {
			observer.observeError(body, summarizeErrorBody(
				recorder.redactor, body, "Upstream WebSocket request failed.",
				resolvedErrorSummarySecretValues(input.APIKey, input.Group.HeaderRules, input.CredentialSecrets...)...,
			))
			body = recorder.redactor.Bytes(body, input.CredentialSecrets...)
		} else {
			safe, maskErr := mask.apply(body, s.handler.websocketLimits.message)
			if maskErr != nil {
				return ErrUpstreamProtocol
			}
			body = safe
		}
		if providerError || (len(event.StreamID) > 0 && !bytes.Equal(body, originalBody)) {
			var fields map[string]json.RawMessage
			if json.Unmarshal(body, &fields) != nil || fields == nil {
				return ErrUpstreamProtocol
			}
			if len(event.StreamID) > 0 {
				// 流名已与客户端本轮核对，不能把合法标识误当密钥改写。
				fields["stream_id"] = event.StreamID
				body, err = json.Marshal(fields)
				if err != nil {
					return err
				}
			}
		}
		if responsealias.Needs(input.ExternalModel, input.UpstreamModelID) {
			body, err = responsealias.RewriteJSON(protocol.OpenAIResponses, body, input.ExternalModel)
			if err != nil {
				return err
			}
		}
		if response.Model != "" && (!result.ResponseModelMismatch || response.Model != input.UpstreamModelID) {
			result.UpstreamReportedModel = response.Model
			result.ResponseModelObserved = true
			result.ResponseModelMismatch = response.Model != input.UpstreamModelID
		}
		if providerError && !result.Committed && (bufferFirstError || (bufferRecoverableError && codexrecovery.Classify(string(body)) != "")) {
			// 先保留已脱敏的错误，待分类及候选选择结束后再决定是否交付。
			// 失败响应不能登记为后续请求的续接目标。
			result.Body = append([]byte(nil), body...)
			return nil
		}
		if len(event.Response) > 0 {
			if response.ID != "" {
				if len(response.ID) > 4096 {
					return ErrUpstreamProtocol
				}
				s.mu.Lock()
				prior, exists := s.parents[response.ID]
				if exists && (prior.lane != lane || prior.complete) {
					s.mu.Unlock()
					return ErrUpstreamProtocol
				}
				if !exists {
					s.parentOrder = append(s.parentOrder, response.ID)
				}
				interrupted := prior.interruptRequested && response.Status == "incomplete" && response.IncompleteDetails.Reason == "interrupted"
				if interrupted && observer.terminalDisposition == dialect.StreamEventIncomplete {
					confirmedInterrupt = prior.interrupt
				}
				s.parents[response.ID] = websocketParent{lane: lane,
					complete:           observer.sawTerminal && !providerError && (observer.terminalDisposition == dialect.StreamEventCompleted || interrupted),
					interruptRequested: prior.interruptRequested, interrupt: prior.interrupt, autoSelection: recorder.autoSelection()}
				for len(s.parentOrder) > s.handler.websocketLimits.responses {
					delete(s.parents, s.parentOrder[0])
					s.parentOrder = s.parentOrder[1:]
				}
				s.mu.Unlock()
			}
			if !providerError && binding.capabilities.StoredResponses && onResponse != nil {
				if err := onResponse(event.Response); err != nil {
					return err
				}
			}
		}
		frames := [][]byte{body}
		if restored != nil {
			frames, err = restored.Push(body)
			if err != nil {
				restoreFailure = err
				return ErrUpstreamProtocol
			}
		}
		return emitRestored(ctx, frames)
	})
	if wsResult.AppliedReasoning != nil {
		result.AppliedReasoning = wsResult.AppliedReasoning.Clone()
	}
	if restored != nil && wsResult.Error == nil && restoreFailure == nil {
		frames, err := restored.Finish()
		if err != nil {
			restoreFailure = err
		} else if err := emitRestored(ctx, frames); err != nil {
			restoreFailure = err
		}
	}
	first.stop()
	if idle != nil {
		idle.stop()
	}
	result.DispatchState = wsResult.DispatchState
	result.RequestWritten = wsResult.DispatchState == execution.DispatchMaybeSent
	result.Header = wsResult.Header
	result.ExecutionError = wsResult.Error
	result.Usage = observer.finalizeUsage()
	result.StatusCode = http.StatusOK
	if wsResult.Error != nil {
		copy := wsResult.Error.Clone()
		result.ExecutionError = &copy
		if copy.StatusCode >= 400 {
			result.StatusCode = copy.StatusCode
		}
		if copy.Hint == "" {
			result.ExecutionError.Hint = streamErrorFailureHint(copy.StatusCode, copy.Code)
		}
		result.Err = executionFailureError(ctx, &copy)
		result.ErrorSummary = copy.Summary
	}
	result.Stream = observer.endObservation()
	if eventProtocolFailure || (wsResult.Error != nil && wsResult.Error.Code == "upstream_protocol_error") {
		result.Err = ErrUpstreamProtocol
		result.Stream = streamTerminalObservation(StreamEndUpstreamProtocolError)
	} else if !observer.sawTerminal {
		if result.DispatchState == execution.DispatchNotSent && result.ExecutionError != nil {
			// 握手/准备被明确拒绝，尚无业务流；保留原错误供健康和刷新判定。
			result.Stream = StreamObservation{}
		} else {
			result.Stream = streamTerminalObservation(StreamEndUpstreamTerminated)
			if result.Err == nil {
				result.Err = fmt.Errorf("%w: missing WebSocket terminal", ErrUpstreamProtocol)
			}
		}
	}
	knownUpstreamError := wsResult.Error != nil && (wsResult.Error.Kind == execution.ErrorKindHTTP || wsResult.Error.Kind == execution.ErrorKindProvider)
	if len(result.Body) > 0 && knownUpstreamError {
		replaySafety := result.ExecutionError.ReplaySafety
		result.ExecutionError = firstStreamErrorEvidence(result.Body, result.ExecutionError,
			result.StatusCode, "", result.ErrorSummary, recorder.redactor, input.CredentialSecrets)
		// 仅复用错误字段解析，不引入 HTTP 启动缓冲特有的容量拒绝证明。
		result.ExecutionError.ReplaySafety = replaySafety
	}
	if !observer.terminalForwarded && !knownUpstreamError && (timedOut.Load() || errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		result.Stream = streamTerminalObservation(StreamEndIdleTimeout)
		result.Err = upstreamExecutionTimeoutError{}
		result.ExecutionError = &execution.ErrorEvidence{Kind: execution.ErrorKindTimeout, OriginHint: execution.ErrorOriginUpstream, ScopeHint: execution.ErrorScopeRequest, Code: "websocket_timeout", Summary: "WebSocket upstream request timed out."}
	}
	if s.ctx.Err() != nil && !observer.terminalForwarded {
		result.Stream = prioritizeStreamObservation(s.ctx, s.ctx.Err(), result.Stream)
	}
	if restoreFailure != nil {
		result.Err = errRedactionStream
		result.Stream = streamTerminalObservation(StreamEndRedactionFailed)
		result.ExecutionError = &execution.ErrorEvidence{
			Kind: execution.ErrorKindInternal, OriginHint: execution.ErrorOriginInternal,
			ScopeHint: execution.ErrorScopeRequest, Code: "response_redaction_failed",
			Summary: "Response content could not be restored safely.",
		}
		result.ErrorSummary = result.ExecutionError.Summary
	}
	// 原始 incomplete 已交付；只有匹配的中断确认与成功写入均成立，才按正常交互收尾记账。
	if confirmedInterrupt != nil && result.Stream.EndReason == StreamEndProviderIncomplete &&
		observer.terminalForwarded && result.Err == nil && result.ExecutionError == nil {
		select {
		case <-confirmedInterrupt.done:
			if confirmedInterrupt.err == nil && ctx.Err() == nil && s.ctx.Err() == nil {
				result.Stream = StreamObservation{EndReason: StreamEndCleanEOF}
			}
		case <-ctx.Done():
		case <-s.ctx.Done():
		}
	}
	return result
}

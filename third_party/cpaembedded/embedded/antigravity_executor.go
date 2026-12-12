package embedded

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	internalcache "github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	internalexecutor "github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/proxyutil"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// AntigravityExecutionError is the bounded error shape allowed to cross the
// embedded boundary. The upstream response body is parsed locally then dropped.
type AntigravityExecutionError struct {
	status        int
	typeValue     string
	codeValue     string
	summary       string
	retryAfter    time.Duration
	requestScoped bool
}

func (err *AntigravityExecutionError) Error() string {
	if err == nil || err.summary == "" {
		return "Antigravity upstream request failed"
	}
	return err.summary
}

func (err *AntigravityExecutionError) StatusCode() int {
	if err == nil {
		return 0
	}
	return err.status
}

func (err *AntigravityExecutionError) ErrorType() string {
	if err == nil {
		return ""
	}
	return err.typeValue
}

func (err *AntigravityExecutionError) ErrorCode() string {
	if err == nil {
		return ""
	}
	return err.codeValue
}

func (err *AntigravityExecutionError) RetryAfter() *time.Duration {
	if err == nil || err.retryAfter <= 0 {
		return nil
	}
	value := err.retryAfter
	return &value
}

func (err *AntigravityExecutionError) IsRequestScoped() bool {
	return err != nil && err.requestScoped
}

// AntigravityHTTPExecutor is the execution-only CPA surface consumed by
// GPT-Load. It deliberately excludes CPA's manager, auth refresh persistence,
// selector, cooldown ownership, and credits fallback.
type AntigravityHTTPExecutor interface {
	ExecuteCanonical(context.Context, string, AntigravityCredential, ExecuteRequest) (ExecuteResponse, error)
	CountTokensCanonical(context.Context, string, AntigravityCredential, ExecuteRequest) (ExecuteResponse, error)
	ExecuteStreamCanonical(context.Context, string, AntigravityCredential, ExecuteRequest) (*ExecuteStreamResponse, error)
}

type antigravityHTTPExecutor struct {
	cfg     *internalconfig.Config
	inner   *internalexecutor.AntigravityExecutor
	baseURL string
}

// NewAntigravityHTTPExecutor creates the production execution-only facade.
func NewAntigravityHTTPExecutor() AntigravityHTTPExecutor {
	return newAntigravityHTTPExecutor(antigravityExecutionBase)
}

func newAntigravityHTTPExecutor(baseURL string) *antigravityHTTPExecutor {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = antigravityExecutionBase
	}
	// RequestRetry=0, the auth's stop rules and a fixed auth base_url guarantee
	// that CPA never retries within a GPT-Load attempt or falls back between
	// daily and production hosts.
	// QuotaExceeded remains zero-valued, so no credits flag can trigger paid use.
	// CPA's global signature cache is only used by its Antigravity translator and
	// is not scoped by GPT-Load tenant or credential. Keep it disabled; the
	// isolated reasoning replay lane below remains available through ContinuityKey.
	internalcache.SetSignatureCacheEnabled(false)
	cfg := &internalconfig.Config{RequestRetry: 0}
	return &antigravityHTTPExecutor{cfg: cfg, inner: internalexecutor.NewAntigravityExecutor(cfg), baseURL: baseURL}
}

// executionBaseURL 按请求解析目标，私有构造地址保留已有测试接缝。
func (executor *antigravityHTTPExecutor) executionBaseURL(apiRoot string) (string, error) {
	endpoints, err := ResolveAntigravityAPIEndpoints(apiRoot)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(apiRoot) == "" && executor.baseURL != "" {
		return executor.baseURL, nil
	}
	return endpoints.ExecutionBase, nil
}

// antigravityNoSameAuthRetryRules 让 CPA 对会自行同凭据重发的失败立即返回。
// CPA 8.1.9 起对首段与续写分段的这些失败最多再发 3 次，RequestRetry 管不到；重试与重放安全由
// GPT-Load 按尝试负责，成功后的下一段续写不受影响。状态集对齐 8.1.23 的
// shouldAntigravitySameAuthMicroRetry 与 shouldAntigravityContinuationLegRetry，升级 CPA 时需复核。
// 400 只匹配不完整封包，不影响续写分段的预算耗尽处理。
var antigravityNoSameAuthRetryRules = []internalconfig.RequestScopedErrorRule{
	{Status: http.StatusBadRequest, MatchRegexr: []string{`(?i)incomplete envelope: unexpected eof`}, Action: cliproxyauth.RequestScopedActionStop},
	{Status: http.StatusTooManyRequests, MatchRegexr: []string{`^`}, Action: cliproxyauth.RequestScopedActionStop},
	{Status: http.StatusInternalServerError, MatchRegexr: []string{`^`}, Action: cliproxyauth.RequestScopedActionStop},
	{Status: http.StatusBadGateway, MatchRegexr: []string{`^`}, Action: cliproxyauth.RequestScopedActionStop},
	{Status: http.StatusServiceUnavailable, MatchRegexr: []string{`^`}, Action: cliproxyauth.RequestScopedActionStop},
	{Status: http.StatusGatewayTimeout, MatchRegexr: []string{`^`}, Action: cliproxyauth.RequestScopedActionStop},
}

// NewAntigravityAuth creates a transient CPA auth object. credentialID is
// intentionally not used as Auth.ID: CPA's private 429 cooldown map is keyed
// by that field, while GPT-Load owns all credential health and cooldown state.
func NewAntigravityAuth(credentialID string, credential AntigravityCredential, baseURL string) *cliproxyauth.Auth {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = antigravityExecutionBase
	}
	// CPA refreshes at a 50-minute skew. The runtime has already prepared this
	// token and owns durable refresh, so use an ephemeral far-future expiry and
	// never pass a refresh token into this execution-only auth.
	now := time.Now().UTC()
	origin, _, _ := splitAntigravityBaseURL(baseURL)
	attributes := map[string]string{
		"base_url":   origin,
		"user_agent": antigravityUserAgent,
	}
	// 没有 refresh token 时，CPA 按 access token 派生签名与会话归属，刷新后会清洗历史签名。
	// 用凭据 ID 与刷新时校验的 Google AccountID 派生 CPA 为外部宿主预留的稳定注册标识，
	// 跨 token 和邮箱刷新保持、跨凭据隔离；邮箱会随 UserInfo 变化，不参与派生。
	if credentialID = strings.TrimSpace(credentialID); credentialID != "" {
		sum := sha256.Sum256([]byte("gpt-load-antigravity\x00" + credentialID + "\x00" + strings.TrimSpace(credential.AccountID)))
		attributes[cliproxyauth.AntigravityModelEnumHomeScopeAttribute] = hex.EncodeToString(sum[:])
	}
	return &cliproxyauth.Auth{
		Provider:   ProviderAntigravity,
		Attributes: attributes,
		Metadata: map[string]any{
			"type":         ProviderAntigravity,
			"access_token": credential.AccessToken,
			"email":        credential.Email,
			"project_id":   credential.ProjectID,
			"timestamp":    now.UnixMilli(),
			"expires_in":   int64(24 * 60 * 60),
			"expired":      now.Add(24 * time.Hour).Format(time.RFC3339),
			// CPA 按 auth metadata 读取请求级规则，优先于全局配置。
			"request_scoped_errors": antigravityNoSameAuthRetryRules,
		},
	}
}

func (executor *antigravityHTTPExecutor) ExecuteCanonical(
	ctx context.Context,
	credentialID string,
	credential AntigravityCredential,
	request ExecuteRequest,
) (ExecuteResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateAntigravityCredential(credential); err != nil {
		return ExecuteResponse{}, err
	}
	baseURL, err := executor.executionBaseURL(request.BaseURL)
	if err != nil {
		return ExecuteResponse{}, err
	}
	request = prepareAntigravityExecutionRequest(request)
	if err := rejectForeignAntigravityCompaction(request); err != nil {
		return ExecuteResponse{}, err
	}
	request.ContinuityKey = targetContinuityScope(request.ContinuityKey, baseURL)
	format := sdktranslator.FromString(request.Format)
	auth := NewAntigravityAuth(credentialID, credential, baseURL)
	auth.ProxyURL = request.ProxyURL
	observation := newProviderExecutionObservation(request, ProviderAntigravity)
	executionCtx, err := executor.executionContext(ctx, credentialID, credential.AccountID, baseURL, request.ProxyURL, observation)
	if err != nil {
		return ExecuteResponse{}, err
	}
	response, err := executor.inner.Execute(executionCtx, authWithoutProxyURL(auth), cliproxyexecutor.Request{
		Model: request.Model, Payload: append([]byte(nil), request.Payload...), Format: format,
	}, antigravityExecutorOptions(request, format, false))
	if err != nil {
		return ExecuteResponse{Headers: observation.responseHeaders(), AppliedReasoningEffort: observation.reasoningEffort(),
			AppliedReasoningMode:         observation.reasoningMode(),
			AppliedReasoningBudgetTokens: observation.reasoningBudgetTokens()}, normalizeAntigravityExecutionError(err)
	}
	return ExecuteResponse{
		Payload: response.Payload, Headers: response.Headers.Clone(),
		AppliedReasoningEffort:       observation.reasoningEffort(),
		AppliedReasoningMode:         observation.reasoningMode(),
		AppliedReasoningBudgetTokens: observation.reasoningBudgetTokens(),
	}, nil
}

func (executor *antigravityHTTPExecutor) CountTokensCanonical(
	ctx context.Context,
	credentialID string,
	credential AntigravityCredential,
	request ExecuteRequest,
) (ExecuteResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateAntigravityCredential(credential); err != nil {
		return ExecuteResponse{}, err
	}
	baseURL, err := executor.executionBaseURL(request.BaseURL)
	if err != nil {
		return ExecuteResponse{}, err
	}
	request = prepareAntigravityExecutionRequest(request)
	request.ContinuityKey = targetContinuityScope(request.ContinuityKey, baseURL)
	format := sdktranslator.FromString(request.Format)
	auth := NewAntigravityAuth(credentialID, credential, baseURL)
	auth.ProxyURL = request.ProxyURL
	executionCtx, err := executor.executionContext(ctx, credentialID, credential.AccountID, baseURL, request.ProxyURL, nil)
	if err != nil {
		return ExecuteResponse{}, err
	}
	response, err := executor.inner.CountTokens(executionCtx, authWithoutProxyURL(auth), cliproxyexecutor.Request{
		Model: request.Model, Payload: append([]byte(nil), request.Payload...), Format: format,
	}, antigravityExecutorOptions(request, format, false))
	if err != nil {
		return ExecuteResponse{}, normalizeAntigravityExecutionError(err)
	}
	return ExecuteResponse{
		Payload: normalizeAntigravityCountTokens(request.Format, response.Payload), Headers: response.Headers.Clone(),
	}, nil
}

func (executor *antigravityHTTPExecutor) ExecuteStreamCanonical(
	ctx context.Context,
	credentialID string,
	credential AntigravityCredential,
	request ExecuteRequest,
) (*ExecuteStreamResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateAntigravityCredential(credential); err != nil {
		return nil, err
	}
	baseURL, err := executor.executionBaseURL(request.BaseURL)
	if err != nil {
		return nil, err
	}
	request = prepareAntigravityExecutionRequest(request)
	if err := rejectForeignAntigravityCompaction(request); err != nil {
		return nil, err
	}
	request.ContinuityKey = targetContinuityScope(request.ContinuityKey, baseURL)
	format := sdktranslator.FromString(request.Format)
	auth := NewAntigravityAuth(credentialID, credential, baseURL)
	auth.ProxyURL = request.ProxyURL
	observation := newProviderExecutionObservation(request, ProviderAntigravity)
	executionCtx, err := executor.executionContext(ctx, credentialID, credential.AccountID, baseURL, request.ProxyURL, observation)
	if err != nil {
		return nil, err
	}
	response, err := executor.inner.ExecuteStream(executionCtx, authWithoutProxyURL(auth), cliproxyexecutor.Request{
		Model: request.Model, Payload: append([]byte(nil), request.Payload...), Format: format,
	}, antigravityExecutorOptions(request, format, true))
	if err != nil {
		return &ExecuteStreamResponse{Headers: observation.responseHeaders(), AppliedReasoningEffort: observation.reasoningEffort(),
			AppliedReasoningMode:         observation.reasoningMode(),
			AppliedReasoningBudgetTokens: observation.reasoningBudgetTokens()}, normalizeAntigravityExecutionError(err)
	}
	chunks := make(chan ExecuteStreamChunk)
	go func() {
		defer close(chunks)
		for chunk := range response.Chunks {
			converted := ExecuteStreamChunk{Payload: chunk.Payload}
			if chunk.Err != nil {
				converted.Err = normalizeAntigravityExecutionError(chunk.Err)
			}
			select {
			case chunks <- converted:
			case <-ctx.Done():
				return
			}
		}
	}()
	return &ExecuteStreamResponse{
		Headers: response.Headers.Clone(), Chunks: chunks, AppliedReasoningEffort: observation.reasoningEffort(),
		AppliedReasoningMode:         observation.reasoningMode(),
		AppliedReasoningBudgetTokens: observation.reasoningBudgetTokens(),
	}, nil
}

func antigravityExecutorOptions(
	request ExecuteRequest,
	format sdktranslator.Format,
	stream bool,
) cliproxyexecutor.Options {
	options := cliproxyexecutor.Options{
		Stream: stream, Headers: request.Headers.Clone(), OriginalRequest: append([]byte(nil), request.OriginalRequest...),
		SourceFormat: format, ResponseFormat: format,
	}
	if scope := strings.TrimSpace(request.ContinuityKey); scope != "" {
		options.Metadata = map[string]any{
			cliproxyexecutor.ExecutionSessionMetadataKey: scope,
			// CPA 的原生 sessionId 和私有 replay 分别读取两种 metadata。
			cliproxyexecutor.DerivedSessionIDMetadataKey: scope,
		}
	}
	return options
}

func prepareAntigravityExecutionRequest(request ExecuteRequest) ExecuteRequest {
	if strings.TrimSpace(request.ContinuityKey) == "" && strings.TrimSpace(request.AttemptID) != "" {
		request.ContinuityKey = "gpt-load-antigravity-attempt\x00" + strings.TrimSpace(request.AttemptID)
	}
	request.Payload = stripAntigravityReplayInputs(request.Payload)
	request.OriginalRequest = stripAntigravityReplayInputs(request.OriginalRequest)
	request.Headers = request.Headers.Clone()
	stripAntigravityReplayHeaders(request.Headers)
	return request
}

// rejectForeignAntigravityCompaction 在发送前拒绝无法展开的 compaction。
// CPA 8.1.9 起会丢弃这类条目后继续请求，静默丢失上下文，因此保留原有的 400 契约。
func rejectForeignAntigravityCompaction(request ExecuteRequest) error {
	for _, payload := range [][]byte{request.Payload, request.OriginalRequest} {
		if !helps.HasResponsesCompactionItem(payload) {
			continue
		}
		if _, err := helps.ExpandAntigravityCompactionCapsules(payload); err != nil {
			return &AntigravityExecutionError{
				status: http.StatusBadRequest, requestScoped: true,
				summary: antigravityExecutionSummary(http.StatusBadRequest, "", ""),
			}
		}
	}
	return nil
}

func stripAntigravityReplayInputs(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	result := append([]byte(nil), raw...)
	for _, path := range []string{
		"session_id", "sessionId", "prompt_cache_key",
		"metadata.session_id", "metadata.sessionId", "metadata.user_id",
		"request.sessionId", "request.session_id",
	} {
		updated, err := sjson.DeleteBytes(result, path)
		if err != nil {
			continue
		}
		result = updated
	}
	return result
}

func stripAntigravityReplayHeaders(headers http.Header) {
	for name := range headers {
		switch {
		case strings.EqualFold(name, "Session-Id"),
			strings.EqualFold(name, "Session_id"),
			strings.EqualFold(name, "X-Claude-Code-Session-Id"),
			strings.EqualFold(name, "X-Claude-Code-Agent-Id"):
			delete(headers, name)
		}
	}
}

func antigravityUsageInteger(raw []byte, path string) (int64, bool) {
	value := gjson.GetBytes(raw, path)
	if !value.Exists() || value.Type != gjson.Number {
		return 0, false
	}
	parsed, err := strconv.ParseInt(value.Raw, 10, 64)
	if err != nil || parsed < 0 {
		return 0, false
	}
	return parsed, true
}

func normalizeAntigravityCountTokens(format string, raw []byte) []byte {
	if strings.TrimSpace(format) != "openai-response" {
		return append([]byte(nil), raw...)
	}
	count, ok := antigravityUsageInteger(raw, "totalTokens")
	if !ok {
		return append([]byte(nil), raw...)
	}
	encoded, err := json.Marshal(struct {
		Object      string `json:"object"`
		InputTokens int64  `json:"input_tokens"`
	}{Object: "response.input_tokens", InputTokens: count})
	if err != nil {
		return append([]byte(nil), raw...)
	}
	return encoded
}

const antigravityExecutionTransportCacheCapacity = 8192

type antigravityExecutionTransportKey struct {
	credential string
	baseURL    string
	proxyURL   string
}

var antigravityExecutionTransports = helps.NewTransportCache[antigravityExecutionTransportKey](
	antigravityExecutionTransportCacheCapacity,
)

type antigravityExecutionContext struct{ context.Context }

func (ctx antigravityExecutionContext) Value(key any) any {
	if key == "gin" {
		return nil
	}
	return ctx.Context.Value(key)
}

func (executor *antigravityHTTPExecutor) executionContext(
	ctx context.Context,
	credentialID string,
	accountID string,
	baseURL string,
	proxyURL string,
	observation *executionObservation,
) (context.Context, error) {
	ctx = antigravityExecutionContext{Context: ctx}
	credentialScope := strings.TrimSpace(credentialID)
	if credentialScope == "" {
		credentialScope = strings.TrimSpace(accountID)
	}
	if credentialScope == "" {
		credentialScope = "anonymous"
	}
	key := antigravityExecutionTransportKey{
		credential: credentialScope,
		baseURL:    baseURL,
		proxyURL:   strings.TrimSpace(proxyURL),
	}
	transport, err := antigravityExecutionTransports.Get(key, func() (*http.Transport, error) {
		transport, _, proxyErr := proxyutil.BuildHTTPTransport(proxyURL)
		if proxyErr != nil {
			return nil, proxyErr
		}
		if transport == nil {
			base, ok := http.DefaultTransport.(*http.Transport)
			if !ok || base == nil {
				base = &http.Transport{}
			}
			transport = base.Clone()
		}
		transport.ForceAttemptHTTP2 = false
		transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		} else {
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		}
		transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
		if transport.MaxIdleConnsPerHost >= 0 && transport.MaxIdleConnsPerHost < 100 {
			transport.MaxIdleConnsPerHost = 100
		}
		if transport.MaxIdleConns > 0 && transport.MaxIdleConns < transport.MaxIdleConnsPerHost {
			transport.MaxIdleConns = transport.MaxIdleConnsPerHost
		}
		if transport.IdleConnTimeout > 0 && transport.IdleConnTimeout < 10*time.Minute {
			transport.IdleConnTimeout = 10 * time.Minute
		}
		return transport, nil
	})
	if err != nil {
		return nil, fmt.Errorf("prepare Antigravity execution transport: %w", err)
	}
	var base http.RoundTripper = transport
	if _, host, prefix := splitAntigravityBaseURL(baseURL); prefix != "" {
		base = antigravityPathPrefixRoundTripper{base: transport, host: host, prefix: prefix}
	}
	return context.WithValue(ctx, "cliproxy.roundtripper", noRedirectRoundTripper{
		base: base, observation: observation,
	}), nil
}

// splitAntigravityBaseURL 拆出 CPA 可接受的 scheme://host、请求 host 与路径前缀。
// CPA 会丢弃带路径的 base_url 并回落官方端点，因此前缀由执行 transport 补回。
func splitAntigravityBaseURL(baseURL string) (origin, host, prefix string) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return baseURL, "", ""
	}
	// 经 url.URL 重新编码，保留 IPv6 区域标识的 %25 转义。
	origin = (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host}).String()
	return origin, parsed.Host, strings.TrimRight(parsed.EscapedPath(), "/")
}

// antigravityPathPrefixRoundTripper 只为发往代理根 host 的请求补上路径前缀。
type antigravityPathPrefixRoundTripper struct {
	base   http.RoundTripper
	host   string
	prefix string
}

func (t antigravityPathPrefixRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != t.host {
		return t.base.RoundTrip(req)
	}
	rawPath := t.prefix + req.URL.EscapedPath()
	path, err := url.PathUnescape(rawPath)
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	req = req.Clone(req.Context())
	req.URL.Path, req.URL.RawPath = path, rawPath
	return t.base.RoundTrip(req)
}

func normalizeAntigravityExecutionError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	status := 0
	var statusError interface {
		error
		StatusCode() int
	}
	if errors.As(err, &statusError) && statusError != nil {
		status = statusError.StatusCode()
	}
	if status == 0 {
		return err
	}
	retryAfter := time.Duration(0)
	var retry interface{ RetryAfter() *time.Duration }
	if errors.As(err, &retry) && retry != nil {
		if value := retry.RetryAfter(); value != nil && *value > 0 {
			retryAfter = *value
		}
	}
	typeValue, codeValue := antigravityExecutionErrorFields(status, []byte(statusError.Error()))
	return &AntigravityExecutionError{
		status: status, typeValue: typeValue, codeValue: codeValue, retryAfter: retryAfter,
		requestScoped: status >= http.StatusBadRequest && status < http.StatusInternalServerError &&
			status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusTooManyRequests,
		summary: antigravityExecutionSummary(status, typeValue, codeValue),
	}
}

func antigravityExecutionErrorFields(status int, raw []byte) (string, string) {
	defer clear(raw)
	var payload struct {
		Error struct {
			Status  string `json:"status"`
			Message string `json:"message"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return "", ""
	}
	code := ""
	for _, detail := range payload.Error.Details {
		reason := boundedAntigravityErrorScalar(detail.Reason)
		if AntigravityCreditBalanceExhausted(status, reason) {
			code = reason
			break
		}
		if code == "" {
			code = reason
		}
	}
	return boundedAntigravityErrorScalar(payload.Error.Status), code
}

func boundedAntigravityErrorScalar(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 128 || !utf8.ValidString(value) || strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	return value
}

// AntigravityCreditBalanceExhausted 与 CPA 的显式余额耗尽原因保持一致。
func AntigravityCreditBalanceExhausted(status int, reason string) bool {
	if status != http.StatusTooManyRequests {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "INSUFFICIENT_G1_CREDITS_BALANCE", "PREPAID_BALANCE_EXHAUSTED", "PREPAID_BALANCE_EXCEEDED",
		"INSUFFICIENT_CREDITS", "CREDITS_EXHAUSTED":
		return true
	default:
		return false
	}
}

func antigravityExecutionSummary(status int, typeValue, codeValue string) string {
	switch {
	case status == http.StatusUnauthorized:
		return "Antigravity authorization was rejected"
	case status == http.StatusForbidden:
		return "Antigravity access was denied"
	case AntigravityCreditBalanceExhausted(status, codeValue):
		return "Antigravity Google One AI credits are unavailable"
	case status == http.StatusTooManyRequests:
		return "Antigravity upstream rate limit was reached"
	case status >= http.StatusInternalServerError:
		return "Antigravity upstream service failed"
	case typeValue != "":
		return fmt.Sprintf("Antigravity upstream request failed: %s", typeValue)
	default:
		return fmt.Sprintf("Antigravity upstream request failed with status %d", status)
	}
}

var _ AntigravityHTTPExecutor = (*antigravityHTTPExecutor)(nil)
var _ cliproxyexecutor.RequestScopedError = (*AntigravityExecutionError)(nil)
var _ cliproxyexecutor.StatusError = (*AntigravityExecutionError)(nil)

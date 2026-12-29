package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"gpt-load/internal/accessquota"
	"gpt-load/internal/channel"
	"gpt-load/internal/codexrecovery"
	"gpt-load/internal/dialect"
	"gpt-load/internal/platform/config"
	"gpt-load/internal/pricing"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
	"gpt-load/internal/telemetry"
	"gpt-load/internal/usage"
)

var exhaustedQuotaRules = []accessquota.Rule{{
	ID: 401, Revision: 1, Kind: accessquota.KindTotal, LimitNanoUSD: 100,
}}

// exhaustAccessQuota 让访问密钥 1 的总额度刚好用尽，返回运行时供核对免费请求没有记账。
func exhaustAccessQuota(t *testing.T, handler *Handler) *accessquota.Runtime {
	t.Helper()
	runtime := accessquota.NewRuntime()
	if err := runtime.Reconcile(map[uint][]accessquota.Rule{1: exhaustedQuotaRules}); err != nil {
		t.Fatal(err)
	}
	ticket, decision := runtime.Admit(1, handler.now())
	if !decision.Allowed {
		t.Fatalf("Admit() = %#v", decision)
	}
	runtime.Complete(ticket, 100)
	handler.accessQuota = runtime
	return runtime
}

func gatewayPriceRule(channelID channel.ID, model string, nanoUSD int64) pricing.Rule {
	price := pricing.Price{NanoUSDPerMillion: pricing.NanoUSD(nanoUSD), Set: true}
	return pricing.Rule{
		Identity: pricing.Identity{ChannelID: string(channelID), ModelID: model},
		Prices:   pricing.Prices{Input: price, Output: price},
	}
}

func setGatewayPriceRules(t *testing.T, handler *Handler, rules ...pricing.Rule) {
	t.Helper()
	table, err := pricing.NewTable(rules)
	if err != nil {
		t.Fatal(err)
	}
	handler.priceTables = &mutableGatewayPriceTableProvider{table: table}
}

func sendQuotaRequest(engine *gin.Engine, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer gl-client")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func assertAccessQuotaRejection(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	var body accessKeyCostLimitErrorBody
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode quota rejection: %v; body=%s", err, response.Body.String())
	}
	if response.Code != http.StatusTooManyRequests || body.Code != reasonAccessKeyCostLimitExceeded.Code ||
		body.Error.Type != "usage_limit_reached" || len(body.Data.BlockingRules) != 1 ||
		body.Data.BlockingRules[0].ID != exhaustedQuotaRules[0].ID {
		t.Fatalf("quota rejection = %d %s", response.Code, response.Body.String())
	}
}

func freeQuotaUpstreamResult() UpstreamResult {
	return UpstreamResult{
		StatusCode: http.StatusOK, Header: make(http.Header), Body: []byte(`{"ok":true}`), RequestWritten: true,
		Usage: usage.Result{State: usage.StateComplete, Tokens: usage.Tokens{UncachedInput: 1_000_000, Output: 1_000_000}},
	}
}

func TestHandlerAllowsOnlyExplicitlyFreeModelsAfterCostLimitExhausted(t *testing.T) {
	free := gatewayPriceRule(channel.OpenAI, "gpt-4o", 0)
	paid := gatewayPriceRule(channel.OpenAI, "gpt-4o", 1_000_000)
	paidFast := free
	paidFast.ModeSchedules = map[pricing.Mode]pricing.Schedule{pricing.ModeFast: {Prices: paid.Prices}}
	for _, test := range []struct {
		name            string
		rules           []pricing.Rule
		groupMultiplier string
		keyMultiplier   string
		overrides       []any
		body            string
		allowed         bool
	}{
		{name: "free model", rules: []pricing.Rule{free}, allowed: true},
		{name: "unpriced model"},
		{name: "paid model", rules: []pricing.Rule{paid}},
		{name: "paid fast mode not requested", rules: []pricing.Rule{paidFast}, allowed: true},
		{name: "paid fast mode requested", rules: []pricing.Rule{paidFast},
			body: `{"model":"gpt-4o","service_tier":"priority"}`},
		{name: "paid fast mode set by group override", rules: []pricing.Rule{paidFast},
			overrides: []any{map[string]any{"set": map[string]any{"service_tier": "priority"}}}},
		{name: "zero group multiplier", rules: []pricing.Rule{paid}, groupMultiplier: "0", allowed: true},
		{name: "zero access key multiplier", rules: []pricing.Rule{paid}, keyMultiplier: "0", allowed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			forwarder := &scriptedForwarder{results: []UpstreamResult{freeQuotaUpstreamResult()}}
			engine, handler, manager, _ := newRequestLogHandlerTestRuntime(
				t, forwarder, &recordingAccessKeyRPMLimiter{}, &recordingRequestLogSink{}, "sk-first",
			)
			runtime := exhaustAccessQuota(t, handler)
			setGatewayPriceRules(t, handler, test.rules...)
			input := gatewayAccessQuotaCompileInput(handler, exhaustedQuotaRules)
			multiplier := func(value string) string {
				if value == "" {
					return "1"
				}
				return value
			}
			setGatewayPriceMultipliers(t, &input, multiplier(test.groupMultiplier), multiplier(test.keyMultiplier))
			if test.overrides != nil {
				input.Groups[0].Settings = config.Settings{state.SettingParameterOverrides: test.overrides}
			}
			if _, err := manager.Publish(input); err != nil {
				t.Fatal(err)
			}
			body := test.body
			if body == "" {
				body = `{"model":"gpt-4o"}`
			}

			response := sendQuotaRequest(engine, "/v1/chat/completions", body)

			if test.allowed {
				if response.Code != http.StatusOK || len(forwarder.inputs) != 1 {
					t.Fatalf("free response/attempts = %d/%d, want 200/1; body=%s",
						response.Code, len(forwarder.inputs), response.Body.String())
				}
			} else {
				assertAccessQuotaRejection(t, response)
				if len(forwarder.inputs) != 0 {
					t.Fatalf("rejected request reached upstream %d times", len(forwarder.inputs))
				}
			}
			if used := runtime.Snapshot(1, handler.now()).Rules[0].UsedNanoUSD; used != 100 {
				t.Fatalf("exhausted quota usage = %d, want 100", used)
			}
		})
	}
}

func TestHandlerUsesOnlyFreeTargetsAfterCostLimitExhausted(t *testing.T) {
	forwarder := &scriptedForwarder{results: []UpstreamResult{
		freeQuotaUpstreamResult(), freeQuotaUpstreamResult(), freeQuotaUpstreamResult(), freeQuotaUpstreamResult(),
		{
			StatusCode: http.StatusTooManyRequests, Header: make(http.Header), RequestWritten: true,
			Body:               []byte(`{"error":{"type":"rate_limit_error"}}`),
			ClassificationBody: []byte(`{"error":{"type":"rate_limit_error"}}`),
		},
	}}
	engine, handler, manager, registry := newRequestLogHandlerTestRuntime(
		t, forwarder, &recordingAccessKeyRPMLimiter{}, &recordingRequestLogSink{}, "sk-paid", "sk-mixed",
	)
	publishPaidAndMixedQuotaGroups(t, handler, manager, registry)
	exhaustAccessQuota(t, handler)

	for range 4 {
		if response := sendQuotaRequest(engine, "/v1/chat/completions", `{"model":"gpt-4o"}`); response.Code != http.StatusOK {
			t.Fatalf("free response = %d %s", response.Code, response.Body.String())
		}
	}
	// 免费候选失败后返回它的错误，不能换到收费候选。
	response := sendQuotaRequest(engine, "/v1/chat/completions", `{"model":"gpt-4o"}`)
	if response.Code != http.StatusTooManyRequests || !strings.Contains(response.Body.String(), "rate_limit_error") {
		t.Fatalf("failed free response = %d %s", response.Code, response.Body.String())
	}
	if len(forwarder.inputs) != 5 {
		t.Fatalf("attempts = %d, want 5", len(forwarder.inputs))
	}
	for index, input := range forwarder.inputs {
		if input.Group.ID != 2 || input.UpstreamModelID != "free" {
			t.Fatalf("attempt %d used group %d model %q, want the free target", index+1, input.Group.ID, input.UpstreamModelID)
		}
	}
	// 免费候选只是在冷却，应提示稍后重试，而不是额度用尽。
	response = sendQuotaRequest(engine, "/v1/chat/completions", `{"model":"gpt-4o"}`)
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") == "" ||
		!strings.Contains(response.Body.String(), `"code":"upstream_rate_limited"`) {
		t.Fatalf("cooling free response = %d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
}

func TestHandlerRejectsPaidContinuationAfterCostLimitExhausted(t *testing.T) {
	forwarder := &scriptedForwarder{}
	engine, handler, manager, registry := newRequestLogHandlerTestRuntime(
		t, forwarder, &recordingAccessKeyRPMLimiter{}, &recordingRequestLogSink{}, "sk-paid", "sk-mixed",
	)
	handler.dialects = dialect.NewSet(dialect.NewOpenAIResponses())
	publishPaidAndMixedQuotaGroups(t, handler, manager, registry)
	exhaustAccessQuota(t, handler)
	if !handler.responseBindings.Record(1, "resp-paid", state.CredentialRef{ID: 1, GroupID: 1, IdentityGeneration: 1}) {
		t.Fatal("cannot store response binding")
	}

	// 续接固定在收费账号上，其他分组有免费候选也不能换过去。
	response := sendQuotaRequest(engine, "/v1/responses", `{"model":"gpt-4o","previous_response_id":"resp-paid","input":"hi"}`)

	assertAccessQuotaRejection(t, response)
	if len(forwarder.inputs) != 0 {
		t.Fatalf("rejected continuation reached upstream %d times", len(forwarder.inputs))
	}
}

// publishPaidAndMixedQuotaGroups 让分组 1 只有收费模型，分组 2 用同一个名称同时提供免费和收费模型。
func publishPaidAndMixedQuotaGroups(
	t *testing.T,
	handler *Handler,
	manager *state.Manager,
	registry *state.CredentialRegistry,
) {
	t.Helper()
	entries, err := registry.SnapshotGroupCredentialEntriesExact(1, []uint{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	entries[1].GroupID = 2
	if err := registry.ReplaceCredentials(entries); err != nil {
		t.Fatal(err)
	}
	input := gatewayAccessQuotaCompileInput(handler, exhaustedQuotaRules)
	input.Groups[0].Models = []state.ModelConfig{{ID: "paid", Alias: "gpt-4o"}}
	mixed := input.Groups[0]
	mixed.ID, mixed.Name = 2, "mixed"
	mixed.Models = []state.ModelConfig{{ID: "free", Alias: "gpt-4o"}, {ID: "paid", Alias: "gpt-4o"}}
	input.Groups = append(input.Groups, mixed)
	input.Credentials = append(input.Credentials, state.CredentialConfig{
		ID: 2, GroupID: 2, Version: 1, IdentityGeneration: 2, Fingerprint: "credential-2", Status: state.CredentialStatusActive,
	})
	if _, err := manager.Publish(input); err != nil {
		t.Fatal(err)
	}
	setGatewayPriceRules(t, handler,
		gatewayPriceRule(channel.OpenAI, "free", 0),
		gatewayPriceRule(channel.OpenAI, "paid", 1_000_000),
	)
}

func TestHandlerChecksAdvisorPriceAfterCostLimitExhausted(t *testing.T) {
	for _, test := range []struct {
		name         string
		advisorPrice int64
		overridden   bool
		allowed      bool
	}{
		{name: "free advisor", allowed: true},
		{name: "paid advisor", advisorPrice: 1_000_000},
		{name: "free advisor added by group override", overridden: true, allowed: true},
		{name: "paid advisor added by group override", advisorPrice: 1_000_000, overridden: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			forwarder := &scriptedForwarder{results: []UpstreamResult{freeQuotaUpstreamResult()}}
			engine, handler, manager, _ := newRequestLogHandlerTestRuntime(
				t, forwarder, &recordingAccessKeyRPMLimiter{}, &recordingRequestLogSink{}, "sk-first",
			)
			handler.dialects = dialect.NewSet(dialect.NewAnthropic())
			exhaustAccessQuota(t, handler)
			setGatewayPriceRules(t, handler,
				gatewayPriceRule(channel.Anthropic, "claude-haiku-4-5", 0),
				gatewayPriceRule(channel.Anthropic, "claude-sonnet-5-5", test.advisorPrice),
			)
			input := gatewayAccessQuotaCompileInput(handler, exhaustedQuotaRules)
			input.Groups[0].ChannelID = channel.Anthropic
			input.Groups[0].Models = []state.ModelConfig{{ID: "claude-haiku-4-5"}, {ID: "claude-sonnet-5-5"}}
			body := map[string]any{
				"model": "claude-haiku-4-5", "max_tokens": 16,
				"messages": []any{map[string]any{"role": "user", "content": "ping"}},
			}
			tools := []any{map[string]any{"type": "advisor_20260301", "name": "advisor", "model": "claude-sonnet-5-5"}}
			if test.overridden {
				input.Groups[0].Settings = config.Settings{state.SettingParameterOverrides: []any{
					map[string]any{"set": map[string]any{"tools": tools}},
				}}
			} else {
				body["tools"] = tools
			}
			if _, err := manager.Publish(input); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}

			response := sendQuotaRequest(engine, "/v1/messages", string(encoded))

			if test.allowed {
				if response.Code != http.StatusOK || len(forwarder.inputs) != 1 ||
					!strings.Contains(string(forwarder.inputs[0].Request.Body), "claude-sonnet-5-5") {
					t.Fatalf("free advisor response/attempts = %d/%d; body=%s",
						response.Code, len(forwarder.inputs), response.Body.String())
				}
				return
			}
			assertAccessQuotaRejection(t, response)
			if len(forwarder.inputs) != 0 {
				t.Fatalf("paid advisor reached upstream %d times", len(forwarder.inputs))
			}
		})
	}
}

func TestHandlerChecksOverriddenAdvisorAfterRejectedHistoryRemoved(t *testing.T) {
	forwarder := &scriptedForwarder{results: []UpstreamResult{freeQuotaUpstreamResult()}}
	engine, handler, manager, _ := newRequestLogHandlerTestRuntime(
		t, forwarder, &recordingAccessKeyRPMLimiter{}, &recordingRequestLogSink{}, "sk-first",
	)
	handler.dialects = dialect.NewSet(dialect.NewOpenAIResponses())
	exhaustAccessQuota(t, handler)
	setGatewayPriceRules(t, handler,
		gatewayPriceRule(channel.OpenAI, "gpt-4o", 0),
		gatewayPriceRule(channel.OpenAI, "paid-advisor", 1_000_000),
	)
	input := gatewayAccessQuotaCompileInput(handler, exhaustedQuotaRules)
	input.Groups[0].Settings = config.Settings{state.SettingParameterOverrides: []any{
		map[string]any{"set": map[string]any{"tools": []any{
			map[string]any{"type": "advisor_20260301", "name": "advisor", "model": "paid-advisor"},
		}}},
	}}
	if _, err := manager.Publish(input); err != nil {
		t.Fatal(err)
	}
	// 该会话的历史密文曾被上游拒绝，外发前会清理并重建请求体，不能因此漏掉覆盖加入的 advisor。
	session := handler.invalidLineageKey(1, protocol.OpenAIResponses, dialect.RequestMetadata{PromptCacheKey: "session"})
	handler.invalidLineage.Mark(
		codexrecovery.InvalidLineageKey(1, 1, session),
		[]string{codexrecovery.EncryptedContentDigest("rejected")},
		handler.invalidLineageNow(),
	)

	response := sendQuotaRequest(engine, "/v1/responses", `{"model":"gpt-4o","prompt_cache_key":"session","input":[`+
		`{"type":"reasoning","summary":[],"encrypted_content":"rejected"},{"type":"message","role":"user","content":"hi"}]}`)

	assertAccessQuotaRejection(t, response)
	if len(forwarder.inputs) != 0 {
		t.Fatalf("paid advisor reached upstream %d times", len(forwarder.inputs))
	}
}

func TestRequestAuditCallStaysBlockedAfterCostLimitExhausted(t *testing.T) {
	forwarder := &scriptedForwarder{results: []UpstreamResult{auditReply(auditPass), auditReply(`{"choices":[]}`)}}
	handler, engine := auditEngine(t, forwarder)
	sink := &recordingRequestLogSink{}
	handler.requestLogSink = sink
	setGatewayPriceRules(t, handler, gatewayPriceRule(channel.OpenAI, "gpt-4o", 0))
	exhaustAccessQuota(t, handler)

	// 业务模型免费，但审查调用本身会产生费用；不能跳过审查，也不能超额调用。
	response := sendAuditRequest(engine, `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}`)

	assertAccessQuotaRejection(t, response)
	if len(forwarder.inputs) != 0 {
		t.Fatalf("exhausted audit reached upstream %d times", len(forwarder.inputs))
	}
	// 审查没有执行，日志不能显示为通过。
	audit := sink.snapshot()[0].RequestAudit
	if audit == nil || audit.Status != "incomplete" || audit.Reason != reasonAccessKeyCostLimitExceeded.Code {
		t.Fatalf("exhausted audit log = %+v", audit)
	}
}

func TestWebsocketAllowsOnlyExplicitlyFreeModelAfterCostLimitExhausted(t *testing.T) {
	upstream := websocketSettingsUpstream(t, false)
	handler, engine, _ := websocketTestHandler(t, upstream.URL+"/v1", channel.OpenAI)
	runtime := exhaustAccessQuota(t, handler)
	setGatewayPriceRules(t, handler, gatewayPriceRule(channel.OpenAI, "upstream", 0))
	server := httptest.NewServer(engine)
	defer server.Close()
	conn := dialGatewayWebsocket(t, server.URL)
	send := func() (event struct {
		Type  string                        `json:"type"`
		Error accessKeyCostLimitClientError `json:"error"`
		Data  accessKeyCostLimitErrorData   `json:"data"`
	}) {
		t.Helper()
		if err := conn.WriteJSON(map[string]any{"type": "response.create", "model": "public", "input": "test"}); err != nil {
			t.Fatal(err)
		}
		if err := conn.ReadJSON(&event); err != nil {
			t.Fatal(err)
		}
		return event
	}

	if event := send(); event.Type != "response.completed" {
		t.Fatalf("free turn = %+v", event)
	}
	if used := runtime.Snapshot(1, handler.now()).Rules[0].UsedNanoUSD; used != 100 {
		t.Fatalf("exhausted quota usage = %d, want 100", used)
	}

	// 同一连接改价后，绑定的账号不再免费，后续轮次恢复按额度拒绝。
	setGatewayPriceRules(t, handler, gatewayPriceRule(channel.OpenAI, "upstream", 1_000_000))
	if event := send(); event.Error.Code != reasonAccessKeyCostLimitExceeded.Code ||
		event.Error.Type != "usage_limit_reached" || len(event.Data.BlockingRules) != 1 {
		t.Fatalf("paid turn = %+v", event)
	}
}

// repricingTableProvider 从第 paidFrom 次读取起返回收费价格表，模拟请求处理途中改价。
type repricingTableProvider struct {
	mu         sync.Mutex
	free, paid *pricing.Table
	paidFrom   int
	loads      int
}

func (provider *repricingTableProvider) Load() *pricing.Table {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	provider.loads++
	if provider.loads >= provider.paidFrom {
		return provider.paid
	}
	return provider.free
}

func (provider *repricingTableProvider) repriced() bool {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	return provider.loads >= provider.paidFrom
}

func TestFreeRequestIsBilledAtAdmittedPriceAfterCostLimitExhausted(t *testing.T) {
	priceTable := func(nanoUSD int64) *pricing.Table {
		t.Helper()
		table, err := pricing.NewTable([]pricing.Rule{gatewayPriceRule(channel.OpenAI, "upstream", nanoUSD)})
		if err != nil {
			t.Fatal(err)
		}
		return table
	}
	free, paid := priceTable(0), priceTable(1_000_000)
	for _, test := range []struct {
		name string
		send func(*testing.T, *repricingTableProvider) telemetry.RequestEvent
	}{
		{name: "http", send: func(t *testing.T, prices *repricingTableProvider) telemetry.RequestEvent {
			sink := &recordingRequestLogSink{}
			forwarder := &scriptedForwarder{results: []UpstreamResult{freeQuotaUpstreamResult()}}
			engine, handler, manager, _ := newRequestLogHandlerTestRuntime(
				t, forwarder, &recordingAccessKeyRPMLimiter{}, sink, "sk-first",
			)
			exhaustAccessQuota(t, handler)
			handler.priceTables = prices
			input := gatewayAccessQuotaCompileInput(handler, exhaustedQuotaRules)
			input.Groups[0].Models = []state.ModelConfig{{ID: "upstream", Alias: "public"}}
			if _, err := manager.Publish(input); err != nil {
				t.Fatal(err)
			}
			sendQuotaRequest(engine, "/v1/chat/completions", `{"model":"public"}`)
			return sink.snapshot()[0]
		}},
		{name: "websocket", send: func(t *testing.T, prices *repricingTableProvider) telemetry.RequestEvent {
			upstream := websocketSettingsUpstream(t, false)
			handler, engine, _ := websocketTestHandler(t, upstream.URL+"/v1", channel.OpenAI)
			sink := &recordingRequestLogSink{}
			handler.requestLogSink = sink
			exhaustAccessQuota(t, handler)
			handler.priceTables = prices
			server := httptest.NewServer(engine)
			t.Cleanup(server.Close)
			conn := dialGatewayWebsocket(t, server.URL)
			if err := conn.WriteJSON(map[string]any{"type": "response.create", "model": "public", "input": "test"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := conn.ReadMessage(); err != nil {
				t.Fatal(err)
			}
			return waitWebsocketLogs(t, sink, 1)[0]
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			// 让改价依次落在每次读取价格表的位置，直到整个请求都没有遇到改价。
			for paidFrom := 1; ; paidFrom++ {
				prices := &repricingTableProvider{free: free, paid: paid, paidFrom: paidFrom}
				event := test.send(t, prices)
				if cost := event.Usage.Pricing.EstimatedCostNanoUSD; cost != 0 {
					t.Fatalf("price change at load %d billed %d nano USD without quota", paidFrom, cost)
				}
				if !prices.repriced() {
					if event.Status != telemetry.RequestStatusSuccess {
						t.Fatalf("free request status = %q, want success", event.Status)
					}
					return
				}
			}
		})
	}
}

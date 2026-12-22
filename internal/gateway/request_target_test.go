package gateway

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	"gpt-load/internal/protocol"
	"gpt-load/internal/state"
)

const (
	groupHeader      = "X-GPTLoad-Group-ID"
	credentialHeader = "X-GPTLoad-Credential-ID"
)

func postTarget(engine http.Handler, path, body string, headers http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer gl-client")
	for name, values := range headers {
		req.Header[http.CanonicalHeaderKey(name)] = values
	}
	res := httptest.NewRecorder()
	engine.ServeHTTP(res, req)
	return res
}

func TestRequestTargetSelectsCredentialAndStripsHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-two" || r.Header.Values(groupHeader) != nil || r.Header.Values(credentialHeader) != nil {
			t.Error("wrong credential or leaked target headers")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(storedResponse("resp_target").Body)
	}))
	defer upstream.Close()
	h, engine, _ := newContinuationFixture(t, newTestExecutionForwarder(t))
	setContinuationChannel(t, h, channel.OpenAI, upstream.URL)
	res := postTarget(engine, "/v1/responses", `{"model":"gpt-4o","input":"first","store":true}`, http.Header{groupHeader: {"1"}, credentialHeader: {"2"}})
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body)
	}
	res = postTarget(engine, "/v1/responses", `{"model":"gpt-4o","input":"next","previous_response_id":"resp_target"}`, http.Header{credentialHeader: {"1"}})
	assertGatewayReasonTest(t, res, http.StatusConflict, "request_target_conflict")
}

func TestRequestTargetLimitsRetries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers http.Header
		want    []uint
	}{
		{"automatic", nil, []uint{1, 2, 3}},
		{"group failover", http.Header{groupHeader: {"2"}}, []uint{2, 3}},
		{"credential only", http.Header{credentialHeader: {"3"}}, []uint{3}},
		{"different group", http.Header{groupHeader: {"1"}, credentialHeader: {"2"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := customGatewayFailure(http.StatusUnauthorized)
			forwarder := &scriptedForwarder{results: []UpstreamResult{failure, failure, failure}}
			engine, _ := newDialectGatewayEngineWithForwarder(t, protocol.OpenAICompletions, "gpt-4o", dialect.NewSet(dialect.NewOpenAI()), forwarder,
				dialectGatewayGroup{id: 1, name: "first", channelID: channel.OpenAI, apiKeys: []string{"one"}},
				dialectGatewayGroup{id: 2, name: "second", channelID: channel.OpenAI, apiKeys: []string{"two", "three"}})
			res := postTarget(engine, "/v1/chat/completions", `{"model":"gpt-4o"}`, tc.headers)
			var got []uint
			for _, input := range forwarder.inputs {
				got = append(got, input.Credential.ID)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("attempts=%v want=%v body=%s", got, tc.want, res.Body)
			}
			if len(tc.want) == 0 {
				assertGatewayReasonTest(t, res, http.StatusServiceUnavailable, "no_available_candidate")
			}
		})
	}
}

func TestRequestTargetRejectsUnavailableTargets(t *testing.T) {
	forwarder := &scriptedForwarder{}
	h, manager, registry := newHandlerForTest(t, forwarder, "one", "two")
	configureAutoModelTest(t, h, manager, state.FilterSet{})
	engine := newAffinityTestEngine(t, h)
	post := func(headers http.Header) *httptest.ResponseRecorder {
		return postTarget(engine, "/v1/chat/completions", `{"model":"gpt-4o"}`, headers)
	}
	for _, headers := range []http.Header{{groupHeader: {"0"}}, {credentialHeader: {"1", "2"}}} {
		assertGatewayReasonTest(t, post(headers), http.StatusBadRequest, "invalid_request_target")
	}
	unknown := http.Header{credentialHeader: {"99"}}
	assertGatewayReasonTest(t, post(unknown), http.StatusServiceUnavailable, "no_available_candidate")
	auto := postTarget(engine, "/v1/chat/completions", `{"model":"auto-probe","messages":[{"role":"user","content":"test"}]}`, unknown)
	assertGatewayReasonTest(t, auto, http.StatusForbidden, "auto_model_target_forbidden")

	registry.SetCooldown(1, time.Now().Add(time.Hour))
	assertGatewayReasonTest(t, post(http.Header{credentialHeader: {"1"}}), http.StatusTooManyRequests, "upstream_rate_limited")

	// gpt-4o 和凭据 2 都在分组 1，指定任一目标都不能突破密钥的分组限制。
	configureAutoModelTest(t, h, manager, state.FilterSet{Groups: map[uint]struct{}{2: {}}})
	for _, headers := range []http.Header{{groupHeader: {"1"}}, {credentialHeader: {"2"}}} {
		assertGatewayReasonTest(t, post(headers), http.StatusServiceUnavailable, "no_available_candidate")
	}
	if len(forwarder.inputs) != 0 {
		t.Fatal("invalid or unauthorized target reached upstream")
	}
}

func TestRequestTargetResponsesWebsocket(t *testing.T) {
	observed := &encryptedRecoveryBodies{}
	upstream := websocketContextRecoveryUpstream(t, observed, false, func(string, string) string { return "" })
	h, engine, input := websocketTestHandler(t, upstream.URL, channel.OpenAI)
	addWebsocketErrorBackup(t, h, input)
	server := httptest.NewServer(engine)
	defer server.Close()

	conn := dialGatewayWebsocketWithHeaders(t, server.URL, http.Header{groupHeader: {"2"}})
	for range 2 {
		reply := websocketContextRecoveryExchange(t, conn, `{"type":"response.create","model":"public","input":"hello"}`)
		if !strings.Contains(reply, "response.completed") {
			t.Fatalf("targeted turn failed: %s", reply)
		}
	}
	_ = conn.Close()
	other := dialGatewayWebsocketWithHeaders(t, server.URL, http.Header{credentialHeader: {"1"}})
	reply := websocketContextRecoveryExchange(t, other, `{"type":"response.create","model":"public","input":"next","previous_response_id":"resp_1"}`)
	keys, _ := observed.snapshot()
	if !strings.Contains(reply, "request_target_conflict") || !slices.Equal(keys, []string{"Bearer fixture-key-two", "Bearer fixture-key-two"}) {
		t.Fatalf("unexpected continuation or upstream selection: reply=%s turns=%d", reply, len(keys))
	}
}

func assertTargetHandshakeRejected(t *testing.T, engine http.Handler, path, credential string, status int) {
	t.Helper()
	server := httptest.NewServer(engine)
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + path
	headers := http.Header{"Authorization": {"Bearer gl-client"}, credentialHeader: {credential}}
	conn, res, err := websocket.DefaultDialer.Dial(url, headers)
	if conn != nil {
		_ = conn.Close()
	}
	if res != nil {
		defer res.Body.Close()
	}
	if err != websocket.ErrBadHandshake || res == nil || res.StatusCode != status {
		t.Fatalf("expected HTTP %d, got response=%v err=%v", status, res, err)
	}
}

func TestRequestTargetCodexLiveBinding(t *testing.T) {
	fake := &liveFakeOpener{}
	h, engine, _, _, _ := liveGatewayFixture(t, fake)
	setLiveGroupMode(h, 2, state.CodexLiveDirect)
	_, offer := liveClientOffer(t)
	res := postTarget(engine, "/v1/live", offer, http.Header{"Content-Type": {"application/sdp"}, groupHeader: {"2"}})
	if res.Code != http.StatusCreated || !slices.Equal(fake.attempted, []uint{2}) {
		t.Fatalf("create status=%d attempts=%v", res.Code, fake.attempted)
	}

	location := res.Header().Get("Location")
	assertTargetHandshakeRejected(t, engine, location, "1", http.StatusConflict)
	hangup := location + "/hangup"
	assertGatewayReasonTest(t, postTarget(engine, hangup, "", http.Header{groupHeader: {"1"}}), http.StatusConflict, "request_target_conflict")
	if res := postTarget(engine, hangup, "", http.Header{groupHeader: {"2"}}); res.Code != http.StatusNoContent {
		t.Fatalf("matching hangup status=%d body=%s", res.Code, res.Body)
	}
}

func TestRequestTargetMistralRealtimeHandshake(t *testing.T) {
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-key-two" || r.Header.Values(credentialHeader) != nil {
			t.Error("wrong credential or leaked target header")
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()
	h, engine, input := websocketTestHandler(t, upstream.URL+"/v1", channel.Mistral)
	addWebsocketErrorBackup(t, h, input)
	assertTargetHandshakeRejected(t, engine, "/v1/audio/transcriptions/realtime?model=public", "2", http.StatusTooManyRequests)
	if attempts.Load() != 1 {
		t.Fatalf("upstream handshake attempts=%d, want 1", attempts.Load())
	}
}

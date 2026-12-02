package bifrost

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"

	"gpt-load/internal/channel"
	"gpt-load/internal/execution"
	"gpt-load/internal/outboundproxy"
	"gpt-load/internal/protocol"
	"gpt-load/internal/provideradapter"
	"gpt-load/internal/testutil/httpsproxytest"
)

func TestEffectiveProviderConfigMapsCustomAttemptProxy(t *testing.T) {
	t.Parallel()

	registry := channel.NewRegistry()
	resolved, err := registry.Resolve(channel.OpenAI, nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		endpoint string
		wantType schemas.ProxyType
		wantURL  string
	}{
		{
			name: "http", endpoint: "http://user:password@proxy.example.com:8080",
			wantType: schemas.HTTPProxy, wantURL: "http://proxy.example.com:8080",
		},
		{
			name: "http default port", endpoint: "http://user:password@proxy.example.com",
			wantType: schemas.HTTPProxy, wantURL: "http://proxy.example.com:80",
		},
		{
			name: "https default port", endpoint: "https://user:password@proxy.example.com",
			wantType: schemas.HTTPProxy, wantURL: "https://proxy.example.com",
		},
		{
			name: "socks5", endpoint: "socks5://user:password@proxy.example.com:1080",
			wantType: schemas.Socks5Proxy, wantURL: "socks5://proxy.example.com:1080",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec := execution.AttemptSpec{Proxy: outboundproxy.Effective{
				Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: test.endpoint},
				Source: outboundproxy.SourceCredential,
			}}
			config, err := buildEffectiveProviderConfigForAttempt(resolved, spec, true)
			if err != nil {
				t.Fatalf("buildEffectiveProviderConfigForAttempt() error = %v", err)
			}
			proxy := config.providerConfig.ProxyConfig
			if proxy == nil || proxy.Type != test.wantType || proxy.URL.GetValue() != test.wantURL {
				t.Fatalf("ProxyConfig = %#v", proxy)
			}
			if proxy.Username.GetValue() != "user" || proxy.Password.GetValue() != "password" {
				t.Fatalf("ProxyConfig auth = %#v/%#v", proxy.Username, proxy.Password)
			}
			if config.baseFingerprint != "" || config.targetFingerprint == "" ||
				config.targetFingerprint == config.fingerprint {
				t.Fatalf(
					"proxy config identity = base %q target %q effective %q",
					config.baseFingerprint,
					config.targetFingerprint,
					config.fingerprint,
				)
			}
		})
	}
}

func TestEffectiveProviderConfigTreatsProxyCredentialsAsPlaintext(t *testing.T) {
	t.Setenv("GPT_LOAD_PROXY_USER", "resolved-user")
	t.Setenv("GPT_LOAD_PROXY_PASSWORD", "resolved-password")

	registry := channel.NewRegistry()
	resolved, err := registry.Resolve(channel.OpenAI, nil)
	if err != nil {
		t.Fatal(err)
	}
	spec := execution.AttemptSpec{Proxy: outboundproxy.Effective{
		Config: outboundproxy.Config{
			Mode: outboundproxy.ModeCustom,
			URL:  "http://env.GPT_LOAD_PROXY_USER:env.GPT_LOAD_PROXY_PASSWORD@proxy.example.com:8080",
		},
		Source: outboundproxy.SourceCredential,
	}}
	config, err := buildEffectiveProviderConfigForAttempt(resolved, spec, true)
	if err != nil {
		t.Fatalf("buildEffectiveProviderConfigForAttempt() error = %v", err)
	}
	proxy := config.providerConfig.ProxyConfig
	if proxy == nil {
		t.Fatal("ProxyConfig = nil")
	}
	if proxy.Username.GetValue() != "env.GPT_LOAD_PROXY_USER" ||
		proxy.Password.GetValue() != "env.GPT_LOAD_PROXY_PASSWORD" ||
		proxy.Username.SecretType != schemas.SecretTypePlainText ||
		proxy.Password.SecretType != schemas.SecretTypePlainText {
		t.Fatalf("ProxyConfig auth = %#v/%#v, want literal plaintext", proxy.Username, proxy.Password)
	}
}

func TestEffectiveProviderConfigDoesNotInjectProxyIntoUnsupportedProviders(t *testing.T) {
	t.Parallel()

	registry := channel.NewRegistry()
	for _, test := range []struct {
		channelID channel.ID
		params    json.RawMessage
	}{
		{channelID: channel.AzureOpenAI, params: json.RawMessage(`{"endpoint":"https://resource.openai.azure.com"}`)},
		{channelID: channel.AWSBedrock, params: json.RawMessage(`{"region":"us-east-1"}`)},
		{channelID: channel.GoogleVertex, params: json.RawMessage(`{"location":"global"}`)},
	} {
		resolved, err := registry.Resolve(test.channelID, test.params)
		if err != nil {
			t.Fatalf("Resolve(%q) error = %v", test.channelID, err)
		}
		for _, effective := range []outboundproxy.Effective{
			{
				Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "http://proxy.example.com:8080"},
				Source: outboundproxy.SourceGlobal,
			},
			{
				Config: outboundproxy.Config{Mode: outboundproxy.ModeEnvironment},
				Source: outboundproxy.SourceEnvironment,
			},
		} {
			config, err := buildEffectiveProviderConfigForAttempt(resolved, execution.AttemptSpec{Proxy: effective}, true)
			if err != nil {
				t.Fatalf("buildEffectiveProviderConfigForAttempt(%q, %q) error = %v", test.channelID, effective.Config.Mode, err)
			}
			if config.providerConfig.ProxyConfig != nil {
				t.Fatalf("channel %q mode %q injected ProxyConfig = %#v", test.channelID, effective.Config.Mode, config.providerConfig.ProxyConfig)
			}
		}
	}
}

func TestRuntimeAcceptsAttemptMatchingProxyConfig(t *testing.T) {
	runtime := newRuntimeForTest(t, testRuntimeOptions{
		openAIBaseURL: "https://api.openai.com",
	})
	spec := openAIChatAttempt(t, channel.OpenAI, "https://api.openai.com", "test-key")
	spec.Proxy = outboundproxy.Effective{
		Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "http://proxy.example.com:8080"},
		Source: outboundproxy.SourceGroup,
	}
	if _, failure := runtime.prepare(spec, false); failure != nil {
		t.Fatalf("proxy attempt preflight failure = %#v", failure)
	}
}

func TestRuntimeHTTPSProxyTunnelsUnaryAndSSE(t *testing.T) {
	if !httpsproxytest.Isolated(t) {
		return
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy authentication reached the upstream")
		}
		var input struct{ Stream bool }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if input.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl\",\"object\":\"chat.completion.chunk\",\"model\":\"served\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"via proxy\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		writeSuccess(w, "via proxy")
	}))
	defer upstream.Close()
	proxy := httpsproxytest.New(t, upstream.URL, nil)
	httpsproxytest.Trust(proxy.Server)
	runtime := newTestRuntime(t)
	spec := compatibleSpec(upstream.URL)
	spec.Proxy = outboundproxy.Effective{
		Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: proxy.URL},
		Source: outboundproxy.SourceGroup,
	}
	result := runtime.Execute(t.Context(), spec)
	if result.Error != nil || !bytes.Contains(result.Body, []byte("via proxy")) {
		t.Fatalf("unary result = %+v", result)
	}
	var stream bytes.Buffer
	terminal := runtime.ExecuteStream(t.Context(), spec, func(event execution.StreamEvent) error {
		stream.Write(event.Data)
		return nil
	})
	if terminal.Error != nil || !strings.Contains(stream.String(), "via proxy") || proxy.Connects.Load() == 0 {
		t.Fatalf("stream result = %+v, events = %q, CONNECTs = %d", terminal, &stream, proxy.Connects.Load())
	}

	const user, password = "fixture-proxy-user", "fixture-proxy-password"
	var rejections atomic.Int32
	rejecting := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		rejections.Add(1)
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 407 %s %s %s\r\nContent-Length: 0\r\n\r\n", user, password, r.Header.Get("Proxy-Authorization"))
		_ = rw.Flush()
	}))
	defer rejecting.Close()
	endpoint, err := url.Parse(rejecting.URL)
	if err != nil {
		t.Fatal(err)
	}
	endpoint.User = url.UserPassword(user, password)
	spec.Proxy.Config.URL = endpoint.String()
	result = runtime.Execute(t.Context(), spec)
	encoded := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
	if result.Error == nil || rejections.Load() == 0 || strings.Contains(result.Error.Summary, user) ||
		strings.Contains(result.Error.Summary, password) || strings.Contains(result.Error.Summary, encoded) {
		t.Fatalf("rejected proxy exposed credentials or did not fail: %+v", result.Error)
	}
}

func TestEffectiveProviderConfigUsesSDKProviderAndCanonicalDefaultBaseURL(t *testing.T) {
	registry := channel.NewRegistry()

	defaultOpenAI := effectiveConfigForTest(t, registry, channel.OpenAI, nil)
	explicitOpenAI := effectiveConfigForTest(t, registry, channel.OpenAI, json.RawMessage(`{"base_url":"https://api.openai.com/"}`))
	if defaultOpenAI.provider != schemas.OpenAI || defaultOpenAI.custom {
		t.Fatalf("OpenAI config = provider %q custom %t", defaultOpenAI.provider, defaultOpenAI.custom)
	}
	if defaultOpenAI.providerConfig.NetworkConfig.BaseURL != "https://api.openai.com" {
		t.Fatalf("OpenAI default base URL = %q", defaultOpenAI.providerConfig.NetworkConfig.BaseURL)
	}
	if defaultOpenAI.fingerprint != explicitOpenAI.fingerprint ||
		string(defaultOpenAI.canonical) != string(explicitOpenAI.canonical) {
		t.Fatalf("default and explicit OpenAI configs differ: %q/%q", defaultOpenAI.fingerprint, explicitOpenAI.fingerprint)
	}

	for channelID, wantProvider := range map[channel.ID]schemas.ModelProvider{
		channel.DeepSeek:   schemas.DeepSeek,
		channel.OpenRouter: schemas.OpenRouter,
		channel.Groq:       schemas.Groq,
		channel.XAI:        schemas.XAI,
	} {
		config := effectiveConfigForTest(t, registry, channelID, nil)
		if config.provider != wantProvider || config.custom {
			t.Errorf("%s config = provider %q custom %t", channelID, config.provider, config.custom)
		}
	}

	compatible := effectiveConfigForTest(t, registry, channel.OpenAICompatible, json.RawMessage(`{"base_url":"https://relay.example/v1"}`))
	if compatible.provider == schemas.OpenAI || !compatible.custom || compatible.targetBaseURL != "https://relay.example/v1" {
		t.Fatalf("compatible config = provider %q custom %t base %q", compatible.provider, compatible.custom, compatible.targetBaseURL)
	}
}

func TestDeepSeekResponsesProbeUsesDedicatedOpenAIRuntimeConfig(t *testing.T) {
	registry := channel.NewRegistry()
	resolved, err := registry.Resolve(channel.DeepSeek, json.RawMessage(`{"base_url":"https://deepseek.example/api"}`))
	if err != nil {
		t.Fatal(err)
	}
	base, err := buildEffectiveProviderConfig(resolved, true)
	if err != nil {
		t.Fatal(err)
	}
	responses, err := buildDeepSeekResponsesProbeConfig(resolved, true)
	if err != nil {
		t.Fatal(err)
	}
	if base.provider != schemas.DeepSeek || base.custom || responses.provider == base.provider || !responses.custom {
		t.Fatalf("base/responses configs = %+v/%+v", base, responses)
	}
	custom := responses.providerConfig.CustomProviderConfig
	if custom == nil || custom.BaseProviderType != schemas.OpenAI || custom.AllowedRequests == nil ||
		!custom.AllowedRequests.Responses || !custom.AllowedRequests.ResponsesStream ||
		custom.AllowedRequests.ChatCompletion || custom.AllowedRequests.ChatCompletionStream {
		t.Fatalf("DeepSeek Responses custom config = %+v", custom)
	}
	if custom.RequestPathOverrides[schemas.ResponsesRequest] != "https://deepseek.example/api/responses" ||
		custom.RequestPathOverrides[schemas.ResponsesStreamRequest] != "https://deepseek.example/api/responses" {
		t.Fatalf("DeepSeek Responses path overrides = %#v", custom.RequestPathOverrides)
	}
}

func TestRuntimeManagerPartitionsAzureEntraByCredentialIdentity(t *testing.T) {
	registry := channel.NewRegistry()
	target, err := registry.Resolve(
		channel.AzureOpenAI,
		json.RawMessage(`{"endpoint":"https://resource.openai.azure.com"}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := newRuntimeManager(runtimeOptions{}, registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)

	spec := execution.AttemptSpec{
		ChannelID:    string(channel.AzureOpenAI),
		TargetConfig: target.TargetConfig,
	}
	spec.Credential = execution.NewCredentialSnapshot(
		1,
		10,
		100,
		[]byte(`{"client_id":"client","client_secret":"secret-one","tenant_id":"tenant"}`),
	)
	first, failure := manager.configForAttempt(spec)
	if failure != nil {
		t.Fatalf("first config failure = %+v", failure)
	}
	spec.Credential = execution.NewCredentialSnapshot(
		2,
		20,
		200,
		[]byte(`{"client_id":"client","client_secret":"secret-two","tenant_id":"tenant"}`),
	)
	second, failure := manager.configForAttempt(spec)
	if failure != nil {
		t.Fatalf("second config failure = %+v", failure)
	}
	if first.fingerprint == second.fingerprint || bytes.Equal(first.canonical, second.canonical) {
		t.Fatal("distinct Entra credential identities shared one provider runtime config")
	}
	for _, secret := range []string{"secret-one", "secret-two"} {
		if bytes.Contains(first.canonical, []byte(secret)) || bytes.Contains(second.canonical, []byte(secret)) {
			t.Fatalf("provider runtime config contains credential secret %q", secret)
		}
	}

	spec.Credential = execution.NewCredentialSnapshot(3, 30, 300, []byte(`{"api_key":"azure-key-one"}`))
	apiKeyFirst, failure := manager.configForAttempt(spec)
	if failure != nil {
		t.Fatalf("first API-key config failure = %+v", failure)
	}
	spec.Credential = execution.NewCredentialSnapshot(4, 40, 400, []byte(`{"api_key":"azure-key-two"}`))
	apiKeySecond, failure := manager.configForAttempt(spec)
	if failure != nil {
		t.Fatalf("second API-key config failure = %+v", failure)
	}
	if apiKeyFirst.fingerprint != apiKeySecond.fingerprint ||
		!bytes.Equal(apiKeyFirst.canonical, apiKeySecond.canonical) {
		t.Fatal("Azure API keys unexpectedly partitioned provider runtimes")
	}
}

func TestRuntimeManagerReusesOneRuntimePerEffectiveConfig(t *testing.T) {
	registry := channel.NewRegistry()
	config := effectiveConfigForTest(t, registry, channel.DeepSeek, json.RawMessage(`{"base_url":"https://one.example/v1"}`))
	other := effectiveConfigForTest(t, registry, channel.DeepSeek, json.RawMessage(`{"base_url":"https://two.example/v1"}`))
	var creates atomic.Int64
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		creates.Add(1)
		return newFakeManagedRuntime(), nil
	})
	manager.reconcile([]effectiveProviderConfig{config, other})

	first, err := manager.acquire(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := manager.acquire(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	third, err := manager.acquire(context.Background(), other)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Release()

	if first.runtime != second.runtime {
		t.Fatal("same effective config did not reuse one runtime")
	}
	if first.runtime == third.runtime {
		t.Fatal("different effective configs shared one runtime")
	}
	if creates.Load() != 2 {
		t.Fatalf("runtime creates = %d, want 2", creates.Load())
	}
}

func TestRuntimeManagerInitializesSameConfigOnceConcurrentlyAndRetriesFailure(t *testing.T) {
	config := effectiveConfigForTest(t, channel.NewRegistry(), channel.OpenAI, nil)
	var creates atomic.Int64
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		call := creates.Add(1)
		if call == 1 {
			return nil, errors.New("init failed")
		}
		return newFakeManagedRuntime(), nil
	})
	manager.reconcile([]effectiveProviderConfig{config})
	if _, err := manager.acquire(context.Background(), config); err == nil {
		t.Fatal("first acquire error = nil")
	}

	const callers = 24
	leases := make(chan *runtimeLease, callers)
	errorsFound := make(chan error, callers)
	var wait sync.WaitGroup
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			lease, err := manager.acquire(context.Background(), config)
			if err != nil {
				errorsFound <- err
				return
			}
			leases <- lease
		}()
	}
	wait.Wait()
	close(errorsFound)
	close(leases)
	for err := range errorsFound {
		t.Errorf("concurrent acquire error = %v", err)
	}
	var shared managedProviderRuntime
	for lease := range leases {
		if shared == nil {
			shared = lease.runtime
		} else if shared != lease.runtime {
			t.Error("concurrent acquire returned different runtimes")
		}
		lease.Release()
	}
	if creates.Load() != 2 {
		t.Fatalf("runtime creates = %d, want one failure and one successful retry", creates.Load())
	}
}

func TestRuntimeManagerSharesInitializationFailureWithCurrentWaiters(t *testing.T) {
	config := effectiveConfigForTest(t, channel.NewRegistry(), channel.OpenAI, nil)
	initStarted := make(chan struct{})
	releaseInit := make(chan struct{})
	initFailure := errors.New("shared init failure")
	var creates atomic.Int64
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		if creates.Add(1) == 1 {
			close(initStarted)
			<-releaseInit
			return nil, initFailure
		}
		return newFakeManagedRuntime(), nil
	})
	manager.reconcile([]effectiveProviderConfig{config})

	const callers = 12
	errorsFound := make(chan error, callers)
	go func() {
		_, err := manager.acquire(context.Background(), config)
		errorsFound <- err
	}()
	<-initStarted
	for range callers - 1 {
		go func() {
			_, err := manager.acquire(context.Background(), config)
			errorsFound <- err
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(releaseInit)
	for range callers {
		if err := <-errorsFound; !errors.Is(err, initFailure) {
			t.Errorf("concurrent acquire error = %v, want shared initialization failure", err)
		}
	}
	if creates.Load() != 1 {
		t.Fatalf("runtime creates during failed wave = %d, want 1", creates.Load())
	}

	lease, err := manager.acquire(context.Background(), config)
	if err != nil {
		t.Fatalf("subsequent acquire error = %v", err)
	}
	lease.Release()
	if creates.Load() != 2 {
		t.Fatalf("runtime creates after retry = %d, want 2", creates.Load())
	}
	<-manager.beginShutdown()
}

func TestRuntimeManagerRetiresOnlyAfterLastLeaseAndRejectsAfterShutdown(t *testing.T) {
	config := effectiveConfigForTest(t, channel.NewRegistry(), channel.Groq, nil)
	created := make(chan *fakeManagedRuntime, 2)
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		runtime := newFakeManagedRuntime()
		created <- runtime
		return runtime, nil
	})
	manager.reconcile([]effectiveProviderConfig{config})
	lease, err := manager.acquire(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	runtime := <-created
	manager.reconcile(nil)
	if runtime.shutdowns.Load() != 0 {
		t.Fatal("runtime shut down while a lease was in flight")
	}
	lease.Release()
	if runtime.shutdowns.Load() != 1 {
		t.Fatalf("shutdowns after release = %d, want 1", runtime.shutdowns.Load())
	}

	<-manager.beginShutdown()
	if _, err := manager.acquire(context.Background(), config); err == nil {
		t.Fatal("acquire after shutdown error = nil")
	}
}

func TestRuntimeManagerRetiresSupersededProxyRuntime(t *testing.T) {
	registry := channel.NewRegistry()
	resolved, err := registry.Resolve(channel.OpenAI, nil)
	if err != nil {
		t.Fatal(err)
	}
	base, err := buildEffectiveProviderConfig(resolved, true)
	if err != nil {
		t.Fatal(err)
	}
	proxyConfig := func(endpoint string) effectiveProviderConfig {
		t.Helper()
		config, configErr := buildEffectiveProviderConfigForAttempt(
			resolved,
			execution.AttemptSpec{Proxy: outboundproxy.Effective{
				Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: endpoint},
				Source: outboundproxy.SourceGroup,
			}},
			true,
		)
		if configErr != nil {
			t.Fatal(configErr)
		}
		return config
	}
	first := proxyConfig("http://first-proxy.example.com:8080")
	second := proxyConfig("http://second-proxy.example.com:8080")
	created := make(map[string]*fakeManagedRuntime)
	manager := newRuntimeManagerPool(func(_ context.Context, config effectiveProviderConfig) (managedProviderRuntime, error) {
		runtime := newFakeManagedRuntime()
		created[config.fingerprint] = runtime
		return runtime, nil
	})
	manager.reconcile([]effectiveProviderConfig{base, first})
	lease, err := manager.acquire(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()

	manager.reconcile([]effectiveProviderConfig{base, second})
	if got := created[first.fingerprint].shutdowns.Load(); got != 1 {
		t.Fatalf("superseded proxy runtime shutdowns = %d, want 1", got)
	}
	lease, err = manager.acquire(t.Context(), second)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
	if got := created[second.fingerprint].shutdowns.Load(); got != 0 {
		t.Fatalf("active proxy runtime shutdowns = %d, want 0", got)
	}
	<-manager.beginShutdown()
}

func TestRuntimeManagerReconcilesGroupEffectiveProxy(t *testing.T) {
	registry := channel.NewRegistry()
	resolved, err := registry.Resolve(channel.OpenAI, nil)
	if err != nil {
		t.Fatal(err)
	}
	effective := outboundproxy.Effective{
		Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "http://proxy.example.com:8080"},
		Source: outboundproxy.SourceGroup,
	}
	want, err := buildEffectiveProviderConfigForAttempt(
		resolved,
		execution.AttemptSpec{Proxy: effective},
		true,
	)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Reconcile([]provideradapter.RuntimeTarget{{Target: resolved, Proxy: effective}}); err != nil {
		t.Fatal(err)
	}
	manager.pool.mu.Lock()
	activeCanonical, exists := manager.pool.active[want.fingerprint]
	manager.pool.mu.Unlock()
	if !exists || !bytes.Equal(activeCanonical, want.canonical) {
		t.Fatalf("effective proxy runtime is not active: found=%t", exists)
	}
	<-manager.BeginShutdown()
}

func TestNativeMessageRuntimesStayReusableAfterReconcile(t *testing.T) {
	t.Parallel()
	registry := channel.NewRegistry()
	for _, channelID := range []channel.ID{channel.DeepSeek, channel.OpenRouter, channel.Groq, channel.XAI} {
		t.Run(string(channelID), func(t *testing.T) {
			resolved, err := registry.Resolve(channelID, json.RawMessage(`{"base_url":"https://upstream.example/tenant"}`))
			if err != nil {
				t.Fatal(err)
			}
			manager, err := newRuntimeManager(runtimeOptions{}, registry)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(manager.Shutdown)
			manager.pool = newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
				return newFakeManagedRuntime(), nil
			})
			proxy := outboundproxy.Effective{
				Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "http://proxy.example:8080"},
				Source: outboundproxy.SourceGroup,
			}
			for _, clientProtocol := range []protocol.Protocol{protocol.OpenAICompletions, protocol.OpenAIResponses, protocol.Anthropic} {
				operation := execution.OperationChatCompletion
				if clientProtocol == protocol.OpenAIResponses {
					operation = execution.OperationResponsesCreate
				}
				if mode, exists := resolved.Mode(clientProtocol, operation); !exists || mode != channel.RouteNative {
					continue
				}
				spec := execution.AttemptSpec{ClientProtocol: clientProtocol, Operation: operation, RouteMode: execution.RouteNative, Proxy: proxy}
				config, err := buildEffectiveProviderConfigForAttempt(resolved, spec, false)
				if err != nil {
					t.Fatal(err)
				}
				lease, err := manager.pool.acquire(t.Context(), config)
				if err != nil {
					t.Fatal(err)
				}
				original := lease.runtime.(*fakeManagedRuntime)
				lease.Release()
				if err := manager.Reconcile([]provideradapter.RuntimeTarget{{Target: resolved, Proxy: proxy}}); err != nil {
					t.Fatal(err)
				}
				next, err := manager.pool.acquire(t.Context(), config)
				if err != nil {
					t.Fatal(err)
				}
				if next.runtime != original || original.shutdowns.Load() != 0 {
					t.Errorf("active %s runtime was retired by snapshot reconciliation", clientProtocol)
				}
				next.Release()
			}
		})
	}
}

func TestRuntimeManagerPartitionsCredentialProxyByCredential(t *testing.T) {
	registry := channel.NewRegistry()
	resolved, err := registry.Resolve(channel.OpenAI, nil)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)
	config, failure := manager.configForAttempt(execution.AttemptSpec{
		ChannelID:    string(channel.OpenAI),
		TargetConfig: resolved.TargetConfig,
		Credential: execution.NewCredentialSnapshot(
			17,
			1,
			23,
			[]byte(`{"api_key":"secret"}`),
		),
		Proxy: outboundproxy.Effective{
			Config: outboundproxy.Config{Mode: outboundproxy.ModeCustom, URL: "http://proxy.example.com:8080"},
			Source: outboundproxy.SourceCredential,
		},
	})
	if failure != nil {
		t.Fatalf("configForAttempt() failure = %#v", failure)
	}
	if config.credentialPartitionID != 17 || config.baseFingerprint == "" || config.targetFingerprint == "" {
		t.Fatalf("credential proxy partition = %#v", config)
	}
}

func TestRuntimeManagerRetiresCredentialPartitionAfterLastLease(t *testing.T) {
	base := effectiveConfigForTest(
		t,
		channel.NewRegistry(),
		channel.AzureOpenAI,
		json.RawMessage(`{"endpoint":"https://resource.openai.azure.com"}`),
	)
	partition, err := partitionProviderRuntime(
		base,
		execution.NewCredentialSnapshot(17, 1, 23, nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	runtime := newFakeManagedRuntime()
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		return runtime, nil
	})
	manager.reconcile([]effectiveProviderConfig{base})
	lease, err := manager.acquire(context.Background(), partition)
	if err != nil {
		t.Fatal(err)
	}
	manager.retireCredential(17)
	if runtime.shutdowns.Load() != 0 {
		t.Fatal("credential runtime shut down while a lease was in flight")
	}
	lease.Release()
	if runtime.shutdowns.Load() != 1 {
		t.Fatalf("credential runtime shutdowns = %d, want 1", runtime.shutdowns.Load())
	}
	<-manager.beginShutdown()
}

func TestRuntimeManagerKeepsRuntimesRetiringWhenReconcileArrivesAfterShutdown(t *testing.T) {
	config := effectiveConfigForTest(t, channel.NewRegistry(), channel.Groq, nil)
	runtime := newFakeManagedRuntime()
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		return runtime, nil
	})
	manager.reconcile([]effectiveProviderConfig{config})
	lease, err := manager.acquire(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	done := manager.beginShutdown()
	manager.reconcile([]effectiveProviderConfig{config})
	lease.Release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not complete after the final lease was released")
	}
	if got := runtime.shutdowns.Load(); got != 1 {
		t.Fatalf("runtime shutdowns = %d, want 1", got)
	}
}

func TestRuntimeManagerTreatsUnknownDraftConfigAsEphemeral(t *testing.T) {
	config := effectiveConfigForTest(t, channel.NewRegistry(), channel.XAI, nil)
	runtime := newFakeManagedRuntime()
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		return runtime, nil
	})
	manager.reconcile(nil)
	lease, err := manager.acquire(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.shutdowns.Load() != 0 {
		t.Fatal("ephemeral runtime shut down before its lease was released")
	}
	lease.Release()
	if runtime.shutdowns.Load() != 1 {
		t.Fatalf("ephemeral runtime shutdowns = %d, want 1", runtime.shutdowns.Load())
	}
}

func TestRuntimeManagerDoesNotImposeACoreCountLimit(t *testing.T) {
	registry := channel.NewRegistry()
	configs := make([]effectiveProviderConfig, 0, 100)
	for index := range 100 {
		configs = append(configs, effectiveConfigForTest(
			t,
			registry,
			channel.DeepSeek,
			json.RawMessage(`{"base_url":"https://runtime-`+fmt.Sprint(index)+`.example"}`),
		))
	}
	var creates atomic.Int64
	manager := newRuntimeManagerPool(func(context.Context, effectiveProviderConfig) (managedProviderRuntime, error) {
		creates.Add(1)
		return newFakeManagedRuntime(), nil
	})
	manager.reconcile(configs)
	for _, config := range configs {
		lease, err := manager.acquire(context.Background(), config)
		if err != nil {
			t.Fatalf("acquire(%s) error = %v", config.fingerprint, err)
		}
		lease.Release()
	}
	manager.mu.Lock()
	entryCount := len(manager.entries)
	manager.mu.Unlock()
	if entryCount != len(configs) || creates.Load() != int64(len(configs)) {
		t.Fatalf("entries/creates = %d/%d, want %d/%d", entryCount, creates.Load(), len(configs), len(configs))
	}
	<-manager.beginShutdown()
}

func TestRuntimeManagerRetiringOneCoreDoesNotStopAnother(t *testing.T) {
	registry := channel.NewRegistry()
	firstConfig := effectiveConfigForTest(t, registry, channel.DeepSeek, json.RawMessage(`{"base_url":"https://first.example"}`))
	secondConfig := effectiveConfigForTest(t, registry, channel.DeepSeek, json.RawMessage(`{"base_url":"https://second.example"}`))
	created := make(map[string]*fakeManagedRuntime)
	manager := newRuntimeManagerPool(func(_ context.Context, config effectiveProviderConfig) (managedProviderRuntime, error) {
		runtime := newFakeManagedRuntime()
		created[config.fingerprint] = runtime
		return runtime, nil
	})
	manager.reconcile([]effectiveProviderConfig{firstConfig, secondConfig})
	for _, config := range []effectiveProviderConfig{firstConfig, secondConfig} {
		lease, err := manager.acquire(context.Background(), config)
		if err != nil {
			t.Fatal(err)
		}
		lease.Release()
	}

	manager.reconcile([]effectiveProviderConfig{secondConfig})
	if got := created[firstConfig.fingerprint].shutdowns.Load(); got != 1 {
		t.Fatalf("retired runtime shutdowns = %d, want 1", got)
	}
	if got := created[secondConfig.fingerprint].shutdowns.Load(); got != 0 {
		t.Fatalf("active runtime shutdowns = %d, want 0", got)
	}
	lease, err := manager.acquire(context.Background(), secondConfig)
	if err != nil {
		t.Fatal(err)
	}
	if lease.runtime != created[secondConfig.fingerprint] {
		t.Fatal("active runtime was replaced while another Core retired")
	}
	lease.Release()
	<-manager.beginShutdown()
}

func TestProductionRuntimeManagerIsolatesDeepSeekURLsAndDirectKeys(t *testing.T) {
	serverKeys := func(label string) (*httptest.Server, *sync.Mutex, *[]string) {
		var mu sync.Mutex
		keys := make([]string, 0, 2)
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path != "/chat/completions" {
				t.Errorf("%s path = %q", label, request.URL.Path)
			}
			mu.Lock()
			keys = append(keys, request.Header.Get("Authorization"))
			mu.Unlock()
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"id":"chat","object":"chat.completion","created":1,"model":"served","choices":[{"index":0,"message":{"role":"assistant","content":"`+label+`"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
		}))
		return server, &mu, &keys
	}
	firstServer, firstMu, firstKeys := serverKeys("first")
	defer firstServer.Close()
	secondServer, secondMu, secondKeys := serverKeys("second")
	defer secondServer.Close()

	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)

	for _, test := range []struct {
		url          string
		credentialID uint
		key          string
	}{
		{url: firstServer.URL, credentialID: 1, key: "key-one"},
		{url: firstServer.URL, credentialID: 2, key: "key-two"},
		{url: secondServer.URL, credentialID: 3, key: "key-three"},
	} {
		result := manager.Execute(context.Background(), deepSeekAttempt(t, test.url, test.credentialID, test.key))
		if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
			t.Fatalf("Execute(%s) = %+v validation=%v", test.url, result, validationErr)
		}
	}

	manager.pool.mu.Lock()
	entryCount := len(manager.pool.entries)
	configuredProviderCounts := make([]int, 0, entryCount)
	for _, entry := range manager.pool.entries {
		runtime, ok := entry.runtime.(*Runtime)
		if !ok {
			manager.pool.mu.Unlock()
			t.Fatalf("runtime type = %T", entry.runtime)
		}
		providers, providerErr := runtime.account.GetConfiguredProviders()
		if providerErr != nil {
			manager.pool.mu.Unlock()
			t.Fatalf("GetConfiguredProviders() error = %v", providerErr)
		}
		configuredProviderCounts = append(configuredProviderCounts, len(providers))
	}
	manager.pool.mu.Unlock()
	if entryCount != 2 {
		t.Fatalf("runtime entries = %d, want one per unique URL", entryCount)
	}
	for _, count := range configuredProviderCounts {
		if count != 1 {
			t.Fatalf("configured providers per Core = %d, want 1", count)
		}
	}
	firstMu.Lock()
	gotFirstKeys := append([]string(nil), (*firstKeys)...)
	firstMu.Unlock()
	secondMu.Lock()
	gotSecondKeys := append([]string(nil), (*secondKeys)...)
	secondMu.Unlock()
	if len(gotFirstKeys) != 2 || gotFirstKeys[0] != "Bearer key-one" || gotFirstKeys[1] != "Bearer key-two" {
		t.Fatalf("first endpoint keys = %#v", gotFirstKeys)
	}
	if len(gotSecondKeys) != 1 || gotSecondKeys[0] != "Bearer key-three" {
		t.Fatalf("second endpoint keys = %#v", gotSecondKeys)
	}
}

func TestProductionRuntimeManagerUsesNativeProviderPathContracts(t *testing.T) {
	tests := []struct {
		channelID channel.ID
		wantPath  string
	}{
		{channelID: channel.DeepSeek, wantPath: "/chat/completions"},
		{channelID: channel.OpenRouter, wantPath: "/v1/chat/completions"},
		{channelID: channel.Groq, wantPath: "/v1/chat/completions"},
		{channelID: channel.XAI, wantPath: "/v1/chat/completions"},
	}
	for _, test := range tests {
		t.Run(string(test.channelID), func(t *testing.T) {
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				if request.URL.Path != test.wantPath {
					t.Errorf("path = %q, want %q", request.URL.Path, test.wantPath)
				}
				if request.URL.RawQuery != "trace=%2F&cursor=next" {
					t.Errorf("query = %q", request.URL.RawQuery)
				}
				if got := request.Header.Get("Authorization"); got != "Bearer native-key" {
					t.Errorf("Authorization = %q", got)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, `{"id":"chat","object":"chat.completion","created":1,"model":"served","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			}))
			defer server.Close()

			manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(manager.Shutdown)

			spec := openAIChatAttempt(t, test.channelID, server.URL, "native-key")
			spec.RawQuery = "trace=%2F&cursor=next"
			result := manager.Execute(context.Background(), spec)
			if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
				t.Fatalf("Execute() = %+v validation=%v", result, validationErr)
			}
			if calls.Load() != 1 {
				t.Fatalf("upstream calls = %d, want 1", calls.Load())
			}
		})
	}
}

func TestProductionRuntimeManagerUsesDeclaredResponsesOperation(t *testing.T) {
	tests := []struct {
		channelID channel.ID
		wantPath  string
		response  string
	}{
		{
			channelID: channel.DeepSeek,
			wantPath:  "/responses",
			response:  `{"id":"resp","object":"response","created_at":1,"status":"completed","model":"served","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`,
		},
		{
			channelID: channel.OpenRouter,
			wantPath:  "/v1/responses",
			response:  `{"id":"resp","object":"response","created_at":1,"status":"completed","model":"served","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`,
		},
		{
			channelID: channel.Groq,
			wantPath:  "/v1/chat/completions",
			response:  `{"id":"chat","object":"chat.completion","created":1,"model":"served","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		},
		{
			channelID: channel.XAI,
			wantPath:  "/v1/responses",
			response:  `{"id":"resp","object":"response","created_at":1,"status":"completed","model":"served","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`,
		},
	}
	for _, test := range tests {
		t.Run(string(test.channelID), func(t *testing.T) {
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				if request.URL.Path != test.wantPath {
					t.Errorf("path = %q, want %q", request.URL.Path, test.wantPath)
				}
				if request.URL.RawQuery != "trace=%2F&cursor=next" {
					t.Errorf("query = %q", request.URL.RawQuery)
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, test.response)
			}))
			defer server.Close()

			manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(manager.Shutdown)

			spec := openAIResponsesAttempt(t, test.channelID, server.URL)
			spec.RawQuery = "trace=%2F&cursor=next"
			result := manager.Execute(context.Background(), spec)
			if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
				t.Fatalf("Execute() = %+v validation=%v", result, validationErr)
			}
			if calls.Load() != 1 {
				t.Fatalf("upstream calls = %d, want 1", calls.Load())
			}
		})
	}
}

func TestProductionRuntimeManagerPreservesUpstreamManagedResponsesStore(t *testing.T) {
	tests := []struct {
		channelID channel.ID
		wantPath  string
	}{
		{channelID: channel.OpenAI, wantPath: "/v1/responses"},
		{channelID: channel.GPTLoad, wantPath: "/v1/responses"},
		{channelID: channel.XAI, wantPath: "/v1/responses"},
		{channelID: channel.NewAPI, wantPath: "/v1/responses"},
		{channelID: channel.CLIProxyAPI, wantPath: "/v1/responses"},
		{channelID: channel.Sub2API, wantPath: "/v1/responses"},
	}
	for _, test := range tests {
		for _, request := range []struct {
			name      string
			body      string
			wantStore bool
		}{
			{name: "store true", body: `{"model":"upstream-model","input":"hello","store":true}`,
				wantStore: true},
			{name: "store omitted", body: `{"model":"upstream-model","input":"hello"}`},
		} {
			t.Run(string(test.channelID)+"/"+request.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, upstream *http.Request) {
					if upstream.Method != http.MethodPost || upstream.URL.Path != test.wantPath {
						t.Errorf("upstream target = %s %s, want POST %s", upstream.Method, upstream.URL.Path, test.wantPath)
					}
					body, err := io.ReadAll(upstream.Body)
					if err != nil {
						t.Fatal(err)
					}
					var payload map[string]json.RawMessage
					if err := json.Unmarshal(body, &payload); err != nil {
						t.Fatalf("decode upstream request: %v; body=%s", err, body)
					}
					store, exists := payload["store"]
					if exists != request.wantStore || exists && string(store) != "true" {
						t.Errorf("upstream store = %s/%t, want true/%t; body=%s", store, exists, request.wantStore, body)
					}
					writer.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(writer, `{"id":"resp","object":"response","status":"completed","model":"upstream-model","store":false,"output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
				}))
				defer server.Close()

				manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
				if err != nil {
					t.Fatal(err)
				}
				if err := manager.Start(context.Background()); err != nil {
					t.Fatal(err)
				}
				defer manager.Shutdown()

				spec := openAIResponsesAttempt(t, test.channelID, server.URL)
				spec.Body = []byte(request.body)
				result := manager.Execute(context.Background(), spec)
				if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
					t.Fatalf("Execute() = %+v validation=%v", result, validationErr)
				}
			})
		}
	}
}

func TestProductionRuntimeManagerUsesDeepSeekNativeAnthropicEndpoint(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.Method != http.MethodPost || request.URL.Path != "/anthropic/v1/messages" {
			t.Errorf("request target = %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("X-Api-Key") != "native-key" || request.Header.Get("Authorization") != "" {
			t.Errorf("credential headers = x-api-key:%q authorization:%q", request.Header.Get("X-Api-Key"), request.Header.Get("Authorization"))
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"id":"msg","type":"message","role":"assistant","model":"served","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer server.Close()

	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)

	spec := deepSeekAnthropicAttempt(t, server.URL)
	result := manager.Execute(context.Background(), spec)
	if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
		t.Fatalf("Execute() = %+v validation=%v", result, validationErr)
	}
	if calls.Load() != 1 || result.UpstreamProtocol != protocol.Anthropic {
		t.Fatalf("calls/result = %d/%+v", calls.Load(), result)
	}
}

func TestProductionRuntimeManagerRejectsDeepSeekAnthropicContainerBeforeDispatch(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()

	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)

	spec := deepSeekAnthropicAttempt(t, server.URL)
	spec.RouteRequirement = execution.RouteRequirementNative
	spec.Body = []byte(`{"model":"client-model","max_tokens":16,"container":{"id":"container_123"},"messages":[{"role":"user","content":"hello"}]}`)
	result := manager.Execute(context.Background(), spec)
	if validationErr := result.Validate(); validationErr != nil {
		t.Fatalf("Execute() validation = %v; result=%+v", validationErr, result)
	}
	if result.DispatchState != execution.DispatchNotSent || result.ResponseStarted || result.Error == nil ||
		result.Error.Kind != execution.ErrorKindConversionUnsupported ||
		result.Error.Code != execution.ErrorCodeCriticalSemanticLoss {
		t.Fatalf("Execute() = %+v", result)
	}
	if calls.Load() != 0 {
		t.Fatalf("upstream calls = %d, want 0", calls.Load())
	}
}

func TestProductionRuntimeManagerPreservesDeepSeekAnthropicEffort(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			OutputConfig *struct {
				Effort string `json:"effort"`
			} `json:"output_config"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode request body: %v; body=%s", err, body)
		}
		if payload.OutputConfig == nil || payload.OutputConfig.Effort != "high" {
			t.Errorf("output_config = %+v; body=%s", payload.OutputConfig, body)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"id":"msg","type":"message","role":"assistant","model":"served","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer server.Close()

	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)

	spec := deepSeekAnthropicAttempt(t, server.URL)
	spec.Body = []byte(`{"model":"client-model","max_tokens":8192,"thinking":{"type":"enabled","budget_tokens":4096},"output_config":{"effort":"high"},"messages":[{"role":"user","content":"hello"}]}`)
	result := manager.Execute(context.Background(), spec)
	if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
		t.Fatalf("Execute() = %+v validation=%v", result, validationErr)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls.Load())
	}
}

func TestProductionRuntimeManagerPreservesDeepSeekAnthropicEffortStream(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var payload struct {
			Stream       bool `json:"stream"`
			OutputConfig *struct {
				Effort string `json:"effort"`
			} `json:"output_config"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode request body: %v; body=%s", err, body)
			return
		}
		if !payload.Stream || payload.OutputConfig == nil || payload.OutputConfig.Effort != "high" {
			t.Errorf("stream/output_config = %t/%+v; body=%s", payload.Stream, payload.OutputConfig, body)
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(writer, anthropicResponsesStreamFixture)
	}))
	defer server.Close()

	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)

	spec := deepSeekAnthropicAttempt(t, server.URL)
	spec.Body = []byte(`{"model":"client-model","max_tokens":8192,"stream":true,"thinking":{"type":"enabled","budget_tokens":4096},"output_config":{"effort":"high"},"messages":[{"role":"user","content":"hello"}]}`)
	result := manager.ExecuteStream(context.Background(), spec, func(execution.StreamEvent) error { return nil })
	if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
		t.Fatalf("ExecuteStream() = %+v validation=%v", result, validationErr)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls.Load())
	}
}

func TestProductionRuntimeManagerUsesDeepSeekNativeResponsesStream(t *testing.T) {
	const upstreamStream = "event: response.created\n" +
		"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream\",\"object\":\"response\",\"status\":\"in_progress\",\"model\":\"served\",\"output\":[]}}\n\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"served\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/responses" {
			t.Errorf("request target = %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer native-key" {
			t.Errorf("Authorization = %q", request.Header.Get("Authorization"))
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil || payload["stream"] != true {
			t.Errorf("stream request = %s err=%v", body, err)
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(writer, upstreamStream)
	}))
	defer server.Close()

	manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Shutdown)

	spec := openAIResponsesAttempt(t, channel.DeepSeek, server.URL)
	var data bytes.Buffer
	result := manager.ExecuteStream(context.Background(), spec, func(event execution.StreamEvent) error {
		if event.Kind == execution.StreamEventData {
			data.Write(event.Data)
		}
		return nil
	})
	if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
		t.Fatalf("ExecuteStream() = %+v validation=%v", result, validationErr)
	}
	if !strings.Contains(data.String(), "event: response.created") ||
		!strings.Contains(data.String(), "event: response.completed") ||
		result.UpstreamProtocol != protocol.OpenAIResponses {
		t.Fatalf("stream/result = %q/%+v", data.String(), result)
	}
}

func TestProductionRuntimeManagerUsesNativeProviderListModelsPaths(t *testing.T) {
	tests := []struct {
		channelID channel.ID
		wantPath  string
	}{
		{channelID: channel.DeepSeek, wantPath: "/models"},
		{channelID: channel.OpenRouter, wantPath: "/v1/models"},
		{channelID: channel.Groq, wantPath: "/v1/models"},
		{channelID: channel.XAI, wantPath: "/v1/models"},
	}
	for _, test := range tests {
		t.Run(string(test.channelID), func(t *testing.T) {
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				if test.channelID == channel.OpenRouter && request.URL.Path == "/v1/embeddings/models" {
					if request.URL.RawQuery != "" {
						t.Errorf("embedding models query = %q, want empty", request.URL.RawQuery)
					}
					_, _ = io.WriteString(writer, `{"object":"list","data":[{"id":"embedding-only","architecture":{"output_modalities":["embeddings"]}}]}`)
					return
				}
				if request.URL.Path != test.wantPath {
					t.Errorf("path = %q, want %q", request.URL.Path, test.wantPath)
				}
				if test.channelID == channel.OpenRouter && request.URL.RawQuery == "output_modalities=decisions" {
					_, _ = io.WriteString(writer, `{"object":"list","data":[{"id":"decision-only","architecture":{"output_modalities":["decisions"]}}]}`)
					return
				}
				if request.URL.RawQuery != "cursor=%2F&limit=10" {
					t.Errorf("query = %q", request.URL.RawQuery)
				}
				_, _ = io.WriteString(writer, `{"object":"list","data":[{"id":"model-one","object":"model"}]}`)
			}))
			defer server.Close()

			manager, err := newRuntimeManager(runtimeOptions{allowPrivateNetwork: true}, channel.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(manager.Shutdown)

			spec := listModelsAttempt(t, test.channelID, server.URL)
			spec.RawQuery = "cursor=%2F&limit=10"
			result := manager.Execute(context.Background(), spec)
			if validationErr := result.Validate(); validationErr != nil || result.Error != nil {
				t.Fatalf("Execute() = %+v validation=%v", result, validationErr)
			}
			wantCalls := int64(1)
			if test.channelID == channel.OpenRouter {
				wantCalls = 3
			}
			wantEmbeddingModel := test.channelID == channel.OpenRouter
			if calls.Load() != wantCalls || !bytes.Contains(result.Body, []byte(`"id":"model-one"`)) ||
				bytes.Contains(result.Body, []byte(`"id":"embedding-only"`)) != wantEmbeddingModel ||
				bytes.Contains(result.Body, []byte(`"id":"decision-only"`)) != (test.channelID == channel.OpenRouter) {
				t.Fatalf("calls/body = %d/%s", calls.Load(), result.Body)
			}
		})
	}
}

func deepSeekAttempt(t *testing.T, baseURL string, credentialID uint, apiKey string) execution.AttemptSpec {
	t.Helper()
	target, err := channel.NewRegistry().Resolve(channel.DeepSeek, json.RawMessage(`{"base_url":"`+baseURL+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := target.Mode(protocol.OpenAICompletions, execution.OperationChatCompletion)
	if !ok {
		t.Fatal("DeepSeek Chat route is missing")
	}
	return execution.NewAttemptSpec(execution.AttemptSpec{
		RequestID:      "manager-request",
		AttemptID:      "manager-attempt",
		Sequence:       1,
		ChannelID:      string(channel.DeepSeek),
		TargetConfig:   target.TargetConfig,
		RouteMode:      execution.RouteMode(mode),
		ClientProtocol: protocol.OpenAICompletions,
		Operation:      execution.OperationChatCompletion,
		ClientModel:    "client-model",
		UpstreamModel:  "deepseek-chat",
		Method:         http.MethodPost,
		Path:           "/v1/chat/completions",
		Header:         make(http.Header),
		Body:           []byte(`{"model":"client-model","messages":[{"role":"user","content":"hello"}]}`),
		Credential: execution.NewCredentialSnapshot(
			credentialID,
			1,
			1,
			[]byte(`{"api_key":"`+apiKey+`"}`),
		),
	})
}

func openAIChatAttempt(t *testing.T, channelID channel.ID, baseURL string, apiKey string) execution.AttemptSpec {
	t.Helper()
	registry := channel.NewRegistry()
	target, err := registry.Resolve(channelID, json.RawMessage(`{"base_url":"`+baseURL+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := target.Mode(protocol.OpenAICompletions, execution.OperationChatCompletion)
	if !ok {
		t.Fatalf("%s Chat route is missing", channelID)
	}
	return execution.NewAttemptSpec(execution.AttemptSpec{
		RequestID:      "native-path-request",
		AttemptID:      "native-path-attempt",
		Sequence:       1,
		ChannelID:      string(channelID),
		TargetConfig:   target.TargetConfig,
		RouteMode:      execution.RouteMode(mode),
		ClientProtocol: protocol.OpenAICompletions,
		Operation:      execution.OperationChatCompletion,
		ClientModel:    "client-model",
		UpstreamModel:  "upstream-model",
		Method:         http.MethodPost,
		Path:           "/v1/chat/completions",
		Header:         make(http.Header),
		Body:           []byte(`{"model":"client-model","messages":[{"role":"user","content":"hello"}]}`),
		Credential:     execution.NewCredentialSnapshot(1, 1, 1, []byte(`{"api_key":"`+apiKey+`"}`)),
	})
}

func openAIResponsesAttempt(t *testing.T, channelID channel.ID, baseURL string) execution.AttemptSpec {
	t.Helper()
	registry := channel.NewRegistry()
	target, err := registry.Resolve(channelID, json.RawMessage(`{"base_url":"`+baseURL+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := target.Mode(protocol.OpenAIResponses, execution.OperationResponsesCreate)
	if !ok {
		t.Fatalf("%s Responses route is missing", channelID)
	}
	return execution.NewAttemptSpec(execution.AttemptSpec{
		RequestID:      "responses-path-request",
		AttemptID:      "responses-path-attempt",
		Sequence:       1,
		ChannelID:      string(channelID),
		TargetConfig:   target.TargetConfig,
		RouteMode:      execution.RouteMode(mode),
		ClientProtocol: protocol.OpenAIResponses,
		Operation:      execution.OperationResponsesCreate,
		ClientModel:    "upstream-model",
		UpstreamModel:  "upstream-model",
		Method:         http.MethodPost,
		Path:           "/v1/responses",
		Header:         make(http.Header),
		Body:           []byte(`{"model":"upstream-model","input":"hello","stream":false}`),
		Credential:     execution.NewCredentialSnapshot(1, 1, 1, []byte(`{"api_key":"native-key"}`)),
	})
}

func deepSeekAnthropicAttempt(t *testing.T, baseURL string) execution.AttemptSpec {
	t.Helper()
	registry := channel.NewRegistry()
	target, err := registry.Resolve(channel.DeepSeek, json.RawMessage(`{"base_url":"`+baseURL+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := target.Mode(protocol.Anthropic, execution.OperationChatCompletion)
	if !ok {
		t.Fatal("DeepSeek Anthropic route is missing")
	}
	return execution.NewAttemptSpec(execution.AttemptSpec{
		RequestID:      "deepseek-anthropic-request",
		AttemptID:      "deepseek-anthropic-attempt",
		Sequence:       1,
		ChannelID:      string(channel.DeepSeek),
		TargetConfig:   target.TargetConfig,
		RouteMode:      execution.RouteMode(mode),
		ClientProtocol: protocol.Anthropic,
		Operation:      execution.OperationChatCompletion,
		ClientModel:    "client-model",
		UpstreamModel:  "upstream-model",
		Method:         http.MethodPost,
		Path:           "/v1/messages",
		Header:         make(http.Header),
		Body:           []byte(`{"model":"client-model","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`),
		Credential:     execution.NewCredentialSnapshot(1, 1, 1, []byte(`{"api_key":"native-key"}`)),
	})
}

func listModelsAttempt(t *testing.T, channelID channel.ID, baseURL string) execution.AttemptSpec {
	t.Helper()
	registry := channel.NewRegistry()
	target, err := registry.Resolve(channelID, json.RawMessage(`{"base_url":"`+baseURL+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	mode, ok := target.Mode(protocol.OpenAICompletions, execution.OperationListModels)
	if !ok {
		t.Fatalf("%s ListModels route is missing", channelID)
	}
	return execution.NewAttemptSpec(execution.AttemptSpec{
		RequestID:      "models-path-request",
		AttemptID:      "models-path-attempt",
		Sequence:       1,
		ChannelID:      string(channelID),
		TargetConfig:   target.TargetConfig,
		RouteMode:      execution.RouteMode(mode),
		ClientProtocol: protocol.OpenAICompletions,
		Operation:      execution.OperationListModels,
		Method:         http.MethodGet,
		Path:           "/v1/models",
		Header:         make(http.Header),
		Credential:     execution.NewCredentialSnapshot(1, 1, 1, []byte(`{"api_key":"native-key"}`)),
	})
}

func effectiveConfigForTest(
	t *testing.T,
	registry *channel.Registry,
	channelID channel.ID,
	params json.RawMessage,
) effectiveProviderConfig {
	t.Helper()
	resolved, err := registry.Resolve(channelID, params)
	if err != nil {
		t.Fatalf("Resolve(%s) error = %v", channelID, err)
	}
	config, err := buildEffectiveProviderConfig(resolved, true)
	if err != nil {
		t.Fatalf("buildEffectiveProviderConfig(%s) error = %v", channelID, err)
	}
	return config
}

type fakeManagedRuntime struct {
	shutdowns atomic.Int64
	done      chan struct{}
	once      sync.Once
}

func newFakeManagedRuntime() *fakeManagedRuntime {
	return &fakeManagedRuntime{done: make(chan struct{})}
}

func (*fakeManagedRuntime) Execute(context.Context, execution.AttemptSpec) execution.AttemptResult {
	return execution.AttemptResult{}
}

func (*fakeManagedRuntime) ExecuteStream(context.Context, execution.AttemptSpec, execution.StreamSink) execution.StreamResult {
	return execution.StreamResult{}
}

func (runtime *fakeManagedRuntime) BeginShutdown() <-chan struct{} {
	runtime.once.Do(func() {
		runtime.shutdowns.Add(1)
		close(runtime.done)
	})
	return runtime.done
}

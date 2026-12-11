package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"gpt-load/internal/catalog"
	"gpt-load/internal/channel"
	"gpt-load/internal/dialect"
	"gpt-load/internal/health"
	"gpt-load/internal/state"
	"gpt-load/internal/testutil/encryptiontest"
)

// HTTP 路径读取当前目录代次，不解密凭据或访问上游。
func TestModelLimitsHTTPReadsPublishedCatalog(t *testing.T) {
	keyService := encryptiontest.Service(t, "capacity-handler-test")
	manager := state.NewManager()
	_, err := manager.Publish(state.CompileInput{
		ChannelRegistry: channel.NewRegistry(),
		Groups:          []state.GroupConfig{{ConnectionType: "api_key", ID: 1, Name: "test", ChannelID: channel.OpenAI, Params: json.RawMessage(`{}`), Models: []state.ModelConfig{{ID: "upstream", Alias: "alias"}}, Enabled: true}},
		AccessKeys:      []state.AccessKeyConfig{{ID: 1, Name: "client", KeyHash: keyService.Hash("gl-test"), Status: state.AccessKeyStatusActive}},
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &catalog.Runtime{}
	generation := limitCatalog()
	generation.Providers["openai"] = generation.Providers["first"]
	runtime.Publish(generation)
	handler := NewHandlerWithLifecycle(manager, state.NewCredentialRegistry(), channel.NewRegistry(), nil, &decryptPanicEncryption{Service: keyService}, panicForwarder{}, dialect.NewSet(), health.NewStatsStore(), health.NewMutationCoordinator(), nil, nil, nil, nil, nil, nil, runtime, nil)
	handler.registry = panicRuntimeRegistry{}
	engine := gin.New()
	bindGatewayRoutesForTest(t, engine, handler)
	request := func() openAIModel {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		r.Header.Set("Authorization", "Bearer gl-test")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("response %d: %s", w.Code, w.Body.String())
		}
		var list openAIModelList
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Data) != 1 {
			t.Fatalf("list = %#v", list)
		}
		var raw struct {
			Data []map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"context_length", "max_input_tokens", "max_completion_tokens"} {
			if value, ok := raw.Data[0][field]; ok && string(value) == "null" {
				t.Fatalf("unknown %s must be omitted, not null", field)
			}
		}
		return list.Data[0]
	}
	// 专用 Codex 协商不应受到普通目录容量字段影响。
	codexRequest := func() string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/models?client_version=0.154.0", nil)
		r.Header.Set("Authorization", "Bearer gl-test")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("Codex response %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	withCatalog := codexRequest()
	handler.catalog = nil
	withoutCatalog := codexRequest()
	handler.catalog = runtime
	if withCatalog != withoutCatalog {
		t.Fatal("ordinary catalog changed Codex response")
	}
	first := request()
	if first.ContextLength == nil || *first.ContextLength != 128000 {
		t.Fatalf("initial context = %#v", first)
	}
	generation.Providers["openai"].Models["upstream"] = catalog.Model{Metadata: catalog.ModelMetadata{Limits: catalog.ModelLimits{Context: limitPointer(64000)}}}
	runtime.Publish(generation)
	second := request()
	if second.ContextLength == nil || *second.ContextLength != 64000 || second.MaxCompletionTokens != nil {
		t.Fatalf("updated context = %#v", second)
	}
	runtime.Publish(nil)
	third := request()
	if third.ContextLength != nil || third.MaxInputTokens != nil || third.MaxCompletionTokens != nil {
		t.Fatalf("missing catalog = %#v", third)
	}
}

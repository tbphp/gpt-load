package embedded

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	internalcache "github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type antigravityStatusTestError struct {
	status int
	body   string
}

func (err antigravityStatusTestError) Error() string   { return err.body }
func (err antigravityStatusTestError) StatusCode() int { return err.status }

func TestParseAntigravityCredentialJSONRequiresCanonicalStableIdentity(t *testing.T) {
	credential, err := ParseAntigravityCredentialJSON([]byte(`{
		"type":"antigravity",
		"access_token":"access-secret",
		"refresh_token":"refresh-secret",
		"account_id":"google-account-one",
		"email":"owner@example.com",
		"project_id":"project-one",
		"expires_in":3600,
		"timestamp":1770000000000,
		"expired":"2026-08-17T10:00:00Z",
		"last_refresh":"2026-08-17T09:00:00Z"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if credential.AccountID != "google-account-one" || credential.ProjectID != "project-one" ||
		credential.Email != "owner@example.com" {
		t.Fatalf("credential = %#v", credential)
	}

	for _, raw := range [][]byte{
		[]byte(`{"type":"antigravity","access_token":"a","refresh_token":"r","email":"owner@example.com","project_id":"project-one","expired":"2026-08-17T10:00:00Z"}`),
		[]byte(`{"type":"antigravity","access_token":"a","refresh_token":"r","account_id":"account-one","email":"owner@example.com","project_id":"project-one","expired":"2026-08-17T10:00:00Z","proxy":"http://example.invalid"}`),
		[]byte(`{"type":"antigravity","access_token":"a","access_token":"b","refresh_token":"r","account_id":"account-one","email":"owner@example.com","project_id":"project-one","expired":"2026-08-17T10:00:00Z"}`),
	} {
		if _, err := ParseAntigravityCredentialJSON(raw); err == nil {
			t.Fatalf("ParseAntigravityCredentialJSON(%s) error = nil", raw)
		}
	}
}

func TestAntigravityCredentialSecretValuesAreRedactable(t *testing.T) {
	credential, err := ParseAntigravityCredentialJSON([]byte(`{
		"type":"antigravity",
		"access_token":"access-secret",
		"refresh_token":"refresh-secret",
		"account_id":"google-account-one",
		"email":"owner@example.com",
		"project_id":"project-one",
		"expired":"2026-08-17T10:00:00Z"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range credential.SecretValues() {
		if secret == "" || !strings.Contains("access-secret refresh-secret google-account-one owner@example.com project-one", secret) {
			t.Fatalf("unexpected secret value %q", secret)
		}
	}
}

func TestCompleteAntigravityBrowserAuthorizationEnrichesIdentityAndProject(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/token":
			if err := request.ParseForm(); err != nil || request.Form.Get("grant_type") != "authorization_code" ||
				request.Form.Get("code") != "authorization-code" || request.Form.Get("redirect_uri") != AntigravityRedirectURI {
				t.Fatalf("token form = %#v, err=%v", request.Form, err)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"access_token":"access-secret","refresh_token":"refresh-secret","expires_in":3600}`))
		case "/userinfo":
			if got := request.Header.Get("Authorization"); got != "Bearer access-secret" {
				t.Fatalf("userinfo authorization = %q", got)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"id":"google-account-one","email":"owner@example.com","verified_email":true}`))
		case "/load":
			if got := request.Header.Get("Authorization"); got != "Bearer access-secret" {
				t.Fatalf("load authorization = %q", got)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"cloudaicompanionProject":"project-one"}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	credential, err := CompleteAntigravityBrowserAuthorization(context.Background(), BrowserAuthorizationCompletion{
		ExpectedState: "expected-state", ReturnedState: "expected-state", Code: "authorization-code",
	}, AntigravityOptions{
		TokenURL: server.URL + "/token", UserInfoURL: server.URL + "/userinfo",
		LoadCodeAssistURL: server.URL + "/load", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if credential.AccountID != "google-account-one" || credential.Email != "owner@example.com" ||
		credential.ProjectID != "project-one" || credential.AccessToken != "access-secret" ||
		credential.RefreshToken != "refresh-secret" {
		t.Fatalf("credential = %#v", credential)
	}
}

func TestDiscoverAntigravityProjectUsesCPAControlPlaneHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/load":
			if request.Header.Get("Accept") != "" || request.Header.Get("User-Agent") != misc.AntigravityRequestUserAgent("antigravity/hub/2.40.0 (aidev_client; os_type=darwin; arch=arm64; cl=1042482837)") ||
				request.Header.Get("X-Goog-Api-Client") != "" {
				t.Fatalf("loadCodeAssist headers = %#v", request.Header)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"allowedTiers":[{"id":"free-tier","isDefault":true}]}`))
		case "/onboard":
			if request.Header.Get("Accept") != "*/*" || request.Header.Get("User-Agent") != misc.AntigravityOnboardUserUserAgent("antigravity/hub/2.40.0 (aidev_client; os_type=darwin; arch=arm64; cl=1042482837)") ||
				request.Header.Get("X-Goog-Api-Client") != "" {
				t.Fatalf("onboardUser headers = %#v", request.Header)
			}
			var body map[string]any
			err := json.NewDecoder(request.Body).Decode(&body)
			metadata, metadataOK := body["metadata"].(map[string]any)
			if err != nil || body["tier_id"] != "free-tier" ||
				!metadataOK || metadata["ide_version"] != misc.AntigravityVersionFromUserAgent(misc.AntigravityOnboardUserUserAgent("antigravity/hub/2.40.0 (aidev_client; os_type=darwin; arch=arm64; cl=1042482837)")) {
				t.Fatalf("onboardUser body = %#v, error = %v", body, err)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"done":true,"response":{"projectId":"project-one"}}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	projectID, _, err := discoverAntigravityProject(t.Context(), "access-secret", AntigravityOptions{
		LoadCodeAssistURL: server.URL + "/load", OnboardUserURL: server.URL + "/onboard", HTTPClient: server.Client(),
	})
	if err != nil || projectID != "project-one" {
		t.Fatalf("discoverAntigravityProject() = %q, %v", projectID, err)
	}
}

func TestBeginAntigravityBrowserAuthorizationUsesFixedCallback(t *testing.T) {
	t.Parallel()

	authorization, err := BeginAntigravityBrowserAuthorization()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(authorization.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	if authorization.State == "" || parsed.Query().Get("redirect_uri") != AntigravityRedirectURI ||
		parsed.Query().Get("state") != authorization.State {
		t.Fatalf("authorization = %#v", authorization)
	}
}

func TestRefreshAntigravityCredentialOnceKeepsIdentityAndExistingProject(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/token":
			if err := request.ParseForm(); err != nil || request.Form.Get("grant_type") != "refresh_token" ||
				request.Form.Get("refresh_token") != "refresh-secret" {
				t.Errorf("refresh form = %#v, err=%v", request.Form, err)
			}
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"access_token":"new-access-secret","expires_in":3600}`))
		case "/userinfo":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"id":"google-account-one","email":"renamed@example.com","verified_email":true}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	refreshed, err := RefreshAntigravityCredentialOnce(context.Background(), AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "old-access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2026-08-17T10:00:00Z",
	}, AntigravityOptions{
		TokenURL: server.URL + "/token", UserInfoURL: server.URL + "/userinfo", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.AccessToken != "new-access-secret" || refreshed.RefreshToken != "refresh-secret" ||
		refreshed.AccountID != "google-account-one" || refreshed.Email != "renamed@example.com" ||
		refreshed.ProjectID != "project-one" {
		t.Fatalf("refreshed = %#v", refreshed)
	}
}

func TestRefreshAntigravityCredentialOncePreservesTokenRetryAfter(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Retry-After", "1800")
		writer.WriteHeader(http.StatusTooManyRequests)
		_, _ = writer.Write([]byte(`{"error":"temporarily_unavailable"}`))
	}))
	defer server.Close()

	_, err := RefreshAntigravityCredentialOnce(context.Background(), AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "old-access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2026-08-17T10:00:00Z",
	}, AntigravityOptions{TokenURL: server.URL, HTTPClient: server.Client()})
	var tokenErr *AntigravityTokenEndpointError
	if !errors.As(err, &tokenErr) || tokenErr.StatusCode != http.StatusTooManyRequests ||
		tokenErr.Code != "temporarily_unavailable" || tokenErr.RetryAfter != 30*time.Minute {
		t.Fatalf("RefreshAntigravityCredentialOnce() error = %#v", err)
	}
}

func TestImportAntigravityCredentialEnrichesNativeCPAFile(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/userinfo":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"id":"google-account-one","email":"owner@example.com","verified_email":true}`))
		case "/load":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"projectId":"verified-project"}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	credential, err := ImportAntigravityCredential(context.Background(), []byte(`{
		"type":"antigravity",
		"access_token":"access-secret",
		"refresh_token":"refresh-secret",
		"email":"owner@example.com",
		"project_id":"unverified-project",
		"expires_in":3600,
		"timestamp":1770000000000,
		"expired":"2030-01-01T00:00:00Z",
		"disabled":false,
		"prefix":"team-a",
		"note":"source note",
		"websockets":false
	}`), AntigravityOptions{
		UserInfoURL: server.URL + "/userinfo", LoadCodeAssistURL: server.URL + "/load", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if credential.AccountID != "google-account-one" || credential.ProjectID != "verified-project" ||
		credential.Email != "owner@example.com" {
		t.Fatalf("credential = %#v", credential)
	}
	canonical, err := MarshalAntigravityCredential(credential)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"disabled", "prefix", "note", "websockets"} {
		if strings.Contains(string(canonical), field) {
			t.Fatalf("canonical credential retained CPA control %q: %s", field, canonical)
		}
	}
}

func TestImportAntigravityCredentialAcceptsDownloadedCanonicalFile(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/userinfo":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"id":"google-account-one","email":"renamed@example.com","verified_email":true}`))
		case "/load":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"projectId":"verified-project"}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	raw := `{
		"type":"antigravity",
		"access_token":"access-secret",
		"refresh_token":"refresh-secret",
		"account_id":"google-account-one",
		"email":"owner@example.com",
		"project_id":"downloaded-project",
		"expires_in":3600,
		"timestamp":1770000000000,
		"expired":"2030-01-01T00:00:00Z",
		"last_refresh":"2029-12-31T23:00:00Z"
	}`
	options := AntigravityOptions{
		UserInfoURL: server.URL + "/userinfo", LoadCodeAssistURL: server.URL + "/load", HTTPClient: server.Client(),
	}
	credential, err := ImportAntigravityCredential(t.Context(), []byte(raw), options)
	if err != nil {
		t.Fatal(err)
	}
	if credential.AccountID != "google-account-one" || credential.Email != "renamed@example.com" ||
		credential.ProjectID != "verified-project" {
		t.Fatalf("credential = %#v", credential)
	}
	if _, err := ImportAntigravityCredential(
		t.Context(),
		[]byte(strings.Replace(raw, `"account_id":"google-account-one"`, `"account_id":"different-account"`, 1)),
		options,
	); err == nil {
		t.Fatal("ImportAntigravityCredential() accepted a mismatched canonical account ID")
	}
}

func TestImportAntigravityCredentialRejectsNativeFileEmailMismatch(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/userinfo" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"id":"google-account-one","email":"renamed@example.com","verified_email":true}`))
	}))
	defer server.Close()

	_, err := ImportAntigravityCredential(t.Context(), []byte(`{
		"type":"antigravity",
		"access_token":"access-secret",
		"refresh_token":"refresh-secret",
		"email":"owner@example.com",
		"project_id":"project-one",
		"expired":"2030-01-01T00:00:00Z"
	}`), AntigravityOptions{UserInfoURL: server.URL + "/userinfo", HTTPClient: server.Client()})
	if err == nil {
		t.Fatal("ImportAntigravityCredential() accepted a native file with mismatched email")
	}
}

func TestImportAntigravityCredentialRefreshesAtMostOnce(t *testing.T) {
	t.Parallel()

	var tokenCalls int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/token":
			tokenCalls++
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"access_token":"new-access-secret","expires_in":3600}`))
		case "/userinfo":
			writer.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	_, err := ImportAntigravityCredential(t.Context(), []byte(`{
		"type":"antigravity",
		"access_token":"expired-access-secret",
		"refresh_token":"refresh-secret",
		"email":"owner@example.com",
		"expired":"2020-01-01T00:00:00Z"
	}`), AntigravityOptions{
		TokenURL: server.URL + "/token", UserInfoURL: server.URL + "/userinfo", HTTPClient: server.Client(),
	})
	if err == nil {
		t.Fatal("ImportAntigravityCredential() error = nil, want userinfo rejection")
	}
	if tokenCalls != 1 {
		t.Fatalf("token calls = %d, want one refresh attempt", tokenCalls)
	}
}

func TestParseAntigravityImportedCredentialRequiresBooleanDisabled(t *testing.T) {
	base := `{"type":"antigravity","access_token":"access-secret","refresh_token":"refresh-secret","email":"owner@example.com","expires_in":3600,"timestamp":1770000000000}`
	for _, raw := range []string{
		strings.TrimSuffix(base, "}") + `,"disabled":null}`,
		strings.TrimSuffix(base, "}") + `,"disabled":"false"}`,
	} {
		if _, err := parseAntigravityImportedCredential([]byte(raw)); err == nil {
			t.Fatalf("parseAntigravityImportedCredential(%s) error = nil", raw)
		}
	}
}

func TestParseAntigravityImportedCredentialRejectsMalformedCPAControlMetadata(t *testing.T) {
	raw := []byte(`{
		"type":"antigravity",
		"access_token":"access-secret",
		"refresh_token":"refresh-secret",
		"email":"owner@example.com",
		"expires_in":3600,
		"timestamp":1770000000000,
		"prefix":123
	}`)
	if _, err := parseAntigravityImportedCredential(raw); err == nil {
		t.Fatal("parseAntigravityImportedCredential() accepted malformed CPA prefix metadata")
	}
}

func TestDiscoverAntigravityModelsUsesOnlyLiveAccountModels(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/models" {
			http.NotFound(writer, request)
			return
		}
		if got := request.Header.Get("Authorization"); got != "Bearer access-secret" {
			t.Errorf("models authorization = %q", got)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{
			"models":{
				"gemini-live":{"displayName":"Gemini Live"},
				"chat_20706":{"displayName":"Internal"},
				"bad\nmodel":{"displayName":"Invalid"},
				"bad\u0001model":{"displayName":"Invalid"}
			}
		}`))
	}))
	defer server.Close()

	models, err := DiscoverAntigravityModels(context.Background(), AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}, AntigravityOptions{FetchModelsURL: server.URL + "/models", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "gemini-live" || models[0].DisplayName != "Gemini Live" {
		t.Fatalf("models = %#v", models)
	}
}

func TestDiscoverAntigravityModelsRejectsExcessiveModelMap(t *testing.T) {
	t.Parallel()
	const oversizedModelCount = 20_001

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		models := make(map[string]any, oversizedModelCount)
		for index := 0; index < oversizedModelCount; index++ {
			models[fmt.Sprintf("gemini-test-%d", index)] = map[string]any{}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"models": models})
	}))
	defer server.Close()

	_, err := DiscoverAntigravityModels(t.Context(), AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}, AntigravityOptions{FetchModelsURL: server.URL, HTTPClient: server.Client()})
	if err == nil {
		t.Fatal("DiscoverAntigravityModels() error = nil, want oversized live model map rejection")
	}
}

func TestFetchAntigravityPlanUsesDefaultHubRequest(t *testing.T) {
	const userAgent = "antigravity/hub/2.40.0 (aidev_client; os_type=darwin; arch=arm64; cl=1042482837)"
	calls := 0
	client := &http.Client{Transport: claudeRoundTripperFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		if request.Method != http.MethodPost || request.URL.String() != "https://daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist" {
			t.Errorf("plan request = %s %s", request.Method, request.URL)
		}
		if request.Header.Get("User-Agent") != userAgent || request.Header.Get("Accept") != "" ||
			request.Header.Get("Authorization") != "Bearer access-secret" || request.Header.Get("Content-Type") != "application/json" {
			t.Errorf("plan request headers = %#v", request.Header)
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"currentTier":{"id":"free-tier"}}`)), Request: request,
		}, nil
	})}
	plan, _, _, _, err := fetchAntigravityPlan(t.Context(), AntigravityCredential{AccessToken: "access-secret"}, AntigravityOptions{HTTPClient: client})
	if err != nil || plan != "free-tier" || calls != 1 {
		t.Fatalf("plan/error/calls = %q/%v/%d", plan, err, calls)
	}
}

func TestObserveAntigravityAccountDoesNotInventQuota(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/load":
			_, _ = writer.Write([]byte(`{
				"currentTier":{"id":"free-tier"},
				"paidTier":{"id":"google-one-ai","availableCredits":[
					{"creditType":"GOOGLE_ONE_AI","creditAmount":"25000","minimumCreditAmountForUsage":"50"}
				]}
			}`))
		case "/quota":
			_, _ = writer.Write([]byte(`{
				"groups":[{"displayName":"Gemini Models","buckets":[
					{"bucketId":"gemini-weekly","displayName":"Weekly Limit Remaining","window":"weekly","resetTime":"2030-01-01T00:00:00Z","remainingFraction":0.75}
				]}]
			}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	observation, err := ObserveAntigravityAccount(context.Background(), AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}, AntigravityOptions{
		LoadCodeAssistURL: server.URL + "/load", RetrieveUserQuotaURL: server.URL + "/quota", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if observation.PlanID != "google-one-ai" || !observation.CreditsObserved || observation.GoogleOneAICredits == nil ||
		observation.GoogleOneAICredits.Amount != 25000 || observation.GoogleOneAICredits.MinimumAmount != 50 {
		t.Fatalf("observation = %#v", observation)
	}
	if len(observation.QuotaGroups) != 1 || len(observation.QuotaGroups[0].Buckets) != 1 ||
		observation.QuotaGroups[0].Buckets[0].ID != "gemini-weekly" ||
		observation.QuotaGroups[0].Buckets[0].RemainingFraction == nil ||
		*observation.QuotaGroups[0].Buckets[0].RemainingFraction != 0.75 {
		t.Fatalf("quota groups = %#v", observation.QuotaGroups)
	}
}

func TestObserveAntigravityAccountDistinguishesEmptyAndMissingCredits(t *testing.T) {
	tests := []struct {
		name            string
		loadResponse    string
		creditsObserved bool
	}{
		{
			name:            "explicit empty credits",
			loadResponse:    `{"currentTier":{"id":"free-tier"},"paidTier":{"availableCredits":[]}}`,
			creditsObserved: true,
		},
		{
			name:            "missing credits field",
			loadResponse:    `{"currentTier":{"id":"free-tier"},"paidTier":{}}`,
			creditsObserved: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch request.URL.Path {
				case "/load":
					_, _ = writer.Write([]byte(test.loadResponse))
				case "/quota":
					_, _ = writer.Write([]byte(`{"groups":[{"displayName":"Gemini","buckets":[{"bucketId":"weekly","window":"weekly","remainingFraction":1}]}]}`))
				default:
					http.NotFound(writer, request)
				}
			}))
			defer server.Close()

			observation, err := ObserveAntigravityAccount(t.Context(), AntigravityCredential{
				Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
				AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
				Expire: "2030-01-01T00:00:00Z",
			}, AntigravityOptions{
				LoadCodeAssistURL: server.URL + "/load", RetrieveUserQuotaURL: server.URL + "/quota", HTTPClient: server.Client(),
			})
			if err != nil || observation.CreditsObserved != test.creditsObserved || observation.GoogleOneAICredits != nil {
				t.Fatalf("observation = %#v, error = %v", observation, err)
			}
		})
	}
}

func TestObserveAntigravityAccountKeepsSuccessfulPartialSource(t *testing.T) {
	tests := []struct {
		name                string
		loadStatus          int
		quotaStatus         int
		wantAccountObserved bool
		wantQuotaObserved   bool
	}{
		{name: "quota survives plan failure", loadStatus: http.StatusServiceUnavailable, quotaStatus: http.StatusOK, wantQuotaObserved: true},
		{name: "plan survives quota failure", loadStatus: http.StatusOK, quotaStatus: http.StatusServiceUnavailable, wantAccountObserved: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				switch request.URL.Path {
				case "/load":
					writer.WriteHeader(test.loadStatus)
					if test.loadStatus == http.StatusOK {
						_, _ = writer.Write([]byte(`{"currentTier":{"id":"free-tier"}}`))
					}
				case "/quota":
					writer.WriteHeader(test.quotaStatus)
					if test.quotaStatus == http.StatusOK {
						_, _ = writer.Write([]byte(`{"groups":[{"displayName":"Gemini Models","buckets":[{"bucketId":"weekly","window":"weekly","resetTime":"2030-01-01T00:00:00Z","remainingFraction":0.5}]}]}`))
					}
				}
			}))
			defer server.Close()

			observation, err := ObserveAntigravityAccount(t.Context(), AntigravityCredential{
				Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
				AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
				Expire: "2030-01-01T00:00:00Z",
			}, AntigravityOptions{
				LoadCodeAssistURL: server.URL + "/load", RetrieveUserQuotaURL: server.URL + "/quota", HTTPClient: server.Client(),
			})
			if err != nil || observation.AccountObserved != test.wantAccountObserved ||
				observation.QuotaObserved != test.wantQuotaObserved || len(observation.IncompleteSources) != 1 {
				t.Fatalf("observation = %#v, error = %v", observation, err)
			}
		})
	}
}

func TestObserveAntigravityAccountPreservesAuthorizationFailureWhenAllSourcesReject(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	_, err := ObserveAntigravityAccount(t.Context(), AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}, AntigravityOptions{
		LoadCodeAssistURL: server.URL + "/load", RetrieveUserQuotaURL: server.URL + "/quota", HTTPClient: server.Client(),
	})
	var upstream *AntigravityUpstreamHTTPError
	if !errors.As(err, &upstream) || upstream.StatusCode != http.StatusUnauthorized {
		t.Fatalf("error = %v, want bounded 401", err)
	}
}

func TestAntigravityGoogleOneAICreditsIgnoresUnavailableBalance(t *testing.T) {
	t.Parallel()

	credits, observed, err := antigravityGoogleOneAICredits(map[string]any{
		"availableCredits": []any{
			map[string]any{
				"creditType":                  "GOOGLE_ONE_AI",
				"minimumCreditAmountForUsage": "50",
			},
		},
	})
	if err != nil {
		t.Fatalf("antigravityGoogleOneAICredits() error = %v", err)
	}
	if credits != nil || observed {
		t.Fatalf("antigravityGoogleOneAICredits() = %#v/%t, want unavailable balance", credits, observed)
	}
}

func TestAntigravityExecutionOnlyBridgeUsesOneFixedUpstreamDispatch(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls++
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		if strings.Contains(string(body), `"enabledCreditTypes"`) {
			t.Errorf("execution-only request must not opt into Google One AI credits: %s", body)
		}
		if request.Header.Get("Authorization") != "Bearer access-secret" {
			t.Errorf("authorization = %q", request.Header.Get("Authorization"))
		}
		switch request.URL.Path {
		case "/v1internal:generateContent":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}}`))
		case "/v1internal:countTokens":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"totalTokens":3}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	executor := newAntigravityHTTPExecutor(server.URL)
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	request := ExecuteRequest{
		Model: "gemini-live", Format: "gemini",
		Payload:         []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
		OriginalRequest: []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
	}
	response, err := executor.ExecuteCanonical(context.Background(), "credential-one", credential, request)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !strings.Contains(string(response.Payload), `"text":"ok"`) {
		t.Fatalf("calls=%d response=%s", calls, response.Payload)
	}
	count, err := executor.CountTokensCanonical(context.Background(), "credential-one", credential, request)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !strings.Contains(string(count.Payload), "3") {
		t.Fatalf("calls=%d count=%s", calls, count.Payload)
	}
}

func TestAntigravityExecutionOnlyBridgeScopesConnectionsByCredential(t *testing.T) {
	connections := make(map[string][]string)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		authorization := request.Header.Get("Authorization")
		connections[authorization] = append(connections[authorization], request.RemoteAddr)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}}`))
	}))
	defer server.Close()

	executor := newAntigravityHTTPExecutor(server.URL)
	request := ExecuteRequest{
		Model: "gemini-live", Format: "gemini",
		Payload:         []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
		OriginalRequest: []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
	}
	credential := func(accessToken string) AntigravityCredential {
		return AntigravityCredential{
			Type: ProviderAntigravity, AccessToken: accessToken, RefreshToken: "refresh-secret",
			AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
			Expire: "2030-01-01T00:00:00Z",
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := executor.ExecuteCanonical(t.Context(), "credential-one", credential("access-one"), request); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := executor.ExecuteCanonical(t.Context(), "credential-two", credential("access-two"), request); err != nil {
		t.Fatal(err)
	}

	first := connections["Bearer access-one"]
	second := connections["Bearer access-two"]
	if len(first) != 2 || first[0] != first[1] {
		t.Fatalf("same credential connections = %#v, want one reused connection", first)
	}
	if len(second) != 1 || second[0] == first[0] {
		t.Fatalf("cross-credential connections = %#v / %#v, want isolated pools", first, second)
	}
}

func TestAntigravityRejectsForeignCompactionBeforeDispatch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	executor := newAntigravityHTTPExecutor(server.URL)
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	request := ExecuteRequest{
		Model: "gemini-live", Format: "openai-response",
		Payload: []byte(`{"model":"gemini-live","input":[{"type":"compaction","encrypted_content":"foreign-capsule"}]}`),
	}
	for _, stream := range []bool{false, true} {
		var err error
		if stream {
			_, err = executor.ExecuteStreamCanonical(t.Context(), "credential-one", credential, request)
		} else {
			_, err = executor.ExecuteCanonical(t.Context(), "credential-one", credential, request)
		}
		var failure *AntigravityExecutionError
		if !errors.As(err, &failure) || failure.StatusCode() != http.StatusBadRequest || calls.Load() != 0 {
			t.Fatalf("stream=%t error=%v upstream calls=%d", stream, err, calls.Load())
		}
	}
}

func TestAntigravityExecutionOnlyBridgeRejectsRedirects(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writer.Header().Set("Location", "/redirected")
		writer.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	_, err := newAntigravityHTTPExecutor(server.URL).ExecuteCanonical(t.Context(), "credential-one", AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}, ExecuteRequest{
		Model: "gemini-live", Format: "gemini",
		Payload:         []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
		OriginalRequest: []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
		ProxyURL:        "direct",
	})
	if !errors.Is(err, ErrRedirectNotAllowed) || calls.Load() != 1 {
		t.Fatalf("redirect result = %v, calls = %d", err, calls.Load())
	}
}

func TestAntigravityExecutionOnlyBridgeDoesNotRetryOrKeepPrivateCooldown(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls++
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusTooManyRequests)
		_, _ = writer.Write([]byte(`{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"reason":"RATE_LIMIT_EXCEEDED"},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"0.45s"}]}}`))
	}))
	defer server.Close()

	executor := newAntigravityHTTPExecutor(server.URL)
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	request := ExecuteRequest{
		Model: "gemini-live", Format: "gemini",
		Payload:         []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
		OriginalRequest: []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
	}
	for attempt := 0; attempt < 2; attempt++ {
		_, err := executor.ExecuteCanonical(context.Background(), "credential-one", credential, request)
		var upstream *AntigravityExecutionError
		if !errors.As(err, &upstream) || upstream.StatusCode() != http.StatusTooManyRequests ||
			upstream.ErrorType() != "RESOURCE_EXHAUSTED" || upstream.ErrorCode() != "RATE_LIMIT_EXCEEDED" {
			t.Fatalf("attempt %d error = %v", attempt, err)
		}
		if retryAfter := upstream.RetryAfter(); retryAfter == nil || *retryAfter != 450*time.Millisecond {
			t.Fatalf("attempt %d retry after = %v", attempt, retryAfter)
		}
	}
	if calls != 2 {
		t.Fatalf("upstream calls = %d, want one dispatch for each GPT-Load attempt", calls)
	}
}

func TestAntigravityExecutionOnlyBridgeBlocksSDKSameAuthRetries(t *testing.T) {
	// CPA 8.1.9 起会对这些失败用同一凭据自行重发；网关的一次尝试只能产生一次上游请求。
	failures := []struct {
		name, contentType, body string
		status                  int
	}{
		{"plain_502", "text/plain", "502 Bad Gateway", http.StatusBadGateway},
		{"overloaded_503", "application/json", `{"error":{"code":503,"message":"prefill_queue_overloaded","status":"UNAVAILABLE"}}`, http.StatusServiceUnavailable},
		{"tpu_500", "application/json", `{"error":{"code":500,"message":"TPU device returned error","status":"INTERNAL"}}`, http.StatusInternalServerError},
		{"overloaded_429", "application/json", `{"error":{"code":429,"message":"overloaded_too_many_retries_per_request","status":"RESOURCE_EXHAUSTED"}}`, http.StatusTooManyRequests},
		{"incomplete_envelope_400", "application/json", `{"error":{"code":400,"message":"Incomplete envelope: unexpected EOF","status":"INVALID_ARGUMENT"}}`, http.StatusBadRequest},
	}
	operations := []struct {
		name, model string
		stream      bool
	}{
		{"generate", "gemini-live", false},
		{"stream", "gemini-live", true},
		{"image", "gemini-3-pro-image", false},
	}
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	for _, failure := range failures {
		for _, operation := range operations {
			t.Run(failure.name+"/"+operation.name, func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
					calls.Add(1)
					writer.Header().Set("Content-Type", failure.contentType)
					writer.WriteHeader(failure.status)
					_, _ = io.WriteString(writer, failure.body)
				}))
				defer server.Close()
				executor := newAntigravityHTTPExecutor(server.URL)
				request := ExecuteRequest{
					Model: operation.model, Format: "gemini",
					Payload:         []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
					OriginalRequest: []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
				}
				var err error
				if operation.stream {
					var response *ExecuteStreamResponse
					response, err = executor.ExecuteStreamCanonical(t.Context(), "credential-one", credential, request)
					if err == nil {
						for chunk := range response.Chunks {
							if chunk.Err != nil && err == nil {
								err = chunk.Err
							}
						}
					}
				} else {
					_, err = executor.ExecuteCanonical(t.Context(), "credential-one", credential, request)
				}
				var upstream *AntigravityExecutionError
				if !errors.As(err, &upstream) || upstream.StatusCode() != failure.status || calls.Load() != 1 {
					t.Fatalf("error=%v upstream calls=%d, want status %d from one dispatch", err, calls.Load(), failure.status)
				}
			})
		}
	}
}

func TestAntigravityExecutionOnlyBridgeAdvancesContinuationWithoutLegRetries(t *testing.T) {
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			var firstLegCalls, secondLegCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Error(err)
				}
				if strings.Contains(string(body), `"continuationToken":"leg-two"`) {
					// 下一段续写可以发起，但失败后不能由 SDK 重发同一续写令牌。
					secondLegCalls.Add(1)
					writer.Header().Set("Content-Type", "application/json")
					writer.WriteHeader(http.StatusGatewayTimeout)
					_, _ = io.WriteString(writer, `{"error":{"code":504,"message":"TPU device returned error","status":"DEADLINE_EXCEEDED"}}`)
					return
				}
				firstLegCalls.Add(1)
				leg := `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"part one"}]},"finishReason":"CONTINUATION","continuationToken":"leg-two"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":2,"totalTokenCount":4}}}`
				if stream {
					writer.Header().Set("Content-Type", "text/event-stream")
					leg = "data: " + leg + "\n\n"
				} else {
					writer.Header().Set("Content-Type", "application/json")
				}
				_, _ = io.WriteString(writer, leg)
			}))
			defer server.Close()
			executor := newAntigravityHTTPExecutor(server.URL)
			// Gemini 原生格式会把续写令牌透传给客户端；OpenAI Chat 由 CPA 发起下一段。
			request := ExecuteRequest{
				Model: "gemini-live", Format: "openai",
				Payload:         []byte(`{"model":"gemini-live","messages":[{"role":"user","content":"hello"}]}`),
				OriginalRequest: []byte(`{"model":"gemini-live","messages":[{"role":"user","content":"hello"}]}`),
			}
			if stream {
				response, err := executor.ExecuteStreamCanonical(t.Context(), "credential-one", credential, request)
				if err == nil {
					for range response.Chunks {
					}
				}
			} else {
				_, _ = executor.ExecuteCanonical(t.Context(), "credential-one", credential, request)
			}
			if firstLegCalls.Load() != 1 || secondLegCalls.Load() != 1 {
				t.Fatalf("first/second leg dispatches = %d/%d, want 1/1", firstLegCalls.Load(), secondLegCalls.Load())
			}
		})
	}
}

func TestAntigravityForbiddenIsNotMarkedRequestScoped(t *testing.T) {
	err := normalizeAntigravityExecutionError(antigravityStatusTestError{
		status: http.StatusForbidden,
		body:   `{"error":{"status":"PERMISSION_DENIED"}}`,
	})
	var scoped interface{ IsRequestScoped() bool }
	if !errors.As(err, &scoped) || scoped.IsRequestScoped() {
		t.Fatalf("normalized error = %#v, want non-request-scoped 403", err)
	}
}

func TestAntigravityExecutionErrorPrefersExplicitCreditExhaustion(t *testing.T) {
	err := normalizeAntigravityExecutionError(antigravityStatusTestError{
		status: http.StatusTooManyRequests,
		body:   `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"reason":"RATE_LIMIT_EXCEEDED"},{"reason":"CREDITS_EXHAUSTED"}]}}`,
	})
	var normalized *AntigravityExecutionError
	if !errors.As(err, &normalized) || normalized.ErrorCode() != "CREDITS_EXHAUSTED" ||
		normalized.Error() != "Antigravity Google One AI credits are unavailable" {
		t.Fatalf("normalized credit exhaustion = %#v", err)
	}
}

func TestNormalizeAntigravityExecutionErrorPreservesWrappedStatusFields(t *testing.T) {
	inner := antigravityStatusTestError{
		status: http.StatusTooManyRequests,
		body:   `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"reason":"INSUFFICIENT_G1_CREDITS_BALANCE"}]}}`,
	}
	err := normalizeAntigravityExecutionError(fmt.Errorf("execute Antigravity request: %w", inner))
	var normalized *AntigravityExecutionError
	if !errors.As(err, &normalized) || normalized.ErrorType() != "RESOURCE_EXHAUSTED" ||
		normalized.ErrorCode() != "INSUFFICIENT_G1_CREDITS_BALANCE" {
		t.Fatalf("normalized error = %#v", err)
	}
}

func TestAntigravityExecutionOnlyBridgeNeverRefreshesPreparedNearExpiryToken(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls++
		if request.URL.Path != "/v1internal:generateContent" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}}`))
	}))
	defer server.Close()

	response, err := newAntigravityHTTPExecutor(server.URL).ExecuteCanonical(t.Context(), "credential-one", AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: time.Now().UTC().Add(time.Second).Format(time.RFC3339),
	}, ExecuteRequest{
		Model: "gemini-live", Format: "gemini",
		Payload:         []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
		OriginalRequest: []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`),
	})
	if err != nil || !strings.Contains(string(response.Payload), `"candidates"`) || calls != 1 {
		t.Fatalf("response=%s calls=%d error=%v", response.Payload, calls, err)
	}
}

func TestAntigravityExecutionOnlyBridgeConvertsDeclaredUnaryProtocols(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if got := request.Header.Get("User-Agent"); got != misc.AntigravityRequestUserAgent("antigravity/hub/2.40.0 (aidev_client; os_type=darwin; arch=arm64; cl=1042482837)") {
			t.Errorf("execution identity = %q; want the pinned client version", got)
		}
		if request.URL.Path != "/v1internal:generateContent" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"cachedContentTokenCount":2,"candidatesTokenCount":3,"thoughtsTokenCount":4,"totalTokenCount":12}}`))
	}))
	defer server.Close()

	executor := newAntigravityHTTPExecutor(server.URL)
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	tests := []struct {
		name      string
		format    string
		body      string
		want      string
		wantUsage string
	}{
		{
			name: "Gemini", format: "gemini", want: `"candidates"`, wantUsage: `"thoughtsTokenCount":4`,
			body: `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
		},
		{
			name: "Anthropic", format: "claude", want: `"content"`, wantUsage: `"input_tokens":3,"output_tokens":7,"cache_read_input_tokens":2`,
			body: `{"model":"gemini-live","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name: "OpenAI Chat", format: "openai", want: `"choices"`, wantUsage: `"completion_tokens":7`,
			body: `{"model":"gemini-live","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name: "OpenAI Responses", format: "openai-response", want: `"output"`, wantUsage: `"output_tokens":7`,
			body: `{"model":"gemini-live","input":"hello"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response, err := executor.ExecuteCanonical(t.Context(), "credential-one", credential, ExecuteRequest{
				Model: "gemini-live", Format: test.format, Payload: []byte(test.body), OriginalRequest: []byte(test.body),
			})
			if err != nil || !json.Valid(response.Payload) || !strings.Contains(string(response.Payload), test.want) ||
				!strings.Contains(string(response.Payload), test.wantUsage) {
				t.Fatalf("response=%s error=%v", response.Payload, err)
			}
		})
	}
}

func TestAntigravityBridgeKeepsMidConversationInstructionsInPlace(t *testing.T) {
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	tests := []struct {
		name   string
		format string
		body   string
	}{
		{
			name: "OpenAI Chat", format: "openai",
			body: `{"model":"gemini-live","messages":[{"role":"system","content":"global instruction"},{"role":"user","content":"first question"},{"role":"assistant","content":"first answer"},{"role":"user","content":"second question"},{"role":"system","content":"mid instruction"},{"role":"user","content":"final question"}]}`,
		},
		{
			name: "OpenAI Responses", format: "openai-response",
			body: `{"model":"gemini-live","input":[{"role":"system","content":"global instruction"},{"role":"user","content":"first question"},{"role":"assistant","content":"first answer"},{"role":"user","content":"second question"},{"role":"developer","content":"mid instruction"},{"role":"user","content":"final question"}]}`,
		},
		{
			name: "Anthropic", format: "claude",
			body: `{"model":"gemini-live","max_tokens":64,"system":"global instruction","messages":[{"role":"user","content":"first question"},{"role":"assistant","content":"first answer"},{"role":"user","content":"second question"},{"role":"system","content":"mid instruction"},{"role":"user","content":"final question"}]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			outbound := make(chan []byte, 1)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path != "/v1internal:generateContent" {
					http.NotFound(writer, request)
					return
				}
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Error(err)
				}
				select {
				case outbound <- body:
				default:
					t.Error("unexpected second upstream dispatch")
				}
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}}`))
			}))
			defer server.Close()

			executor := newAntigravityHTTPExecutor(server.URL)
			if _, err := executor.ExecuteCanonical(t.Context(), "credential-one", credential, ExecuteRequest{
				Model: "gemini-live", Format: test.format, Payload: []byte(test.body), OriginalRequest: []byte(test.body),
			}); err != nil {
				t.Fatal(err)
			}
			var received struct {
				Request struct {
					SystemInstruction struct {
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					} `json:"systemInstruction"`
					Contents []struct {
						Role  string `json:"role"`
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					} `json:"contents"`
				} `json:"request"`
			}
			body := <-outbound
			if err := json.Unmarshal(body, &received); err != nil {
				t.Fatalf("decode upstream body: %v", err)
			}
			var system string
			for _, part := range received.Request.SystemInstruction.Parts {
				system += part.Text + "\n"
			}
			var turns []string
			for _, content := range received.Request.Contents {
				for _, part := range content.Parts {
					if part.Text != "" {
						turns = append(turns, content.Role+": "+part.Text)
					}
				}
			}
			// gpt-load 放行中途系统指令的前提：它以标记过的用户内容留在原位，不并入全局指令。
			want := []string{
				"user: first question", "model: first answer", "user: second question",
				"user: <system-reminder>\nmid instruction\n</system-reminder>", "user: final question",
			}
			if !strings.Contains(system, "global instruction") || strings.Contains(system, "mid instruction") ||
				strings.Join(turns, "\x00") != strings.Join(want, "\x00") {
				t.Fatalf("mid-conversation instruction did not stay in place: system=%q contents=%q", system, turns)
			}
		})
	}
}

func TestAntigravityExecutionOnlyBridgeConvertsDeclaredStreamingProtocols(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if got := request.Header.Get("User-Agent"); got != misc.AntigravityRequestUserAgent("antigravity/hub/2.40.0 (aidev_client; os_type=darwin; arch=arm64; cl=1042482837)") {
			t.Errorf("stream identity = %q; want the pinned client version", got)
		}
		if request.URL.Path != "/v1internal:streamGenerateContent" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		_, _ = writer.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"cachedContentTokenCount":2,"candidatesTokenCount":3,"thoughtsTokenCount":4,"totalTokenCount":12}}}` + "\n"))
	}))
	defer server.Close()

	executor := newAntigravityHTTPExecutor(server.URL)
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	tests := []struct {
		name      string
		format    string
		body      string
		want      string
		wantUsage string
	}{
		{
			name: "Gemini", format: "gemini", want: `"candidates"`, wantUsage: `"thoughtsTokenCount":4`,
			body: `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
		},
		{
			name: "Anthropic", format: "claude", want: `"content_block"`, wantUsage: `"output_tokens":7`,
			body: `{"model":"gemini-live","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name: "OpenAI Chat", format: "openai", want: `"choices"`, wantUsage: `"completion_tokens":7`,
			body: `{"model":"gemini-live","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name: "OpenAI Responses", format: "openai-response", want: "response.", wantUsage: `"output_tokens":7`,
			body: `{"model":"gemini-live","input":"hello"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response, err := executor.ExecuteStreamCanonical(t.Context(), "credential-one", credential, ExecuteRequest{
				Model: "gemini-live", Format: test.format, Payload: []byte(test.body), OriginalRequest: []byte(test.body),
			})
			if err != nil || response == nil {
				t.Fatalf("ExecuteStreamCanonical() = %#v, %v", response, err)
			}
			var wire strings.Builder
			for chunk := range response.Chunks {
				if chunk.Err != nil {
					t.Fatalf("stream chunk error = %v", chunk.Err)
				}
				wire.Write(chunk.Payload)
			}
			if !strings.Contains(wire.String(), test.want) || !strings.Contains(wire.String(), test.wantUsage) {
				t.Fatalf("stream wire = %q, want %q and usage %q", wire.String(), test.want, test.wantUsage)
			}
		})
	}
}

func TestAntigravityExecutionOnlyBridgeCountsTokensUpstreamForDeclaredProtocols(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if got := request.Header.Get("User-Agent"); got != misc.AntigravityRequestUserAgent("antigravity/hub/2.40.0 (aidev_client; os_type=darwin; arch=arm64; cl=1042482837)") {
			t.Errorf("token-count identity = %q; want the pinned client version", got)
		}
		calls++
		if request.URL.Path != "/v1internal:countTokens" {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"totalTokens":42}`))
	}))
	defer server.Close()

	executor := newAntigravityHTTPExecutor(server.URL)
	credential := AntigravityCredential{
		Type: ProviderAntigravity, AccessToken: "access-secret", RefreshToken: "refresh-secret",
		AccountID: "google-account-one", Email: "owner@example.com", ProjectID: "project-one",
		Expire: "2030-01-01T00:00:00Z",
	}
	tests := []struct {
		name   string
		format string
		body   string
		want   string
	}{
		{
			name: "Gemini", format: "gemini", want: `"totalTokens":42`,
			body: `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
		},
		{
			name: "Anthropic", format: "claude", want: `"input_tokens":42`,
			body: `{"model":"gemini-live","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name: "OpenAI Responses", format: "openai-response", want: `"object":"response.input_tokens","input_tokens":42`,
			body: `{"model":"gemini-live","input":"hello"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response, err := executor.CountTokensCanonical(t.Context(), "credential-one", credential, ExecuteRequest{
				Model: "gemini-live", Format: test.format, Payload: []byte(test.body), OriginalRequest: []byte(test.body),
			})
			if err != nil || !strings.Contains(string(response.Payload), test.want) {
				t.Fatalf("response=%s error=%v", response.Payload, err)
			}
		})
	}
	if calls != len(tests) {
		t.Fatalf("upstream countTokens calls = %d, want %d", calls, len(tests))
	}
}

func TestNewAntigravityHTTPExecutorDisablesGlobalSignatureCache(t *testing.T) {
	previous := internalcache.SignatureCacheEnabled()
	t.Cleanup(func() { internalcache.SetSignatureCacheEnabled(previous) })
	internalcache.SetSignatureCacheEnabled(true)

	_ = NewAntigravityHTTPExecutor()
	if internalcache.SignatureCacheEnabled() {
		t.Fatal("Antigravity execution must not use CPA's global signature cache")
	}
}

func TestAntigravityExecutionRequestUsesOnlyPrivateContinuityScope(t *testing.T) {
	prepared := prepareAntigravityExecutionRequest(ExecuteRequest{
		Payload:         []byte(`{"contents":[{"parts":[{"text":"keep"}]}],"session_id":"client-session","prompt_cache_key":"client-cache","metadata":{"session_id":"nested"},"request":{"sessionId":"nested-request","session_id":"nested-request-snake"}}`),
		OriginalRequest: []byte(`{"contents":[{"parts":[{"text":"keep"}]}],"session_id":"client-session","prompt_cache_key":"client-cache","metadata":{"session_id":"nested"},"request":{"sessionId":"nested-request","session_id":"nested-request-snake"}}`),
		Headers: http.Header{
			"Session-Id":               {"client-session"},
			"X-Claude-Code-Session-Id": {"client-claude-session"},
			"X-Claude-Code-Agent-Id":   {"client-claude-agent"},
		},
		ContinuityKey: "opaque-tenant-scope",
	})
	if strings.Contains(string(prepared.Payload), "client-session") || strings.Contains(string(prepared.OriginalRequest), "client-cache") ||
		strings.Contains(string(prepared.Payload), "nested-request") || strings.Contains(string(prepared.OriginalRequest), "nested-request-snake") ||
		prepared.Headers.Get("Session-Id") != "" || prepared.Headers.Get("X-Claude-Code-Session-Id") != "" ||
		prepared.Headers.Get("X-Claude-Code-Agent-Id") != "" {
		t.Fatalf("prepared request retained untrusted replay inputs: %#v", prepared)
	}
	if !json.Valid(prepared.Payload) || !json.Valid(prepared.OriginalRequest) ||
		!strings.Contains(string(prepared.Payload), `"text":"keep"`) ||
		!strings.Contains(string(prepared.OriginalRequest), `"text":"keep"`) {
		t.Fatalf("prepared request was corrupted: payload=%q original=%q", prepared.Payload, prepared.OriginalRequest)
	}
	contextWithGin := context.WithValue(t.Context(), "gin", "downstream-request-context")
	executionCtx, err := newAntigravityHTTPExecutor("").executionContext(contextWithGin, "credential-one", "account-one", antigravityExecutionBase, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := executionCtx.Value("gin"); got != nil {
		t.Fatalf("execution context retained downstream gin value: %#v", got)
	}
	options := antigravityExecutorOptions(prepared, "gemini", false)
	if options.Metadata[cliproxyexecutor.ExecutionSessionMetadataKey] != "opaque-tenant-scope" {
		t.Fatalf("options metadata = %#v", options.Metadata)
	}
	fallback := prepareAntigravityExecutionRequest(ExecuteRequest{AttemptID: "attempt-one"})
	if fallback.ContinuityKey == "" || antigravityExecutorOptions(fallback, "gemini", false).Metadata[cliproxyexecutor.ExecutionSessionMetadataKey] == "" {
		t.Fatalf("fallback continuity = %#v", fallback)
	}
}

func TestNormalizeAntigravityResponsesCountTokensContract(t *testing.T) {
	if got := string(normalizeAntigravityCountTokens("openai-response", []byte(`{"totalTokens":42}`))); got != `{"object":"response.input_tokens","input_tokens":42}` {
		t.Fatalf("Responses CountTokens = %s", got)
	}
	if got := string(normalizeAntigravityCountTokens("gemini", []byte(`{"totalTokens":42}`))); got != `{"totalTokens":42}` {
		t.Fatalf("Gemini CountTokens = %s", got)
	}
}

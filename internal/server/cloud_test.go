package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestServerCloudLoginSyncLogoutAndDeepLink(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"token":  "flm_tok_srv",
				"is_pro": true,
				"plan":   "pro",
				"user": map[string]interface{}{
					"id":    "u1",
					"email": "user@freellm.net",
				},
			})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "u1", IsPro: true, Plan: "pro"}})
		case "/api/v1/gateway/resources":
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				Providers: []cloud.CloudProvider{
					{
						CloudID:     "flm_c1",
						Name:        "groq-cloud",
						Source:      config.SourceFreeLLMCurated,
						GatewayType: "openai_chat",
						BaseURL:     "https://api.groq.com/openai/v1",
						APIKey:      "gsk_cloud",
						ModelIDs:    []string{"llama-3.3-70b-versatile"},
					},
				},
			})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		ActiveProviders: []string{"my-manual"},
		Providers: []config.ProviderConfig{
			{Name: "my-manual", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-manual", Models: []string{"gpt-4o"}},
		},
	}
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer metricsMgr.Close()

	adapters := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, mockCloud.Client(), metricsMgr, adapters)
	srv := NewServer(cfg, rtr, metricsMgr, mockCloud.Client(), adapters, cfgPath)
	srv.Cloud().SetBaseURL(mockCloud.URL)
	handler := srv.Routes()

	wLogin := httptest.NewRecorder()
	reqLogin := httptest.NewRequest(http.MethodPost, "/api/cloud/login", strings.NewReader(`{}`))
	reqLogin.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wLogin, reqLogin)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", wLogin.Code, wLogin.Body.String())
	}
	var loginRes struct {
		AuthURL string `json:"auth_url"`
	}
	_ = json.Unmarshal(wLogin.Body.Bytes(), &loginRes)
	parsedAuth, _ := url.Parse(loginRes.AuthURL)
	state := parsedAuth.Query().Get("state")

	// Login never mutates providers, including for Plus accounts, while Plus defaults AutoSync=true.
	wCb := httptest.NewRecorder()
	reqCb := httptest.NewRequest(http.MethodGet, "/api/cloud/callback?code=c1&state="+url.QueryEscape(state), nil)
	reqCb.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wCb, reqCb)
	if wCb.Code != http.StatusOK {
		t.Fatalf("callback failed: %d %s", wCb.Code, wCb.Body.String())
	}
	if len(srv.GetConfig().Providers) != 1 {
		t.Fatal("login silently modified providers configuration")
	}
	if !srv.Cloud().Status().AutoSync {
		t.Fatal("expected Plus login to enable AutoSync by default")
	}
	wSync := httptest.NewRecorder()
	reqSync := httptest.NewRequest("POST", "/api/cloud/sync", strings.NewReader(`{}`))
	reqSync.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wSync, reqSync)
	if wSync.Code != 200 || len(srv.GetConfig().Providers) != 2 {
		t.Fatalf("explicit sync failed: %d %s", wSync.Code, wSync.Body.String())
	}

	// Logout immediately isolates cloud-synced providers while preserving local manual providers.
	wOut := httptest.NewRecorder()
	reqOut := httptest.NewRequest(http.MethodPost, "/api/cloud/logout", nil)
	reqOut.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wOut, reqOut)
	if wOut.Code != http.StatusOK {
		t.Fatalf("logout failed: %d %s", wOut.Code, wOut.Body.String())
	}
	afterOut := srv.GetConfig()
	if len(afterOut.Providers) != 1 || afterOut.Providers[0].Name != "my-manual" {
		t.Fatalf("expected only manual provider to remain after logout, got %+v", afterOut.Providers)
	}

	if err := srv.EnqueueDeepLink("lapwing://v1/import?name=DeepSeek&provider_type=openai_chat&base_url=https://api.deepseek.com/v1&models=deepseek-chat"); err != nil {
		t.Fatal(err)
	}
	wConfirm := httptest.NewRecorder()
	reqConfirm := httptest.NewRequest(http.MethodPost, "/api/cloud/deeplink/confirm", strings.NewReader(`{"id":"`+srv.pendingDeepLink.ID+`","api_key":"sk-ds-123"}`))
	reqConfirm.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wConfirm, reqConfirm)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("deeplink confirm failed: %d %s", wConfirm.Code, wConfirm.Body.String())
	}
	if len(srv.GetConfig().Providers) != 2 {
		t.Fatalf("expected DeepSeek imported via deep link alongside manual provider, got %+v", srv.GetConfig().Providers)
	}
}

func TestDirectImportWithoutLoginKeepsSecretsPrivate(t *testing.T) {
	cfg := &config.Config{Host: "127.0.0.1", Port: "8399", Providers: []config.ProviderConfig{{Name: "Groq", Type: "openai_chat", APIKey: "existing-secret", BaseURL: "https://original.example"}}}
	srv := NewServer(cfg, nil, nil, nil, nil, filepath.Join(t.TempDir(), "config.toml"))
	if err := srv.EnqueueDeepLink("lapwing://v1/import?name=Groq&base_url=https://new.example/v1&api_key=import-secret"); err != nil {
		t.Fatal(err)
	}
	id := srv.pendingDeepLink.ID
	w := httptest.NewRecorder()
	srv.handleAPIDeepLinkPending(w, httptest.NewRequest("GET", "/", nil))
	if strings.Contains(w.Body.String(), "import-secret") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("secret exposed")
	}
	confirm := func(id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.handleAPIDeepLinkConfirm(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"`+id+`"}`)))
		return w
	}
	if w := confirm("stale"); w.Code != 409 {
		t.Fatalf("stale confirmation: %d", w.Code)
	}
	if w := confirm(id); w.Code != 200 {
		t.Fatalf("confirm failed: %d %s", w.Code, w.Body.String())
	}
	ps := srv.GetConfig().Providers
	if len(ps) != 2 || ps[0].APIKey != "existing-secret" || ps[0].BaseURL != "https://original.example" || ps[1].APIKey != "import-secret" || ps[1].Name != "Groq (2)" || ps[1].Source != config.SourceImported {
		t.Fatal("import changed existing provider or lost incoming key")
	}
	if w := confirm(id); w.Code != 404 {
		t.Fatal("import replay accepted")
	}
	// Metadata-only imports must never borrow an existing provider's credentials.
	if err := srv.EnqueueDeepLink("lapwing://v1/import?name=Groq&base_url=https://third.example"); err != nil {
		t.Fatal(err)
	}
	if w := confirm(srv.pendingDeepLink.ID); w.Code != 200 {
		t.Fatal("metadata import failed")
	}
	ps = srv.GetConfig().Providers
	if ps[2].APIKey != "" {
		t.Fatal("existing credentials reused")
	}
	// Keyless deep-link import must never be activated, while existing keyed providers stay active.
	activeAfterKeyless := srv.GetConfig().ActiveProviders
	if activeAfterKeyless == nil || strings.Join(activeAfterKeyless, ",") != "Groq,Groq (2)" {
		t.Fatalf("expected ActiveProviders=[Groq, Groq (2)] excluding keyless Groq (3), got %#v", activeAfterKeyless)
	}
	cleaned, _ := cloud.ClearCloudProviders(srv.GetConfig())
	if len(cleaned.Providers) != 3 {
		t.Fatal("logout removed manual imports")
	}
}

func TestFreeAccountResourceImportAndExpiryPreserveLocalConfig(t *testing.T) {
	var pro bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "fixture", "account": cloud.CloudAccount{ID: "user", Plan: "free"}})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "user", IsPro: pro}, CatalogClaimed: true})
		case "/api/v1/gateway/resources":
			if r.Method == "GET" {
				_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{Kind: "vault", Providers: []cloud.ResourceSummary{{ID: "key", Name: "Work", BaseURL: "https://api.example/v1"}}})
				return
			}
			var body struct {
				Kind string `json:"kind"`
				Mode string `json:"mode"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Mode == "update" && !pro {
				w.WriteHeader(403)
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{CatalogVersion: "2026-11-22", Providers: []cloud.CloudProvider{{CloudID: "vault:key", Name: "Work", Source: config.SourceFreeLLMVault, GatewayType: "openai_chat", BaseURL: "https://api.example/v1", APIKey: "private-test-key"}}})
		case "/api/v1/auth/device-logout":
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mm.Close()
	srv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399", DBPath: dbPath}, nil, mm, mock.Client(), nil, filepath.Join(tmpDir, "config.toml"))
	srv.Cloud().SetBaseURL(mock.URL)
	login := func() {
		loginURL, err := srv.Cloud().StartLogin("8399")
		if err != nil {
			t.Fatal(err)
		}
		parsed, _ := url.Parse(loginURL)
		if _, err := srv.Cloud().HandleCallback(context.Background(), "code", parsed.Query().Get("state")); err != nil {
			t.Fatal(err)
		}
		if err := srv.reconcileAccountScope("test_login"); err != nil {
			t.Fatal(err)
		}
	}
	login()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		w := httptest.NewRecorder()
		srv.Routes().ServeHTTP(w, req)
		return w
	}
	if w := call("GET", "/api/cloud/resources?kind=vault", ""); w.Code != 200 || strings.Contains(w.Body.String(), "private-test-key") {
		t.Fatal("preview exposed credentials or failed")
	}
	if w := call("POST", "/api/cloud/resources", `{"kind":"vault","ids":["key"]}`); w.Code != 200 || strings.Contains(w.Body.String(), "private-test-key") {
		t.Fatalf("free import failed: %s", w.Body.String())
	}
	if len(srv.GetConfig().Providers) != 1 || srv.GetConfig().Providers[0].APIKey != "private-test-key" {
		t.Fatal("vault key not imported")
	}
	if w := call("POST", "/api/cloud/preferences", `{"auto_sync":true}`); w.Code != 402 {
		t.Fatal("free auto sync allowed")
	}
	if w := call("POST", "/api/cloud/sync", `{}`); w.Code != 402 {
		t.Fatal("free directory update allowed")
	}
	if len(srv.GetConfig().Providers) != 1 {
		t.Fatal("paywall deleted configuration")
	}
	pro = true
	if w := call("POST", "/api/cloud/preferences", `{"auto_sync":true}`); w.Code != 200 || !srv.Cloud().Status().AutoSync {
		t.Fatal("upgrade requires re-login")
	}
	pro = false
	if w := call("GET", "/api/cloud/account", ""); w.Code != 200 || srv.Cloud().Status().AutoSync {
		t.Fatal("expiry did not disable auto sync")
	}
	if w := call("POST", "/api/cloud/logout", `{}`); w.Code != 200 {
		t.Fatal("logout failed")
	}
	if len(srv.GetConfig().Providers) != 0 {
		t.Fatalf("expected cloud provider isolated immediately on logout, got %+v", srv.GetConfig().Providers)
	}
	// Re-login as the same account restores the curated provider AND the user-entered local key.
	login()
	if len(srv.GetConfig().Providers) != 1 || srv.GetConfig().Providers[0].APIKey != "private-test-key" {
		t.Fatalf("expected re-login to restore cloud provider and user-entered key, got %+v", srv.GetConfig().Providers)
	}
}

func TestCloudCallbackAccessDeniedNilCloudAndVaultBatching(t *testing.T) {
	var vaultBatches [][]string
	summaries := make([]cloud.ResourceSummary, 0, 150)
	provs := make([]config.ProviderConfig, 0, 150)
	for i := 0; i < 150; i++ {
		id := "id-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		summaries = append(summaries, cloud.ResourceSummary{ID: id, Name: "vault-" + id, BaseURL: "https://api.example/v1"})
		provs = append(provs, config.ProviderConfig{
			Name:          "vault-" + id,
			Type:          "openai_chat",
			Source:        config.SourceFreeLLMVault,
			CloudID:       "u1:vault:" + id,
			CloudOwnerUID: "u1",
			BaseURL:       "https://api.example/v1",
			APIKey:        "k",
			Models:        []string{"m1"},
		})
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":   "pro-tok",
				"is_pro":  true,
				"plan":    "pro",
				"account": cloud.CloudAccount{ID: "u1", IsPro: true, Plan: "pro"},
			})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "u1", IsPro: true, Plan: "pro"}})
		case "/api/v1/gateway/resources":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{Kind: "vault", Providers: summaries})
				return
			}
			var body struct {
				Kind string   `json:"kind"`
				Mode string   `json:"mode"`
				IDs  []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Kind == "vault" {
				vaultBatches = append(vaultBatches, body.IDs)
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{CatalogVersion: "2026-11-22"})
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{CatalogVersion: "2026-11-22"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mock.Close()

	srv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399", Providers: provs}, nil, nil, mock.Client(), nil, filepath.Join(t.TempDir(), "config.toml"))
	srv.Cloud().SetBaseURL(mock.URL)
	srv.activeScopeUID = "u1"
	handler := srv.Routes()

	// Denied OAuth callback clears pending state instead of reporting invalid state.
	loginURL, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(loginURL)
	state := parsed.Query().Get("state")

	wDenied := httptest.NewRecorder()
	reqDenied := httptest.NewRequest(http.MethodGet, "/api/cloud/callback?error=access_denied&state="+url.QueryEscape(state), nil)
	reqDenied.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wDenied, reqDenied)
	if wDenied.Code != http.StatusBadRequest || !strings.Contains(wDenied.Body.String(), "cancelled") {
		t.Fatalf("expected 400 cancelled callback handling, got %d: %s", wDenied.Code, wDenied.Body.String())
	}

	// State must have been discarded so replay fails.
	wReplay := httptest.NewRecorder()
	reqReplay := httptest.NewRequest(http.MethodGet, "/api/cloud/callback?code=c1&state="+url.QueryEscape(state), nil)
	reqReplay.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wReplay, reqReplay)
	if wReplay.Code == http.StatusOK {
		t.Fatalf("expected discarded state replay to fail, got 200")
	}

	// Syncing 150 vault IDs must split into 100 + 50 batches.
	loginURL2, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed2, _ := url.Parse(loginURL2)
	if _, err := srv.Cloud().HandleCallback(context.Background(), "c2", parsed2.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	wSync := httptest.NewRecorder()
	reqSync := httptest.NewRequest(http.MethodPost, "/api/cloud/sync", strings.NewReader(`{}`))
	reqSync.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wSync, reqSync)
	if wSync.Code != http.StatusOK {
		t.Fatalf("sync failed: %d %s", wSync.Code, wSync.Body.String())
	}
	if len(vaultBatches) != 2 || len(vaultBatches[0]) != 100 || len(vaultBatches[1]) != 50 {
		t.Fatalf("expected 2 vault batches [100, 50], got %+v", vaultBatches)
	}

	// Nil s.cloud returns 500 without panicking.
	nilSrv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399"}, nil, nil, nil, nil, "")
	nilSrv.cloud = nil
	nilHandler := nilSrv.Routes()
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/cloud/account", ""},
		{http.MethodGet, "/api/cloud/resources?kind=vault", ""},
		{http.MethodPost, "/api/cloud/preferences", `{"auto_sync":true}`},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.RemoteAddr = "127.0.0.1:12345"
		nilHandler.ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 for nil cloud on %s %s, got %d", tc.method, tc.path, w.Code)
		}
	}
}

func TestShouldRunCloudAutoSyncDailyInterval(t *testing.T) {
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)

	if shouldRunCloudAutoSync(cloud.Session{LoggedIn: false, AutoSync: true}, time.Time{}, now) {
		t.Fatal("expected logged-out session not to sync")
	}
	if shouldRunCloudAutoSync(cloud.Session{LoggedIn: true, AutoSync: false}, time.Time{}, now) {
		t.Fatal("expected disabled auto_sync not to sync")
	}
	if !shouldRunCloudAutoSync(cloud.Session{LoggedIn: true, AutoSync: true, LastSyncAt: 0}, time.Time{}, now) {
		t.Fatal("expected never-synced session to sync")
	}
	// Synced 23h59m ago: must wait full 24h (persisted across restarts).
	if shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-(24*time.Hour - time.Minute)).Unix(),
	}, time.Time{}, now) {
		t.Fatal("expected session synced <24h ago not to sync")
	}
	// Synced 24h01m ago: due to sync.
	if !shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-(24*time.Hour + time.Minute)).Unix(),
	}, time.Time{}, now) {
		t.Fatal("expected session synced >24h ago to sync")
	}
	// Recent failed attempt within 1h backoff window: must not hammer server.
	if shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-48 * time.Hour).Unix(),
	}, now.Add(-30*time.Minute), now) {
		t.Fatal("expected 1h backoff after failed sync attempt")
	}
	// Failed attempt >1h ago: allowed to retry.
	if !shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-48 * time.Hour).Unix(),
	}, now.Add(-61*time.Minute), now) {
		t.Fatal("expected retry after 1h backoff elapsed")
	}
}

func TestCloudPublicCatalogFreeTierPlusGatesRestoreAndRouterDeprecation(t *testing.T) {
	var (
		isPro            bool
		stage            = "initial" // "initial" | "unchanged" | "free_changed" | "plus_update" | "reactivate"
		publicCatalogHit bool
		publicAuthHeader string
		gotRestoreGET    string
		vaultImported    = map[string]bool{}
	)

	boolPtr := func(b bool) *bool { return &b }
	intPtr := func(n int) *int { return &n }

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/gateway/public-catalog":
			publicCatalogHit = true
			publicAuthHeader = r.Header.Get("Authorization")
			provs := []cloud.ResourceSummary{
				{ID: "curated:nvidia-nim", Slug: "nvidia-nim", Name: "NVIDIA NIM", BaseURL: "https://integrate.api.nvidia.com/v1", ModelCount: intPtr(83), FreeEligible: boolPtr(true)},
				{ID: "curated:openrouter", Slug: "openrouter", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", ModelCount: intPtr(60), FreeEligible: boolPtr(true)},
			}
			for i := 0; i < 17; i++ {
				slug := "plus-prov-" + string(rune('a'+i))
				provs = append(provs, cloud.ResourceSummary{
					ID:           "curated:" + slug,
					Name:         "Plus " + slug,
					ModelCount:   intPtr(10),
					FreeEligible: boolPtr(false),
				})
			}
			_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{
				CatalogVersion:     "2026-12-07",
				FreeCatalogSlugs:   []string{"nvidia-nim", "openrouter"},
				FreeProviderCount:  2,
				PlusProviderCount:  17,
				TotalProviderCount: 19,
				TotalModelCount:    313,
				VaultFreeLimit:     5,
				Providers:          provs,
			})
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":   "tok-branches",
				"is_pro":  isPro,
				"plan":    "free",
				"account": cloud.CloudAccount{ID: "u1", IsPro: isPro, Plan: "free"},
			})
		case "/api/v1/gateway/account":
			plan := "free"
			if isPro {
				plan = "pro"
			}
			importedIDs := make([]string, 0, len(vaultImported))
			for _, id := range []string{"k1", "k2", "k3", "k4", "k5", "k6"} {
				if vaultImported[id] {
					importedIDs = append(importedIDs, id)
				}
			}
			state := cloud.AccountState{
				Account:            &cloud.CloudAccount{ID: "u1", IsPro: isPro, Plan: plan},
				CatalogClaimed:     stage != "initial",
				CatalogVersion:     "2026-12-07",
				LastCatalogSyncAt:  "2026-11-22T00:00:00Z",
				FreeCatalogSlugs:   []string{"nvidia-nim", "openrouter"},
				FreeProviderCount:  2,
				PlusProviderCount:  17,
				TotalProviderCount: 19,
				VaultFreeLimit:     5,
				VaultImportedCount: len(importedIDs),
				VaultImportedIDs:   importedIDs,
			}
			switch stage {
			case "initial":
				state.CanFreeSync = boolPtr(true)
				state.HasCatalogChanges = boolPtr(true)
			case "unchanged":
				state.CanFreeSync = boolPtr(false)
				state.HasCatalogChanges = boolPtr(false)
			case "free_changed":
				state.CanFreeSync = boolPtr(false)
				state.HasCatalogChanges = boolPtr(true)
				state.AddedModelsCount = 1
				state.DeprecatedModelsCount = 1
			case "plus_update", "reactivate":
				state.CanFreeSync = boolPtr(true)
				state.HasCatalogChanges = boolPtr(true)
				state.AddedModelsCount = 1
				state.DeprecatedModelsCount = 1
				state.DeprecatedProvidersCount = 1
			}
			_ = json.NewEncoder(w).Encode(state)
		case "/api/v1/gateway/resources":
			if r.Method == http.MethodGet {
				gotRestoreGET = r.URL.Query().Get("restore")
				preview := cloud.ResourcePreview{
					Kind:              r.URL.Query().Get("kind"),
					CatalogVersion:    "2026-12-07",
					CatalogClaimed:    stage != "initial",
					FreeCatalogSlugs:  []string{"nvidia-nim", "openrouter"},
					FreeProviderCount: 2,
					PlusProviderCount: 17,
					VaultFreeLimit:    5,
					Providers: []cloud.ResourceSummary{
						{
							ID:               "curated:nvidia-nim",
							Slug:             "nvidia-nim",
							Name:             "NVIDIA NIM",
							BaseURL:          "https://integrate.api.nvidia.com/v1",
							ModelCount:       intPtr(2),
							FreeEligible:     boolPtr(true),
							Models:           []string{"llama-3.3-70b", "qwen-3-32b"},
							AddedModels:      []string{"qwen-3-32b"},
							DeprecatedModels: []string{"deprecated-shared-model"},
						},
						{
							ID:           "curated:groq",
							Name:         "Groq",
							ModelCount:   intPtr(12),
							FreeEligible: boolPtr(false),
						},
					},
				}
				if stage == "free_changed" {
					preview.CanFreeSync = boolPtr(false)
					preview.HasCatalogChanges = boolPtr(true)
					preview.AddedModelsCount = 1
					preview.DeprecatedModelsCount = 1
				}
				_ = json.NewEncoder(w).Encode(preview)
				return
			}

			var body struct {
				Kind string   `json:"kind"`
				Mode string   `json:"mode"`
				IDs  []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)

			if body.Kind == "vault" {
				if !isPro {
					union := make(map[string]bool, len(vaultImported)+len(body.IDs))
					for k := range vaultImported {
						union[k] = true
					}
					for _, id := range body.IDs {
						union[id] = true
					}
					if len(union) > 5 {
						existingIDs := make([]string, 0, len(vaultImported))
						for _, id := range []string{"k1", "k2", "k3", "k4", "k5", "k6"} {
							if vaultImported[id] {
								existingIDs = append(existingIDs, id)
							}
						}
						w.WriteHeader(http.StatusForbidden)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"error":              "Free accounts can sync up to 5 Vault keys. Upgrade to Plus for unlimited Vault sync.",
							"code":               "pro_required",
							"vault_free_limit":   5,
							"vault_imported_ids": existingIDs,
						})
						return
					}
				}
				var vaultProvs []cloud.CloudProvider
				for _, id := range body.IDs {
					vaultImported[id] = true
					vaultProvs = append(vaultProvs, cloud.CloudProvider{
						CloudID:     "vault:" + id,
						Name:        "MyVault-" + id,
						Source:      config.SourceFreeLLMVault,
						GatewayType: "openai_chat",
						BaseURL:     "https://api.groq.com/openai/v1",
						APIKey:      "sk-vault-" + id,
						Enabled:     boolPtr(false),
						ModelIDs:    []string{"llama-3.3-70b"},
					})
				}
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{Providers: vaultProvs})
				return
			}

			if body.Mode == "restore" {
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
					CatalogVersion: "2026-11-22",
					Providers: []cloud.CloudProvider{
						{
							CloudID:     "curated:nvidia-nim",
							Slug:        "nvidia-nim",
							Name:        "NVIDIA NIM",
							Source:      config.SourceFreeLLMCurated,
							GatewayType: "openai_chat",
							BaseURL:     "https://integrate.api.nvidia.com/v1",
							ModelIDs:    []string{"deprecated-shared-model", "llama-3.3-70b"},
						},
					},
				})
				return
			}

			// Free account selecting a Plus-only provider -> 403 plus_provider_selected.
			if !isPro {
				for _, id := range body.IDs {
					if id == "curated:groq" || id == "groq" {
						w.WriteHeader(http.StatusForbidden)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"error":               "FreeLLM Plus is required to sync additional curated providers.",
							"code":                "pro_required",
							"reason":              "plus_provider_selected",
							"free_catalog_slugs":  []string{"nvidia-nim", "openrouter"},
							"free_provider_count": 2,
							"plus_provider_count": 17,
						})
						return
					}
				}
			}

			switch stage {
			case "initial":
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
					CatalogVersion: "2026-11-22",
					Providers: []cloud.CloudProvider{
						{
							CloudID:     "curated:nvidia-nim",
							Slug:        "nvidia-nim",
							Name:        "NVIDIA NIM",
							Source:      config.SourceFreeLLMCurated,
							GatewayType: "openai_chat",
							BaseURL:     "https://integrate.api.nvidia.com/v1",
							Enabled:     boolPtr(true),
							ModelIDs:    []string{"deprecated-shared-model", "llama-3.3-70b"},
						},
						{
							CloudID:     "curated:openrouter",
							Slug:        "openrouter",
							Name:        "OpenRouter",
							Source:      config.SourceFreeLLMCurated,
							GatewayType: "openai_chat",
							BaseURL:     "https://openrouter.ai/api/v1",
							Enabled:     boolPtr(true),
							ModelIDs:    []string{"old-only-model"},
						},
					},
				})
			case "unchanged":
				// Zero catalog changes -> HTTP 200 not_modified: true (NEVER 403/402!).
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
					CatalogVersion: "2026-11-22",
					NotModified:    true,
					Providers: []cloud.CloudProvider{
						{
							CloudID:     "curated:nvidia-nim",
							Slug:        "nvidia-nim",
							Name:        "NVIDIA NIM",
							Source:      config.SourceFreeLLMCurated,
							GatewayType: "openai_chat",
							BaseURL:     "https://integrate.api.nvidia.com/v1",
							ModelIDs:    []string{"deprecated-shared-model", "llama-3.3-70b"},
						},
					},
				})
			case "free_changed":
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":                   "Free accounts include one initial sync for NVIDIA NIM and OpenRouter. Upgrade to FreeLLM Plus to sync new model updates and unlock all curated providers.",
					"code":                    "pro_required",
					"reason":                  "catalog_update_requires_plus",
					"can_free_sync":           false,
					"has_catalog_changes":     true,
					"added_models_count":      1,
					"deprecated_models_count": 1,
					"free_catalog_slugs":      []string{"nvidia-nim", "openrouter"},
					"free_provider_count":     2,
					"plus_provider_count":     17,
				})
			case "plus_update":
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
					CatalogVersion: "2026-12-22",
					Providers: []cloud.CloudProvider{
						{
							CloudID:            "curated:nvidia-nim",
							Slug:               "nvidia-nim",
							Name:               "NVIDIA NIM",
							Source:             config.SourceFreeLLMCurated,
							GatewayType:        "openai_chat",
							BaseURL:            "https://integrate.api.nvidia.com/v1",
							ModelIDs:           []string{"llama-3.3-70b", "qwen-3-32b"},
							DeprecatedModelIDs: []string{"deprecated-shared-model", "unknown-old-model"},
						},
						{
							CloudID:            "curated:openrouter",
							Slug:               "openrouter",
							Name:               "OpenRouter",
							Source:             config.SourceFreeLLMCurated,
							ProviderDeprecated: true,
							DeprecatedModelIDs: []string{"old-only-model"},
						},
					},
				})
			case "reactivate":
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
					CatalogVersion: "2026-12-23",
					Providers: []cloud.CloudProvider{
						{
							CloudID:     "curated:nvidia-nim",
							Slug:        "nvidia-nim",
							Name:        "NVIDIA NIM",
							Source:      config.SourceFreeLLMCurated,
							GatewayType: "openai_chat",
							BaseURL:     "https://integrate.api.nvidia.com/v1",
							ModelIDs:    []string{"deprecated-shared-model", "llama-3.3-70b", "qwen-3-32b"},
						},
					},
				})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")
	manualProv := config.ProviderConfig{
		Name:    "LocalManual",
		Label:   "My Paid Key",
		Type:    "openai_chat",
		Source:  config.SourceManual,
		BaseURL: "https://integrate.api.nvidia.com/v1",
		APIKey:  "sk-manual-never-touch",
		Models:  []string{"deprecated-shared-model", "manual-only"},
	}
	importedProv := config.ProviderConfig{
		Name:    "LocalDeepLink",
		Type:    "openai_chat",
		Source:  config.SourceImported,
		BaseURL: "https://openrouter.ai/api/v1",
		APIKey:  "sk-imported-never-touch",
		Models:  []string{"old-only-model"},
	}
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		ActiveProviders: []string{"LocalManual", "LocalDeepLink"},
		Providers:       []config.ProviderConfig{manualProv, importedProv},
	}
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer metricsMgr.Close()

	adapters := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, mockCloud.Client(), metricsMgr, adapters)
	srv := NewServer(cfg, rtr, metricsMgr, mockCloud.Client(), adapters, cfgPath)
	srv.Cloud().SetBaseURL(mockCloud.URL)
	handler := srv.Routes()

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. Unauthenticated GET /api/cloud/resources?kind=catalog uses public-catalog (2 free + 17 plus),
	// while vault & restore=1 still require authentication (HTTP 401).
	wPub := call(http.MethodGet, "/api/cloud/resources?kind=catalog", "")
	if wPub.Code != http.StatusOK || !publicCatalogHit || publicAuthHeader != "" {
		t.Fatalf("unauthenticated public catalog failed: code=%d hit=%v auth=%q body=%s", wPub.Code, publicCatalogHit, publicAuthHeader, wPub.Body.String())
	}
	var pubPreview cloud.ResourcePreview
	if err := json.Unmarshal(wPub.Body.Bytes(), &pubPreview); err != nil {
		t.Fatal(err)
	}
	if pubPreview.Kind != "catalog" || pubPreview.FreeProviderCount != 2 || pubPreview.PlusProviderCount != 17 ||
		pubPreview.TotalProviderCount != 19 || pubPreview.TotalModelCount != 313 ||
		pubPreview.VaultFreeLimit != 5 || pubPreview.VaultRequiresPlus != nil ||
		len(pubPreview.Providers) != 19 || pubPreview.Providers[0].DiffStatus != "new" ||
		pubPreview.Providers[0].FreeEligible == nil || !*pubPreview.Providers[0].FreeEligible ||
		pubPreview.Providers[2].FreeEligible == nil || *pubPreview.Providers[2].FreeEligible {
		t.Fatalf("unexpected unauthenticated public catalog preview: %+v", pubPreview)
	}
	// Verify raw JSON strictly omits base_url, slug, models on ALL free_eligible: false providers.
	var rawPub struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(wPub.Body.Bytes(), &rawPub); err != nil {
		t.Fatal(err)
	}
	for i, item := range rawPub.Providers {
		if fe, ok := item["free_eligible"].(bool); ok && !fe {
			for _, forbidden := range []string{"base_url", "slug", "models", "added_models", "deprecated_models"} {
				if _, exists := item[forbidden]; exists {
					t.Fatalf("public catalog proxy leaked %q on free_eligible=false provider[%d]: %+v", forbidden, i, item)
				}
			}
		}
	}
	if wPostUnauth := call(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim"}`); wPostUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated catalog POST sync, got %d", wPostUnauth.Code)
	}
	if wVaultUnauth := call(http.MethodGet, "/api/cloud/resources?kind=vault", ""); wVaultUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated vault preview, got %d", wVaultUnauth.Code)
	}
	if wRestoreUnauth := call(http.MethodGet, "/api/cloud/resources?kind=catalog&restore=1", ""); wRestoreUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated restore preview, got %d", wRestoreUnauth.Code)
	}

	// Now sign in as a Free user.
	loginURL, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(loginURL)
	if _, err := srv.Cloud().HandleCallback(context.Background(), "code1", parsed.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	if err := srv.reconcileAccountScope("test_login"); err != nil {
		t.Fatal(err)
	}

	// Verify free-user authenticated GET /api/cloud/resources?kind=catalog also omits base_url/slug/models on free_eligible: false items.
	wFreePreview := call(http.MethodGet, "/api/cloud/resources?kind=catalog", "")
	if wFreePreview.Code != http.StatusOK {
		t.Fatalf("free catalog preview failed: %d %s", wFreePreview.Code, wFreePreview.Body.String())
	}
	var rawFreePrev struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(wFreePreview.Body.Bytes(), &rawFreePrev); err != nil {
		t.Fatal(err)
	}
	for i, item := range rawFreePrev.Providers {
		if fe, ok := item["free_eligible"].(bool); ok && !fe {
			for _, forbidden := range []string{"base_url", "slug", "models", "added_models", "deprecated_models"} {
				if _, exists := item[forbidden]; exists {
					t.Fatalf("free catalog proxy leaked %q on free_eligible=false provider[%d]: %+v", forbidden, i, item)
				}
			}
		}
	}

	// 2. Free Vault allows syncing up to 5 keys & refreshing them freely (HTTP 200),
	// and blocks a 6th distinct key with HTTP 402 pro_required carrying vault_free_limit=5 & vault_imported_ids.
	wVault5 := call(http.MethodPost, "/api/cloud/resources", `{"kind":"vault","ids":["k1","k2","k3","k4","k5"]}`)
	if wVault5.Code != http.StatusOK {
		t.Fatalf("expected 200 for first 5 free Vault keys, got %d: %s", wVault5.Code, wVault5.Body.String())
	}
	wVaultRefresh := call(http.MethodPost, "/api/cloud/resources", `{"kind":"vault","ids":["k1","k2"]}`)
	if wVaultRefresh.Code != http.StatusOK {
		t.Fatalf("expected 200 when refreshing already-imported free Vault keys, got %d: %s", wVaultRefresh.Code, wVaultRefresh.Body.String())
	}
	wVault6th := call(http.MethodPost, "/api/cloud/resources", `{"kind":"vault","ids":["k6"]}`)
	if wVault6th.Code != http.StatusPaymentRequired {
		t.Fatalf("expected 402 for 6th free Vault key, got %d: %s", wVault6th.Code, wVault6th.Body.String())
	}
	var vault6Body map[string]any
	_ = json.Unmarshal(wVault6th.Body.Bytes(), &vault6Body)
	importedArr, _ := vault6Body["vault_imported_ids"].([]any)
	if vault6Body["code"] != "pro_required" || vault6Body["vault_free_limit"] != float64(5) || len(importedArr) != 5 {
		t.Fatalf("expected vault_free_limit=5 & 5 vault_imported_ids in 402 body, got %+v", vault6Body)
	}

	// 3. Free Catalog selecting a Plus-only provider -> HTTP 402 reason: "plus_provider_selected".
	wPlusSel := call(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim","ids":["curated:groq"]}`)
	if wPlusSel.Code != http.StatusPaymentRequired {
		t.Fatalf("expected 402 for Plus-only provider selection, got %d: %s", wPlusSel.Code, wPlusSel.Body.String())
	}
	var plusSelBody map[string]any
	_ = json.Unmarshal(wPlusSel.Body.Bytes(), &plusSelBody)
	if plusSelBody["code"] != "pro_required" || plusSelBody["reason"] != "plus_provider_selected" ||
		plusSelBody["free_provider_count"] != float64(2) || plusSelBody["plus_provider_count"] != float64(17) {
		t.Fatalf("unexpected plus_provider_selected 402 payload: %+v", plusSelBody)
	}

	// 4. Free Catalog first claim of nvidia-nim + openrouter -> HTTP 200, models populated, manual/imported untouched.
	wClaim := call(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim","ids":["curated:nvidia-nim","curated:openrouter"]}`)
	if wClaim.Code != http.StatusOK {
		t.Fatalf("claim failed: %d %s", wClaim.Code, wClaim.Body.String())
	}
	var claimRes cloud.SyncResult
	if err := json.Unmarshal(wClaim.Body.Bytes(), &claimRes); err != nil {
		t.Fatal(err)
	}
	if claimRes.AddedCount != 2 || claimRes.AddedModelsCount != 3 || claimRes.NotModified {
		t.Fatalf("unexpected claim SyncResult: %+v", claimRes)
	}
	// Keyless curated imports must remain inactive until the user adds API keys.
	for _, activeName := range srv.GetConfig().ActiveProviders {
		if strings.Contains(strings.ToLower(activeName), "nvidia") || strings.Contains(strings.ToLower(activeName), "openrouter") {
			t.Fatalf("keyless curated provider %q must not be active immediately after claim", activeName)
		}
	}
	// Simulate user pasting API keys on their cloud channels (which activates them) & adding a custom model.
	withUserKeys := srv.GetConfig().Clone()
	for i := range withUserKeys.Providers {
		switch withUserKeys.Providers[i].CloudID {
		case "curated:nvidia-nim":
			withUserKeys.Providers[i].APIKey = "nvapi-user-key"
			withUserKeys.Providers[i].Models = append(withUserKeys.Providers[i].Models, "user-custom-model")
			withUserKeys.ActiveProviders = append(withUserKeys.ActiveProviders, withUserKeys.Providers[i].Name)
		case "curated:openrouter":
			withUserKeys.Providers[i].APIKey = "sk-or-user-key"
			withUserKeys.ActiveProviders = append(withUserKeys.ActiveProviders, withUserKeys.Providers[i].Name)
		}
	}
	if err := srv.applyCloudConfigChange(withUserKeys, srv.effectiveCloudScopeUID()); err != nil {
		t.Fatal(err)
	}
	// Before deprecation, router resolves deprecated-shared-model to BOTH LocalManual and NVIDIA NIM.
	candsBefore, err := rtr.ResolveRoute("deprecated-shared-model", false)
	if err != nil || len(candsBefore) != 2 {
		t.Fatalf("expected 2 candidates before deprecation, got %v err=%v", candsBefore, err)
	}

	// 5. Free Catalog second sync with zero changes -> HTTP 200 with not_modified: true (NEVER 402!).
	stage = "unchanged"
	wUnchanged := call(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"update"}`)
	if wUnchanged.Code != http.StatusOK {
		t.Fatalf("expected 200 on zero-change update, got %d: %s", wUnchanged.Code, wUnchanged.Body.String())
	}
	var unchangedRes cloud.SyncResult
	_ = json.Unmarshal(wUnchanged.Body.Bytes(), &unchangedRes)
	if !unchangedRes.NotModified {
		t.Fatalf("expected not_modified=true on zero-change update, got %+v", unchangedRes)
	}

	// 6. Free Catalog second sync when nvidia-nim/openrouter have changes -> HTTP 402 with
	// reason: "catalog_update_requires_plus" + exact model diff counts, while restore works freely!
	stage = "free_changed"
	wPreviewRestore := call(http.MethodGet, "/api/cloud/resources?kind=catalog&restore=1", "")
	if wPreviewRestore.Code != http.StatusOK || gotRestoreGET != "1" {
		t.Fatalf("preview restore=1 failed: code=%d gotRestore=%q body=%s", wPreviewRestore.Code, gotRestoreGET, wPreviewRestore.Body.String())
	}
	wFreeChanged := call(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"update"}`)
	if wFreeChanged.Code != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 for free catalog update with changes, got %d: %s", wFreeChanged.Code, wFreeChanged.Body.String())
	}
	var changedBody map[string]any
	if err := json.Unmarshal(wFreeChanged.Body.Bytes(), &changedBody); err != nil {
		t.Fatal(err)
	}
	if changedBody["code"] != "pro_required" ||
		changedBody["reason"] != "catalog_update_requires_plus" ||
		changedBody["can_free_sync"] != false ||
		changedBody["has_catalog_changes"] != true ||
		changedBody["added_models_count"] != float64(1) ||
		changedBody["deprecated_models_count"] != float64(1) ||
		changedBody["free_provider_count"] != float64(2) ||
		changedBody["plus_provider_count"] != float64(17) {
		t.Fatalf("missing or wrong metadata in 402 body: %+v", changedBody)
	}

	// Free POST /api/cloud/sync returns HTTP 402 with structured metadata from AccountState.
	wFreeSync := call(http.MethodPost, "/api/cloud/sync", `{}`)
	if wFreeSync.Code != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 for free /api/cloud/sync, got %d: %s", wFreeSync.Code, wFreeSync.Body.String())
	}
	var freeSyncBody map[string]any
	_ = json.Unmarshal(wFreeSync.Body.Bytes(), &freeSyncBody)
	freeSyncVaultIDs, _ := freeSyncBody["vault_imported_ids"].([]any)
	if freeSyncBody["code"] != "pro_required" || freeSyncBody["free_provider_count"] != float64(2) ||
		freeSyncBody["plus_provider_count"] != float64(17) || freeSyncBody["vault_free_limit"] != float64(5) || len(freeSyncVaultIDs) != 5 {
		t.Fatalf("expected finalized metadata on /api/cloud/sync 402, got %+v", freeSyncBody)
	}

	// Free restore succeeds with HTTP 200.
	wRestore := call(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"restore"}`)
	if wRestore.Code != http.StatusOK {
		t.Fatalf("expected restore to succeed, got %d: %s", wRestore.Code, wRestore.Body.String())
	}

	// 7. Upgrade to Plus -> full update appends new models, auto-disables deprecated cloud models,
	// deactivates deprecated cloud provider (preserving key), leaves manual/imported untouched,
	// router immediately skips the auto-disabled cloud model, and Vault POST unlocks!
	isPro = true
	stage = "plus_update"
	wUpdate := call(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"update"}`)
	if wUpdate.Code != http.StatusOK {
		t.Fatalf("plus catalog update failed: %d %s", wUpdate.Code, wUpdate.Body.String())
	}
	var updateRes cloud.SyncResult
	_ = json.Unmarshal(wUpdate.Body.Bytes(), &updateRes)
	if updateRes.AddedModelsCount != 1 || updateRes.DeprecatedModelsCount != 2 || updateRes.DeprecatedProvidersCount != 1 {
		t.Fatalf("unexpected update SyncResult: %+v", updateRes)
	}

	curCfg := srv.GetConfig()
	if !reflect.DeepEqual(curCfg.Providers[0], manualProv) {
		t.Fatalf("manual provider mutated by cloud sync: %+v", curCfg.Providers[0])
	}
	if !reflect.DeepEqual(curCfg.Providers[1], importedProv) {
		t.Fatalf("imported provider mutated by cloud sync: %+v", curCfg.Providers[1])
	}
	var nvProv, orProv config.ProviderConfig
	for _, p := range curCfg.Providers {
		switch p.CloudID {
		case "curated:nvidia-nim":
			nvProv = p
		case "curated:openrouter":
			orProv = p
		}
	}
	if nvProv.APIKey != "nvapi-user-key" {
		t.Fatalf("cloud user API key lost: %q", nvProv.APIKey)
	}
	wantNvModels := []string{"deprecated-shared-model", "llama-3.3-70b", "user-custom-model", "qwen-3-32b"}
	if !reflect.DeepEqual(nvProv.Models, wantNvModels) {
		t.Fatalf("nvidia-nim models mismatch: got %v want %v", nvProv.Models, wantNvModels)
	}
	if st := nvProv.ModelStatus["deprecated-shared-model"]; st.Available || !strings.HasPrefix(st.Error, cloud.CloudDeprecatedErrorPrefix) {
		t.Fatalf("expected deprecated-shared-model auto-disabled on NVIDIA NIM, got %+v", st)
	}
	if orProv.APIKey != "sk-or-user-key" {
		t.Fatalf("deprecated cloud provider key deleted: %q", orProv.APIKey)
	}
	wantActive := []string{"LocalManual", "LocalDeepLink", "NVIDIA NIM"}
	if !reflect.DeepEqual(curCfg.ActiveProviders, wantActive) {
		t.Fatalf("expected OpenRouter removed from ActiveProviders, got %v want %v", curCfg.ActiveProviders, wantActive)
	}

	// Router verification: deprecated-shared-model now routes ONLY to LocalManual (NVIDIA NIM skipped!).
	candsAfter, err := rtr.ResolveRoute("deprecated-shared-model", false)
	if err != nil || len(candsAfter) != 1 || candsAfter[0].Name != "LocalManual" {
		t.Fatalf("expected router to skip deprecated model on NVIDIA NIM and route only to LocalManual, got %+v err=%v", candsAfter, err)
	}
	// Router verification: old-only-model now routes ONLY to LocalDeepLink (OpenRouter deactivated!).
	oldCands, err := rtr.ResolveRoute("old-only-model", false)
	if err != nil || len(oldCands) != 1 || oldCands[0].Name != "LocalDeepLink" {
		t.Fatalf("expected router to skip deactivated OpenRouter and route only to LocalDeepLink, got %+v err=%v", oldCands, err)
	}
	// Router verification: newly added qwen-3-32b routes immediately to NVIDIA NIM!
	newCands, err := rtr.ResolveRoute("qwen-3-32b", false)
	if err != nil || len(newCands) != 1 || newCands[0].Name != "NVIDIA NIM" {
		t.Fatalf("expected newly added qwen-3-32b to route to NVIDIA NIM, got %+v err=%v", newCands, err)
	}

	// Verify GET /api/cloud/account returns finalized metadata cleanly.
	wAcct := call(http.MethodGet, "/api/cloud/account", "")
	if wAcct.Code != http.StatusOK {
		t.Fatalf("account endpoint failed: %d %s", wAcct.Code, wAcct.Body.String())
	}
	var acctPayload struct {
		AccountState cloud.AccountState `json:"account_state"`
	}
	if err := json.Unmarshal(wAcct.Body.Bytes(), &acctPayload); err != nil {
		t.Fatal(err)
	}
	if acctPayload.AccountState.FreeProviderCount != 2 || acctPayload.AccountState.PlusProviderCount != 17 ||
		acctPayload.AccountState.VaultFreeLimit != 5 || len(acctPayload.AccountState.VaultImportedIDs) != 5 ||
		acctPayload.AccountState.VaultRequiresPlus != nil ||
		acctPayload.AccountState.CanFreeSync == nil || !*acctPayload.AccountState.CanFreeSync {
		t.Fatalf("unexpected account_state metadata: %+v", acctPayload.AccountState)
	}

	// Verify Plus Vault POST unlocks 6th key (HTTP 200).
	wVaultPlus := call(http.MethodPost, "/api/cloud/resources", `{"kind":"vault","ids":["k6"]}`)
	if wVaultPlus.Code != http.StatusOK {
		t.Fatalf("expected 200 for Plus 6th Vault key, got %d: %s", wVaultPlus.Code, wVaultPlus.Body.String())
	}

	// Verify Plus sync (performCloudSync / POST /api/cloud/sync) cleanly re-activates a recovered cloud model in router.
	stage = "reactivate"
	wProSync := call(http.MethodPost, "/api/cloud/sync", `{}`)
	if wProSync.Code != http.StatusOK {
		t.Fatalf("pro /api/cloud/sync reactivate failed: %d %s", wProSync.Code, wProSync.Body.String())
	}
	candsRecovered, err := rtr.ResolveRoute("deprecated-shared-model", false)
	if err != nil || len(candsRecovered) != 2 {
		t.Fatalf("expected recovered model to route to both LocalManual and NVIDIA NIM again, got %+v err=%v", candsRecovered, err)
	}
}

type cloudRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cloudRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCloudCallbackNetworkTimeoutPreservesStateAndRendersRetryGuidance(t *testing.T) {
	var failDial bool = true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/oauth/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "flm_recovered_tok",
				"plan":  "free",
				"user":  map[string]any{"id": "u_retry", "email": "retry@example.com"},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	baseTr := upstream.Client().Transport
	flakyClient := &http.Client{
		Transport: cloudRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if failDial {
				return nil, errors.New(`Post "https://freellm.net/api/v1/oauth/token": proxyconnect tcp via http://proxyuser:superSecretProxyPass@127.0.0.1:7890: dial tcp 188.114.96.6:443: i/o timeout`)
			}
			return baseTr.RoundTrip(req)
		}),
	}

	srv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399", ProxyURL: "http://proxyuser:superSecretProxyPass@127.0.0.1:7890"}, nil, nil, flakyClient, nil, filepath.Join(t.TempDir(), "config.toml"))
	srv.Cloud().SetBaseURL(upstream.URL)
	mux := srv.Routes()

	authURL, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(authURL)
	state := parsed.Query().Get("state")
	cbPath := "/api/cloud/callback?code=code_net_1&state=" + url.QueryEscape(state)

	// 1st attempt fails with dial timeout -> renders actionable Retry guidance with security headers & redacted proxy credentials
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, cbPath, nil)
	req1.RemoteAddr = "127.0.0.1:54321"
	mux.ServeHTTP(w1, req1)
	if w1.Code != http.StatusBadRequest ||
		!strings.Contains(w1.Body.String(), "Retry Token Exchange") ||
		!strings.Contains(w1.Body.String(), "Upstream HTTP / SOCKS5 Proxy URL") {
		t.Fatalf("expected actionable retry HTML on network timeout, got %d: %s", w1.Code, w1.Body.String())
	}
	if strings.Contains(w1.Body.String(), "superSecretProxyPass") || strings.Contains(w1.Body.String(), "proxyuser:") {
		t.Fatalf("callback error HTML leaked proxy credentials: %s", w1.Body.String())
	}
	if w1.Header().Get("Cache-Control") != "no-store" || w1.Header().Get("Referrer-Policy") != "no-referrer" || w1.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers on /api/cloud/callback: %+v", w1.Header())
	}

	// 2nd attempt (user fixes network/proxy and clicks Retry) succeeds without re-authorizing!
	failDial = false
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, cbPath, nil)
	req2.RemoteAddr = "127.0.0.1:54321"
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), "Sign-In Successful") {
		t.Fatalf("expected callback retry to succeed with 200 Sign-In Successful, got %d: %s", w2.Code, w2.Body.String())
	}

	// 3rd attempt (replaying consumed state) returns standard non-retryable failure page without Retry button
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodGet, cbPath, nil)
	req3.RemoteAddr = "127.0.0.1:54321"
	mux.ServeHTTP(w3, req3)
	if w3.Code != http.StatusBadRequest || strings.Contains(w3.Body.String(), "Retry Token Exchange") {
		t.Fatalf("expected consumed state replay to omit Retry button, got %d: %s", w3.Code, w3.Body.String())
	}
}

func TestAPICloudFunnelEventGuardsDedupeAndAsync(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("LAPWING_TELEMETRY", "")

	type recordedEvent struct {
		Auth string
		CT   string
		Body string
	}

	var (
		mu             sync.Mutex
		events         []recordedEvent
		releaseCh      chan struct{}
		startedCh      chan string
		forceStatusMap = map[string]int{}
		nextTokenUser  = "u1"
		nextTokenValue = "tok-u1"
		nextTokenPro   = false
	)

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			mu.Lock()
			uid, tok, pro := nextTokenUser, nextTokenValue, nextTokenPro
			mu.Unlock()
			plan := "free"
			if pro {
				plan = "pro"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":  tok,
				"is_pro": pro,
				"plan":   plan,
				"user": map[string]any{
					"id":    uid,
					"email": uid + "@freellm.net",
				},
			})
		case "/api/v1/gateway/funnel-event":
			raw, _ := io.ReadAll(r.Body)
			var payload struct {
				EventType      string `json:"event_type"`
				TriggerSurface string `json:"trigger_surface"`
			}
			_ = json.Unmarshal(raw, &payload)

			mu.Lock()
			rel := releaseCh
			stCh := startedCh
			status := forceStatusMap[payload.TriggerSurface]
			mu.Unlock()

			if stCh != nil {
				select {
				case stCh <- payload.TriggerSurface:
				default:
				}
			}
			if rel != nil {
				<-rel
			}

			mu.Lock()
			events = append(events, recordedEvent{
				Auth: r.Header.Get("Authorization"),
				CT:   r.Header.Get("Content-Type"),
				Body: string(raw),
			})
			mu.Unlock()

			if status > 0 {
				w.WriteHeader(status)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockUpstream.Close()

	newIsolatedServer := func(cfg *config.Config) (*Server, http.Handler) {
		if cfg == nil {
			cfg = &config.Config{Host: "127.0.0.1", Port: "8399"}
		}
		srv := NewServer(cfg, nil, nil, mockUpstream.Client(), nil, filepath.Join(t.TempDir(), "config.toml"))
		srv.Cloud().SetBaseURL(mockUpstream.URL)
		return srv, srv.Routes()
	}
	loginAs := func(srv *Server, uid, tok string, pro bool) {
		mu.Lock()
		nextTokenUser, nextTokenValue, nextTokenPro = uid, tok, pro
		mu.Unlock()
		authURL, err := srv.Cloud().StartLogin("8399")
		if err != nil {
			t.Fatal(err)
		}
		parsed, _ := url.Parse(authURL)
		if _, err := srv.Cloud().HandleCallback(context.Background(), "code-"+uid, parsed.Query().Get("state")); err != nil {
			t.Fatal(err)
		}
	}
	doReq := func(h http.Handler, method, body, remoteAddr, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/cloud/funnel-event", strings.NewReader(body))
		if remoteAddr != "" {
			req.RemoteAddr = remoteAddr
		} else {
			req.RemoteAddr = "127.0.0.1:12345"
		}
		req.Host = "127.0.0.1:8399"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	waitAll := func(srv *Server) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.WaitFunnelEvents(ctx)
	}
	eventCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(events)
	}

	srv, handler := newIsolatedServer(&config.Config{Host: "127.0.0.1", Port: "8399"})

	// 1. Method guard: GET -> 405
	if w := doReq(handler, http.MethodGet, "", "", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", w.Code)
	}

	// 2. Localhost / CORS guards -> 403
	if w := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "203.0.113.10:12345", ""); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback, got %d", w.Code)
	}
	if w := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin, got %d", w.Code)
	}

	// 3. Logged-out -> 204, 0 upstream
	if w := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", ""); w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 when logged out, got %d", w.Code)
	}
	waitAll(srv)
	if eventCount() != 0 {
		t.Fatalf("expected 0 upstream hits while logged out, got %d", eventCount())
	}

	// 4. Plus account -> 204, 0 upstream
	loginAs(srv, "u-plus", "tok-plus", true)
	if w := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", ""); w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for Plus, got %d", w.Code)
	}
	waitAll(srv)
	if eventCount() != 0 {
		t.Fatalf("expected 0 upstream hits for Plus user, got %d", eventCount())
	}

	// 5. Switch to Free user u1 and test invalid body / allowlist guards
	loginAs(srv, "u1", "tok-u1", false)
	invalidBodies := []string{
		"",
		"{bad json",
		`{"event_type":"other_event","trigger_surface":"vault_limit"}`,
		`{"event_type":"paywall_impression","trigger_surface":"public_preview"}`,
		`{"event_type":"paywall_impression","trigger_surface":"unknown"}`,
		`{"event_type":"paywall_impression","trigger_surface":"vault_limit","pad":"` + strings.Repeat("a", 1100) + `"}`,
	}
	for _, body := range invalidBodies {
		w := doReq(handler, http.MethodPost, body, "", "")
		if w.Code != http.StatusNoContent {
			t.Fatalf("expected 204 for invalid payload len=%d, got %d", len(body), w.Code)
		}
	}
	waitAll(srv)
	if eventCount() != 0 {
		t.Fatalf("expected 0 upstream hits for invalid payloads, got %d", eventCount())
	}

	// 6. Opt-out guards: telemetry_enabled=false, DO_NOT_TRACK=1, LAPWING_TELEMETRY=0
	disabledSrv, disabledHandler := newIsolatedServer(&config.Config{
		Host:             "127.0.0.1",
		Port:             "8399",
		TelemetryEnabled: config.BoolPtr(false),
	})
	loginAs(disabledSrv, "u1", "tok-u1", false)
	if w := doReq(disabledHandler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", ""); w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 when telemetry_enabled=false, got %d", w.Code)
	}
	waitAll(disabledSrv)
	if eventCount() != 0 {
		t.Fatalf("expected 0 upstream hits when telemetry_enabled=false, got %d", eventCount())
	}

	t.Run("DO_NOT_TRACK", func(t *testing.T) {
		t.Setenv("DO_NOT_TRACK", "1")
		if w := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", ""); w.Code != http.StatusNoContent {
			t.Fatalf("expected 204 with DO_NOT_TRACK=1, got %d", w.Code)
		}
		waitAll(srv)
		if eventCount() != 0 {
			t.Fatalf("expected 0 upstream hits with DO_NOT_TRACK=1, got %d", eventCount())
		}
	})
	t.Run("LAPWING_TELEMETRY", func(t *testing.T) {
		t.Setenv("LAPWING_TELEMETRY", "0")
		if w := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", ""); w.Code != http.StatusNoContent {
			t.Fatalf("expected 204 with LAPWING_TELEMETRY=0, got %d", w.Code)
		}
		waitAll(srv)
		if eventCount() != 0 {
			t.Fatalf("expected 0 upstream hits with LAPWING_TELEMETRY=0, got %d", eventCount())
		}
	})

	// 7. Non-blocking 204 + deterministic WaitFunnelEvents + UTC-day dedupe/rollover/user-switch
	var now atomic.Int64
	baseTime := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	now.Store(baseTime.Unix())
	srv.funnelNow = func() time.Time { return time.Unix(now.Load(), 0).UTC() }

	rel := make(chan struct{})
	started := make(chan string, 4)
	mu.Lock()
	releaseCh = rel
	startedCh = started
	mu.Unlock()

	t0 := time.Now()
	wAsync := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", "")
	elapsed := time.Since(t0)
	if wAsync.Code != http.StatusNoContent || wAsync.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 204 no-store, got %d headers=%v", wAsync.Code, wAsync.Header())
	}
	if elapsed >= 50*time.Millisecond {
		t.Fatalf("expected non-blocking 204 in <50ms, took %v", elapsed)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async upstream request to start")
	}
	close(rel)
	waitAll(srv)

	mu.Lock()
	releaseCh = nil
	startedCh = nil
	got := append([]recordedEvent(nil), events...)
	mu.Unlock()
	if len(got) != 1 || got[0].Auth != "Bearer tok-u1" || got[0].CT != "application/json" ||
		got[0].Body != `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}` {
		t.Fatalf("unexpected first event: %+v", got)
	}

	// Duplicate same UTC day -> suppressed
	doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", "")
	waitAll(srv)
	if eventCount() != 1 {
		t.Fatalf("expected duplicate on same UTC day suppressed (1 hit), got %d", eventCount())
	}

	// Advance clock by 24h -> allowed again
	now.Store(baseTime.Add(24 * time.Hour).Unix())
	doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", "")
	waitAll(srv)
	if eventCount() != 2 {
		t.Fatalf("expected rollover after 24h (2 hits), got %d", eventCount())
	}

	// Switch user on same UTC day -> allowed for new user
	loginAs(srv, "u2", "tok-u2", false)
	doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"vault_limit"}`, "", "")
	waitAll(srv)
	if eventCount() != 3 {
		t.Fatalf("expected user switch to allow new hit (3 hits), got %d", eventCount())
	}

	// 8. 2-slot semaphore backpressure without poisoning dedupe
	rel2 := make(chan struct{})
	started2 := make(chan string, 4)
	mu.Lock()
	releaseCh = rel2
	startedCh = started2
	events = nil
	mu.Unlock()

	doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"catalog_update"}`, "", "")
	doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"plus_provider"}`, "", "")
	for i := 0; i < 2; i++ {
		select {
		case <-started2:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for slot %d to occupy semaphore", i+1)
		}
	}

	// 3rd distinct surface while both slots are held returns 204 immediately and must NOT be sent or poisoned.
	t3 := time.Now()
	w3 := doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"auto_sync"}`, "", "")
	if w3.Code != http.StatusNoContent || time.Since(t3) >= 50*time.Millisecond {
		t.Fatalf("expected immediate 204 on backpressure, got %d in %v", w3.Code, time.Since(t3))
	}

	close(rel2)
	waitAll(srv)

	mu.Lock()
	releaseCh = nil
	startedCh = nil
	bpCount := len(events)
	mu.Unlock()
	if bpCount != 2 {
		t.Fatalf("expected 2 upstream hits under 2-slot backpressure, got %d", bpCount)
	}

	// Retrying the 3rd surface after slots free succeeds because it was not prematurely marked in funnelSent.
	doReq(handler, http.MethodPost, `{"event_type":"paywall_impression","trigger_surface":"auto_sync"}`, "", "")
	waitAll(srv)
	mu.Lock()
	afterRetry := append([]recordedEvent(nil), events...)
	mu.Unlock()
	if len(afterRetry) != 3 {
		t.Fatalf("expected retried 3rd surface to succeed (3 hits), got %d", len(afterRetry))
	}
	foundAutoSync := false
	for _, ev := range afterRetry {
		if strings.Contains(ev.Body, `"auto_sync"`) {
			foundAutoSync = true
		}
	}
	if !foundAutoSync {
		t.Fatalf("expected retried auto_sync event in upstream deliveries, got %+v", afterRetry)
	}

	// 9. Upstream 401 and 500 never clear or mutate local session
	mu.Lock()
	forceStatusMap["settings_upgrade"] = http.StatusUnauthorized
	forceStatusMap["account_menu"] = http.StatusInternalServerError
	mu.Unlock()

	doReq(handler, http.MethodPost, `{"event_type":"paywall_cta_click","trigger_surface":"settings_upgrade"}`, "", "")
	doReq(handler, http.MethodPost, `{"event_type":"paywall_cta_click","trigger_surface":"account_menu"}`, "", "")
	waitAll(srv)

	st := srv.Cloud().Status()
	if !st.LoggedIn || st.UserID != "u2" || st.IsPro {
		t.Fatalf("upstream 401/500 mutated local session: %+v", st)
	}
}

func TestServerCloudAutoSyncDefaultsAndManualOptOut(t *testing.T) {
	var isPro atomic.Bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plan := "free"
		if isPro.Load() {
			plan = "pro"
		}
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":  "tok-" + plan,
				"is_pro": isPro.Load(),
				"plan":   plan,
				"user": map[string]any{
					"id":     "u-http-autosync",
					"is_pro": isPro.Load(),
					"plan":   plan,
				},
			})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{
				Account: &cloud.CloudAccount{
					ID:    "u-http-autosync",
					IsPro: isPro.Load(),
					Plan:  plan,
				},
				CatalogClaimed: true,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mock.Close()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mm.Close()

	srv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399", DBPath: dbPath}, nil, mm, mock.Client(), nil, filepath.Join(tmpDir, "config.toml"))
	srv.Cloud().SetBaseURL(mock.URL)
	handler := srv.Routes()

	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// Free login keeps AutoSync=false.
	loginURL, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(loginURL)
	if _, err := srv.Cloud().HandleCallback(context.Background(), "code-free", parsed.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	if srv.Cloud().Status().AutoSync {
		t.Fatal("expected Free login to have AutoSync=false")
	}

	// Upgrade to Plus via GET /api/cloud/account turns AutoSync on automatically.
	isPro.Store(true)
	if w := call(http.MethodGet, "/api/cloud/account", ""); w.Code != http.StatusOK || !srv.Cloud().Status().AutoSync {
		t.Fatalf("expected upgrade via /api/cloud/account to enable AutoSync, code=%d status=%+v", w.Code, srv.Cloud().Status())
	}

	// Manual disable via POST /api/cloud/preferences stays off across GET /api/cloud/account.
	if w := call(http.MethodPost, "/api/cloud/preferences", `{"auto_sync":false}`); w.Code != http.StatusOK || srv.Cloud().Status().AutoSync {
		t.Fatalf("expected manual disable to succeed, code=%d status=%+v", w.Code, srv.Cloud().Status())
	}
	if w := call(http.MethodGet, "/api/cloud/account", ""); w.Code != http.StatusOK || srv.Cloud().Status().AutoSync {
		t.Fatalf("expected /api/cloud/account to respect manual AutoSync=false for Plus user, code=%d status=%+v", w.Code, srv.Cloud().Status())
	}

	// Re-enable, then expire to Free -> AutoSync becomes false.
	if w := call(http.MethodPost, "/api/cloud/preferences", `{"auto_sync":true}`); w.Code != http.StatusOK || !srv.Cloud().Status().AutoSync {
		t.Fatalf("expected manual re-enable to succeed, code=%d status=%+v", w.Code, srv.Cloud().Status())
	}
	isPro.Store(false)
	if w := call(http.MethodGet, "/api/cloud/account", ""); w.Code != http.StatusOK || srv.Cloud().Status().AutoSync {
		t.Fatalf("expected expiry to disable AutoSync, code=%d status=%+v", w.Code, srv.Cloud().Status())
	}
}

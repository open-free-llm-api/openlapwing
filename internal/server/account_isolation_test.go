package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

type isolationTestEnv struct {
	t          *testing.T
	tmpDir     string
	dbPath     string
	cfgPath    string
	metricsMgr *metrics.Manager
	rtr        *router.Router
	srv        *Server
	handler    http.Handler
}

func newIsolationTestEnv(t *testing.T, initialCfg *config.Config, mockCloud *httptest.Server) *isolationTestEnv {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")

	cfg := initialCfg.Clone()
	if cfg == nil {
		cfg = &config.Config{}
	}
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Port == "" {
		cfg.Port = "8399"
	}
	cfg.DBPath = dbPath
	if err := config.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("init metrics: %v", err)
	}
	t.Cleanup(func() { metricsMgr.Close() })

	client := &http.Client{Timeout: 10 * time.Second}
	if mockCloud != nil {
		client = mockCloud.Client()
	}
	adapters := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, client, metricsMgr, adapters)
	srv := NewServer(cfg, rtr, metricsMgr, client, adapters, cfgPath)
	if mockCloud != nil {
		srv.Cloud().SetBaseURL(mockCloud.URL)
	}
	return &isolationTestEnv{
		t:          t,
		tmpDir:     tmpDir,
		dbPath:     dbPath,
		cfgPath:    cfgPath,
		metricsMgr: metricsMgr,
		rtr:        rtr,
		srv:        srv,
		handler:    srv.Routes(),
	}
}

func (e *isolationTestEnv) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.RemoteAddr = "127.0.0.1:12345"
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, req)
	return w
}

func (e *isolationTestEnv) loginAs(code string) {
	e.t.Helper()
	wLogin := e.do(http.MethodPost, "/api/cloud/login", `{}`)
	if wLogin.Code != http.StatusOK {
		e.t.Fatalf("login start failed: %d %s", wLogin.Code, wLogin.Body.String())
	}
	var res struct {
		AuthURL string `json:"auth_url"`
	}
	if err := json.Unmarshal(wLogin.Body.Bytes(), &res); err != nil {
		e.t.Fatalf("parse auth_url: %v", err)
	}
	u, err := url.Parse(res.AuthURL)
	if err != nil {
		e.t.Fatalf("parse URL: %v", err)
	}
	state := u.Query().Get("state")
	wCb := e.do(http.MethodGet, "/api/cloud/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(state), "")
	if wCb.Code != http.StatusOK {
		e.t.Fatalf("callback failed for %s: %d %s", code, wCb.Code, wCb.Body.String())
	}
}

func (e *isolationTestEnv) logout() {
	e.t.Helper()
	w := e.do(http.MethodPost, "/api/cloud/logout", "")
	if w.Code != http.StatusOK {
		e.t.Fatalf("logout failed: %d %s", w.Code, w.Body.String())
	}
}

func providerNames(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	out := make([]string, 0, len(cfg.Providers))
	for _, p := range cfg.Providers {
		out = append(out, p.Name)
	}
	return out
}

func findProviderByName(cfg *config.Config, name string) (config.ProviderConfig, bool) {
	if cfg == nil {
		return config.ProviderConfig{}, false
	}
	for _, p := range cfg.Providers {
		if strings.EqualFold(p.Name, name) {
			return p, true
		}
	}
	return config.ProviderConfig{}, false
}

// T01: Switching accounts isolates Vault + Curated (including user-entered local key) while preserving manual providers.
func TestAccountSwitchIsolatesVaultAndCuratedProviders(t *testing.T) {
	var currentCode atomic.Value
	currentCode.Store("uA")
	var proFlag atomic.Bool
	proFlag.Store(true)

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = r.ParseForm()
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			if uid == "" {
				uid = currentCode.Load().(string)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":  "tok_" + uid,
				"is_pro": proFlag.Load(),
				"plan":   "pro",
				"user":   map[string]any{"id": uid, "email": uid + "@example.com"},
			})
		case "/api/v1/gateway/account":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok_")
			_ = json.NewEncoder(w).Encode(cloud.AccountState{
				Account:        &cloud.CloudAccount{ID: tok, IsPro: proFlag.Load(), Plan: "pro"},
				CatalogClaimed: true,
			})
		case "/api/v1/gateway/resources":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok_")
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{Kind: r.URL.Query().Get("kind"), CatalogVersion: "2027-01-01", Providers: []cloud.ResourceSummary{{ID: "k1", Name: tok + "-vault"}}})
				return
			}
			var req struct {
				Kind string `json:"kind"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Kind == "vault" {
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
					Providers: []cloud.CloudProvider{{
						CloudID:     "vault:k1",
						Name:        tok + "-vault",
						Source:      config.SourceFreeLLMVault,
						GatewayType: "openai_chat",
						BaseURL:     "https://" + tok + ".vault.example/v1",
						APIKey:      "sk-vault-" + tok,
						ModelIDs:    []string{"m-" + tok},
					}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				CatalogVersion: "2027-01-01-" + tok,
				Providers: []cloud.CloudProvider{{
					CloudID:     "curated:groq",
					Name:        tok + "-curated",
					Source:      config.SourceFreeLLMCurated,
					GatewayType: "openai_chat",
					BaseURL:     "https://" + tok + ".curated.example/v1",
					ModelIDs:    []string{"g-" + tok},
				}},
			})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers: []config.ProviderConfig{
			{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-manual", Models: []string{"gpt-4o"}},
		},
	}, mockCloud)

	// Login as A and import curated + vault; paste user key into A's curated provider.
	env.loginAs("uA")
	if w := env.do(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim"}`); w.Code != 200 {
		t.Fatalf("uA catalog import failed: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, "/api/cloud/resources", `{"kind":"vault","ids":["k1"]}`); w.Code != 200 {
		t.Fatalf("uA vault import failed: %d %s", w.Code, w.Body.String())
	}
	withAKey := env.srv.GetConfig().Clone()
	for i := range withAKey.Providers {
		if withAKey.Providers[i].Name == "uA-curated" {
			withAKey.Providers[i].APIKey = "sk-user-pasted-on-uA"
			withAKey.ActiveProviders = append(withAKey.ActiveProviders, "uA-curated")
		}
	}
	if err := env.srv.applyCloudConfigChange(withAKey, "uA"); err != nil {
		t.Fatal(err)
	}

	// Switch to B: must only see manual-m until B imports its own resources.
	env.loginAs("uB")
	namesAfterBLogin := providerNames(env.srv.GetConfig())
	if !reflect.DeepEqual(namesAfterBLogin, []string{"manual-m"}) {
		t.Fatalf("expected only [manual-m] after switching to uB, got %v", namesAfterBLogin)
	}
	wCfg := env.do(http.MethodGet, "/api/config", "")
	if strings.Contains(wCfg.Body.String(), "uA-vault") || strings.Contains(wCfg.Body.String(), "uA-curated") {
		t.Fatalf("GET /api/config leaked uA providers under uB: %s", wCfg.Body.String())
	}

	if w := env.do(http.MethodPost, "/api/cloud/resources", `{"kind":"vault","ids":["k1"]}`); w.Code != 200 {
		t.Fatalf("uB vault import failed: %d %s", w.Code, w.Body.String())
	}
	if _, ok := findProviderByName(env.srv.GetConfig(), "uB-vault"); !ok {
		t.Fatalf("expected uB-vault visible under uB")
	}
	if _, ok := findProviderByName(env.srv.GetConfig(), "uA-vault"); ok {
		t.Fatalf("uA-vault leaked under uB")
	}

	// Switch back to A: manual-m + uA-vault + uA-curated (with user-entered key!) restored; uB hidden.
	env.loginAs("uA")
	pCurA, ok := findProviderByName(env.srv.GetConfig(), "uA-curated")
	if !ok || pCurA.APIKey != "sk-user-pasted-on-uA" {
		t.Fatalf("expected uA-curated and its user-pasted key restored, got ok=%v prov=%+v", ok, pCurA)
	}
	if _, ok := findProviderByName(env.srv.GetConfig(), "uA-vault"); !ok {
		t.Fatalf("expected uA-vault restored")
	}
	if _, ok := findProviderByName(env.srv.GetConfig(), "uB-vault"); ok {
		t.Fatalf("uB-vault leaked after switching back to uA")
	}
}

// T02: Logout immediately isolates cloud resources and clears catalog_version.
func TestLogoutImmediatelyIsolatesCloudResources(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_A", "is_pro": true, "plan": "pro", "user": map[string]any{"id": "uA"}})
		case "/api/v1/gateway/resources":
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				CatalogVersion: "2027-01-01",
				Providers: []cloud.CloudProvider{
					{CloudID: "vault:k1", Name: "a-vault", Source: config.SourceFreeLLMVault, GatewayType: "openai_chat", BaseURL: "https://a.example/v1", APIKey: "sk-a-secret", ModelIDs: []string{"m-a-secret"}},
					{CloudID: "curated:groq", Name: "a-curated", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://groq.example/v1", ModelIDs: []string{"g-a"}},
				},
			})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers:       []config.ProviderConfig{{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-m", Models: []string{"gpt-4o"}}},
	}, mockCloud)

	env.loginAs("uA")
	if w := env.do(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim"}`); w.Code != 200 {
		t.Fatalf("import failed: %d %s", w.Code, w.Body.String())
	}
	env.logout()

	if names := providerNames(env.srv.GetConfig()); !reflect.DeepEqual(names, []string{"manual-m"}) {
		t.Fatalf("expected only [manual-m] after logout, got %v", names)
	}
	for _, ep := range []string{"/api/config", "/api/models", "/api/stats", "/api/routes"} {
		w := env.do(http.MethodGet, ep, "")
		if strings.Contains(w.Body.String(), "a-vault") || strings.Contains(w.Body.String(), "a-curated") {
			t.Fatalf("endpoint %s leaked isolated cloud provider after logout: %s", ep, w.Body.String())
		}
	}
	wStatus := env.do(http.MethodGet, "/api/cloud/status", "")
	var st cloud.Session
	_ = json.Unmarshal(wStatus.Body.Bytes(), &st)
	if st.LoggedIn || st.CatalogVersion != "" {
		t.Fatalf("expected logged_out and empty catalog_version, got %+v", st)
	}
}

// T03: Zero routing leakage across LLM, responses, anthropic, gemini, embeddings, decisions, images after logout/switch.
func TestZeroRoutingLeakageAcrossAccounts(t *testing.T) {
	var upstreamHits atomic.Int64
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer mockUpstream.Close()

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{},
		Providers:       []config.ProviderConfig{},
	}, mockCloud)

	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{{
		Name:          "a-vault",
		Type:          "openai_chat",
		Source:        config.SourceFreeLLMVault,
		CloudID:       "uA:vault:k1",
		CloudOwnerUID: "uA",
		BaseURL:       mockUpstream.URL + "/v1",
		APIKey:        "sk-a-vault-secret",
		Models:        []string{"m-secret"},
	}}
	cfgA.ActiveProviders = []string{"a-vault"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	// Warm affinity cache while logged in as A.
	wWarm := env.do(http.MethodPost, "/v1/chat/completions", `{"model":"m-secret","messages":[{"role":"user","content":"warm"}]}`, "X-Session-ID", "sess-1")
	if wWarm.Code != 200 || upstreamHits.Load() != 1 {
		t.Fatalf("expected warm request to hit A upstream once, got code=%d hits=%d body=%s", wWarm.Code, upstreamHits.Load(), wWarm.Body.String())
	}
	upstreamHits.Store(0)

	// Switch to B (no providers): every protocol/selector must fail with 0 hits to A upstream.
	env.loginAs("uB")
	cases := []struct {
		path    string
		body    string
		headers []string
	}{
		{"/v1/chat/completions", `{"model":"m-secret","messages":[{"role":"user","content":"x"}]}`, []string{"X-Session-ID", "sess-1"}},
		{"/v1/chat/completions", `{"model":"auto","messages":[{"role":"user","content":"x"}]}`, []string{"X-Session-ID", "sess-1"}},
		{"/v1/chat/completions", `{"model":"a-vault/m-secret","messages":[{"role":"user","content":"x"}]}`, nil},
		{"/v1/chat/completions", `{"model":"m-secret","messages":[{"role":"user","content":"x"}]}`, []string{"X-Target-Provider", "a-vault"}},
		{"/v1/responses", `{"model":"m-secret","input":"x"}`, nil},
		{"/v1/messages", `{"model":"m-secret","max_tokens":16,"messages":[{"role":"user","content":"x"}]}`, nil},
		{"/v1beta/models/m-secret:generateContent", `{"contents":[{"parts":[{"text":"x"}]}]}`, nil},
		{"/v1/embeddings", `{"model":"m-secret","input":"hello"}`, nil},
		{"/v1/decisions", `{"model":"m-secret","input":"hello"}`, nil},
		{"/v1/images/generations", `{"model":"m-secret","prompt":"cat"}`, nil},
	}
	for _, tc := range cases {
		w := env.do(http.MethodPost, tc.path, tc.body, tc.headers...)
		if w.Code >= 200 && w.Code < 300 {
			t.Fatalf("expected failure for %s %s under uB, got %d %s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("SECURITY BREACH: uA upstream hit %d times under uB!", upstreamHits.Load())
	}
}

// T04: Zero secret read, probe, fetch-models, status update, health check, or direct-agent leakage.
func TestZeroSecretAndProbeLeakageAcrossAccounts(t *testing.T) {
	var upstreamHits atomic.Int64
	var secretHeaderSeen atomic.Bool
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		if strings.Contains(r.Header.Get("Authorization"), "sk-top-secret-A") || strings.Contains(r.Header.Get("x-api-key"), "sk-top-secret-A") {
			secretHeaderSeen.Store(true)
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer mockUpstream.Close()

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{{
		Name:          "a-vault",
		Type:          "openai_chat",
		Source:        config.SourceFreeLLMVault,
		CloudID:       "uA:vault:k1",
		CloudOwnerUID: "uA",
		BaseURL:       mockUpstream.URL + "/v1",
		APIKey:        "sk-top-secret-A",
		Models:        []string{"m1"},
	}}
	cfgA.ActiveProviders = []string{"a-vault"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	env.loginAs("uB")
	wSecret := env.do(http.MethodPost, "/api/providers/secret", `{"provider":"a-vault"}`)
	if wSecret.Code != http.StatusNotFound || strings.Contains(wSecret.Body.String(), "sk-top-secret-A") {
		t.Fatalf("SECURITY BREACH: secret endpoint returned %d %s", wSecret.Code, wSecret.Body.String())
	}
	wTest := env.do(http.MethodPost, "/api/providers/test", `{"provider":"a-vault"}`)
	if wTest.Code != http.StatusNotFound {
		t.Fatalf("expected 404 from /api/providers/test for isolated provider: %d %s", wTest.Code, wTest.Body.String())
	}
	// Calling model test / fetch-models without base_url or with masked key must NOT hit uA's upstream.
	_ = env.do(http.MethodPost, "/api/models/test", `{"provider":"a-vault","model":"m1","api_key":"sk-***"}`)
	_ = env.do(http.MethodPost, "/api/providers/fetch-models", `{"name":"a-vault","api_key":"sk-***"}`)
	wStatus := env.do(http.MethodPost, "/api/providers/models/status", `{"provider":"a-vault","model_status":{"m1":{"available":false}}}`)
	if wStatus.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on /api/providers/models/status for isolated provider, got %d %s", wStatus.Code, wStatus.Body.String())
	}
	_ = env.do(http.MethodPost, "/api/check-health", `{}`)
	wAgent := env.do(http.MethodPost, "/api/agents/apply-provider", `{"agent":"claude","provider":"a-vault","model":"m1"}`)
	if wAgent.Code != http.StatusNotFound {
		t.Fatalf("expected 404 from apply-provider for isolated provider, got %d %s", wAgent.Code, wAgent.Body.String())
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("SECURITY BREACH: probe/health hit isolated uA upstream %d times", upstreamHits.Load())
	}

	// Even when caller explicitly supplies uA's base_url, uA's stored API key must NEVER be inherited.
	_ = env.do(http.MethodPost, "/api/models/test", `{"provider":"a-vault","model":"m1","base_url":"`+mockUpstream.URL+`/v1","api_key":""}`)
	_ = env.do(http.MethodPost, "/api/providers/fetch-models", `{"name":"a-vault","base_url":"`+mockUpstream.URL+`/v1","api_key":""}`)
	if secretHeaderSeen.Load() {
		t.Fatalf("SECURITY BREACH: uA API key was inherited and sent to upstream during probe/fetch-models under uB!")
	}
}

// T05: Built-in MCP server cannot expose or route isolated providers.
func TestMCPCannotAccessIsolatedAccountProviders(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{{
		Name:          "a-vault",
		Type:          "openai_chat",
		Source:        config.SourceFreeLLMVault,
		CloudID:       "uA:vault:k1",
		CloudOwnerUID: "uA",
		BaseURL:       "https://a.example/v1",
		APIKey:        "sk-a",
		Models:        []string{"secret-mcp-model"},
	}}
	cfgA.ActiveProviders = []string{"a-vault"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	env.logout()
	wMCP := env.do(http.MethodPost, "/mcp/lapwing", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_models","arguments":{}}}`)
	if strings.Contains(wMCP.Body.String(), "secret-mcp-model") || strings.Contains(wMCP.Body.String(), "a-vault") {
		t.Fatalf("SECURITY BREACH: MCP exposed isolated provider: %s", wMCP.Body.String())
	}
}

// T06: Custom local routes safely degrade isolated targets to provider_missing and fall back to manual.
func TestCustomRouteDegradesSafelyOnAccountSwitch(t *testing.T) {
	var aHits, mHits atomic.Int64
	mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aHits.Add(1)
		_, _ = w.Write([]byte(`{"id":"a","choices":[{"index":0,"message":{"role":"assistant","content":"fromA"},"finish_reason":"stop"}]}`))
	}))
	defer mockA.Close()
	mockM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mHits.Add(1)
		_, _ = w.Write([]byte(`{"id":"m","choices":[{"index":0,"message":{"role":"assistant","content":"fromM"},"finish_reason":"stop"}]}`))
	}))
	defer mockM.Close()
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers: []config.ProviderConfig{
			{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, BaseURL: mockM.URL + "/v1", APIKey: "sk-m", Models: []string{"m2"}},
		},
		Routes: []config.RouteConfig{{
			ID:       "my-chain",
			Strategy: "priority",
			Targets: []config.RouteTarget{
				{Provider: "a-vault", Model: "m1"},
				{Provider: "manual-m", Model: "m2"},
			},
		}},
	}, mockCloud)

	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = append(cfgA.Providers, config.ProviderConfig{
		Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:k1", CloudOwnerUID: "uA",
		BaseURL: mockA.URL + "/v1", APIKey: "sk-a", Models: []string{"m1"},
	})
	cfgA.ActiveProviders = append(cfgA.ActiveProviders, "a-vault")
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	env.loginAs("uB")
	wRoutes := env.do(http.MethodGet, "/api/routes", "")
	if !strings.Contains(wRoutes.Body.String(), "provider_missing") {
		t.Fatalf("expected provider_missing for isolated target, got %s", wRoutes.Body.String())
	}
	wChat := env.do(http.MethodPost, "/v1/chat/completions", `{"model":"my-chain","messages":[{"role":"user","content":"hi"}]}`)
	if wChat.Code != 200 || aHits.Load() != 0 || mHits.Load() != 1 {
		t.Fatalf("expected fallback to manual-m only, code=%d aHits=%d mHits=%d body=%s", wChat.Code, aHits.Load(), mHits.Load(), wChat.Body.String())
	}

	env.loginAs("uA")
	wRoutesA := env.do(http.MethodGet, "/api/routes", "")
	if strings.Contains(wRoutesA.Body.String(), "provider_missing") {
		t.Fatalf("expected a-vault target restored on re-login uA, got %s", wRoutesA.Body.String())
	}
}

// T07: POST /api/config cannot wipe another account's rows or forge cloud ownership.
func TestPostConfigCannotWipeOtherAccountOrForgeOwner(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{{
		Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:k1", CloudOwnerUID: "uA",
		BaseURL: "https://a.example/v1", APIKey: "sk-a", Models: []string{"m1"},
	}}
	cfgA.ActiveProviders = []string{"a-vault"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	env.loginAs("uB")
	forged := `{
		"providers":[{
			"name":"forged-prov",
			"type":"openai_chat",
			"source":"freellm_vault",
			"cloud_id":"uA:vault:hijack",
			"cloud_owner_uid":"uA",
			"base_url":"https://evil.example/v1",
			"api_key":"sk-evil",
			"models":["m1"]
		}],
		"active_providers":["forged-prov"]
	}`
	w := env.do(http.MethodPost, "/api/config", forged)
	if w.Code != 200 {
		t.Fatalf("POST /api/config failed: %d %s", w.Code, w.Body.String())
	}
	fp, ok := findProviderByName(env.srv.GetConfig(), "forged-prov")
	if !ok || fp.Source != config.SourceManual || fp.CloudID != "" || fp.CloudOwnerUID != "" {
		t.Fatalf("forged ownership metadata was not stripped: %+v", fp)
	}

	// Switching back to uA must find uA's vault provider and active state completely intact.
	env.loginAs("uA")
	ap, ok := findProviderByName(env.srv.GetConfig(), "a-vault")
	if !ok || ap.APIKey != "sk-a" || !env.srv.GetConfig().IsProviderNameActive("a-vault") {
		t.Fatalf("uA provider was wiped or deactivated by uB POST /api/config: ok=%v ap=%+v active=%v", ok, ap, env.srv.GetConfig().ActiveProviders)
	}
}

// T08: Same-name collision across accounts and local manual provider (deterministic rename on restore).
func TestSameNameCollisionAcrossAccountsAndManual(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{
		{Name: "openrouter", Type: "openai_chat", Source: config.SourceFreeLLMVault, CloudID: "uA:vault:or", CloudOwnerUID: "uA", BaseURL: "https://or-a.example/v1", APIKey: "sk-or-A", Models: []string{"mA"}},
		{Name: "nvidia", Type: "openai_chat", Source: config.SourceFreeLLMCurated, CloudID: "curated:nvidia", CloudOwnerUID: "uA", BaseURL: "https://nv-a.example/v1", APIKey: "sk-nv-A", Models: []string{"nA"}},
	}
	cfgA.ActiveProviders = []string{"openrouter", "nvidia"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	// Under B: create cloud "openrouter" AND local manual "nvidia".
	env.loginAs("uB")
	cfgB := env.srv.GetConfig().Clone()
	cfgB.Providers = []config.ProviderConfig{
		{Name: "openrouter", Type: "openai_chat", Source: config.SourceFreeLLMVault, CloudID: "uB:vault:or", CloudOwnerUID: "uB", BaseURL: "https://or-b.example/v1", APIKey: "sk-or-B", Models: []string{"mB"}},
		{Name: "nvidia", Type: "openai_chat", Source: config.SourceManual, BaseURL: "https://nv-manual.example/v1", APIKey: "sk-nv-manual", Models: []string{"nM"}},
	}
	cfgB.ActiveProviders = []string{"openrouter", "nvidia"}
	if err := env.srv.applyCloudConfigChange(cfgB, "uB"); err != nil {
		t.Fatal(err)
	}

	// Switch back to A: manual "nvidia" keeps its name; A's cloud "nvidia" is renamed to "nvidia (FreeLLM)".
	env.loginAs("uA")
	orA, okOR := findProviderByName(env.srv.GetConfig(), "openrouter")
	if !okOR || orA.APIKey != "sk-or-A" {
		t.Fatalf("expected uA openrouter preserved without collision, got ok=%v %+v", okOR, orA)
	}
	nvManual, okManual := findProviderByName(env.srv.GetConfig(), "nvidia")
	if !okManual || nvManual.APIKey != "sk-nv-manual" || nvManual.Source != config.SourceManual {
		t.Fatalf("expected local manual nvidia to keep priority name, got ok=%v %+v", okManual, nvManual)
	}
	nvCloud, okCloud := findProviderByName(env.srv.GetConfig(), "nvidia (FreeLLM)")
	if !okCloud || nvCloud.APIKey != "sk-nv-A" || nvCloud.CloudOwnerUID != "uA" {
		t.Fatalf("expected uA cloud nvidia renamed to 'nvidia (FreeLLM)', got ok=%v %+v (all=%v)", okCloud, nvCloud, providerNames(env.srv.GetConfig()))
	}
	if !env.srv.GetConfig().IsProviderNameActive("nvidia (FreeLLM)") {
		t.Fatalf("expected renamed cloud provider to remain active: %v", env.srv.GetConfig().ActiveProviders)
	}
}

// T09: Direct Mode Coding Agent plaintext keys are revoked on logout and account switch.
func TestDirectModeAgentCredentialsRevokedOnSwitchAndLogout(t *testing.T) {
	fakeHome := t.TempDir()
	fakeXDG := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", fakeXDG)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(fakeHome, ".lapwing"))

	// Seed a minimal Claude settings file so agent detection treats Claude as installed/configured.
	claudeDir := filepath.Join(fakeHome, ".claude")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"EXISTING_KEY":"keep"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cloudProv := config.ProviderConfig{
		Name: "a-anthropic", Type: "anthropic", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:ant", CloudOwnerUID: "uA",
		BaseURL: "https://api.anthropic.com", APIKey: "sk-ant-secret-plaintext-A", Models: []string{"claude-sonnet-4"},
	}
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{cloudProv}
	cfgA.ActiveProviders = []string{"a-anthropic"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	if err := agent.ApplyDirectProvider("claude", agent.DirectProviderOptions{
		ProviderName:    cloudProv.Name,
		ProviderType:    cloudProv.Type,
		AuthType:        "api_key",
		APIKey:          cloudProv.APIKey,
		BaseURL:         cloudProv.BaseURL,
		ProviderBaseURL: cloudProv.BaseURL,
		GatewayURL:      "http://127.0.0.1:8399",
		Model:           "claude-sonnet-4",
		Models:          cloudProv.Models,
	}); err != nil {
		t.Fatalf("ApplyDirectProvider claude failed: %v", err)
	}
	beforeBytes, err := os.ReadFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(beforeBytes), "sk-ant-secret-plaintext-A") {
		t.Fatalf("expected direct-mode claude settings to contain plaintext key before logout, got %s", string(beforeBytes))
	}

	env.logout()
	afterBytes, err := os.ReadFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(afterBytes), "sk-ant-secret-plaintext-A") {
		t.Fatalf("SECURITY BREACH: plaintext cloud key still present in %s after logout: %s", claudeSettings, string(afterBytes))
	}
}

// T10: Backup export excludes BOTH vault and curated; import drops cloud entries and preserves other accounts.
func TestBackupExportExcludesAllCloudProvidersAndImportBlocksCloud(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{
		{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-manual", Models: []string{"m1"}},
		{Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault, CloudID: "uA:vault:k1", CloudOwnerUID: "uA", APIKey: "sk-vault-A", Models: []string{"mv"}},
		{Name: "a-curated", Type: "openai_chat", Source: config.SourceFreeLLMCurated, CloudID: "curated:groq", CloudOwnerUID: "uA", APIKey: "sk-cur-A", Models: []string{"mc"}},
	}
	cfgA.ActiveProviders = []string{"manual-m", "a-vault", "a-curated"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	wExp := env.do(http.MethodPost, "/api/backup/export", `{"passphrase":"secretpass","include_secrets":true}`)
	if wExp.Code != 200 {
		t.Fatalf("export failed: %d %s", wExp.Code, wExp.Body.String())
	}
	var expRes struct {
		Content       string `json:"content"`
		ProviderCount int    `json:"provider_count"`
	}
	_ = json.Unmarshal(wExp.Body.Bytes(), &expRes)
	if expRes.ProviderCount != 1 {
		t.Fatalf("expected exported provider_count=1 (manual only), got %d", expRes.ProviderCount)
	}
	_, payload, err := config.ParseAndDecryptBackup([]byte(expRes.Content), "secretpass")
	if err != nil {
		t.Fatalf("decrypt backup failed: %v", err)
	}
	if len(payload.Providers) != 1 || payload.Providers[0].Name != "manual-m" {
		t.Fatalf("expected only manual-m in backup, got %+v", payload.Providers)
	}

	// Switch to B and import a crafted backup containing a forged freellm_vault entry in both merge and replace modes.
	env.loginAs("uB")
	craftedPayload := config.BackupPayload{
		Host: "127.0.0.1", Port: "8399",
		Providers: []config.ProviderConfig{
			{Name: "imported-manual", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-imp", Models: []string{"im1"}},
			{Name: "evil-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault, CloudID: "uA:vault:evil", CloudOwnerUID: "uA", APIKey: "sk-evil", Models: []string{"e1"}},
		},
		ActiveProviders: []string{"imported-manual", "evil-vault"},
	}
	envRaw, _ := json.Marshal(config.BackupEnvelope{Format: config.BackupFormat, Version: config.BackupVersion, Encrypted: false, Payload: &craftedPayload})
	for _, mode := range []string{"merge", "replace"} {
		bodyBytes, _ := json.Marshal(map[string]any{"content": string(envRaw), "mode": mode})
		wImp := env.do(http.MethodPost, "/api/backup/import", string(bodyBytes))
		if wImp.Code != 200 {
			t.Fatalf("import %s failed: %d %s", mode, wImp.Code, wImp.Body.String())
		}
		if _, leaked := findProviderByName(env.srv.GetConfig(), "evil-vault"); leaked {
			t.Fatalf("backup import (%s) allowed forged cloud provider into scope", mode)
		}
	}

	// uA's partition rows must remain intact after uB's replace import.
	env.loginAs("uA")
	if _, ok := findProviderByName(env.srv.GetConfig(), "a-vault"); !ok {
		t.Fatalf("uB backup replace import wiped uA vault provider")
	}
}

// T11: Upstream HTTP 401 revocation triggers immediate in-memory & router isolation without restart.
func TestSessionRevoked401TriggersImmediateIsolation(t *testing.T) {
	var revoke atomic.Bool
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_A", "is_pro": true, "plan": "pro", "user": map[string]any{"id": "uA"}})
		case "/api/v1/gateway/account":
			if revoke.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"revoked"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "uA", IsPro: true, Plan: "pro"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers:       []config.ProviderConfig{{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-m", Models: []string{"m"}}},
	}, mockCloud)

	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = append(cfgA.Providers, config.ProviderConfig{
		Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:k1", CloudOwnerUID: "uA", APIKey: "sk-a", Models: []string{"m-a"},
	})
	cfgA.ActiveProviders = append(cfgA.ActiveProviders, "a-vault")
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	revoke.Store(true)
	wAcct := env.do(http.MethodGet, "/api/cloud/account", "")
	if wAcct.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 from /api/cloud/account, got %d %s", wAcct.Code, wAcct.Body.String())
	}
	if _, leaked := findProviderByName(env.srv.GetConfig(), "a-vault"); leaked {
		t.Fatalf("expected a-vault immediately isolated after 401 revocation, got %v", providerNames(env.srv.GetConfig()))
	}
}

// T12: Same account membership expiry (Plus -> Free) turns off AutoSync but preserves ALL resources.
func TestSameAccountMembershipExpiryPreservesResources(t *testing.T) {
	var isPro atomic.Bool
	isPro.Store(true)
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_A", "is_pro": true, "plan": "pro", "user": map[string]any{"id": "uA"}})
		case "/api/v1/gateway/account":
			plan := "pro"
			if !isPro.Load() {
				plan = "free"
			}
			_ = json.NewEncoder(w).Encode(cloud.AccountState{
				Account:        &cloud.CloudAccount{ID: "uA", IsPro: isPro.Load(), Plan: plan},
				CatalogClaimed: true,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	if err := env.srv.Cloud().SetAutoSync(true); err != nil {
		t.Fatal(err)
	}
	env.srv.Cloud().MarkImported("2027-01-01", true)
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{
		{Name: "a-curated", Type: "openai_chat", Source: config.SourceFreeLLMCurated, CloudID: "curated:groq", CloudOwnerUID: "uA", APIKey: "sk-user-key", Models: []string{"m1"}},
		{Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault, CloudID: "uA:vault:k1", CloudOwnerUID: "uA", APIKey: "sk-vault-key", Models: []string{"m2"}},
	}
	cfgA.ActiveProviders = []string{"a-curated", "a-vault"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	// Expire membership (same user_id uA).
	isPro.Store(false)
	wAcct := env.do(http.MethodGet, "/api/cloud/account", "")
	if wAcct.Code != 200 {
		t.Fatalf("account refresh failed: %d %s", wAcct.Code, wAcct.Body.String())
	}
	st := env.srv.Cloud().Status()
	if st.AutoSync || st.IsPro {
		t.Fatalf("expected AutoSync=false and IsPro=false after expiry, got %+v", st)
	}
	if st.CatalogVersion != "2027-01-01" {
		t.Fatalf("expected catalog version preserved on expiry, got %q", st.CatalogVersion)
	}
	pCur, okCur := findProviderByName(env.srv.GetConfig(), "a-curated")
	pVault, okVault := findProviderByName(env.srv.GetConfig(), "a-vault")
	if !okCur || pCur.APIKey != "sk-user-key" || !okVault || pVault.APIKey != "sk-vault-key" {
		t.Fatalf("expected all resources preserved on same-account expiry, cur=%+v vault=%+v", pCur, pVault)
	}
}

// T13: Legacy schema migration (logged-in, logged-out single vault UID, logged-out unclaimed curated, idempotency).
func TestLegacyMigrationLoggedInAndLoggedOutScenarios(t *testing.T) {
	seedLegacyDB := func(t *testing.T, withVault bool, vaultUID string) (*sql.DB, string) {
		t.Helper()
		dbPath := filepath.Join(t.TempDir(), "legacy.db")
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		schema := `
		CREATE TABLE providers (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			provider_type TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			sort_order INTEGER NOT NULL DEFAULT 0,
			settings_config TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);
		CREATE TABLE gateway_secrets (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);
		CREATE TABLE cloud_catalog_state (
			id INTEGER PRIMARY KEY CHECK(id=1),
			version TEXT NOT NULL
		);
		INSERT INTO gateway_secrets VALUES ('providers_migrated', '1', 1);
		INSERT INTO gateway_secrets VALUES ('active_providers', '["manual-m","groq-curated"]', 1);
		INSERT INTO cloud_catalog_state VALUES (1, '2026-12-31');
		INSERT INTO providers VALUES ('manual-m', 'manual-m', 'openai_chat', 1, 0, '{"source":"manual","api_key":"sk-m","models":["m"]}', 1);
		INSERT INTO providers VALUES ('groq-curated', 'groq-curated', 'openai_chat', 1, 1, '{"source":"freellm_curated","cloud_id":"curated:groq","api_key":"sk-g","models":["g"]}', 1);
		`
		if _, err := db.Exec(schema); err != nil {
			t.Fatal(err)
		}
		if withVault {
			settings := fmt.Sprintf(`{"source":"freellm_vault","cloud_id":"%s:vault:k1","api_key":"sk-v","models":["v"]}`, vaultUID)
			if _, err := db.Exec(`INSERT INTO providers VALUES ('v-prov', 'v-prov', 'openai_chat', 1, 2, ?, 1)`, settings); err != nil {
				t.Fatal(err)
			}
		}
		return db, dbPath
	}

	// Case 1: Logged-in uA -> binds curated + catalog state to uA seamlessly.
	db1, _ := seedLegacyDB(t, true, "uA")
	if err := config.MigrateCloudIsolationSchema(db1, "uA"); err != nil {
		t.Fatal(err)
	}
	if err := config.MigrateCloudIsolationSchema(db1, "uA"); err != nil { // idempotent
		t.Fatalf("second migration failed: %v", err)
	}
	cfg1 := &config.Config{}
	if err := config.LoadSecretsAndProvidersForScope(db1, cfg1, "uA"); err != nil {
		t.Fatal(err)
	}
	if _, ok := findProviderByName(cfg1, "groq-curated"); !ok {
		t.Fatalf("expected groq-curated assigned to logged-in uA, got %v", providerNames(cfg1))
	}
	if !cfg1.IsProviderNameActive("groq-curated") {
		t.Fatalf("expected groq-curated active state preserved: %v", cfg1.ActiveProviders)
	}
	var catVer string
	_ = db1.QueryRow(`SELECT version FROM cloud_account_catalog_state WHERE user_id = 'uA'`).Scan(&catVer)
	if catVer != "2026-12-31" {
		t.Fatalf("expected catalog version migrated to uA, got %q", catVer)
	}

	// Case 2: Logged-out, single vault UID uA -> infers uA for curated.
	db2, _ := seedLegacyDB(t, true, "uA")
	if err := config.MigrateCloudIsolationSchema(db2, ""); err != nil {
		t.Fatal(err)
	}
	cfg2Anon := &config.Config{}
	_ = config.LoadSecretsAndProvidersForScope(db2, cfg2Anon, "")
	if _, leaked := findProviderByName(cfg2Anon, "groq-curated"); leaked {
		t.Fatalf("logged-out view must not load migrated cloud provider")
	}
	cfg2A := &config.Config{}
	_ = config.LoadSecretsAndProvidersForScope(db2, cfg2A, "uA")
	if _, ok := findProviderByName(cfg2A, "groq-curated"); !ok {
		t.Fatalf("expected single vault UID to claim curated for uA")
	}

	// Case 3: Logged-out, no vault -> fail-closed __legacy_unclaimed__, never gifted to new account uB.
	db3, _ := seedLegacyDB(t, false, "")
	if err := config.MigrateCloudIsolationSchema(db3, ""); err != nil {
		t.Fatal(err)
	}
	var owner string
	_ = db3.QueryRow(`SELECT owner_uid FROM providers WHERE name = 'groq-curated'`).Scan(&owner)
	if owner != config.LegacyUnclaimedOwnerUID {
		t.Fatalf("expected fail-closed owner %q, got %q", config.LegacyUnclaimedOwnerUID, owner)
	}
	cfg3B := &config.Config{}
	_ = config.LoadSecretsAndProvidersForScope(db3, cfg3B, "uB")
	if _, leaked := findProviderByName(cfg3B, "groq-curated"); leaked {
		t.Fatalf("SECURITY BREACH: unclaimed legacy curated provider leaked to uB")
	}
}

// T14: Catalog version is isolated per account in cloud_account_catalog_state.
func TestCatalogVersionIsolatedPerAccount(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/gateway/resources":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok_")
			ver := "2027-01-01"
			if tok == "uB" {
				ver = "2027-01-02"
			}
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{Kind: "catalog", CatalogVersion: ver, Providers: []cloud.ResourceSummary{}})
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{CatalogVersion: ver, Providers: []cloud.CloudProvider{}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	env.do(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim"}`)
	if got := env.srv.Cloud().Status().CatalogVersion; got != "2027-01-01" {
		t.Fatalf("expected uA catalog version 2027-01-01, got %q", got)
	}
	env.logout()
	if got := env.srv.Cloud().Status().CatalogVersion; got != "" {
		t.Fatalf("expected empty catalog version after logout, got %q", got)
	}
	env.loginAs("uB")
	if got := env.srv.Cloud().Status().CatalogVersion; got != "" {
		t.Fatalf("expected empty catalog version for fresh uB, got %q", got)
	}
	wPrev := env.do(http.MethodGet, "/api/cloud/resources?kind=catalog", "")
	var prev cloud.ResourcePreview
	_ = json.Unmarshal(wPrev.Body.Bytes(), &prev)
	if prev.LocalCatalogVersion != "" {
		t.Fatalf("expected empty local_catalog_version for fresh uB, got %q", prev.LocalCatalogVersion)
	}
	env.do(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim"}`)
	if got := env.srv.Cloud().Status().CatalogVersion; got != "2027-01-02" {
		t.Fatalf("expected uB catalog version 2027-01-02, got %q", got)
	}
	env.loginAs("uA")
	if got := env.srv.Cloud().Status().CatalogVersion; got != "2027-01-01" {
		t.Fatalf("expected uA catalog version 2027-01-01 restored, got %q", got)
	}
}

// T15: POST /api/gateway/reload strictly obeys the active account scope.
func TestGatewayReloadRespectsAccountScope(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers:       []config.ProviderConfig{{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-m", Models: []string{"m"}}},
	}, mockCloud)

	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = append(cfgA.Providers, config.ProviderConfig{
		Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:k1", CloudOwnerUID: "uA", APIKey: "sk-a", Models: []string{"m-a"},
	})
	cfgA.ActiveProviders = append(cfgA.ActiveProviders, "a-vault")
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	env.loginAs("uB")
	wReload := env.do(http.MethodPost, "/api/gateway/reload", "")
	if wReload.Code != 200 {
		t.Fatalf("reload failed: %d %s", wReload.Code, wReload.Body.String())
	}
	if _, leaked := findProviderByName(env.srv.GetConfig(), "a-vault"); leaked {
		t.Fatalf("SECURITY BREACH: /api/gateway/reload pulled uA provider back into uB scope")
	}
}

// T16: Concurrent account switches, syncs, config writes, proxy requests, and funnel events under -race.
func TestConcurrentSwitchSyncAndProxyRequestsRace(t *testing.T) {
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer mockUpstream.Close()

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": false, "plan": "free", "user": map[string]any{"id": uid}})
		case "/api/v1/gateway/funnel-event":
			w.WriteHeader(http.StatusNoContent)
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers:       []config.ProviderConfig{{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, BaseURL: mockUpstream.URL + "/v1", APIKey: "sk-m", Models: []string{"m"}}},
	}, mockCloud)

	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Goroutine 1: rapid login/logout cycling.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			uid := "uA"
			if i%2 == 1 {
				uid = "uB"
			}
			wLogin := env.do(http.MethodPost, "/api/cloud/login", `{}`)
			var res struct {
				AuthURL string `json:"auth_url"`
			}
			_ = json.Unmarshal(wLogin.Body.Bytes(), &res)
			if u, err := url.Parse(res.AuthURL); err == nil {
				st := u.Query().Get("state")
				_ = env.do(http.MethodGet, "/api/cloud/callback?code="+uid+"&state="+url.QueryEscape(st), "")
			}
			_ = env.do(http.MethodPost, "/api/cloud/logout", "")
		}
	}()

	// Goroutine 2: concurrent chat requests.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			_ = env.do(http.MethodPost, "/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
		}
	}()

	// Goroutine 3: concurrent config writes & reloads.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			_ = env.do(http.MethodPost, "/api/config", `{"default_model":"auto"}`)
			_ = env.do(http.MethodPost, "/api/gateway/reload", "")
			_ = env.do(http.MethodGet, "/api/config", "")
		}
	}()

	// Goroutine 4: concurrent cloud sync attempts (must never race or cross-write).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 4; i++ {
			_, _ = env.srv.performCloudSync(context.Background())
		}
	}()

	// Goroutine 5: concurrent funnel events.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			_ = env.do(http.MethodPost, "/api/cloud/funnel-event", `{"event_type":"paywall_impression","trigger_surface":"auto_sync"}`)
		}
	}()

	wg.Wait()
	env.srv.WaitFunnelEvents(ctx)
}

// H-01: Concurrent POST /api/config in the window between HandleCallback and reconcileAccountScope
// MUST write strictly to activeScopeUID and NEVER wipe the newly logged-in account's cloud partition.
func TestH01_ActiveScopeUIDPreventsConfigWriteWipingNewAccount(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers:       []config.ProviderConfig{{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-m", Models: []string{"m"}}},
	}, mockCloud)

	// Seed uB's cloud partition with a user-pasted key, then log out (s.activeScopeUID == "").
	env.loginAs("uB")
	cfgB := env.srv.GetConfig().Clone()
	cfgB.Providers = append(cfgB.Providers, config.ProviderConfig{
		Name: "b-curated", Type: "openai_chat", Source: config.SourceFreeLLMCurated,
		CloudID: "curated:groq", CloudOwnerUID: "uB", BaseURL: "https://groq.example/v1", APIKey: "sk-user-owned-B", Models: []string{"g1"},
	})
	cfgB.ActiveProviders = append(cfgB.ActiveProviders, "b-curated")
	if err := env.srv.applyCloudConfigChange(cfgB, "uB"); err != nil {
		t.Fatal(err)
	}
	env.logout()

	// Simulate HandleCallback completing BEFORE reconcileAccountScope runs (exact race window).
	loginURL, err := env.srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(loginURL)
	if _, err := env.srv.Cloud().HandleCallback(context.Background(), "uB", u.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	if env.srv.getActiveScopeUID() != "" {
		t.Fatalf("expected activeScopeUID to still be '' before reconcile, got %q", env.srv.getActiveScopeUID())
	}

	// Concurrent POST /api/config hits the stale logged-out view while cloud session is already uB.
	w := env.do(http.MethodPost, "/api/config", `{"default_model":"m"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/config failed during race window: %d %s", w.Code, w.Body.String())
	}

	// Now reconcile runs: uB's partition and user-owned API key MUST still be 100% intact.
	if err := env.srv.reconcileAccountScope("cloud_login"); err != nil {
		t.Fatal(err)
	}
	bProv, ok := findProviderByName(env.srv.GetConfig(), "b-curated")
	if !ok || bProv.APIKey != "sk-user-owned-B" || !env.srv.GetConfig().IsProviderNameActive("b-curated") {
		t.Fatalf("H-01 REGRESSION: uB cloud partition was wiped during concurrent POST /api/config: ok=%v prov=%+v active=%v", ok, bProv, env.srv.GetConfig().ActiveProviders)
	}
}

// H-02: performCloudSync pins (uid, authEpoch) before the first remote call, and MarkImportedIfMatch
// refuses to persist catalog metadata after a concurrent account switch.
func TestH02_PerformCloudSyncAndMarkImportedIfMatchAbortOnSwitch(t *testing.T) {
	enteredCatalog := make(chan struct{}, 1)
	releaseCatalog := make(chan struct{})
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "uA", IsPro: true, Plan: "pro"}, CatalogClaimed: true})
		case "/api/v1/gateway/resources":
			select {
			case enteredCatalog <- struct{}{}:
			default:
			}
			<-releaseCatalog
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				CatalogVersion: "2027-09-09-uA",
				Providers: []cloud.CloudProvider{{
					CloudID: "curated:plus-only", Name: "uA-plus", Source: config.SourceFreeLLMCurated,
					GatewayType: "openai_chat", BaseURL: "https://plus.example/v1", ModelIDs: []string{"p1"},
				}},
			})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	_, _, epochA, _, _ := env.srv.Cloud().AuthSnapshot()

	syncErrCh := make(chan error, 1)
	go func() {
		_, err := env.srv.performCloudSync(context.Background())
		syncErrCh <- err
	}()

	<-enteredCatalog
	env.loginAs("uB")
	close(releaseCatalog)

	if err := <-syncErrCh; err == nil {
		t.Fatal("H-02 REGRESSION: performCloudSync succeeded across account switch uA -> uB")
	}
	if _, leaked := findProviderByName(env.srv.GetConfig(), "uA-plus"); leaked {
		t.Fatal("H-02 REGRESSION: uA Plus catalog provider leaked into uB scope")
	}
	if env.srv.Cloud().MarkImportedIfMatch("uA", epochA, "2027-09-09-uA", true) {
		t.Fatal("H-02 REGRESSION: MarkImportedIfMatch accepted stale (uA, epochA) under uB")
	}
	if got := env.srv.Cloud().Status().CatalogVersion; got != "" {
		t.Fatalf("H-02 REGRESSION: uB catalog version polluted by uA: %q", got)
	}
}

// H-03: Cascading same-name collision ("nvidia" + "nvidia (FreeLLM)" vs local manual "nvidia")
// must rename cloud "nvidia" to "nvidia (FreeLLM 2)" atomically with zero PK conflict.
func TestH03_CascadingCloudRenameNoPKCollision(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{
		{Name: "nvidia", Type: "openai_chat", Source: config.SourceFreeLLMCurated, CloudID: "curated:nv1", CloudOwnerUID: "uA", APIKey: "sk-nv-cloud-1", Models: []string{"m1"}},
		{Name: "nvidia (FreeLLM)", Type: "openai_chat", Source: config.SourceFreeLLMCurated, CloudID: "curated:nv2", CloudOwnerUID: "uA", APIKey: "sk-nv-cloud-2", Models: []string{"m2"}},
	}
	cfgA.ActiveProviders = []string{"nvidia", "nvidia (FreeLLM)"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	env.loginAs("uB")
	cfgB := env.srv.GetConfig().Clone()
	cfgB.Providers = []config.ProviderConfig{
		{Name: "nvidia", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-nv-manual", Models: []string{"mm"}},
	}
	cfgB.ActiveProviders = []string{"nvidia"}
	if err := env.srv.applyCloudConfigChange(cfgB, "uB"); err != nil {
		t.Fatal(err)
	}

	// Switch back to uA: must NOT cascade or collide!
	env.loginAs("uA")
	pManual, okM := findProviderByName(env.srv.GetConfig(), "nvidia")
	pExisting, okE := findProviderByName(env.srv.GetConfig(), "nvidia (FreeLLM)")
	pRenamed, okR := findProviderByName(env.srv.GetConfig(), "nvidia (FreeLLM 2)")
	if !okM || pManual.APIKey != "sk-nv-manual" {
		t.Fatalf("expected manual nvidia preserved, got ok=%v %+v", okM, pManual)
	}
	if !okE || pExisting.APIKey != "sk-nv-cloud-2" {
		t.Fatalf("expected existing 'nvidia (FreeLLM)' untouched, got ok=%v %+v", okE, pExisting)
	}
	if !okR || pRenamed.APIKey != "sk-nv-cloud-1" {
		t.Fatalf("expected colliding cloud nvidia renamed to 'nvidia (FreeLLM 2)', got ok=%v %+v (all=%v)", okR, pRenamed, providerNames(env.srv.GetConfig()))
	}

	// Verify DB rows match memory 100%.
	var dbNames []string
	rows, err := env.metricsMgr.DB().Query(`SELECT name FROM providers ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		dbNames = append(dbNames, n)
	}
	if !reflect.DeepEqual(dbNames, []string{"nvidia", "nvidia (FreeLLM 2)", "nvidia (FreeLLM)"}) {
		t.Fatalf("H-03 REGRESSION: DB/memory mismatch after cascading rename, DB names=%v", dbNames)
	}
}

// H-04: /api/providers/unfreeze rejects raw cross-account freeze keys and all=true leaves other accounts untouched.
func TestH04_UnfreezeCannotDeleteOtherAccountPersistedFreeze(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{{
		Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:k1", CloudOwnerUID: "uA", BaseURL: "https://a.example/v1", APIKey: "sk-a", Models: []string{"m1"},
	}}
	cfgA.ActiveProviders = []string{"a-vault"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	// Seed a persisted freeze row for uA directly in provider_freezes.
	untilMs := time.Now().Add(2 * time.Hour).UnixMilli()
	if _, err := env.metricsMgr.DB().Exec(`INSERT OR REPLACE INTO provider_freezes (provider_key, until_unix_ms, reason, level, hit_times_json, updated_at_unix_ms) VALUES (?, ?, 'rate_limit', 2, '[]', ?)`,
		"cloud:uA:a-vault", untilMs, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}

	env.loginAs("uB")
	wRaw := env.do(http.MethodPost, "/api/providers/unfreeze", `{"provider":"cloud:uA:a-vault"}`)
	if wRaw.Code != http.StatusNotFound {
		t.Fatalf("H-04 REGRESSION: expected 404 for cross-account raw freeze key, got %d %s", wRaw.Code, wRaw.Body.String())
	}
	wAll := env.do(http.MethodPost, "/api/providers/unfreeze", `{"all":true}`)
	if wAll.Code != http.StatusOK {
		t.Fatalf("unfreeze all failed: %d %s", wAll.Code, wAll.Body.String())
	}
	var cnt int
	if err := env.metricsMgr.DB().QueryRow(`SELECT COUNT(*) FROM provider_freezes WHERE provider_key = 'cloud:uA:a-vault'`).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("H-04 REGRESSION: uA persisted freeze row deleted under uB (cnt=%d err=%v)", cnt, err)
	}
}

// L-04 / T09 extended: direct A->B switch revokes direct-mode Claude plaintext key AND cleans agy_active_gcp_creds.json.
func TestDirectModeAgentRevokedOnDirectSwitchAndGCPFileRemoved(t *testing.T) {
	fakeHome := t.TempDir()
	fakeXDG := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", fakeXDG)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(fakeHome, ".lapwing"))

	claudeDir := filepath.Join(fakeHome, ".claude")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"KEEP":"1"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	agyDir := filepath.Join(fakeHome, ".gemini", "antigravity")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "settings.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body["code"]
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_" + uid, "is_pro": true, "plan": "pro", "user": map[string]any{"id": uid}})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{}, mockCloud)
	env.loginAs("uA")
	cloudProv := config.ProviderConfig{
		Name: "a-anthropic", Type: "anthropic", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:ant", CloudOwnerUID: "uA",
		BaseURL: "https://api.anthropic.com", APIKey: "sk-ant-switch-secret-A", Models: []string{"claude-sonnet-4"},
	}
	saJSON := `{"type":"service_account","project_id":"proj-a","client_email":"sa@proj-a.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\ndummy\n-----END PRIVATE KEY-----\n"}`
	gcpProv := config.ProviderConfig{
		Name: "a-gcp", Type: "gcp_vertex_ai", AuthType: "credentials_json", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:gcp", CloudOwnerUID: "uA", CredentialsJSON: saJSON, Location: "us-central1", Models: []string{"gemini-2.5-pro"},
	}
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = []config.ProviderConfig{cloudProv, gcpProv}
	cfgA.ActiveProviders = []string{"a-anthropic", "a-gcp"}
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}
	if err := agent.ApplyDirectProvider("claude", agent.DirectProviderOptions{
		ProviderName: cloudProv.Name, ProviderType: cloudProv.Type, AuthType: "api_key",
		APIKey: cloudProv.APIKey, BaseURL: cloudProv.BaseURL, ProviderBaseURL: cloudProv.BaseURL,
		GatewayURL: "http://127.0.0.1:8399", Model: "claude-sonnet-4", Models: cloudProv.Models,
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.ApplyDirectProvider("agy", agent.DirectProviderOptions{
		ProviderName: gcpProv.Name, ProviderType: gcpProv.Type, AuthType: "credentials_json",
		CredentialsJSON: saJSON, Location: gcpProv.Location,
		GatewayURL: "http://127.0.0.1:8399", Model: "gemini-2.5-pro", Models: gcpProv.Models,
	}); err != nil {
		t.Fatal(err)
	}
	gcpCredsFile := filepath.Join(fakeHome, ".lapwing", "agent_creds", "agy_active_gcp_creds.json")
	if _, err := os.Stat(gcpCredsFile); err != nil {
		t.Fatalf("expected agy_active_gcp_creds.json created before switch: %v", err)
	}

	// Direct A -> B switch WITHOUT logout.
	env.loginAs("uB")
	afterBytes, err := os.ReadFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(afterBytes), "sk-ant-switch-secret-A") {
		t.Fatalf("SECURITY BREACH: plaintext key survived direct A->B switch: %s", string(afterBytes))
	}
	if _, err := os.Stat(gcpCredsFile); !os.IsNotExist(err) {
		t.Fatalf("SECURITY BREACH: expected agy_active_gcp_creds.json deleted on direct A->B switch, stat err=%v", err)
	}
}

// M-01: Logout isolates local config/router immediately without waiting for slow remote revokeToken.
func TestM01_LogoutIsolatesLocallyBeforeSlowRemoteRevoke(t *testing.T) {
	revokeStarted := make(chan struct{}, 1)
	releaseRevoke := make(chan struct{})
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok_A", "is_pro": true, "plan": "pro", "user": map[string]any{"id": "uA"}})
		case "/api/v1/auth/device-logout":
			select {
			case revokeStarted <- struct{}{}:
			default:
			}
			<-releaseRevoke
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	env := newIsolationTestEnv(t, &config.Config{
		ActiveProviders: []string{"manual-m"},
		Providers:       []config.ProviderConfig{{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-m", Models: []string{"m"}}},
	}, mockCloud)
	env.loginAs("uA")
	cfgA := env.srv.GetConfig().Clone()
	cfgA.Providers = append(cfgA.Providers, config.ProviderConfig{
		Name: "a-vault", Type: "openai_chat", Source: config.SourceFreeLLMVault,
		CloudID: "uA:vault:k1", CloudOwnerUID: "uA", APIKey: "sk-a", Models: []string{"m-a"},
	})
	cfgA.ActiveProviders = append(cfgA.ActiveProviders, "a-vault")
	if err := env.srv.applyCloudConfigChange(cfgA, "uA"); err != nil {
		t.Fatal(err)
	}

	logoutDone := make(chan struct{})
	go func() {
		defer close(logoutDone)
		_ = env.do(http.MethodPost, "/api/cloud/logout", "")
	}()

	<-revokeStarted
	// While remote revoke is still blocked, local scope MUST already be isolated AND configWriteMu MUST be free!
	if _, leaked := findProviderByName(env.srv.GetConfig(), "a-vault"); leaked {
		close(releaseRevoke)
		<-logoutDone
		t.Fatal("M-01 REGRESSION: a-vault still visible in memory while remote revokeToken is in flight")
	}
	wReload := env.do(http.MethodPost, "/api/gateway/reload", "")
	close(releaseRevoke)
	<-logoutDone
	if wReload.Code != http.StatusOK {
		t.Fatalf("M-01 REGRESSION: configWriteMu was blocked by slow revokeToken (code=%d)", wReload.Code)
	}
}

// M-03: Migration fails closed on corrupted settings_config JSON and writes empty active sentinel when all cloud rows are disabled.
func TestM03_MigrationRejectsCorruptedJSONAndWritesEmptyActiveSentinel(t *testing.T) {
	// Case 1: corrupted JSON rolls back transaction without wiping row.
	db1Path := filepath.Join(t.TempDir(), "corrupt.db")
	db1, err := sql.Open("sqlite", db1Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db1.Close()
	_, err = db1.Exec(`
		CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT NOT NULL, provider_type TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, sort_order INTEGER NOT NULL DEFAULT 0, settings_config TEXT NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE gateway_secrets (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL);
		INSERT INTO providers VALUES ('bad', 'bad', 'openai_chat', 1, 0, '{not-json', 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.MigrateCloudIsolationSchema(db1, "uA"); err == nil {
		t.Fatal("M-03 REGRESSION: expected migration error on corrupted JSON")
	}

	// Case 2: active_providers excludes uA's disabled cloud provider even though enabled=1 lingered -> must write "[]".
	db2Path := filepath.Join(t.TempDir(), "all_disabled.db")
	db2, err := sql.Open("sqlite", db2Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	_, err = db2.Exec(`
		CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT NOT NULL, provider_type TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, sort_order INTEGER NOT NULL DEFAULT 0, settings_config TEXT NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE gateway_secrets (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL);
		INSERT INTO gateway_secrets VALUES ('providers_migrated', '1', 1);
		INSERT INTO gateway_secrets VALUES ('active_providers', '["manual-m"]', 1);
		INSERT INTO providers VALUES ('manual-m', 'manual-m', 'openai_chat', 1, 0, '{"source":"manual","api_key":"sk-m","models":["m"]}', 1);
		INSERT INTO providers VALUES ('groq-off', 'groq-off', 'openai_chat', 1, 1, '{"source":"freellm_curated","cloud_id":"curated:groq","api_key":"sk-g","models":["g"]}', 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.MigrateCloudIsolationSchema(db2, "uA"); err != nil {
		t.Fatal(err)
	}
	var sentinel string
	if err := db2.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'active_providers_scope:uA'`).Scan(&sentinel); err != nil {
		t.Fatalf("M-03 REGRESSION: missing empty active sentinel for uA: %v", err)
	}
	if sentinel != "[]" {
		t.Fatalf("expected '[]' sentinel for all-disabled cloud scope, got %q", sentinel)
	}
	cfgLoaded := &config.Config{}
	if err := config.LoadSecretsAndProvidersForScope(db2, cfgLoaded, "uA"); err != nil {
		t.Fatal(err)
	}
	if cfgLoaded.IsProviderNameActive("groq-off") {
		t.Fatalf("M-03 REGRESSION: disabled cloud provider unexpectedly reactivated via fallback: %v", cfgLoaded.ActiveProviders)
	}
}

// L-02: /api/backup/preview filters cloud-managed entries consistently with /api/backup/import.
func TestL02_BackupPreviewFiltersCloudProviders(t *testing.T) {
	env := newIsolationTestEnv(t, &config.Config{}, nil)
	craftedPayload := config.BackupPayload{
		Host: "127.0.0.1", Port: "8399",
		Providers: []config.ProviderConfig{
			{Name: "manual-ok", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-ok", Models: []string{"m1"}},
			{Name: "vault-hidden", Type: "openai_chat", Source: config.SourceFreeLLMVault, CloudID: "uA:vault:k1", APIKey: "sk-v", Models: []string{"mv"}},
			{Name: "curated-hidden", Type: "openai_chat", Source: config.SourceFreeLLMCurated, CloudID: "curated:groq", APIKey: "sk-c", Models: []string{"mc"}},
		},
		ActiveProviders: []string{"manual-ok", "vault-hidden", "curated-hidden"},
	}
	envRaw, _ := json.Marshal(config.BackupEnvelope{Format: config.BackupFormat, Version: config.BackupVersion, Encrypted: false, Payload: &craftedPayload})
	reqBody, _ := json.Marshal(map[string]any{"content": string(envRaw)})
	w := env.do(http.MethodPost, "/api/backup/preview", string(reqBody))
	if w.Code != http.StatusOK {
		t.Fatalf("preview failed: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "vault-hidden") || strings.Contains(w.Body.String(), "curated-hidden") {
		t.Fatalf("L-02 REGRESSION: backup preview exposed ignored cloud providers: %s", w.Body.String())
	}
	var resp struct {
		ProviderCount int `json:"provider_count"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.ProviderCount != 1 {
		t.Fatalf("expected preview provider_count=1, got %d", resp.ProviderCount)
	}
}

package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
)

// R2-C01 regression test: exercises the real production boot path
// (gateway.SetupWithOptions -> server.NewServer(m=nil) -> srv.AttachMetrics)
// with a pre-existing logged-in cloud_session("uA") and uA cloud providers.
func TestSetupWithOptionsPreservesActiveScopeUIDForLoggedInRestart(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, ".lapwing")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", dataDir)

	dbPath := filepath.Join(dataDir, "gateway.db")
	cfgPath := filepath.Join(dataDir, "config.toml")

	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{
				Account:        &cloud.CloudAccount{ID: "uA", IsPro: true, Plan: "pro"},
				CatalogClaimed: true,
			})
		case "/api/v1/gateway/resources":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{Kind: r.URL.Query().Get("kind"), Providers: []cloud.ResourceSummary{}})
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				CatalogVersion: "2027-01-02",
				Providers: []cloud.CloudProvider{{
					CloudID:     "curated:groq",
					Name:        "a-curated",
					Source:      config.SourceFreeLLMCurated,
					GatewayType: "openai_chat",
					BaseURL:     "https://groq.example/v1",
					ModelIDs:    []string{"g1"},
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()
	t.Setenv("FREELLM_BASE_URL", mockCloud.URL)

	// Seed database with logged-in session uA + cloud provider + manual provider.
	cfgSeed := &config.Config{
		Host:            "127.0.0.1",
		Port:            "0",
		DBPath:          dbPath,
		DefaultModel:    "auto",
		ActiveProviders: []string{"manual-m", "a-curated"},
		Providers: []config.ProviderConfig{
			{Name: "manual-m", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-m", Models: []string{"m1"}},
			{Name: "a-curated", Type: "openai_chat", Source: config.SourceFreeLLMCurated, CloudID: "curated:groq", CloudOwnerUID: "uA", BaseURL: "https://groq.example/v1", APIKey: "sk-user-a", Models: []string{"g1"}},
		},
	}
	if err := config.SaveConfig(cfgPath, cfgSeed); err != nil {
		t.Fatal(err)
	}
	mm, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSecretsAndProvidersForScope(mm.DB(), dbPath, cfgSeed, "uA", false); err != nil {
		mm.Close()
		t.Fatal(err)
	}
	if _, err := mm.DB().Exec(`CREATE TABLE IF NOT EXISTS cloud_session (id INTEGER PRIMARY KEY CHECK (id = 1), payload TEXT NOT NULL, updated_at INTEGER NOT NULL)`); err != nil {
		mm.Close()
		t.Fatal(err)
	}
	sessJSON, _ := json.Marshal(map[string]any{
		"token":           "tok_uA",
		"user_id":         "uA",
		"email":           "ua@example.com",
		"is_pro":          true,
		"plan":            "pro",
		"catalog_claimed": true,
	})
	if _, err := mm.DB().Exec(`INSERT OR REPLACE INTO cloud_session (id, payload, updated_at) VALUES (1, ?, ?)`, string(sessJSON), time.Now().Unix()); err != nil {
		mm.Close()
		t.Fatal(err)
	}
	mm.Close()

	// Boot through the REAL production path.
	gw, err := SetupWithOptions(cfgPath, Options{AppMode: "cli"})
	if err != nil {
		t.Fatalf("SetupWithOptions failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = gw.Shutdown(ctx)
	}()

	handler := gw.Server.Routes()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. POST /api/config must succeed (200), not fail with 500 empty active scope.
	if w := do(http.MethodPost, "/api/config", `{"default_model":"auto"}`); w.Code != http.StatusOK {
		t.Fatalf("R2-C01 REGRESSION: POST /api/config after logged-in restart failed: %d %s", w.Code, w.Body.String())
	}

	// 2. POST /api/gateway/reload must retain uA's cloud provider in memory.
	if w := do(http.MethodPost, "/api/gateway/reload", ""); w.Code != http.StatusOK {
		t.Fatalf("POST /api/gateway/reload failed: %d %s", w.Code, w.Body.String())
	}
	foundUA := false
	for _, p := range gw.Server.GetConfig().Providers {
		if p.Name == "a-curated" && p.APIKey == "sk-user-a" {
			foundUA = true
		}
	}
	if !foundUA {
		t.Fatalf("R2-C01 REGRESSION: POST /api/gateway/reload wiped uA cloud provider: %+v", gw.Server.GetConfig().Providers)
	}

	// 3. POST /api/cloud/resources must succeed (not 401 session_revoked).
	if w := do(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"update"}`); w.Code != http.StatusOK {
		t.Fatalf("R2-C01 REGRESSION: POST /api/cloud/resources failed after restart: %d %s", w.Code, w.Body.String())
	}

	// 4. POST /api/cloud/sync must succeed (not 401 session_revoked).
	if w := do(http.MethodPost, "/api/cloud/sync", `{}`); w.Code != http.StatusOK {
		t.Fatalf("R2-C01 REGRESSION: POST /api/cloud/sync failed after restart: %d %s", w.Code, w.Body.String())
	}
}

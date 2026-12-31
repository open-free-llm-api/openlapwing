package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestVertexModelProbeUsesSavedCredentialsAndProject(t *testing.T) {
	for _, tc := range []struct{ name, field, path string }{
		{"saved", "", "/projects/saved/locations/global/"},
		{"edited", `,"project_id":"edited"`, "/projects/edited/locations/global/"},
		{"express", `,"project_id":""`, "/v1/publishers/google/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{Providers: []config.ProviderConfig{{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "saved", APIKey: "test-secret"}}}
			calls := 0
			client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) < 44*time.Second || time.Until(deadline) > 45*time.Second {
					t.Error("model probe must use a 45-second timeout")
				}
				if !strings.Contains(r.URL.Path, tc.path) || !strings.HasSuffix(r.URL.Path, "gemini-4-argon:generateContent") {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				if r.URL.Query().Get("key") != "test-secret" || r.URL.Query().Get("alt") != "" {
					t.Error("unexpected credentials or streaming parameter")
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"pong"}]},"finishReason":"STOP"}]}`))}, nil
			})}
			s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")
			w := httptest.NewRecorder()
			s.handleAPIModelTest(w, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"gcp","type":"gcp_vertex_ai","api_key":"••••","model":"gemini-4-argon"`+tc.field+`}`)))
			if calls != 1 || !strings.Contains(w.Body.String(), `"status":"healthy"`) {
				t.Fatalf("calls=%d response=%s", calls, w.Body.String())
			}
		})
	}
}

func TestModelProbeUsesMinimalCostTokensAcrossProtocols(t *testing.T) {
	cfg := &config.Config{
		Providers: []config.ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "saved", APIKey: "test-secret", Models: []string{"gemini-4-argon"}},
			{Name: "studio", Type: "google_ai_studio", APIKey: "test-secret", Models: []string{"gemini-2.5-pro"}},
			{Name: "openrouter", Type: "openai_compatible", BaseURL: "https://openrouter.example/v1", APIKey: "sk-or", Models: []string{"deepseek/deepseek-r1", "openai/o3-mini"}},
			{Name: "anth", Type: "anthropic", BaseURL: "https://anthropic.example", APIKey: "sk-ant", Models: []string{"claude-sonnet-4-5"}},
			{Name: "oai-resp", Type: "openai_responses", BaseURL: "https://oai.example/v1", APIKey: "sk-oai", Models: []string{"gpt-5-codex"}},
		},
	}
	var captured []struct {
		url  string
		body map[string]interface{}
	}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(raw, &parsed)
		captured = append(captured, struct {
			url  string
			body map[string]interface{}
		}{url: r.URL.String(), body: parsed})

		var respJSON string
		switch {
		case strings.Contains(r.Host, "openrouter.example"):
			respJSON = `{"choices":[{"message":{"role":"assistant","content":"p"},"finish_reason":"length"}]}`
		case strings.Contains(r.Host, "anthropic.example"):
			respJSON = `{"id":"msg_1","type":"message","role":"assistant","stop_reason":"max_tokens","content":[{"type":"text","text":"p"}],"usage":{"input_tokens":4,"output_tokens":4}}`
		case strings.Contains(r.Host, "oai.example"):
			respJSON = `{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"p"}]}]}`
		default:
			respJSON = `{"candidates":[{"content":{"parts":[{"text":"p"}]},"finishReason":"MAX_TOKENS"}]}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(respJSON))}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, registry), nil, client, registry, "")
	handler := s.Routes()

	cases := []struct {
		provider string
		model    string
		check    func(t *testing.T, body map[string]interface{})
	}{
		{
			provider: "gcp",
			model:    "gemini-4-argon",
			check: func(t *testing.T, body map[string]interface{}) {
				gc := body["generationConfig"].(map[string]interface{})
				if gc["maxOutputTokens"] != float64(256) {
					t.Fatalf("gcp expected maxOutputTokens=256, got %v", gc["maxOutputTokens"])
				}
				tc := gc["thinkingConfig"].(map[string]interface{})
				if tc["thinkingLevel"] != "LOW" {
					t.Fatalf("gcp expected thinkingLevel=LOW, got %v", tc)
				}
			},
		},
		{
			provider: "studio",
			model:    "gemini-2.5-pro",
			check: func(t *testing.T, body map[string]interface{}) {
				gc := body["generationConfig"].(map[string]interface{})
				if gc["maxOutputTokens"] != float64(256) {
					t.Fatalf("studio expected maxOutputTokens=256, got %v", gc["maxOutputTokens"])
				}
				tc := gc["thinkingConfig"].(map[string]interface{})
				if tc["thinkingBudget"] != float64(128) {
					t.Fatalf("studio expected thinkingBudget=128, got %v", tc)
				}
			},
		},
		{
			provider: "openrouter",
			model:    "deepseek/deepseek-r1",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_tokens"] != float64(4) {
					t.Fatalf("openrouter chat expected max_tokens=4, got %v", body["max_tokens"])
				}
			},
		},
		{
			provider: "openrouter",
			model:    "openai/o3-mini",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_completion_tokens"] != float64(16) || body["reasoning_effort"] != "low" {
					t.Fatalf("openrouter o3 expected max_completion_tokens=16 & reasoning_effort=low, got %+v", body)
				}
				if _, hasMaxTok := body["max_tokens"]; hasMaxTok {
					t.Fatalf("openrouter o3 must omit max_tokens, got %+v", body)
				}
				if _, hasTemp := body["temperature"]; hasTemp {
					t.Fatalf("openrouter o3 must omit temperature, got %+v", body)
				}
			},
		},
		{
			provider: "anth",
			model:    "claude-sonnet-4-5",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_tokens"] != float64(4) {
					t.Fatalf("anthropic expected max_tokens=4, got %v", body["max_tokens"])
				}
				if _, hasThinking := body["thinking"]; hasThinking {
					t.Fatalf("anthropic probe must not enable extended thinking: %+v", body)
				}
			},
		},
		{
			provider: "oai-resp",
			model:    "gpt-5-codex",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_output_tokens"] != float64(16) {
					t.Fatalf("responses expected max_output_tokens=16, got %v", body["max_output_tokens"])
				}
				rMap, _ := body["reasoning"].(map[string]interface{})
				if rMap["effort"] != "low" {
					t.Fatalf("responses expected reasoning.effort=low, got %+v", body["reasoning"])
				}
			},
		},
	}

	for i, tc := range cases {
		w := httptest.NewRecorder()
		reqBody := `{"provider":"` + tc.provider + `","model":"` + tc.model + `"}`
		r := httptest.NewRequest("POST", "/api/models/test", strings.NewReader(reqBody))
		r.RemoteAddr = "127.0.0.1:54321"
		handler.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"healthy"`) {
			t.Fatalf("%s/%s probe failed: code=%d body=%s", tc.provider, tc.model, w.Code, w.Body.String())
		}
		tc.check(t, captured[i].body)
	}
	if cfg.Providers[0].ProjectID != "saved" {
		t.Fatal("probe changed live provider config")
	}
}

func TestVertexCredentialsJSONConfigMaskingSecretAndModelProbe(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	dbPath := filepath.Join(tmpDir, "gateway.db")
	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	savedCreds := `{"type":"authorized_user","client_id":"cid-saved","client_secret":"csec-saved","refresh_token":"rtok-saved","quota_project_id":"quota-saved"}`
	cfg := &config.Config{
		Port:            "8088",
		ActiveProviders: []string{"gcp"},
		Providers: []config.ProviderConfig{
			{
				Name:            "gcp",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				ProjectID:       "saved-proj",
				Location:        "us-central1",
				CredentialsJSON: savedCreds,
				Models:          []string{"gemini-2.5-flash"},
			},
		},
	}

	var seenUpstreamURL, seenAuth string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "oauth2.googleapis.com" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"ya29.probe-tok","expires_in":3600}`)),
			}, nil
		}
		seenUpstreamURL = r.URL.String()
		seenAuth = r.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"pong"}]}}]}`)),
		}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, mgr, adapter.NewRegistry()), mgr, client, adapter.NewRegistry(), "")
	handler := s.Routes()

	wGet := httptest.NewRecorder()
	reqGetCfg := httptest.NewRequest("GET", "/api/config", nil)
	reqGetCfg.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wGet, reqGetCfg)
	if wGet.Code != http.StatusOK || strings.Contains(wGet.Body.String(), "rtok-saved") || !strings.Contains(wGet.Body.String(), `"credentials_json":"••••••••"`) {
		t.Fatalf("expected masked credentials_json in GET /api/config, got %d: %s", wGet.Code, wGet.Body.String())
	}

	wSec := httptest.NewRecorder()
	reqSec := httptest.NewRequest("POST", "/api/providers/secret", strings.NewReader(`{"provider":"gcp"}`))
	reqSec.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSec, reqSec)
	if wSec.Code != http.StatusOK {
		t.Fatalf("POST /api/providers/secret failed: %d %s", wSec.Code, wSec.Body.String())
	}
	var secResp map[string]string
	if err := json.Unmarshal(wSec.Body.Bytes(), &secResp); err != nil {
		t.Fatal(err)
	}
	if secResp["credentials_json"] != savedCreds {
		t.Fatalf("expected credentials_json from /api/providers/secret, got %+v", secResp)
	}

	wTest := httptest.NewRecorder()
	reqTestProbe := httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"gcp","type":"gcp_vertex_ai","auth_type":"credentials_json","credentials_json":"••••••••","model":"gemini-2.5-flash"}`))
	reqTestProbe.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wTest, reqTestProbe)
	if wTest.Code != http.StatusOK || !strings.Contains(wTest.Body.String(), `"status":"healthy"`) {
		t.Fatalf("expected healthy probe, got %d: %s", wTest.Code, wTest.Body.String())
	}
	if seenAuth != "Bearer ya29.probe-tok" || !strings.Contains(seenUpstreamURL, "us-central1-aiplatform.googleapis.com/v1/projects/saved-proj/locations/us-central1/") {
		t.Fatalf("unexpected upstream request url=%s auth=%s", seenUpstreamURL, seenAuth)
	}

	wSSRF := httptest.NewRecorder()
	reqSSRF := httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"gcp","type":"gcp_vertex_ai","base_url":"https://evil.example.com","credentials_json":"••••••••","model":"gemini-2.5-flash"}`))
	reqSSRF.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSSRF, reqSSRF)
	if wSSRF.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 SSRF rejection, got %d: %s", wSSRF.Code, wSSRF.Body.String())
	}

	savePayload, _ := json.Marshal(map[string]interface{}{
		"providers": []map[string]interface{}{
			{
				"name":             "gcp",
				"type":             "gcp_vertex_ai",
				"auth_type":        "credentials_json",
				"project_id":       "saved-proj",
				"location":         "eu",
				"api_key":          "",
				"credentials_json": "••••••••",
				"models":           []string{"gemini-2.5-flash"},
			},
		},
	})
	wSave := httptest.NewRecorder()
	reqSave := httptest.NewRequest("POST", "/api/config", strings.NewReader(string(savePayload)))
	reqSave.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSave, reqSave)
	if wSave.Code != http.StatusOK {
		t.Fatalf("POST /api/config failed: %d %s", wSave.Code, wSave.Body.String())
	}
	liveCfg := s.GetConfig()
	if liveCfg.Providers[0].CredentialsJSON != savedCreds || liveCfg.Providers[0].Location != "eu" {
		t.Fatalf("POST /api/config did not preserve credentials_json or update location: %+v", liveCfg.Providers[0])
	}
}

func TestGCPLocalADCDiscoveryAndImport(t *testing.T) {
	mgr, err := metrics.InitMetrics(filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	cfg := &config.Config{Host: "0.0.0.0", AllowLAN: true}
	client := &http.Client{}
	s := NewServer(cfg, router.NewRouter(cfg, client, mgr, adapter.NewRegistry()), mgr, client, adapter.NewRegistry(), "")
	handler := s.Routes()

	emptyDir := t.TempDir()
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("CLOUDSDK_CONFIG", emptyDir)

	// 1. Not found when no local ADC file exists.
	wEmpty := httptest.NewRecorder()
	reqEmpty := httptest.NewRequest("GET", "/api/providers/gcp-local-adc", nil)
	reqEmpty.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wEmpty, reqEmpty)
	if wEmpty.Code != http.StatusOK || !strings.Contains(wEmpty.Body.String(), `"found":false`) {
		t.Fatalf("expected found:false, got %d: %s", wEmpty.Code, wEmpty.Body.String())
	}

	// 2. Write valid ADC file + gcloud config_default fallback project.
	adcJSON := `{"type":"authorized_user","client_id":"cid","client_secret":"csec-secret","refresh_token":"rtok-secret"}`
	if err := os.WriteFile(filepath.Join(emptyDir, "application_default_credentials.json"), []byte(adcJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(emptyDir, "configurations"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, "configurations", "config_default"), []byte("[core]\nproject = detected-gcp-proj\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. GET returns metadata without leaking secrets.
	wGet := httptest.NewRecorder()
	reqGet := httptest.NewRequest("GET", "/api/providers/gcp-local-adc", nil)
	reqGet.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK || !strings.Contains(wGet.Body.String(), `"found":true`) || !strings.Contains(wGet.Body.String(), `"detected-gcp-proj"`) {
		t.Fatalf("expected found:true and detected project, got %d: %s", wGet.Code, wGet.Body.String())
	}
	if strings.Contains(wGet.Body.String(), "rtok-secret") || strings.Contains(wGet.Body.String(), "csec-secret") {
		t.Fatalf("GET discovery must never leak secret material: %s", wGet.Body.String())
	}

	// 4. POST from non-localhost LAN client is blocked (403).
	wLAN := httptest.NewRecorder()
	reqLAN := httptest.NewRequest("POST", "/api/providers/gcp-local-adc", nil)
	reqLAN.RemoteAddr = "192.168.1.88:54321"
	handler.ServeHTTP(wLAN, reqLAN)
	if wLAN.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for LAN access to local ADC, got %d: %s", wLAN.Code, wLAN.Body.String())
	}

	// 5. POST from localhost returns raw credentials_json and project_id.
	wPost := httptest.NewRecorder()
	reqPost := httptest.NewRequest("POST", "/api/providers/gcp-local-adc", nil)
	reqPost.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wPost, reqPost)
	if wPost.Code != http.StatusOK || !strings.Contains(wPost.Body.String(), "rtok-secret") || !strings.Contains(wPost.Body.String(), "detected-gcp-proj") {
		t.Fatalf("expected credentials_json and project_id on localhost POST, got %d: %s", wPost.Code, wPost.Body.String())
	}
}

func TestProviderAndModelProbePersistStatusToSQLite(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"google-gemini"},
		Providers: []config.ProviderConfig{
			{
				Name:   "google-gemini",
				Type:   "google_ai_studio",
				APIKey: "AIzaDemoSecret",
				Models: []string{"gemini-2.5-flash", "gemini-2.5-pro"},
			},
		},
	}
	if err := config.SaveSecretsAndProvidersToDB(metricsMgr.DB(), dbPath, cfg, false); err != nil {
		t.Fatalf("seed sqlite failed: %v", err)
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"pong"}]},"finishReason":"STOP"}]}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), nil, client, registry, "")
	s.AttachMetrics(metricsMgr)

	// 1. /api/providers/test persists probed model status and updated_at to memory + SQLite.
	wProv := httptest.NewRecorder()
	s.handleAPIProviderTest(wProv, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"google-gemini"}`)))
	if wProv.Code != http.StatusOK {
		t.Fatalf("provider test failed: %d %s", wProv.Code, wProv.Body.String())
	}
	var provResp struct {
		Model     string `json:"model"`
		Status    string `json:"status"`
		UpdatedAt int64  `json:"updated_at"`
	}
	if err := json.Unmarshal(wProv.Body.Bytes(), &provResp); err != nil {
		t.Fatalf("decode provider test response: %v", err)
	}
	if provResp.Status != "healthy" || provResp.Model == "" || provResp.UpdatedAt <= 0 {
		t.Fatalf("expected healthy persisted response, got %+v", provResp)
	}

	reloaded := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded); err != nil {
		t.Fatalf("reload sqlite failed: %v", err)
	}
	st, ok := reloaded.Providers[0].ModelStatus[provResp.Model]
	if !ok || !st.Available || st.UpdatedAt <= 0 {
		t.Fatalf("expected provider test status persisted in SQLite for %s, got %+v", provResp.Model, reloaded.Providers[0].ModelStatus)
	}

	// 2. /api/models/test without persist does NOT overwrite saved ModelStatus.
	wNoPersist := httptest.NewRecorder()
	s.handleAPIModelTest(wNoPersist, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"google-gemini","type":"google_ai_studio","model":"gemini-2.5-pro"}`)))
	if wNoPersist.Code != http.StatusOK {
		t.Fatalf("model test failed: %d %s", wNoPersist.Code, wNoPersist.Body.String())
	}
	if _, exists := s.GetConfig().Providers[0].ModelStatus["gemini-2.5-pro"]; exists {
		t.Fatalf("expected model test without persist=true not to mutate saved ModelStatus")
	}

	// 3. /api/models/test with persist=true saves status and updated_at to SQLite.
	wPersist := httptest.NewRecorder()
	s.handleAPIModelTest(wPersist, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"google-gemini","type":"google_ai_studio","model":"gemini-2.5-pro","persist":true}`)))
	if wPersist.Code != http.StatusOK {
		t.Fatalf("persisted model test failed: %d %s", wPersist.Code, wPersist.Body.String())
	}
	reloaded2 := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded2); err != nil {
		t.Fatalf("reload sqlite #2 failed: %v", err)
	}
	st2, ok := reloaded2.Providers[0].ModelStatus["gemini-2.5-pro"]
	if !ok || !st2.Available || st2.UpdatedAt <= 0 {
		t.Fatalf("expected persisted model test status in SQLite, got %+v", reloaded2.Providers[0].ModelStatus)
	}
}

func TestProviderTestFallsBackOnModel404AndPrefersVerified(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"nvidia-nim"},
		Providers: []config.ProviderConfig{
			{
				Name:    "nvidia-nim",
				Type:    "openai_chat",
				BaseURL: "https://nim.example/v1",
				APIKey:  "nvapi-test",
				Models:  []string{"retired/old-model", "minimaxai/minimax-m2", "moonshotai/kimi"},
			},
		},
	}

	var tried []string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		m, _ := body["model"].(string)
		tried = append(tried, m)
		if m == "retired/old-model" {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("404 page not found")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, registry), nil, client, registry, "")

	// 1. First test hits 404 on retired/old-model, marks it unavailable, and auto-advances to minimaxai/minimax-m2.
	w1 := httptest.NewRecorder()
	s.handleAPIProviderTest(w1, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"nvidia-nim"}`)))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), `"status":"healthy"`) || !strings.Contains(w1.Body.String(), `"model":"minimaxai/minimax-m2"`) {
		t.Fatalf("expected 404 fallback to healthy second model, got %d: %s", w1.Code, w1.Body.String())
	}
	if len(tried) != 2 || tried[0] != "retired/old-model" || tried[1] != "minimaxai/minimax-m2" {
		t.Fatalf("unexpected probe sequence: %v", tried)
	}
	if s.GetConfig().Providers[0].ModelStatus["retired/old-model"].Available {
		t.Fatalf("expected 404 model marked unavailable")
	}

	// 2. Second test immediately prefers already-verified minimaxai/minimax-m2 in 1 call.
	tried = nil
	w2 := httptest.NewRecorder()
	s.handleAPIProviderTest(w2, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"nvidia-nim"}`)))
	if len(tried) != 1 || tried[0] != "minimaxai/minimax-m2" {
		t.Fatalf("expected verified model preferred on next test, got %v", tried)
	}
}

func TestProviderAutoDisabledWhenZeroAvailableModelsAfterProbeOrStatusSave(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"modelscope", "backup"},
		Providers: []config.ProviderConfig{
			{
				Name:    "modelscope",
				Type:    "openai_chat",
				BaseURL: "https://api-inference.modelscope.cn/v1",
				APIKey:  "ms-demo-key",
				Models:  []string{"chat-a", "chat-b", "Qwen/Qwen-Image"},
			},
			{
				Name:    "backup",
				Type:    "openai_chat",
				BaseURL: "https://backup.example/v1",
				APIKey:  "bk-demo-key",
				Models:  []string{"good-model"},
			},
		},
	}
	if err := config.SaveSecretsAndProvidersToDB(metricsMgr.DB(), dbPath, cfg, false); err != nil {
		t.Fatalf("seed sqlite failed: %v", err)
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"email verification required"}}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), nil, client, registry, "")
	s.AttachMetrics(metricsMgr)

	// 1. Failing the first chat model while chat-b is still untested must NOT disable modelscope yet.
	w1 := httptest.NewRecorder()
	s.handleAPIModelTest(w1, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"modelscope","type":"openai_chat","model":"chat-a","persist":true}`)))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), `"provider_disabled":false`) {
		t.Fatalf("expected provider_disabled=false while chat-b untested, got %d: %s", w1.Code, w1.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 2 {
		t.Fatalf("expected modelscope to stay active before all chat models tested, got %v", s.GetConfig().ActiveProviders)
	}

	// 2. Failing the final chat model (chat-b) leaves 0 available chat models (Qwen/Qwen-Image is non-chat) -> auto-disable modelscope!
	w2 := httptest.NewRecorder()
	s.handleAPIModelTest(w2, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"modelscope","type":"openai_chat","model":"chat-b","persist":true}`)))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"provider_disabled":true`) {
		t.Fatalf("expected provider_disabled=true once all chat models failed, got %d: %s", w2.Code, w2.Body.String())
	}
	if got := strings.Join(s.GetConfig().ActiveProviders, ","); got != "backup" {
		t.Fatalf("expected ActiveProviders=[backup] after auto-disable, got %v", s.GetConfig().ActiveProviders)
	}

	reloaded := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded); err != nil {
		t.Fatalf("reload sqlite failed: %v", err)
	}
	if got := strings.Join(reloaded.ActiveProviders, ","); got != "backup" {
		t.Fatalf("expected auto-disabled ActiveProviders=[backup] persisted to SQLite, got %v", reloaded.ActiveProviders)
	}

	// 3. Marking all models unavailable via /api/providers/models/status also auto-disables backup.
	wSave := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wSave, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(`{"provider":"backup","models":["good-model"],"model_status":{"good-model":{"available":false,"error":"HTTP 403"}}}`)))
	if wSave.Code != http.StatusOK || !strings.Contains(wSave.Body.String(), `"provider_disabled":true`) {
		t.Fatalf("expected models-status save to auto-disable backup, got %d: %s", wSave.Code, wSave.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 0 {
		t.Fatalf("expected empty ActiveProviders after backup disabled, got %v", s.GetConfig().ActiveProviders)
	}

	// 4. Saving models-status with an omitted model clears its stale available=false entry so toggling a model back on persists.
	wReenable := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wReenable, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(`{"provider":"backup","models":["good-model"],"model_status":{}}`)))
	if wReenable.Code != http.StatusOK {
		t.Fatalf("expected models-status clear to succeed, got %d: %s", wReenable.Code, wReenable.Body.String())
	}
	if _, stillFailed := s.GetConfig().Providers[1].ModelStatus["good-model"]; stillFailed {
		t.Fatalf("expected omitted model to be cleared from ModelStatus, got %+v", s.GetConfig().Providers[1].ModelStatus)
	}
}

func TestDeferAutoDisablePreventsPrematureMidBatchDeactivation(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"batch-prov"},
		Providers: []config.ProviderConfig{
			{
				Name:    "batch-prov",
				Type:    "openai_chat",
				BaseURL: "https://batch.example/v1",
				APIKey:  "sk-batch",
				Models:  []string{"bad-1", "good-2"},
				// Both models previously failed in an earlier probe.
				ModelStatus: map[string]config.ModelHealth{
					"bad-1":  {Available: false, Error: "old 403"},
					"good-2": {Available: false, Error: "old 403"},
				},
			},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "bad-1") {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":"model not found"}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, registry), nil, client, registry, "")

	// Mid-batch probe with defer_auto_disable=true must NOT disable batch-prov when bad-1 fails before good-2 is probed.
	w1 := httptest.NewRecorder()
	s.handleAPIModelTest(w1, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"batch-prov","type":"openai_chat","model":"bad-1","persist":true,"defer_auto_disable":true}`)))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), `"provider_disabled":false`) {
		t.Fatalf("expected defer_auto_disable to keep batch-prov active mid-batch, got %d: %s", w1.Code, w1.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 1 || s.GetConfig().ActiveProviders[0] != "batch-prov" {
		t.Fatalf("expected batch-prov still active mid-batch, got %v", s.GetConfig().ActiveProviders)
	}

	// Next model in batch passes -> provider remains active with good-2 verified.
	w2 := httptest.NewRecorder()
	s.handleAPIModelTest(w2, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"batch-prov","type":"openai_chat","model":"good-2","persist":true,"defer_auto_disable":true}`)))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"status":"healthy"`) {
		t.Fatalf("expected good-2 healthy, got %d: %s", w2.Code, w2.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 1 || !s.GetConfig().Providers[0].ModelStatus["good-2"].Available {
		t.Fatalf("expected batch-prov active with good-2 verified, got active=%v status=%+v", s.GetConfig().ActiveProviders, s.GetConfig().Providers[0].ModelStatus)
	}
}

func TestModelDisabledPreservesProbeAvailability(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"openrouter"},
		Providers: []config.ProviderConfig{
			{
				Name:    "openrouter",
				Type:    "openai_chat",
				BaseURL: "https://openrouter.example/v1",
				APIKey:  "sk-test",
				Models:  []string{"paid-pro", "free-flash-free"},
				ModelStatus: map[string]config.ModelHealth{
					"paid-pro":        {Available: true, LatencyMs: 420, UpdatedAt: 100},
					"free-flash-free": {Available: true, LatencyMs: 180, UpdatedAt: 100},
				},
			},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), nil, client, registry, "")
	s.AttachMetrics(metricsMgr)

	// 1. User deselects paid-pro while preserving its healthy probe record.
	wSave := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wSave, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(
		`{"provider":"openrouter","models":["paid-pro","free-flash-free"],"model_status":{"paid-pro":{"available":true,"disabled":true,"latency_ms":420,"updated_at":100},"free-flash-free":{"available":true,"latency_ms":180,"updated_at":100}}}`,
	)))
	if wSave.Code != http.StatusOK {
		t.Fatalf("save models-status failed: %d %s", wSave.Code, wSave.Body.String())
	}

	reloaded := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded); err != nil {
		t.Fatalf("reload sqlite failed: %v", err)
	}
	paidStatus := reloaded.Providers[0].ModelStatus["paid-pro"]
	if !paidStatus.Available || !paidStatus.Disabled || paidStatus.LatencyMs != 420 {
		t.Fatalf("expected paid-pro to preserve available=true, latency=420 with disabled=true, got %+v", paidStatus)
	}
	if !isProviderModelDisabled(reloaded.Providers[0], "paid-pro") {
		t.Fatalf("expected paid-pro to be treated as serving-disabled")
	}
	if isProviderModelDisabled(reloaded.Providers[0], "free-flash-free") {
		t.Fatalf("expected free-flash-free to remain enabled")
	}

	// 2. /v1/models excludes paid-pro when disabled=true, while keeping free-flash-free.
	wModels := httptest.NewRecorder()
	s.Routes().ServeHTTP(wModels, httptest.NewRequest("GET", "/v1/models", nil))
	if wModels.Code != http.StatusOK {
		t.Fatalf("/v1/models failed: %d %s", wModels.Code, wModels.Body.String())
	}
	if strings.Contains(wModels.Body.String(), `"paid-pro"`) {
		t.Fatalf("expected disabled paid-pro excluded from /v1/models, got %s", wModels.Body.String())
	}
	if !strings.Contains(wModels.Body.String(), `"free-flash-free"`) {
		t.Fatalf("expected enabled free-flash-free in /v1/models, got %s", wModels.Body.String())
	}

	// 3. Re-probing a user-disabled model updates availability without silently
	// re-enabling it or mutating provider-level runtime health.
	metricsMgr.ClearProviderHealth("openrouter")
	wProbe := httptest.NewRecorder()
	s.handleAPIModelTest(wProbe, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(
		`{"provider":"openrouter","type":"openai_chat","model":"paid-pro","persist":true}`,
	)))
	if wProbe.Code != http.StatusOK {
		t.Fatalf("re-probe paid-pro failed: %d %s", wProbe.Code, wProbe.Body.String())
	}
	afterProbe := s.GetConfig().Providers[0].ModelStatus["paid-pro"]
	if !afterProbe.Available || !afterProbe.Disabled {
		t.Fatalf("expected re-probe to keep available=true and preserve disabled=true, got %+v", afterProbe)
	}
	probeOnlyCfg := s.GetConfig().Clone()
	probeOnlyCfg.Providers[0].ModelStatus = map[string]config.ModelHealth{
		"paid-pro": afterProbe,
	}
	stats := metricsMgr.GetDashboardData(probeOnlyCfg)
	for _, h := range stats.Providers {
		if h.Name == "openrouter" && h.Status != "idle" {
			t.Fatalf("expected probing disabled model not to mark provider healthy/degraded, got %+v", h)
		}
	}
}

func TestProviderHasNoAvailableModelsHandlesDisabledAndNonChatModels(t *testing.T) {
	// Enabled untested non-chat model with user-disabled chat model must NOT be treated as unavailable.
	provNonChatOnly := config.ProviderConfig{
		Name:   "embed-prov",
		Models: []string{"text-embedding-3-small", "gpt-4o"},
		ModelStatus: map[string]config.ModelHealth{
			"gpt-4o": {Available: true, Disabled: true},
		},
	}
	if providerHasNoAvailableModels(provNonChatOnly) {
		t.Fatalf("expected provider with enabled untested non-chat model not to be considered unavailable")
	}

	// All models explicitly deselected by user -> no available models.
	provAllDisabled := config.ProviderConfig{
		Name:   "none-selected",
		Models: []string{"gpt-4o", "text-embedding-3-small"},
		ModelStatus: map[string]config.ModelHealth{
			"gpt-4o":                 {Available: true, Disabled: true},
			"text-embedding-3-small": {Available: false, Disabled: true},
		},
	}
	if !providerHasNoAvailableModels(provAllDisabled) {
		t.Fatalf("expected provider with all models deselected to report no available models")
	}

	// Enabled chat model untested while another chat model is disabled -> must NOT auto-disable.
	provUntestedEnabledChat := config.ProviderConfig{
		Name:   "mixed",
		Models: []string{"paid-pro", "free-flash"},
		ModelStatus: map[string]config.ModelHealth{
			"paid-pro": {Available: false, Disabled: true, Error: "HTTP 402"},
		},
	}
	if providerHasNoAvailableModels(provUntestedEnabledChat) {
		t.Fatalf("expected provider with untested enabled chat model not to be considered unavailable")
	}
}

func TestFailedProbeOnDisabledModelDoesNotDisableProviderAndDeselectSyncsHealth(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{
				Name:    "p1",
				Type:    "openai_chat",
				BaseURL: "https://p1.example/v1",
				APIKey:  "sk-test",
				Models:  []string{"disabled-chat", "failed-chat", "untested-chat"},
				ModelStatus: map[string]config.ModelHealth{
					"disabled-chat": {Available: true, Disabled: true, LatencyMs: 120, UpdatedAt: 100},
					"failed-chat":   {Available: false, Error: "HTTP 402", UpdatedAt: 100},
				},
			},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusPaymentRequired,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":"payment required"}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), nil, client, registry, "")
	s.AttachMetrics(metricsMgr)

	// Record a degraded probe status on the provider from failed-chat.
	metricsMgr.RecordProbeStatus("p1", 50*time.Millisecond, io.EOF)

	// 1. Even if all enabled chat models were previously failed, probing a user-disabled
	// model that fails must not auto-disable the provider.
	s.mu.Lock()
	s.cfg.Providers[0].Models = []string{"disabled-chat", "failed-chat"}
	s.mu.Unlock()
	wProbe := httptest.NewRecorder()
	s.handleAPIModelTest(wProbe, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(
		`{"provider":"p1","type":"openai_chat","model":"disabled-chat","persist":true}`,
	)))
	if wProbe.Code != http.StatusOK {
		t.Fatalf("probe disabled-chat failed: %d %s", wProbe.Code, wProbe.Body.String())
	}
	if !s.GetConfig().IsProviderNameActive("p1") {
		t.Fatalf("expected failing probe on already-disabled model not to deactivate provider")
	}

	// 2. Deselecting failed-chat and keeping untested-chat clears stale degraded health in metrics.
	wSave := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wSave, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(
		`{"provider":"p1","models":["disabled-chat","failed-chat","untested-chat"],"model_status":{"disabled-chat":{"available":false,"disabled":true,"error":"HTTP 402"},"failed-chat":{"available":false,"disabled":true,"error":"HTTP 402"}}}`,
	)))
	if wSave.Code != http.StatusOK {
		t.Fatalf("save models-status failed: %d %s", wSave.Code, wSave.Body.String())
	}
	stats := metricsMgr.GetDashboardData(s.GetConfig())
	for _, h := range stats.Providers {
		if h.Name == "p1" && h.Status != "idle" {
			t.Fatalf("expected deselecting failed model to reconcile stale degraded health to idle, got %+v", h)
		}
	}
}

func TestProviderTestAdvancesOnTimeoutAndFormatsErrors(t *testing.T) {
	// 1. Non-chat NVIDIA-style models are classified and excluded from auto/chat pool.
	for _, id := range []string{
		"nvidia/nvclip",
		"nvidia/llama-3.2-nv-embedqa-1b-v2",
		"nvidia/llama-3.2-nv-rerankqa-1b-v2",
		"agnes-video-2.5-flash",
		"agnes-video-2.5",
		"agnes-video-3.0-preview",
	} {
		if isChat, _, _ := classifyModel(id); isChat {
			t.Fatalf("expected classifyModel(%q) to mark non-chat", id)
		}
		if config.IsChatCapableModelName(id) {
			t.Fatalf("expected IsChatCapableModelName(%q) to be false", id)
		}
	}

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"nvidia-nim", "auth-fail"},
		Providers: []config.ProviderConfig{
			{
				Name:    "nvidia-nim",
				Type:    "openai_chat",
				BaseURL: "https://nim.example/v1",
				APIKey:  "nvapi-test",
				Models:  []string{"bigcode/starcoder2-15b", "minimaxai/minimax-m3.1-flash", "meta/llama-3.1-8b-instruct"},
			},
			{
				Name:    "auth-fail",
				Type:    "openai_chat",
				BaseURL: "https://auth.example/v1",
				APIKey:  "bad-key",
				Models:  []string{"model-a", "model-b"},
			},
		},
	}

	var tried []string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		m, _ := body["model"].(string)
		tried = append(tried, m)
		if strings.Contains(r.URL.Host, "auth.example") {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":"invalid api key"}`)),
			}, nil
		}
		switch m {
		case "bigcode/starcoder2-15b":
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("404 page not found")),
			}, nil
		case "minimaxai/minimax-m3.1-flash":
			return nil, errors.New(`Post "https://integrate.api.nvidia.com/v1/chat/completions": context deadline exceeded`)
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
			}, nil
		}
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), metricsMgr, client, registry, "")

	// 2. Single-model 404 while another chat model remains untested must NOT flip provider health to degraded.
	wSingle := httptest.NewRecorder()
	s.handleAPIModelTest(wSingle, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"nvidia-nim","model":"bigcode/starcoder2-15b","persist":true,"defer_auto_disable":false}`)))
	if wSingle.Code != http.StatusOK {
		t.Fatalf("single model test failed: %d %s", wSingle.Code, wSingle.Body.String())
	}
	for _, ph := range metricsMgr.GetDashboardData(s.GetConfig()).Providers {
		if ph.Name == "nvidia-nim" && ph.Status != "idle" {
			t.Fatalf("expected single-model failure with untested models remaining to stay idle, got %+v", ph)
		}
	}

	// 3. Single-model timeout returns a clean, readable timeout message.
	wTimeout := httptest.NewRecorder()
	s.handleAPIModelTest(wTimeout, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"nvidia-nim","model":"minimaxai/minimax-m3.1-flash","persist":false}`)))
	if !strings.Contains(wTimeout.Body.String(), "Request timed out after 45s") {
		t.Fatalf("expected formatted timeout error, got: %s", wTimeout.Body.String())
	}

	// 4. Reset statuses; provider test advances past 404 and timeout to find healthy 3rd model.
	s.mu.Lock()
	s.cfg.Providers[0].ModelStatus = nil
	s.mu.Unlock()
	tried = nil
	wProv := httptest.NewRecorder()
	s.handleAPIProviderTest(wProv, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"nvidia-nim"}`)))
	if wProv.Code != http.StatusOK || !strings.Contains(wProv.Body.String(), `"status":"healthy"`) || !strings.Contains(wProv.Body.String(), `"model":"meta/llama-3.1-8b-instruct"`) {
		t.Fatalf("expected provider test to advance past 404 and timeout to healthy 3rd model, got %d: %s", wProv.Code, wProv.Body.String())
	}
	if len(tried) != 3 || tried[0] != "bigcode/starcoder2-15b" || tried[1] != "minimaxai/minimax-m3.1-flash" || tried[2] != "meta/llama-3.1-8b-instruct" {
		t.Fatalf("unexpected probe sequence: %v", tried)
	}
	if gotErr := s.GetConfig().Providers[0].ModelStatus["minimaxai/minimax-m3.1-flash"].Error; !strings.Contains(gotErr, "Request timed out after 15s") {
		t.Fatalf("expected formatted timeout persisted for timed-out model, got %q", gotErr)
	}

	// 5. Auth error (401) still stops immediately on the first candidate and marks provider degraded.
	tried = nil
	wAuth := httptest.NewRecorder()
	s.handleAPIProviderTest(wAuth, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"auth-fail"}`)))
	if len(tried) != 1 || !strings.Contains(wAuth.Body.String(), `"status":"error"`) {
		t.Fatalf("expected 401 to stop immediately on first candidate, tried=%v body=%s", tried, wAuth.Body.String())
	}
	for _, ph := range metricsMgr.GetDashboardData(s.GetConfig()).Providers {
		if ph.Name == "auth-fail" && ph.Status == "idle" {
			t.Fatalf("expected 401 provider test to record degraded health, got %+v", ph)
		}
	}
}

func TestProviderTestAutoRefreshesModelsOnEmptyOrAll404(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"stale-nim", "empty-prov"},
		Providers: []config.ProviderConfig{
			{
				Name:    "stale-nim",
				Type:    "openai_chat",
				BaseURL: "https://stale.example/v1",
				APIKey:  "sk-stale",
				Models:  []string{"retired-model", "user-disabled-model"},
				ModelStatus: map[string]config.ModelHealth{
					"user-disabled-model": {Available: true, Disabled: true, UpdatedAt: 100},
				},
			},
			{
				Name:    "empty-prov",
				Type:    "openai_chat",
				BaseURL: "https://empty.example/v1",
				APIKey:  "sk-empty",
			},
		},
	}
	if err := config.SaveSecretsAndProvidersToDB(metricsMgr.DB(), dbPath, cfg, false); err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}

	staleFetchCalls := 0
	emptyFetchCalls := 0
	var staleProbed []string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			if strings.Contains(r.URL.Host, "stale.example") {
				staleFetchCalls++
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"user-disabled-model"},{"id":"fresh-chat-model"}]}`)),
				}, nil
			}
			emptyFetchCalls++
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"empty-fresh-model"}]}`)),
			}, nil
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		m, _ := body["model"].(string)
		if strings.Contains(r.URL.Host, "stale.example") {
			staleProbed = append(staleProbed, m)
			if m == "retired-model" {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("404 model not found")),
				}, nil
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
		}, nil
	})}

	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), metricsMgr, client, registry, "")

	// 1. All cached chat candidates return 404 -> auto-refresh /models once, preserve user-disabled model, probe fresh model.
	w1 := httptest.NewRecorder()
	s.handleAPIProviderTest(w1, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"stale-nim"}`)))
	if w1.Code != http.StatusOK ||
		!strings.Contains(w1.Body.String(), `"status":"healthy"`) ||
		!strings.Contains(w1.Body.String(), `"model":"fresh-chat-model"`) ||
		!strings.Contains(w1.Body.String(), `"models_refreshed":true`) ||
		!strings.Contains(w1.Body.String(), `"added_models_count":1`) {
		t.Fatalf("expected auto-refresh recovery on all-404, got %d: %s", w1.Code, w1.Body.String())
	}
	if staleFetchCalls != 1 {
		t.Fatalf("expected exactly 1 /models fetch, got %d", staleFetchCalls)
	}
	if len(staleProbed) != 2 || staleProbed[0] != "retired-model" || staleProbed[1] != "fresh-chat-model" {
		t.Fatalf("unexpected stale-nim probe sequence (must skip user-disabled-model): %v", staleProbed)
	}
	if !s.GetConfig().Providers[0].ModelStatus["user-disabled-model"].Disabled {
		t.Fatalf("expected user-disabled-model to stay disabled after auto-refresh")
	}

	// Verify refreshed model list replaced old models (dropping retired-model),
	// preserved user-disabled-model, and persisted ModelsFetchedAt to SQLite.
	reloaded := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded); err != nil {
		t.Fatalf("reload sqlite: %v", err)
	}
	foundFresh := false
	foundRetired := false
	for _, m := range reloaded.Providers[0].Models {
		if m == "fresh-chat-model" {
			foundFresh = true
		}
		if m == "retired-model" {
			foundRetired = true
		}
	}
	if !foundFresh || foundRetired {
		t.Fatalf("expected replaced models [user-disabled-model fresh-chat-model] in SQLite, got %v", reloaded.Providers[0].Models)
	}
	if _, hasRetiredStatus := reloaded.Providers[0].ModelStatus["retired-model"]; hasRetiredStatus {
		t.Fatalf("expected retired-model status pruned after replace, got %+v", reloaded.Providers[0].ModelStatus)
	}
	if reloaded.Providers[0].ModelsFetchedAt <= 0 {
		t.Fatalf("expected ModelsFetchedAt persisted after refresh, got %d", reloaded.Providers[0].ModelsFetchedAt)
	}

	// Empty replacement must be a no-op (never wipe existing models or timestamp).
	savedTs := reloaded.Providers[0].ModelsFetchedAt
	if added, updated := s.replaceProviderModels("stale-nim", []string{"", "   "}, savedTs+100); added != 0 || updated != nil {
		t.Fatalf("expected empty replaceProviderModels to be a no-op, got added=%d updated=%+v", added, updated)
	}
	if s.GetConfig().Providers[0].ModelsFetchedAt != savedTs || len(s.GetConfig().Providers[0].Models) != 2 {
		t.Fatalf("expected empty replaceProviderModels not to mutate state")
	}

	// handleAPIProviderModelsStatus should persist explicit models_fetched_at and preserve it when omitted.
	explicitTs := int64(1700001234)
	wStatus1 := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wStatus1, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(`{"provider":"stale-nim","models":["user-disabled-model","fresh-chat-model"],"model_status":{"user-disabled-model":{"available":true,"disabled":true,"updated_at":100}},"models_fetched_at":1700001234}`)))
	if wStatus1.Code != http.StatusOK || s.GetConfig().Providers[0].ModelsFetchedAt != explicitTs {
		t.Fatalf("expected models_fetched_at=%d saved, got code=%d ts=%d", explicitTs, wStatus1.Code, s.GetConfig().Providers[0].ModelsFetchedAt)
	}
	wStatus2 := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wStatus2, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(`{"provider":"stale-nim","models":["user-disabled-model","fresh-chat-model"],"model_status":{"user-disabled-model":{"available":true,"disabled":true,"updated_at":100}}}`)))
	if wStatus2.Code != http.StatusOK || s.GetConfig().Providers[0].ModelsFetchedAt != explicitTs {
		t.Fatalf("expected models_fetched_at=%d preserved when omitted, got code=%d ts=%d", explicitTs, wStatus2.Code, s.GetConfig().Providers[0].ModelsFetchedAt)
	}

	// 2. Provider with 0 cached models auto-fetches /models once and succeeds.
	w2 := httptest.NewRecorder()
	s.handleAPIProviderTest(w2, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"empty-prov"}`)))
	if w2.Code != http.StatusOK ||
		!strings.Contains(w2.Body.String(), `"status":"healthy"`) ||
		!strings.Contains(w2.Body.String(), `"model":"empty-fresh-model"`) ||
		!strings.Contains(w2.Body.String(), `"models_refreshed":true`) {
		t.Fatalf("expected empty provider auto-fetch to succeed, got %d: %s", w2.Code, w2.Body.String())
	}
	if emptyFetchCalls != 1 {
		t.Fatalf("expected exactly 1 /models fetch for empty provider, got %d", emptyFetchCalls)
	}
	if s.GetConfig().Providers[1].ModelsFetchedAt <= 0 {
		t.Fatalf("expected empty provider ModelsFetchedAt recorded after auto-fetch")
	}

	// 3. handleAPIFetchModels returns fetched_at on non-Vertex upstream success.
	wFetch := httptest.NewRecorder()
	s.handleAPIFetchModels(wFetch, httptest.NewRequest("POST", "/api/providers/fetch-models", strings.NewReader(`{"name":"empty-prov","type":"openai_chat"}`)))
	if wFetch.Code != http.StatusOK || !strings.Contains(wFetch.Body.String(), `"fetched_at":`) {
		t.Fatalf("expected handleAPIFetchModels to include fetched_at, got %d: %s", wFetch.Code, wFetch.Body.String())
	}
}

func TestModelProbeReturnsRetryAfterMsOnRateLimit(t *testing.T) {
	client := &http.Client{
		Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
			hdr := make(http.Header)
			hdr.Set("Retry-After", "12")
			hdr.Set("Content-Type", "application/json")
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Rate limit reached"}}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		Providers: []config.ProviderConfig{
			{
				Name:    "groq-test",
				Type:    "openai_chat",
				BaseURL: "https://api.groq.com/openai/v1",
				APIKey:  "gsk-test",
				Models:  []string{"llama-3.3-70b-versatile"},
				ModelStatus: map[string]config.ModelHealth{
					"llama-3.3-70b-versatile": {Available: true, LatencyMs: 95, UpdatedAt: 1700000100},
				},
			},
		},
		ActiveProviders: []string{"groq-test"},
	}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, registry), nil, client, registry, "")

	w := httptest.NewRecorder()
	s.handleAPIModelTest(w, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"groq-test","model":"llama-3.3-70b-versatile","persist":true}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK wrapper for probe error, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"retry_after_ms":12000`) {
		t.Fatalf("expected retry_after_ms=12000 in response, got: %s", w.Body.String())
	}
	st := s.GetConfig().Providers[0].ModelStatus["llama-3.3-70b-versatile"]
	if !st.Available || st.LatencyMs != 95 {
		t.Fatalf("expected transient 429 to preserve healthy model status, got %+v", st)
	}
}

func TestClassifyModelVideoPrecedenceAndAudioModels(t *testing.T) {
	cases := []struct {
		model    string
		wantChat bool
		wantCat  string
	}{
		{"kling-v3-standard-image-to-video", false, "video_gen"},
		{"minimax-h3-max-image-to-video", false, "video_gen"},
		{"gpt-image-2", false, "image_gen"},
		{"whisper-large-v3", false, "audio_transcribe"},
		{"whisper-large-v3-turbo", false, "audio_transcribe"},
		{"Voxtral-Mini-3B-2507", false, "audio_transcribe"},
		{"Voxtral-Small-24B-2507", false, "audio_transcribe"},
		{"gpt-4o-mini", true, "chat"},
	}
	for _, tc := range cases {
		gotChat, gotCat, _ := classifyModel(tc.model)
		if gotChat != tc.wantChat || gotCat != tc.wantCat {
			t.Errorf("classifyModel(%q) = (%v, %q), want (%v, %q)", tc.model, gotChat, gotCat, tc.wantChat, tc.wantCat)
		}
		if config.IsChatCapableModelName(tc.model) != tc.wantChat {
			t.Errorf("IsChatCapableModelName(%q) = %v, want %v", tc.model, config.IsChatCapableModelName(tc.model), tc.wantChat)
		}
	}
}

func TestLocalNoAuthAutoFetchAnd429PreservesHealthyProviderMetrics(t *testing.T) {
	// 1. Word-bounded 429 detection avoids false positives on IDs/ports while matching compact JSON/status:429.
	for _, msg := range []string{
		"upstream failed: request_id=12342956",
		"dial tcp 127.0.0.1:4290: connection refused",
		"dial tcp 127.0.0.1:11429: connection refused",
		"error code req_429 failed",
	} {
		if isRateLimit429ProbeError(msg) {
			t.Fatalf("expected isRateLimit429ProbeError(%q) to be false", msg)
		}
	}
	for _, msg := range []string{
		"upstream returned HTTP 429: too many requests",
		`{"error":{"code":429,"message":"Resource exhausted"}}`,
		"status:429",
		"status=429",
		"error (429)",
		"rate_limit_exceeded",
		"RESOURCE_EXHAUSTED",
	} {
		if !isRateLimit429ProbeError(msg) {
			t.Fatalf("expected isRateLimit429ProbeError(%q) to be true", msg)
		}
	}

	// 1b. pickProviderTestCandidates skips non-chat and disabled models instead of falling back to them.
	nonChatOnly := &config.ProviderConfig{
		Name:   "non-chat-only",
		Models: []string{"whisper-large-v3", "nvidia/nvclip", "disabled-chat"},
		ModelStatus: map[string]config.ModelHealth{
			"disabled-chat": {Available: true, Disabled: true},
		},
	}
	if cands := pickProviderTestCandidates(nonChatOnly, 5); len(cands) != 0 {
		t.Fatalf("expected no chat test candidates when only non-chat/disabled models exist, got %v", cands)
	}

	// 1c. pickProviderTestCandidates ranks fastest proven-healthy models first and demotes failed models last.
	mixedHealth := &config.ProviderConfig{
		Name:   "mixed-health",
		Models: []string{"failed-first", "slow-ok", "untested", "fast-ok"},
		ModelStatus: map[string]config.ModelHealth{
			"failed-first": {Available: false, LatencyMs: 5000, Error: "EOF", UpdatedAt: 1700000001},
			"slow-ok":      {Available: true, LatencyMs: 3380, UpdatedAt: 1700000001},
			"fast-ok":      {Available: true, LatencyMs: 814, UpdatedAt: 1700000001},
		},
	}
	gotMixed := pickProviderTestCandidates(mixedHealth, 4)
	wantMixed := []string{"fast-ok", "slow-ok", "untested", "failed-first"}
	if strings.Join(gotMixed, ",") != strings.Join(wantMixed, ",") {
		t.Fatalf("pickProviderTestCandidates order = %v, want %v", gotMixed, wantMixed)
	}

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	var sawAuthHeaderOnModels bool
	client := &http.Client{
		Transport: responseTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "127.0.0.1:11434" {
				if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/models") {
					if req.Header.Get("Authorization") != "" {
						sawAuthHeaderOnModels = true
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"qwen2.5-coder:7b"}]}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
				}, nil
			}
			// Healthy remote provider hitting transient 429.
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Too many requests"}}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"local-ollama", "healthy-groq"},
		Providers: []config.ProviderConfig{
			{
				Name:    "local-ollama",
				Type:    "openai_chat",
				BaseURL: "http://127.0.0.1:11434/v1",
				APIKey:  "",
				Models:  nil,
			},
			{
				Name:    "healthy-groq",
				Type:    "openai_chat",
				BaseURL: "https://api.groq.com/openai/v1",
				APIKey:  "gsk-test",
				Models:  []string{"llama-3.3-70b-versatile"},
				ModelStatus: map[string]config.ModelHealth{
					"llama-3.3-70b-versatile": {Available: true, LatencyMs: 80, UpdatedAt: 1700000100},
				},
			},
		},
	}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), metricsMgr, client, registry, "")

	// 2. Local no-auth provider with 0 models auto-fetches /models without API key and succeeds.
	wLocal := httptest.NewRecorder()
	s.handleAPIProviderTest(wLocal, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"local-ollama"}`)))
	if wLocal.Code != http.StatusOK || !strings.Contains(wLocal.Body.String(), `"status":"healthy"`) || !strings.Contains(wLocal.Body.String(), `"models_refreshed":true`) {
		t.Fatalf("expected local no-auth provider auto-fetch test to succeed, got %d: %s", wLocal.Code, wLocal.Body.String())
	}
	if sawAuthHeaderOnModels {
		t.Fatalf("expected no Authorization header on local no-auth /models fetch")
	}

	// 3. Transient 429 on an already-healthy provider must not degrade provider-level metrics health.
	metricsMgr.RecordProbeStatus("healthy-groq", 80*time.Millisecond, nil)
	w429 := httptest.NewRecorder()
	s.handleAPIProviderTest(w429, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"healthy-groq"}`)))
	if w429.Code != http.StatusOK {
		t.Fatalf("expected 200 OK wrapper on 429 provider test, got %d: %s", w429.Code, w429.Body.String())
	}
	for _, ph := range metricsMgr.GetDashboardData(s.GetConfig()).Providers {
		if ph.Name == "healthy-groq" && ph.Status != "healthy" {
			t.Fatalf("expected transient 429 on already-healthy provider to keep metrics healthy, got %+v", ph)
		}
	}
}

func TestSortModelsSmartRanksCurrentModels(t *testing.T) {
	gotGemini := sortModelsSmart([]string{"gemini-4-argon", "gemini-4-hydrogen", "gemini-4-neon", "gemini-helium"})
	wantGemini := []string{"gemini-helium", "gemini-4-neon", "gemini-4-hydrogen", "gemini-4-argon"}
	for i := range wantGemini {
		if gotGemini[i] != wantGemini[i] {
			t.Fatalf("gemini order = %v, want %v", gotGemini, wantGemini)
		}
	}
	gotDS := sortModelsSmart([]string{"deepseek-chat", "deepseek-reasoner", "deepseek-flash", "deepseek-v4-pro"})
	wantDS := []string{"deepseek-v4-pro", "deepseek-flash", "deepseek-reasoner", "deepseek-chat"}
	for i := range wantDS {
		if gotDS[i] != wantDS[i] {
			t.Fatalf("deepseek order = %v, want %v", gotDS, wantDS)
		}
	}
}

func TestRecordProviderModelProbeAutoReenablesFailedDisabledModelOnly(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{
				Name:    "p1",
				Type:    "openai_chat",
				BaseURL: "https://p1.example/v1",
				APIKey:  "sk-test",
				Models:  []string{"auto-disabled", "manual-healthy", "manual-untested"},
				ModelStatus: map[string]config.ModelHealth{
					"auto-disabled":   {Available: false, Disabled: true, Error: "Upstream returned empty response (HTTP 200 with no content)", UpdatedAt: 100},
					"manual-healthy":  {Available: true, Disabled: true, UpdatedAt: 100},
					"manual-untested": {Available: false, Disabled: true, UpdatedAt: 100},
				},
			},
		},
	}
	s := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, metricsMgr, adapter.NewRegistry()), metricsMgr, http.DefaultClient, adapter.NewRegistry(), "")

	s.recordProviderModelProbe("p1", "auto-disabled", true, 120, "", false)
	s.recordProviderModelProbe("p1", "manual-healthy", true, 90, "", false)
	s.recordProviderModelProbe("p1", "manual-untested", true, 95, "", false)

	ms := s.GetConfig().Providers[0].ModelStatus
	if !ms["auto-disabled"].Available || ms["auto-disabled"].Disabled {
		t.Fatalf("expected failed auto-disabled model to re-enable on healthy probe, got %+v", ms["auto-disabled"])
	}
	if !ms["manual-healthy"].Disabled {
		t.Fatalf("expected manually disabled healthy model to stay disabled, got %+v", ms["manual-healthy"])
	}
	if !ms["manual-untested"].Disabled {
		t.Fatalf("expected manually disabled untested model to stay disabled, got %+v", ms["manual-untested"])
	}
}

func TestProtocolCheckReportsExecutedModelOnFallback(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer metricsMgr.Close()

	autoFallback := true
	cfg := &config.Config{
		DBPath:          dbPath,
		AutoFallback:    &autoFallback,
		ActiveProviders: []string{"fb"},
		Providers: []config.ProviderConfig{
			{
				Name:    "fb",
				Type:    "openai_chat",
				BaseURL: "https://fb.example/v1",
				APIKey:  "sk-fb",
				Models:  []string{"fallback-real-model"},
				ModelStatus: map[string]config.ModelHealth{
					"fallback-real-model": {Available: true, UpdatedAt: 100},
				},
			},
		},
	}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"id":"c1","object":"chat.completion","model":"fallback-real-model","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), metricsMgr, client, registry, "")

	for _, proto := range []string{"openai_chat", "openai_responses", "anthropic_messages", "gemini_native"} {
		w := httptest.NewRecorder()
		s.handleAPIGatewayProtocolCheck(w, httptest.NewRequest("POST", "/api/gateway/protocol-check", strings.NewReader(`{"model":"missing-model","protocol":"`+proto+`"}`)))
		if w.Code != http.StatusOK {
			t.Fatalf("%s expected 200, got %d: %s", proto, w.Code, w.Body.String())
		}
		var resp protocolCheckResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s decode: %v", proto, err)
		}
		if len(resp.Results) != 1 || !resp.Results[0].OK {
			t.Fatalf("%s expected ok result, got %+v", proto, resp)
		}
		if resp.Results[0].ResolvedModel != "fallback-real-model" {
			t.Fatalf("%s expected resolved_model=fallback-real-model on fallback, got %+v", proto, resp.Results[0])
		}
		if resp.Results[0].Provider != "fb" {
			t.Fatalf("%s expected provider=fb, got %+v", proto, resp.Results[0])
		}
	}
}

func TestFetchModelsFiltersProprietarySupportedEndpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object": "list",
			"data": [
				{"id": "qwen/qwen4-35b-a3b"},
				{"id": "nvidia/nemotron-3.5-decision-8b", "supported_endpoints": ["/v1/decisions", "/v1/systemone"]},
				{"id": "perplexity-ai/pplx-decider-v1.3", "supported_endpoints": ["/v1/decisions"]},
				{"id": "vendor/systemone-only", "supported_endpoints": ["/v1/systemone"]},
				{"id": "vendor/error-messages-only", "supported_endpoints": ["/v1/error-messages"]},
				{"id": "vendor/messages-count-only", "supported_endpoints": ["/v1/messages-count"]},
				{"id": "z-ai/glm-5.3-flash", "supported_endpoints": ["/v1/chat/completions"]},
				{"id": "openai/bare-responses", "supported_endpoints": ["responses"]},
				{"id": "anthropic/bare-messages", "supported_endpoints": ["messages"]}
			]
		}`))
	}))
	defer srv.Close()

	cfg := &config.Config{}
	s := NewServer(cfg, router.NewRouter(cfg, srv.Client(), nil, adapter.NewRegistry()), nil, srv.Client(), adapter.NewRegistry(), "")
	w := httptest.NewRecorder()
	s.handleAPIFetchModels(w, httptest.NewRequest(http.MethodPost, "/api/providers/fetch-models", strings.NewReader(`{"type":"nvidia","base_url":"`+srv.URL+`/v1","api_key":"nv-test-dummy"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("handleAPIFetchModels failed: code=%d body=%s", w.Code, w.Body.String())
	}
	var got struct {
		Models []string `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"qwen/qwen4-35b-a3b", "nvidia/nemotron-3.5-decision-8b", "perplexity-ai/pplx-decider-v1.3", "z-ai/glm-5.3-flash", "openai/bare-responses", "anthropic/bare-messages"}
	if len(got.Models) != len(want) {
		t.Fatalf("expected %v, got %v", want, got.Models)
	}
	for i := range want {
		if got.Models[i] != want[i] {
			t.Fatalf("expected %v, got %v", want, got.Models)
		}
	}
}

func TestV1ModelsExcludesLegacyVerifiedModalityOther(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"cf"},
		Providers: []config.ProviderConfig{
			{
				Name:   "cf",
				Type:   "openai_compatible",
				APIKey: "cf-key",
				Models: []string{"@cf/meta/llama-3.3-70b-instruct-fp8-fast", "@cf/meta/llama-guard-3-8b"},
				ModelStatus: map[string]config.ModelHealth{
					"@cf/meta/llama-3.3-70b-instruct-fp8-fast": {Available: true, LatencyMs: 120},
					"@cf/meta/llama-guard-3-8b":                {Available: true, LatencyMs: 90},
				},
			},
		},
	}
	s := NewServer(cfg, router.NewRouter(cfg, nil, nil, adapter.NewRegistry()), nil, nil, adapter.NewRegistry(), "")

	wV1 := httptest.NewRecorder()
	s.handleModels(wV1, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if wV1.Code != http.StatusOK {
		t.Fatalf("/v1/models failed: %d %s", wV1.Code, wV1.Body.String())
	}
	if strings.Contains(wV1.Body.String(), "@cf/meta/llama-guard-3-8b") {
		t.Fatalf("expected /v1/models to hide ModalityOther model even if previously verified, got %s", wV1.Body.String())
	}
	if !strings.Contains(wV1.Body.String(), "@cf/meta/llama-3.3-70b-instruct-fp8-fast") {
		t.Fatalf("expected /v1/models to keep verified chat model, got %s", wV1.Body.String())
	}

	wDash := httptest.NewRecorder()
	s.handleModels(wDash, httptest.NewRequest(http.MethodGet, "/api/models?all=true", nil))
	if wDash.Code != http.StatusOK || !strings.Contains(wDash.Body.String(), "@cf/meta/llama-guard-3-8b") {
		t.Fatalf("expected /api/models?all=true to retain ModalityOther model for dashboard visibility, code=%d", wDash.Code)
	}
}

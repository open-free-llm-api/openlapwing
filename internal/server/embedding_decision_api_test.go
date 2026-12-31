package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestEmbeddingsAndDecisionsEndpointsFailoverGeminiNativeAndMCP(t *testing.T) {
	// Mock primary OpenAI provider (returns 429 on embeddings, serves gpt-6-luna decisions)
	oaiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/embeddings":
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
		case "/v1/decisions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"model": "gpt-6-luna",
				"answers": {
					"is_defect": {"type": "predicate", "probability": 0.91}
				},
				"usage": {"input_tokens": 33, "output_tokens": 0}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer oaiUpstream.Close()

	// Mock secondary Google AI Studio provider (serves gemini-embedding-2 & gemini-decision-2)
	gemUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, ":embedContent"):
			_, _ = w.Write([]byte(`{"embedding":{"values":[0.25,0.75,-0.5]},"usageMetadata":{"promptTokenCount":11,"totalTokenCount":11}}`))
		case strings.HasSuffix(r.URL.Path, ":batchEmbedContents"):
			_, _ = w.Write([]byte(`{"embeddings":[{"values":[0.1,0.2]},{"values":[0.3,0.4]}]}`))
		case r.URL.Path == "/v1beta/decisions":
			_, _ = w.Write([]byte(`{
				"answers": {
					"is_defect": {"type": "noul", "noul": 0.96, "confidence": 0.96},
					"dept": {"type": "choice", "choice": "hardware", "probabilities": {"hardware": 0.9, "billing": 0.1}, "confidence": 0.9}
				},
				"usage": {"total_input_tokens": 45, "total_output_tokens": 0, "total_tokens": 45}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gemUpstream.Close()

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gateway.db")
	mStore, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mStore.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		APIKey:          "gw-secret-key",
		ActiveProviders: []string{"oai-primary", "gem-backup"},
		Providers: []config.ProviderConfig{
			{
				Name:    "oai-primary",
				Type:    "openai_chat",
				BaseURL: oaiUpstream.URL + "/v1",
				APIKey:  "sk-oai",
				Models:  []string{"text-embedding-3-small", "gpt-6-luna"},
				ModelStatus: map[string]config.ModelHealth{
					"gpt-6-luna": {Available: true, LatencyMs: 50},
				},
			},
			{
				Name:    "gem-backup",
				Type:    "google_ai_studio",
				BaseURL: gemUpstream.URL,
				APIKey:  "gem-key",
				Models:  []string{"gemini-embedding-2", "gemini-decision-2"},
			},
		},
	}
	reg := adapter.NewRegistry()
	rt := router.NewRouter(cfg, gemUpstream.Client(), mStore, reg)
	srv := NewServer(cfg, rt, nil, gemUpstream.Client(), reg, "")
	srv.AttachMetrics(mStore)
	mux := srv.Routes()

	// 1. Auth guard on /v1/embeddings and /v1/decisions when gateway API key is configured
	wUnauth := httptest.NewRecorder()
	mux.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"auto","input":"hi"}`)))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without gateway key, got %d", wUnauth.Code)
	}

	// 2. POST /v1/embeddings with model="auto" fails over from 429 oai-primary -> gem-backup (gemini-embedding-2)
	reqEmb := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"auto","input":"semantic search"}`))
	reqEmb.Header.Set("Authorization", "Bearer gw-secret-key")
	wEmb := httptest.NewRecorder()
	mux.ServeHTTP(wEmb, reqEmb)
	if wEmb.Code != http.StatusOK {
		t.Fatalf("POST /v1/embeddings failed: %d %s", wEmb.Code, wEmb.Body.String())
	}
	if wEmb.Header().Get("X-Provider") != "gem-backup" || wEmb.Header().Get("X-Gateway-Model") != "gemini-embedding-2" {
		t.Fatalf("expected failover headers gem-backup / gemini-embedding-2, got provider=%q model=%q", wEmb.Header().Get("X-Provider"), wEmb.Header().Get("X-Gateway-Model"))
	}
	var embResp struct {
		Data         []struct{ Embedding []float64 `json:"embedding"` } `json:"data"`
		FailoverUsed bool                                               `json:"failover_used"`
	}
	if err := json.Unmarshal(wEmb.Body.Bytes(), &embResp); err != nil || !embResp.FailoverUsed || len(embResp.Data) != 1 || len(embResp.Data[0].Embedding) != 3 {
		t.Fatalf("unexpected embeddings response: err=%v resp=%+v body=%s", err, embResp, wEmb.Body.String())
	}

	// 3. Google GenAI SDK native POST /v1/models/gemini-embedding-2:batchEmbedContents
	reqBatchGem := httptest.NewRequest(http.MethodPost, "/v1/models/gemini-embedding-2:batchEmbedContents", strings.NewReader(`{
		"requests": [
			{"model":"models/gemini-embedding-2","content":{"parts":[{"text":"first"}]}},
			{"model":"models/gemini-embedding-2","content":{"parts":[{"text":"second"}]}}
		]
	}`))
	reqBatchGem.Header.Set("x-goog-api-key", "gw-secret-key")
	wBatchGem := httptest.NewRecorder()
	mux.ServeHTTP(wBatchGem, reqBatchGem)
	if wBatchGem.Code != http.StatusOK || !strings.Contains(wBatchGem.Body.String(), `"embeddings"`) {
		t.Fatalf("Gemini batchEmbedContents failed: %d %s", wBatchGem.Code, wBatchGem.Body.String())
	}

	// 3b. Google GenAI SDK native single POST /v1beta/models/gemini-embedding-2:embedContent (multimodal inlineData + dimensions)
	reqSingleGem := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-embedding-2:embedContent", strings.NewReader(`{
		"content": {
			"parts": [
				{"text": "describe icon"},
				{"inlineData": {"mimeType": "image/png", "data": "AAAA"}}
			]
		},
		"embedContentConfig": {"outputDimensionality": 768, "taskType": "RETRIEVAL_QUERY", "title": "doc"}
	}`))
	reqSingleGem.Header.Set("x-goog-api-key", "gw-secret-key")
	wSingleGem := httptest.NewRecorder()
	mux.ServeHTTP(wSingleGem, reqSingleGem)
	if wSingleGem.Code != http.StatusOK || !strings.Contains(wSingleGem.Body.String(), `"embedding"`) {
		t.Fatalf("Gemini single embedContent failed: %d %s", wSingleGem.Code, wSingleGem.Body.String())
	}

	// 3b2. Error branches on Gemini embedContent (405 GET, 400 invalid JSON, 400 empty content)
	reqGemGet := httptest.NewRequest(http.MethodGet, "/v1beta/models/gemini-embedding-2:embedContent", nil)
	reqGemGet.Header.Set("x-goog-api-key", "gw-secret-key")
	wGemGet := httptest.NewRecorder()
	mux.ServeHTTP(wGemGet, reqGemGet)
	if wGemGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET :embedContent, got %d", wGemGet.Code)
	}
	for _, badBody := range []string{`{bad`, `{}`} {
		reqBadGem := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-embedding-2:embedContent", strings.NewReader(badBody))
		reqBadGem.Header.Set("x-goog-api-key", "gw-secret-key")
		wBadGem := httptest.NewRecorder()
		mux.ServeHTTP(wBadGem, reqBadGem)
		if wBadGem.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on bad :embedContent payload %q, got %d", badBody, wBadGem.Code)
		}
	}
	reqBadBatch := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-embedding-2:batchEmbedContents", strings.NewReader(`{"requests":[{}]}`))
	reqBadBatch.Header.Set("x-goog-api-key", "gw-secret-key")
	wBadBatch := httptest.NewRecorder()
	mux.ServeHTTP(wBadBatch, reqBadBatch)
	if wBadBatch.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty content.parts in :batchEmbedContents, got %d", wBadBatch.Code)
	}

	// 3c. Playground localhost aliases (/api/playground/embeddings & /api/playground/decisions) & /api/routes media_pools
	reqPgEmb := httptest.NewRequest(http.MethodPost, "/api/playground/embeddings", strings.NewReader(`{"model":"gemini-embedding-2","input":"playground test"}`))
	reqPgEmb.RemoteAddr = "127.0.0.1:50000"
	wPgEmb := httptest.NewRecorder()
	mux.ServeHTTP(wPgEmb, reqPgEmb)
	if wPgEmb.Code != http.StatusOK {
		t.Fatalf("/api/playground/embeddings failed: %d %s", wPgEmb.Code, wPgEmb.Body.String())
	}
	reqPgDec := httptest.NewRequest(http.MethodPost, "/api/playground/decisions", strings.NewReader(`{"model":"gemini-decision-2","input":"playground dec","questions":{"is_defect":{"type":"noul","instructions":"Defect?"}}}`))
	reqPgDec.RemoteAddr = "127.0.0.1:50000"
	wPgDec := httptest.NewRecorder()
	mux.ServeHTTP(wPgDec, reqPgDec)
	if wPgDec.Code != http.StatusOK {
		t.Fatalf("/api/playground/decisions failed: %d %s", wPgDec.Code, wPgDec.Body.String())
	}

	reqRoutes := httptest.NewRequest(http.MethodGet, "/api/routes", nil)
	reqRoutes.RemoteAddr = "127.0.0.1:50000"
	wRoutes := httptest.NewRecorder()
	mux.ServeHTTP(wRoutes, reqRoutes)
	if wRoutes.Code != http.StatusOK || !strings.Contains(wRoutes.Body.String(), `"/v1/embeddings"`) || !strings.Contains(wRoutes.Body.String(), `"/v1/decisions"`) {
		t.Fatalf("expected /api/routes media_pools to include /v1/embeddings and /v1/decisions, got %d %s", wRoutes.Code, wRoutes.Body.String())
	}

	// 4. OpenAI-style POST /v1/decisions (array questions with "predicate") cross-translated to Gemini gemini-decision-2
	reqDecOAI := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(`{
		"model": "gemini-decision-2",
		"input": "Audio cuts out on left earcup.",
		"questions": [
			{"name": "is_defect", "type": "predicate", "instructions": "Hardware defect?"},
			{"name": "dept", "type": "choice", "instructions": "Department?", "choices": [{"value":"hardware"},{"value":"billing"}]}
		]
	}`))
	reqDecOAI.Header.Set("Authorization", "Bearer gw-secret-key")
	wDecOAI := httptest.NewRecorder()
	mux.ServeHTTP(wDecOAI, reqDecOAI)
	if wDecOAI.Code != http.StatusOK {
		t.Fatalf("POST /v1/decisions failed: %d %s", wDecOAI.Code, wDecOAI.Body.String())
	}
	if !strings.Contains(wDecOAI.Body.String(), `"type":"predicate"`) || !strings.Contains(wDecOAI.Body.String(), `"choice":"hardware"`) {
		t.Fatalf("expected OpenAI predicate type echoed with Gemini choice answer, got %s", wDecOAI.Body.String())
	}

	// 5. Gemini-native POST /v1beta/decisions routed to dual-mode OpenAI gpt-6-luna (keeping gpt-6-luna in ModalityChat!)
	reqDecGem := httptest.NewRequest(http.MethodPost, "/v1beta/decisions", strings.NewReader(`{
		"model": "gpt-6-luna",
		"input": "Screen arrived shattered.",
		"questions": {
			"is_defect": {"type": "noul", "instructions": "Damaged?"}
		}
	}`))
	reqDecGem.Header.Set("x-goog-api-key", "gw-secret-key")
	wDecGem := httptest.NewRecorder()
	mux.ServeHTTP(wDecGem, reqDecGem)
	if wDecGem.Code != http.StatusOK || !strings.Contains(wDecGem.Body.String(), `"noul":0.91`) {
		t.Fatalf("POST /v1beta/decisions -> gpt-6-luna failed: %d %s", wDecGem.Code, wDecGem.Body.String())
	}

	// 5b. Gemini-native POST /v1beta/decisions returning choice & score answers + X-Target-Provider / X-No-Fallback headers
	reqDecGemFull := httptest.NewRequest(http.MethodPost, "/v1beta/decisions", strings.NewReader(`{
		"model": "gemini-decision-2",
		"input": "Audio cuts out.",
		"questions": {
			"is_defect": {"type": "noul", "instructions": "Defect?"},
			"dept": {"type": "choice", "instructions": "Dept?", "criteria": {"hardware": "", "billing": ""}}
		}
	}`))
	reqDecGemFull.Header.Set("x-goog-api-key", "gw-secret-key")
	reqDecGemFull.Header.Set("X-Target-Provider", "gem-backup")
	reqDecGemFull.Header.Set("X-No-Fallback", "true")
	wDecGemFull := httptest.NewRecorder()
	mux.ServeHTTP(wDecGemFull, reqDecGemFull)
	if wDecGemFull.Code != http.StatusOK || !strings.Contains(wDecGemFull.Body.String(), `"choice":"hardware"`) {
		t.Fatalf("POST /v1beta/decisions choice failed: %d %s", wDecGemFull.Code, wDecGemFull.Body.String())
	}

	// 5c. Method not allowed (405), invalid JSON (400), no-fallback 429 error, and paused gateway (503)
	for _, ep := range []string{"/v1/embeddings", "/v1/decisions", "/v1beta/decisions"} {
		wGet := httptest.NewRecorder()
		mux.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, ep, nil))
		if wGet.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s expected 405, got %d", ep, wGet.Code)
		}

		reqBad := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{bad-json`))
		reqBad.Header.Set("Authorization", "Bearer gw-secret-key")
		reqBad.Header.Set("x-goog-api-key", "gw-secret-key")
		wBad := httptest.NewRecorder()
		mux.ServeHTTP(wBad, reqBad)
		if wBad.Code != http.StatusBadRequest {
			t.Fatalf("POST %s invalid JSON expected 400, got %d", ep, wBad.Code)
		}
	}

	// Forced 429 error on embeddings when X-Target-Provider=oai-primary + X-No-Fallback=true
	reqEmbErr := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"text-embedding-3-small","input":"fail"}`))
	reqEmbErr.Header.Set("Authorization", "Bearer gw-secret-key")
	reqEmbErr.Header.Set("X-Target-Provider", "oai-primary")
	reqEmbErr.Header.Set("X-No-Fallback", "1")
	wEmbErr := httptest.NewRecorder()
	mux.ServeHTTP(wEmbErr, reqEmbErr)
	if wEmbErr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 from pinned failing provider, got %d %s", wEmbErr.Code, wEmbErr.Body.String())
	}

	// Gateway paused state (503) across embeddings & decisions
	srv.mu.Lock()
	srv.paused = true
	srv.mu.Unlock()
	for _, ep := range []string{"/v1/embeddings", "/v1/decisions", "/v1beta/decisions"} {
		reqPaused := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{"model":"auto","input":"hi"}`))
		reqPaused.Header.Set("Authorization", "Bearer gw-secret-key")
		reqPaused.Header.Set("x-goog-api-key", "gw-secret-key")
		wPaused := httptest.NewRecorder()
		mux.ServeHTTP(wPaused, reqPaused)
		if wPaused.Code != http.StatusServiceUnavailable {
			t.Fatalf("paused POST %s expected 503, got %d", ep, wPaused.Code)
		}
	}
	srv.mu.Lock()
	srv.paused = false
	srv.mu.Unlock()

	// 6. Verify /v1/models exposes gemini-embedding-2, gemini-decision-2, and gpt-6-luna with exact modalities
	reqModels := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	reqModels.Header.Set("Authorization", "Bearer gw-secret-key")
	wModels := httptest.NewRecorder()
	mux.ServeHTTP(wModels, reqModels)
	if wModels.Code != http.StatusOK {
		t.Fatalf("GET /v1/models failed: %d", wModels.Code)
	}
	modelsBody := wModels.Body.String()
	for _, wantSub := range []string{`"gemini-embedding-2"`, `"gemini-decision-2"`, `"gpt-6-luna"`, `"embedding"`, `"decision"`} {
		if !strings.Contains(modelsBody, wantSub) {
			t.Fatalf("expected /v1/models to contain %s, got %s", wantSub, modelsBody)
		}
	}

	// 7. Verify MCP tools/call for list_models (including dual-mode gpt-6-luna under decision),
	// batch create_embeddings (cosine_similarity + return_vectors), and evaluate_decisions over /mcp & /api/mcp/rpc
	for _, rpcCase := range []struct {
		endpoint string
		auth     bool
		payload  string
		mustHave []string
	}{
		{
			endpoint: "/api/mcp/rpc",
			payload:  `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_embeddings","arguments":{"inputs":["test vector a","test vector b"],"model":"gemini-embedding-2","return_vectors":true}}}`,
			mustHave: []string{`"cosine_similarity"`, `"embeddings"`, `"count":2`},
		},
		{
			endpoint: "/mcp",
			auth:     true,
			payload:  `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"evaluate_decisions","arguments":{"input":"broken item","model":"gemini-decision-2","questions":{"is_defect":{"type":"noul","instructions":"Defective?"}}}}}`,
			mustHave: []string{`"is_defect"`, `"gemini-decision-2"`},
		},
		{
			endpoint: "/mcp",
			auth:     true,
			payload:  `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_models","arguments":{"modality":"decision"}}}`,
			mustHave: []string{`"gemini-decision-2"`, `"gpt-6-luna"`},
		},
		{
			endpoint: "/mcp",
			auth:     true,
			payload:  `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_models","arguments":{"modality":"embedding"}}}`,
			mustHave: []string{`"gemini-embedding-2"`, `"text-embedding-3-small"`},
		},
	} {
		reqMCP := httptest.NewRequest(http.MethodPost, rpcCase.endpoint, bytes.NewBufferString(rpcCase.payload))
		reqMCP.RemoteAddr = "127.0.0.1:54321"
		if rpcCase.auth {
			reqMCP.Header.Set("Authorization", "Bearer gw-secret-key")
		}
		wMCP := httptest.NewRecorder()
		mux.ServeHTTP(wMCP, reqMCP)
		if wMCP.Code != http.StatusOK || strings.Contains(wMCP.Body.String(), `"isError":true`) {
			t.Fatalf("MCP tool call on %s failed (%d): %s", rpcCase.endpoint, wMCP.Code, wMCP.Body.String())
		}
		for _, want := range rpcCase.mustHave {
			if !strings.Contains(wMCP.Body.String(), want) {
				t.Fatalf("expected MCP response on %s to contain %s, got: %s", rpcCase.endpoint, want, wMCP.Body.String())
			}
		}
	}

	// 8. Verify multi-agent HTTP entrypoint aliases (/embeddings, /v1beta/openai/embeddings, /decisions, /v1beta/openai/decisions)
	for _, ep := range []string{"/embeddings", "/v1beta/openai/embeddings"} {
		reqAlias := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{"model":"gemini-embedding-2","input":"agent alias"}`))
		reqAlias.Header.Set("Authorization", "Bearer gw-secret-key")
		wAlias := httptest.NewRecorder()
		mux.ServeHTTP(wAlias, reqAlias)
		if wAlias.Code != http.StatusOK || !strings.Contains(wAlias.Body.String(), `"embedding"`) {
			t.Fatalf("POST %s failed (%d): %s", ep, wAlias.Code, wAlias.Body.String())
		}
	}
	for _, ep := range []string{"/decisions", "/v1beta/openai/decisions"} {
		reqAlias := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{"model":"gemini-decision-2","input":"agent alias","questions":{"is_defect":{"type":"noul","instructions":"Defect?"}}}`))
		reqAlias.Header.Set("Authorization", "Bearer gw-secret-key")
		wAlias := httptest.NewRecorder()
		mux.ServeHTTP(wAlias, reqAlias)
		if wAlias.Code != http.StatusOK || !strings.Contains(wAlias.Body.String(), `"is_defect"`) {
			t.Fatalf("POST %s failed (%d): %s", ep, wAlias.Code, wAlias.Body.String())
		}
	}
}

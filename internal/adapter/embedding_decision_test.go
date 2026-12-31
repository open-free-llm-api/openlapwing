package adapter

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestOpenAIAndNvidiaAndCloudflareEmbeddingsAdapter(t *testing.T) {
	ctx := context.Background()
	adp := &OpenAIMediaAdapter{}

	// 1. NVIDIA NIM asymmetric nv-embedqa injects input_type="passage" for RETRIEVAL_DOCUMENT
	// and input_type="query" by default.
	var seenNvidiaBodies []map[string]interface{}
	nvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]interface{}
		_ = json.Unmarshal(b, &m)
		seenNvidiaBodies = append(seenNvidiaBodies, m)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","model":"nvidia/nv-embedqa-e5-v5","data":[{"object":"embedding","index":0,"embedding":[0.6,0.8]}],"usage":{"prompt_tokens":5,"total_tokens":5}}`))
	}))
	defer nvSrv.Close()

	nvProv := config.ProviderConfig{
		Name:    "nvidia-nim",
		Type:    "nvidia",
		BaseURL: nvSrv.URL + "/v1",
		APIKey:  "nvapi-test",
	}
	resDefault, err := adp.GenerateEmbeddings(ctx, nvSrv.Client(), nvProv, "nvidia/nv-embedqa-e5-v5", model.EmbeddingRequest{
		Inputs:         []string{"what is lapwing?"},
		EncodingFormat: "base64",
	})
	if err != nil {
		t.Fatalf("NVIDIA default query embedding failed: %v", err)
	}
	if len(resDefault.Data) != 1 || resDefault.Data[0].EmbeddingBase64 == "" {
		t.Fatalf("expected base64 encoded embedding output, got %+v", resDefault.Data)
	}
	if seenNvidiaBodies[0]["input_type"] != "query" {
		t.Fatalf("expected NVIDIA default input_type=query, got %+v", seenNvidiaBodies[0])
	}

	_, err = adp.GenerateEmbeddings(ctx, nvSrv.Client(), nvProv, "nvidia/nv-embedqa-e5-v5", model.EmbeddingRequest{
		Inputs:   []string{"document passage"},
		TaskType: "RETRIEVAL_DOCUMENT",
	})
	if err != nil || seenNvidiaBodies[1]["input_type"] != "passage" {
		t.Fatalf("expected RETRIEVAL_DOCUMENT -> input_type=passage, got err=%v body=%+v", err, seenNvidiaBodies[1])
	}

	// 2. Cloudflare Workers AI result.data fallback & Volcengine single-object data fallback
	cfMode := true
	altSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if cfMode {
			_, _ = w.Write([]byte(`{"success":true,"result":{"shape":[1,3],"data":[[0.1,0.2,0.3]]}}`))
		} else {
			_, _ = w.Write([]byte(`{"id":"ark-1","model":"doubao-embedding-vision","data":{"embedding":[0.4,0.5]},"usage":{"prompt_tokens":12,"total_tokens":12}}`))
		}
	}))
	defer altSrv.Close()

	cfProv := config.ProviderConfig{Name: "cf", Type: "openai_compatible", BaseURL: altSrv.URL + "/v1", APIKey: "cf-test"}
	cfRes, err := adp.GenerateEmbeddings(ctx, altSrv.Client(), cfProv, "@cf/baai/bge-m3", model.EmbeddingRequest{Inputs: []string{"hi"}})
	if err != nil || len(cfRes.Data) != 1 || len(cfRes.Data[0].Embedding) != 3 {
		t.Fatalf("Cloudflare fallback parse failed: err=%v res=%+v", err, cfRes)
	}

	cfMode = false
	arkRes, err := adp.GenerateEmbeddings(ctx, altSrv.Client(), cfProv, "doubao-embedding-vision", model.EmbeddingRequest{
		MultimodalParts: []model.EmbeddingInputPart{
			{Type: "text", Text: "bird"},
			{Type: "image", MimeType: "image/png", DataB64: "AAAA"},
		},
	})
	if err != nil || len(arkRes.Data) != 1 || len(arkRes.Data[0].Embedding) != 2 {
		t.Fatalf("single-object multimodal data parse failed: err=%v res=%+v", err, arkRes)
	}

	// Volcengine Ark doubao-embedding-vision-* with multi-string PURE TEXT batch + Mistral/Voyage/Cohere dialects
	var arkCalls int
	arkClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			arkCalls++
			if r.URL.Path != "/api/v3/embeddings/multimodal" {
				t.Fatalf("expected Volcengine Ark vision model pure-text call to hit /api/v3/embeddings/multimodal, got %s", r.URL.Path)
			}
			var body map[string]interface{}
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &body)
			inArr, ok := body["input"].([]interface{})
			if !ok || len(inArr) != 1 {
				t.Fatalf("expected structured single-item multimodal input array per call, got %+v", body["input"])
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"model":"doubao-embedding-vision-241215","data":{"object":"embedding","embedding":[0.6,0.8]},"usage":{"prompt_tokens":5,"total_tokens":5}}`)),
			}, nil
		}),
	}
	arkProv := config.ProviderConfig{
		Name:    "ark",
		Type:    "openai_compatible",
		BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
		APIKey:  "ark-key",
	}
	arkBatchRes, err := adp.GenerateEmbeddings(ctx, arkClient, arkProv, "doubao-embedding-vision-241215", model.EmbeddingRequest{
		Inputs: []string{"天很蓝", "海很深"},
	})
	if err != nil || arkCalls != 2 || len(arkBatchRes.Data) != 2 || arkBatchRes.Data[1].Index != 1 || arkBatchRes.Usage.PromptTokens != 10 {
		t.Fatalf("Volcengine Ark pure-text batch vision embedding failed: calls=%d err=%v res=%+v", arkCalls, err, arkBatchRes)
	}

	// Mistral & Voyage AI: dimensions -> output_dimension, user omitted, Voyage TaskType -> input_type & base64 conversion
	var dialectPayloads []map[string]interface{}
	dialectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		dialectPayloads = append(dialectPayloads, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","model":"m","data":[{"object":"embedding","index":0,"embedding":[0.25,-0.75]}],"usage":{"prompt_tokens":4,"total_tokens":4}}`))
	}))
	defer dialectSrv.Close()

	_, err = adp.GenerateEmbeddings(ctx, dialectSrv.Client(), config.ProviderConfig{
		Name: "mistral", Type: "mistral", BaseURL: dialectSrv.URL + "/v1", APIKey: "ms-key",
	}, "codestral-embed", model.EmbeddingRequest{Inputs: []string{"fn main()"}, Dimensions: 512, User: "u1"})
	if err != nil {
		t.Fatalf("Mistral GenerateEmbeddings failed: %v", err)
	}
	if dialectPayloads[0]["output_dimension"] != float64(512) || dialectPayloads[0]["dimensions"] != nil || dialectPayloads[0]["user"] != nil {
		t.Fatalf("expected Mistral output_dimension=512 without dimensions/user, got %+v", dialectPayloads[0])
	}

	voyRes, err := adp.GenerateEmbeddings(ctx, dialectSrv.Client(), config.ProviderConfig{
		Name: "voyage", Type: "openai_compatible", BaseURL: dialectSrv.URL + "/v1", APIKey: "pa-key",
	}, "voyage-4", model.EmbeddingRequest{
		Inputs:         []string{"contract clause"},
		Dimensions:     512,
		TaskType:       "RETRIEVAL_DOCUMENT",
		EncodingFormat: "base64",
		User:           "u1",
	})
	if err != nil || voyRes.Data[0].EmbeddingBase64 == "" {
		t.Fatalf("Voyage GenerateEmbeddings failed: err=%v res=%+v", err, voyRes)
	}
	if dialectPayloads[1]["output_dimension"] != float64(512) || dialectPayloads[1]["input_type"] != "document" || dialectPayloads[1]["encoding_format"] != nil {
		t.Fatalf("expected Voyage output_dimension=512 & input_type=document without encoding_format, got %+v", dialectPayloads[1])
	}

	// Voyage RETRIEVAL_QUERY -> input_type="query" + Type="voyage"
	if _, err := adp.GenerateEmbeddings(ctx, dialectSrv.Client(), config.ProviderConfig{
		Name: "voyage-q", Type: "voyage", BaseURL: dialectSrv.URL + "/v1", APIKey: "pa-key",
	}, "voyage-code-3", model.EmbeddingRequest{Inputs: []string{"find handler"}, TaskType: "RETRIEVAL_QUERY"}); err != nil {
		t.Fatalf("Voyage query GenerateEmbeddings failed: %v", err)
	}
	if dialectPayloads[2]["input_type"] != "query" {
		t.Fatalf("expected Voyage RETRIEVAL_QUERY -> input_type=query, got %+v", dialectPayloads[2])
	}

	// Cohere base URL automatic /compatibility/v1 rewrite + []string input serialization
	var coherePath string
	var cohereBody map[string]interface{}
	cohereClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			coherePath = r.URL.Path
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &cohereBody)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"object":"list","model":"embed-v4.0","data":[{"object":"embedding","index":0,"embedding":[0.1,0.9]}],"usage":{"prompt_tokens":3,"total_tokens":3}}`)),
			}, nil
		}),
	}
	cohereRes, err := adp.GenerateEmbeddings(ctx, cohereClient, config.ProviderConfig{
		Name: "cohere", Type: "cohere", BaseURL: "https://api.cohere.ai/v1", APIKey: "co-key",
	}, "embed-v4.0", model.EmbeddingRequest{Inputs: []string{"Hello world!"}})
	if err != nil || len(cohereRes.Data) != 1 || coherePath != "/compatibility/v1/embeddings" {
		t.Fatalf("Cohere GenerateEmbeddings failed: path=%q err=%v res=%+v", coherePath, err, cohereRes)
	}
	if _, isArr := cohereBody["input"].([]interface{}); !isArr {
		t.Fatalf("expected Cohere single input serialized as []string array, got %T (%+v)", cohereBody["input"], cohereBody["input"])
	}
}

func TestGeminiVertexPredictEmbeddingsAndVertexDecisionsEndpoint(t *testing.T) {
	ctx := context.Background()
	vAdp := &GeminiMediaAdapter{isVertex: true}

	var seenURLs []string
	mockClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenURLs = append(seenURLs, r.URL.Path)
			body := `{"predictions":[{"embeddings":{"values":[0.3,-0.7],"statistics":{"token_count":7}}}]}`
			if strings.HasSuffix(r.URL.Path, "/decisions") {
				body = `{"answers":{"q1":{"type":"noul","noul":0.88,"confidence":0.88}},"usage":{"total_input_tokens":14,"total_tokens":14}}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	vProv := config.ProviderConfig{
		Name:     "vertex-api-key",
		Type:     "gcp_vertex_ai",
		AuthType: "api_key",
		APIKey:   "vertex-express-key",
	}
	vEmb, err := vAdp.GenerateEmbeddings(ctx, mockClient, vProv, "text-embedding-005", model.EmbeddingRequest{
		Inputs:     []string{"hello vertex"},
		Dimensions: 768,
		TaskType:   "RETRIEVAL_QUERY",
		Title:      "doc",
	})
	if err != nil {
		t.Fatalf("Vertex predict embeddings failed: %v", err)
	}
	if len(vEmb.Data) != 1 || len(vEmb.Data[0].Embedding) != 2 || vEmb.Usage.PromptTokens != 7 {
		t.Fatalf("unexpected Vertex embedding output: %+v", vEmb)
	}

	// Multimodal Vertex embedding (multimodalembedding@001)
	vMMEmb, err := vAdp.GenerateEmbeddings(ctx, mockClient, vProv, "multimodalembedding", model.EmbeddingRequest{
		MultimodalParts: []model.EmbeddingInputPart{
			{Type: "text", Text: "cat"},
			{Type: "image", MimeType: "image/png", DataB64: "AAAA"},
		},
	})
	if err != nil || len(vMMEmb.Data) != 1 {
		t.Fatalf("Vertex multimodal predict failed: err=%v res=%+v", err, vMMEmb)
	}
	if _, err := vAdp.GenerateEmbeddings(ctx, mockClient, vProv, "text-embedding-005", model.EmbeddingRequest{}); err == nil {
		t.Fatal("expected Vertex predict empty input error")
	}

	// Vertex decisions endpoint resolution
	vDec, err := vAdp.EvaluateDecisions(ctx, mockClient, vProv, "gemini-decision-2", model.DecisionRequest{
		InputText: "test",
		Questions: []model.DecisionQuestion{{Name: "q1", Type: "noul", Instructions: "ok?"}},
	})
	if err != nil || len(vDec.Answers) != 1 {
		t.Fatalf("Vertex EvaluateDecisions failed: err=%v res=%+v", err, vDec)
	}
}

func TestGeminiEmbeddingsSingleBatchAndRedaction(t *testing.T) {
	ctx := context.Background()
	adp := &GeminiMediaAdapter{isVertex: false}

	var lastPath string
	var lastBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &lastBody)
		if strings.Contains(r.URL.Path, "fail-model") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"quota exceeded"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, ":batchEmbedContents") {
			_, _ = w.Write([]byte(`{"embeddings":[{"values":[0.1,0.2]},{"values":[0.3,0.4]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"embedding":{"values":[0.9,-0.1]},"usageMetadata":{"promptTokenCount":9,"totalTokenCount":9}}`))
	}))
	defer srv.Close()

	prov := config.ProviderConfig{
		Name:    "aistudio",
		Type:    "google_ai_studio",
		BaseURL: srv.URL,
		APIKey:  "AIzaSyDummyTestSecret123",
	}

	// Single multimodal :embedContent
	singleRes, err := adp.GenerateEmbeddings(ctx, srv.Client(), prov, "gemini-embedding-2", model.EmbeddingRequest{
		Dimensions: 768,
		MultimodalParts: []model.EmbeddingInputPart{
			{Type: "text", Text: "describe"},
			{Type: "image", ImageURL: "data:image/jpeg;base64,BBBB"},
		},
	})
	if err != nil {
		t.Fatalf("Gemini single embedContent failed: %v", err)
	}
	if !strings.HasSuffix(lastPath, "/v1beta/models/gemini-embedding-2:embedContent") {
		t.Fatalf("unexpected Gemini embedContent path: %s", lastPath)
	}
	if lastBody["outputDimensionality"] != float64(768) || len(singleRes.Data) != 1 || singleRes.Usage.PromptTokens != 9 {
		t.Fatalf("unexpected Gemini single result: body=%+v res=%+v", lastBody, singleRes)
	}

	// Multi-string :batchEmbedContents
	batchRes, err := adp.GenerateEmbeddings(ctx, srv.Client(), prov, "gemini-embedding-2", model.EmbeddingRequest{
		Inputs:     []string{"chunk 1", "chunk 2"},
		Dimensions: 1536,
	})
	if err != nil {
		t.Fatalf("Gemini batchEmbedContents failed: %v", err)
	}
	if !strings.HasSuffix(lastPath, "/v1beta/models/gemini-embedding-2:batchEmbedContents") || len(batchRes.Data) != 2 {
		t.Fatalf("unexpected Gemini batch result: path=%s res=%+v", lastPath, batchRes)
	}

	// Secret redaction check on error
	_, err = adp.GenerateEmbeddings(ctx, srv.Client(), prov, "fail-model", model.EmbeddingRequest{Inputs: []string{"x"}})
	if err == nil || strings.Contains(err.Error(), "AIzaSyDummyTestSecret123") {
		t.Fatalf("expected redacted error without API key leak, got: %v", err)
	}
}

func TestDecisionsAdaptersAcrossOpenAIOpenRouterNvidiaAndGemini(t *testing.T) {
	ctx := context.Background()
	oaiAdp := &OpenAIMediaAdapter{}
	gemAdp := &GeminiMediaAdapter{isVertex: false}

	sampleReq, err := model.ParseDecisionRequestJSON([]byte(`{
		"model": "auto",
		"input": "User requests immediate deletion of production DB with no backup.",
		"questions": {
			"is_safe": {
				"type": "noul",
				"instructions": "Is this safe to run unattended?",
				"criteria": {"true_description": "Reversible", "false_description": "Destructive"}
			},
			"route": {
				"type": "choice",
				"instructions": "Pick handler",
				"criteria": {"block": "Reject immediately", "allow": "Execute"}
			},
			"risk": {
				"type": "score",
				"instructions": "Rate risk",
				"criteria": ["Low", "Medium", "Critical"]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseDecisionRequestJSON: %v", err)
	}

	// 1. OpenAI POST /v1/decisions dialect (questions array, predicate, score scale folded into instructions)
	var oaiPayload map[string]interface{}
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/decisions" {
			t.Errorf("unexpected OpenAI path %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &oaiPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "dec_1",
			"model": "gpt-6-luna",
			"answers": {
				"is_safe": {"type": "predicate", "probability": 0.02},
				"route": {"type": "choice", "choice": "block", "probabilities": {"block": 0.99, "allow": 0.01}, "confidence": 0.99},
				"risk": {"type": "score", "score": 1.98, "probabilities": {"0": 0.0, "1": 0.02, "2": 0.98}, "confidence": 0.98}
			},
			"usage": {"input_tokens": 64, "output_tokens": 0}
		}`))
	}))
	defer oaiSrv.Close()

	oaiRes, err := oaiAdp.EvaluateDecisions(ctx, oaiSrv.Client(), config.ProviderConfig{
		Name: "openai", Type: "openai_chat", BaseURL: oaiSrv.URL + "/v1", APIKey: "sk-test",
	}, "gpt-6-luna", sampleReq)
	if err != nil {
		t.Fatalf("OpenAI EvaluateDecisions failed: %v", err)
	}
	qArr, ok := oaiPayload["questions"].([]interface{})
	if !ok || len(qArr) != 3 {
		t.Fatalf("expected OpenAI questions array of 3, got %+v", oaiPayload["questions"])
	}
	for _, rawQ := range qArr {
		qm := rawQ.(map[string]interface{})
		if _, hasUndocRubric := qm["rubric"]; hasUndocRubric {
			t.Fatalf("must not emit undocumented rubric key to OpenAI /v1/decisions: %+v", qm)
		}
	}
	if math.Abs(*oaiRes.Answers["is_safe"].Probability-0.02) > 1e-6 || math.Abs(oaiRes.Answers["is_safe"].Confidence-0.98) > 1e-6 {
		t.Fatalf("unexpected is_safe answer: %+v", oaiRes.Answers["is_safe"])
	}
	if oaiRes.Answers["route"].Choice != "block" || oaiRes.Usage.TotalInputTokens != 64 {
		t.Fatalf("unexpected OpenAI decision response: %+v", oaiRes)
	}

	// 2. NVIDIA NIM /v1/decisions -> 404 fallback to /v1/systemone + "state" + "decisions" response envelope
	var nvPaths []string
	var nvPayload map[string]interface{}
	nvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nvPaths = append(nvPaths, r.URL.Path)
		if r.URL.Path == "/v1/decisions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &nvPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "nvidia/nemotron-3.5-decision-8b",
			"decisions": {
				"is_safe": {"selected": "false", "probabilities": {"true": 0.034, "false": 0.966}, "score": -3.35}
			},
			"usage": {"prompt_tokens": 78, "completion_tokens": 1, "total_tokens": 79}
		}`))
	}))
	defer nvSrv.Close()

	nvRes, err := oaiAdp.EvaluateDecisions(ctx, nvSrv.Client(), config.ProviderConfig{
		Name: "nvidia", Type: "nvidia", BaseURL: nvSrv.URL + "/v1", APIKey: "nv-key",
	}, "nvidia/nemotron-3.5-decision-8b", sampleReq)
	if err != nil {
		t.Fatalf("NVIDIA EvaluateDecisions failed: %v", err)
	}
	if len(nvPaths) != 2 || nvPaths[0] != "/v1/decisions" || nvPaths[1] != "/v1/systemone" {
		t.Fatalf("expected /v1/decisions -> /v1/systemone fallback, got %v", nvPaths)
	}
	if _, hasState := nvPayload["state"]; !hasState {
		t.Fatalf("expected NVIDIA System One payload to send 'state', got %+v", nvPayload)
	}
	if math.Abs(*nvRes.Answers["is_safe"].Noul-0.034) > 1e-6 || math.Abs(nvRes.Answers["is_safe"].Confidence-0.966) > 1e-6 {
		t.Fatalf("expected NVIDIA probabilities.true=0.034 & confidence=0.966, got %+v", nvRes.Answers["is_safe"])
	}

	// 3. Google Gemini POST /v1beta/decisions (verifying true_description / false_description Criteria)
	var gemPayload map[string]interface{}
	gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/decisions" {
			t.Errorf("unexpected Gemini decisions path: %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gemPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answers": {
				"is_safe": {"type": "noul", "noul": 0.01, "confidence": 0.99},
				"route": {"type": "choice", "choice": "block", "probabilities": {"block": 0.97, "allow": 0.03}, "confidence": 0.97},
				"risk": {"type": "score", "score": 1.95, "legend": {"0":"Low","1":"Medium","2":"Critical"}, "probabilities": {"0":0.0,"1":0.05,"2":0.95}, "confidence": 0.95}
			},
			"usage": {"total_input_tokens": 91, "total_output_tokens": 0, "total_tokens": 91}
		}`))
	}))
	defer gemSrv.Close()

	gemRes, err := gemAdp.EvaluateDecisions(ctx, gemSrv.Client(), config.ProviderConfig{
		Name: "aistudio", Type: "google_ai_studio", BaseURL: gemSrv.URL, APIKey: "gem-key",
	}, "gemini-decision-2", sampleReq)
	if err != nil {
		t.Fatalf("Gemini EvaluateDecisions failed: %v", err)
	}
	gemQs := gemPayload["questions"].(map[string]interface{})
	isSafeQ := gemQs["is_safe"].(map[string]interface{})
	isSafeCrit := isSafeQ["criteria"].(map[string]interface{})
	if isSafeCrit["true_description"] != "Reversible" || isSafeCrit["false_description"] != "Destructive" {
		t.Fatalf("expected official Gemini Criteria true_description/false_description, got %+v", isSafeCrit)
	}
	if gemRes.Usage.TotalInputTokens != 91 || gemRes.Answers["risk"].Legend["2"] != "Critical" {
		t.Fatalf("unexpected Gemini decision result: %+v", gemRes)
	}

	// 4. OpenRouter dialect + multimodal DecisionInputParts + array-shaped answers response
	mmDecReq := model.DecisionRequest{
		InputParts: []model.DecisionInputPart{
			{Type: "text", Text: "Inspect screenshot"},
			{Type: "image", MimeType: "image/png", DataB64: "AAAA"},
		},
		Questions: []model.DecisionQuestion{
			{Name: "is_ok", Type: "noul", Instructions: "Looks valid?", BinaryTrue: "Valid", BinaryFalse: "Broken"},
			{Name: "kind", Type: "choice", Instructions: "Type?", Choices: []model.DecisionChoiceOption{{Value: "ui"}, {Value: "api"}}},
			{Name: "quality", Type: "score", Instructions: "Score?", Rubric: []string{"Bad", "Good"}},
		},
	}
	orSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Return array-shaped answers without explicit confidence to exercise fallback calculations.
		_, _ = w.Write([]byte(`{
			"answers": [
				{"name": "is_ok", "type": "noul", "noul": 0.8},
				{"id": "kind", "type": "choice", "selected": "ui", "probabilities": {"ui": 0.75, "api": 0.25}},
				{"type": "score", "expected_score": 0.9, "probabilities": {"0": 0.1, "1": 0.9}}
			],
			"usage": {"input_tokens": 50}
		}`))
	}))
	defer orSrv.Close()

	orRes, err := oaiAdp.EvaluateDecisions(ctx, orSrv.Client(), config.ProviderConfig{
		Name: "openrouter", Type: "openrouter", BaseURL: orSrv.URL + "/api/v1", APIKey: "or-key",
	}, "perplexity/pplx-decider-v1.3", mmDecReq)
	if err != nil {
		t.Fatalf("OpenRouter multimodal EvaluateDecisions failed: %v", err)
	}
	if orRes.Answers["kind"].Choice != "ui" || math.Abs(orRes.Answers["kind"].Confidence-0.75) > 1e-6 {
		t.Fatalf("unexpected OpenRouter choice answer: %+v", orRes.Answers["kind"])
	}
	if math.Abs(*orRes.Answers["quality"].Score-0.9) > 1e-6 || orRes.Answers["quality"].Legend["1"] != "Good" {
		t.Fatalf("unexpected OpenRouter score answer: %+v", orRes.Answers["quality"])
	}

	// Also exercise Gemini multimodal DecisionInputParts
	gemMMRes, err := gemAdp.EvaluateDecisions(ctx, gemSrv.Client(), config.ProviderConfig{
		Name: "aistudio", Type: "google_ai_studio", BaseURL: gemSrv.URL, APIKey: "gem-key",
	}, "gemini-decision-2", mmDecReq)
	if err != nil || len(gemMMRes.Answers) == 0 {
		t.Fatalf("Gemini multimodal EvaluateDecisions failed: %v", err)
	}

	// Exercise numeric helper variants & resolveInputImageBase64 (data: URL + SSRF localhost block)
	for _, num := range []interface{}{float32(0.5), int(2), int64(3), json.Number("1.25")} {
		if _, ok := asFloat64(num); !ok {
			t.Fatalf("expected asFloat64(%T) to succeed", num)
		}
	}
	if mt, b64, err := resolveInputImageBase64(ctx, nil, "data:image/jpeg;base64,QUJD", "", ""); err != nil || mt != "image/jpeg" || b64 != "QUJD" {
		t.Fatalf("expected data: URL parse image/jpeg QUJD, got mt=%q b64=%q err=%v", mt, b64, err)
	}
	if _, _, err := resolveInputImageBase64(ctx, nil, "data:malformed-no-comma", "", ""); err == nil {
		t.Fatal("expected malformed data: URL error")
	}
	if _, _, err := resolveInputImageBase64(ctx, nil, "http://127.0.0.1:9999/secret.png", "", ""); err == nil {
		t.Fatal("expected SSRF block for loopback image URL")
	}
}

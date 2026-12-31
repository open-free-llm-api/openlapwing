package model

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// EmbeddingInputPart represents a single text or media element in a multimodal embedding request
// (supported by models such as Google gemini-embedding-2 and Volcengine doubao-embedding-vision).
type EmbeddingInputPart struct {
	Type     string `json:"type"` // "text" | "image"
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	DataB64  string `json:"data,omitempty"`
}

// EmbeddingRequest represents a normalized embedding request across OpenAI (/v1/embeddings)
// and Google Gemini (:embedContent / :batchEmbedContents).
type EmbeddingRequest struct {
	Model           string                 `json:"model,omitempty"`
	Inputs          []string               `json:"-"`
	MultimodalParts []EmbeddingInputPart   `json:"-"`
	RawInput        json.RawMessage        `json:"-"`
	Dimensions      int                    `json:"dimensions,omitempty"`
	EncodingFormat  string                 `json:"encoding_format,omitempty"` // "float" (default) | "base64"
	TaskType        string                 `json:"task_type,omitempty"`
	Title           string                 `json:"title,omitempty"`
	User            string                 `json:"user,omitempty"`
	Provider        string                 `json:"provider,omitempty"`
	TargetProvider  string                 `json:"target_provider,omitempty"`
	NoFallback      bool                   `json:"no_fallback,omitempty"`
	Extra           map[string]interface{} `json:"extra,omitempty"`
	Client          string                 `json:"-"`
}

// EmbeddingData holds a single embedding vector in OpenAI-compatible format.
type EmbeddingData struct {
	Object          string    `json:"object"`
	Index           int       `json:"index"`
	Embedding       []float64 `json:"-"`
	EmbeddingBase64 string    `json:"-"`
}

func (d EmbeddingData) MarshalJSON() ([]byte, error) {
	obj := d.Object
	if obj == "" {
		obj = "embedding"
	}
	if d.EmbeddingBase64 != "" && len(d.Embedding) == 0 {
		return json.Marshal(struct {
			Object    string `json:"object"`
			Index     int    `json:"index"`
			Embedding string `json:"embedding"`
		}{
			Object:    obj,
			Index:     d.Index,
			Embedding: d.EmbeddingBase64,
		})
	}
	vec := d.Embedding
	if vec == nil {
		vec = []float64{}
	}
	return json.Marshal(struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float64 `json:"embedding"`
	}{
		Object:    obj,
		Index:     d.Index,
		Embedding: vec,
	})
}

func (d *EmbeddingData) UnmarshalJSON(raw []byte) error {
	var aux struct {
		Object    string          `json:"object"`
		Index     int             `json:"index"`
		Embedding json.RawMessage `json:"embedding"`
	}
	if err := json.Unmarshal(raw, &aux); err != nil {
		return err
	}
	d.Object = aux.Object
	if d.Object == "" {
		d.Object = "embedding"
	}
	d.Index = aux.Index
	trimmed := bytes.TrimSpace(aux.Embedding)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var b64 string
		if err := json.Unmarshal(trimmed, &b64); err != nil {
			return err
		}
		d.EmbeddingBase64 = b64
		return nil
	}
	var vec []float64
	if err := json.Unmarshal(trimmed, &vec); err != nil {
		return err
	}
	d.Embedding = vec
	return nil
}

// FloatValues returns the decoded float64 vector, decoding IEEE-754 little-endian float32 base64 if needed.
func (d EmbeddingData) FloatValues() ([]float64, error) {
	if len(d.Embedding) > 0 || d.EmbeddingBase64 == "" {
		return d.Embedding, nil
	}
	return DecodeFloat32Base64(d.EmbeddingBase64)
}

// ApplyEncodingFormat converts the vector in place to match "float" or "base64" per OpenAI /v1/embeddings spec.
func (d *EmbeddingData) ApplyEncodingFormat(format string) error {
	if strings.EqualFold(strings.TrimSpace(format), "base64") {
		if d.EmbeddingBase64 == "" && len(d.Embedding) > 0 {
			d.EmbeddingBase64 = EncodeFloat32Base64(d.Embedding)
		}
		d.Embedding = nil
		return nil
	}
	if len(d.Embedding) == 0 && d.EmbeddingBase64 != "" {
		vec, err := DecodeFloat32Base64(d.EmbeddingBase64)
		if err != nil {
			return err
		}
		d.Embedding = vec
	}
	d.EmbeddingBase64 = ""
	return nil
}

// EncodeFloat32Base64 encodes float64 values as little-endian IEEE-754 float32 bytes in base64
// per OpenAI POST /v1/embeddings encoding_format="base64" specification:
// https://platform.openai.com/docs/api-reference/embeddings/create#embeddings-create-encoding_format
func EncodeFloat32Base64(vals []float64) string {
	buf := make([]byte, len(vals)*4)
	for i, v := range vals {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(float32(v)))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// DecodeFloat32Base64 decodes little-endian IEEE-754 float32 base64 strings back into []float64.
func DecodeFloat32Base64(b64 string) ([]float64, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, fmt.Errorf("invalid base64 embedding payload: %w", err)
	}
	if len(raw)%4 != 0 {
		return nil, fmt.Errorf("invalid base64 embedding byte length %d (not divisible by 4)", len(raw))
	}
	n := len(raw) / 4
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		bits := binary.LittleEndian.Uint32(raw[i*4:])
		out[i] = float64(math.Float32frombits(bits))
	}
	return out, nil
}

type EmbeddingUsage struct {
	PromptTokens int `json:"prompt_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

type EmbeddingResponse struct {
	Object        string          `json:"object"`
	Data          []EmbeddingData `json:"data"`
	Model         string          `json:"model"`
	Usage         EmbeddingUsage  `json:"usage"`
	ProviderUsed  string          `json:"provider_used,omitempty"`
	ExecutedModel string          `json:"executed_model,omitempty"`
	FailoverUsed  bool            `json:"failover_used,omitempty"`
}

// ParseEmbeddingRequestJSON parses an OpenAI-compatible /v1/embeddings JSON request body,
// supporting string input, []string batch input, multimodal content blocks, and raw token arrays.
func ParseEmbeddingRequestJSON(raw []byte) (EmbeddingRequest, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return EmbeddingRequest{}, err
	}
	var req EmbeddingRequest
	if v, ok := envelope["model"]; ok {
		_ = json.Unmarshal(v, &req.Model)
	}
	if v, ok := envelope["dimensions"]; ok {
		_ = json.Unmarshal(v, &req.Dimensions)
	}
	if v, ok := envelope["encoding_format"]; ok {
		_ = json.Unmarshal(v, &req.EncodingFormat)
	}
	if v, ok := envelope["task_type"]; ok {
		_ = json.Unmarshal(v, &req.TaskType)
	}
	if v, ok := envelope["title"]; ok {
		_ = json.Unmarshal(v, &req.Title)
	}
	if v, ok := envelope["user"]; ok {
		_ = json.Unmarshal(v, &req.User)
	}
	if v, ok := envelope["provider"]; ok {
		_ = json.Unmarshal(v, &req.Provider)
	}
	if v, ok := envelope["target_provider"]; ok {
		_ = json.Unmarshal(v, &req.TargetProvider)
	}
	if v, ok := envelope["no_fallback"]; ok {
		_ = json.Unmarshal(v, &req.NoFallback)
	}

	rawInput, hasInput := envelope["input"]
	if !hasInput || len(bytes.TrimSpace(rawInput)) == 0 || bytes.Equal(bytes.TrimSpace(rawInput), []byte("null")) {
		return EmbeddingRequest{}, errors.New("input is required")
	}
	req.RawInput = rawInput
	trimmed := bytes.TrimSpace(rawInput)
	switch trimmed[0] {
	case '"':
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return EmbeddingRequest{}, fmt.Errorf("invalid string input: %w", err)
		}
		req.Inputs = []string{single}
	case '[':
		var rawItems []json.RawMessage
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return EmbeddingRequest{}, fmt.Errorf("invalid array input: %w", err)
		}
		if len(rawItems) == 0 {
			return EmbeddingRequest{}, errors.New("input array cannot be empty")
		}
		firstItem := bytes.TrimSpace(rawItems[0])
		if len(firstItem) > 0 && firstItem[0] == '"' {
			strs := make([]string, 0, len(rawItems))
			for _, item := range rawItems {
				var s string
				if err := json.Unmarshal(item, &s); err != nil {
					return EmbeddingRequest{}, fmt.Errorf("mixed types in string input array: %w", err)
				}
				strs = append(strs, s)
			}
			req.Inputs = strs
		} else if len(firstItem) > 0 && firstItem[0] == '{' {
			parts, err := parseEmbeddingMultimodalParts(rawItems)
			if err != nil {
				return EmbeddingRequest{}, err
			}
			req.MultimodalParts = parts
		}
		// Numeric token arrays ([]int / [][]int) remain preserved in req.RawInput.
	case '{':
		parts, err := parseEmbeddingMultimodalParts([]json.RawMessage{trimmed})
		if err != nil {
			return EmbeddingRequest{}, err
		}
		req.MultimodalParts = parts
	default:
		return EmbeddingRequest{}, errors.New("input must be a string, array, or content object")
	}

	knownKeys := map[string]bool{
		"model": true, "input": true, "dimensions": true, "encoding_format": true,
		"task_type": true, "title": true, "user": true, "provider": true,
		"target_provider": true, "no_fallback": true,
	}
	for k, v := range envelope {
		if knownKeys[k] {
			continue
		}
		var val interface{}
		if json.Unmarshal(v, &val) == nil {
			if req.Extra == nil {
				req.Extra = make(map[string]interface{})
			}
			req.Extra[k] = val
		}
	}
	return req, nil
}

func parseEmbeddingMultimodalParts(items []json.RawMessage) ([]EmbeddingInputPart, error) {
	parts := make([]EmbeddingInputPart, 0, len(items))
	for _, rawItem := range items {
		var obj map[string]interface{}
		if err := json.Unmarshal(rawItem, &obj); err != nil {
			return nil, fmt.Errorf("invalid multimodal embedding input object: %w", err)
		}
		tp, _ := obj["type"].(string)
		tp = strings.ToLower(strings.TrimSpace(tp))
		if txt, ok := obj["text"].(string); ok && (tp == "" || tp == "text" || tp == "input_text") {
			parts = append(parts, EmbeddingInputPart{Type: "text", Text: txt})
			continue
		}
		if tp == "image_url" || tp == "input_image" || obj["image_url"] != nil {
			imgURL := ""
			switch iv := obj["image_url"].(type) {
			case string:
				imgURL = iv
			case map[string]interface{}:
				imgURL, _ = iv["url"].(string)
			}
			if imgURL == "" {
				imgURL, _ = obj["url"].(string)
			}
			if strings.TrimSpace(imgURL) == "" {
				return nil, errors.New("image_url part missing url")
			}
			parts = append(parts, EmbeddingInputPart{Type: "image", ImageURL: strings.TrimSpace(imgURL)})
			continue
		}
		if tp == "image" || obj["inline_data"] != nil || obj["inlineData"] != nil {
			dataStr, _ := obj["data"].(string)
			mimeStr, _ := obj["mime_type"].(string)
			if mimeStr == "" {
				mimeStr, _ = obj["mimeType"].(string)
			}
			if inl, ok := obj["inline_data"].(map[string]interface{}); ok {
				if dataStr == "" {
					dataStr, _ = inl["data"].(string)
				}
				if mimeStr == "" {
					mimeStr, _ = inl["mime_type"].(string)
				}
			}
			if inl, ok := obj["inlineData"].(map[string]interface{}); ok {
				if dataStr == "" {
					dataStr, _ = inl["data"].(string)
				}
				if mimeStr == "" {
					mimeStr, _ = inl["mimeType"].(string)
				}
			}
			if uStr, ok := obj["uri"].(string); ok && dataStr == "" && strings.TrimSpace(uStr) != "" {
				parts = append(parts, EmbeddingInputPart{Type: "image", ImageURL: strings.TrimSpace(uStr), MimeType: mimeStr})
				continue
			}
			if strings.TrimSpace(dataStr) == "" {
				return nil, errors.New("image part missing base64 data or uri")
			}
			if mimeStr == "" {
				mimeStr = "image/png"
			}
			parts = append(parts, EmbeddingInputPart{Type: "image", MimeType: mimeStr, DataB64: strings.TrimSpace(dataStr)})
			continue
		}
		return nil, fmt.Errorf("unsupported multimodal embedding part type %q", tp)
	}
	return parts, nil
}

// DecisionChoiceOption represents a single mutually exclusive option in a "choice" decision question.
type DecisionChoiceOption struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

// DecisionQuestion represents a normalized structured decision question across:
//   - OpenAI Decisions API (POST /v1/decisions: predicate | choice | score)
//   - Google Gemini Decisions API (POST /v1beta/decisions: noul | choice | score)
//   - OpenRouter / Perplexity / NVIDIA System One Decisions API (POST /v1/decisions: noul | choice | score)
type DecisionQuestion struct {
	Name         string                 `json:"name"`
	Type         string                 `json:"type"` // canonical: "noul" | "choice" | "score" (or passthrough custom type)
	RawType      string                 `json:"-"`    // caller's original type token ("predicate" vs "noul")
	Instructions string                 `json:"instructions"`
	Choices      []DecisionChoiceOption `json:"choices,omitempty"`
	Rubric       []string               `json:"rubric,omitempty"`
	BinaryTrue   string                 `json:"binary_true,omitempty"`
	BinaryFalse  string                 `json:"binary_false,omitempty"`
	RawCriteria  json.RawMessage        `json:"-"`
}

type DecisionInputPart struct {
	Type     string `json:"type"` // "text" | "image"
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	DataB64  string `json:"data,omitempty"`
}

// DecisionRequest represents a unified multi-protocol calibrated decisions evaluation request.
type DecisionRequest struct {
	Model          string                 `json:"model,omitempty"`
	InputText      string                 `json:"-"`
	HasPlainString bool                   `json:"-"`
	InputParts     []DecisionInputPart    `json:"-"`
	RawInput       json.RawMessage        `json:"-"`
	Questions      []DecisionQuestion     `json:"questions"`
	PromptCacheKey string                 `json:"prompt_cache_key,omitempty"`
	InboundStyle   string                 `json:"-"` // "openai_array" | "gemini_map" | "openrouter_state"
	Provider       string                 `json:"provider,omitempty"`
	TargetProvider string                 `json:"target_provider,omitempty"`
	NoFallback     bool                   `json:"no_fallback,omitempty"`
	Extra          map[string]interface{} `json:"extra,omitempty"`
	Client         string                 `json:"-"`
}

// DecisionAnswer holds the calibrated answer for a single DecisionQuestion.
type DecisionAnswer struct {
	Type          string             `json:"type"` // "noul" | "predicate" | "choice" | "score"
	Noul          *float64           `json:"noul,omitempty"`
	Probability   *float64           `json:"probability,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Score         *float64           `json:"score,omitempty"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Legend        map[string]string  `json:"legend,omitempty"`
}

type DecisionUsage struct {
	PromptTokens      int `json:"prompt_tokens"`
	TotalInputTokens  int `json:"total_input_tokens"`
	TotalOutputTokens int `json:"total_output_tokens"`
	TotalTokens       int `json:"total_tokens"`
}

type DecisionResponse struct {
	Model          string                    `json:"model,omitempty"`
	Answers        map[string]DecisionAnswer `json:"answers"`
	PromptFeedback interface{}               `json:"prompt_feedback,omitempty"`
	Usage          DecisionUsage             `json:"usage"`
	ProviderUsed   string                    `json:"provider_used,omitempty"`
	ExecutedModel  string                    `json:"executed_model,omitempty"`
	FailoverUsed   bool                      `json:"failover_used,omitempty"`
}

// ParseDecisionRequestJSON parses calibrated decision payloads into a unified DecisionRequest across:
//   - OpenAI Decisions API (POST /v1/decisions, "input" + "questions" array with predicate/choice/score):
//     https://platform.openai.com/docs/api-reference/decisions
//   - Google Gemini Decisions API (POST /v1beta/decisions, "input" + keyed "questions" map with noul/choice/score):
//     https://ai.google.dev/api/decisions
//   - OpenRouter Decisions API (POST /api/v1/decisions, "state" + keyed "questions" map):
//     https://openrouter.ai/docs/api-reference/decisions
//   - NVIDIA NIM Nemotron Decision / System One API (POST /v1/decisions & /v1/systemone, "state" + keyed "questions" map):
//     https://build.nvidia.com/nvidia/nemotron-3_5-decision-8b
func ParseDecisionRequestJSON(raw []byte) (DecisionRequest, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return DecisionRequest{}, err
	}
	var req DecisionRequest
	if v, ok := env["model"]; ok {
		_ = json.Unmarshal(v, &req.Model)
	}
	if v, ok := env["prompt_cache_key"]; ok {
		_ = json.Unmarshal(v, &req.PromptCacheKey)
	}
	if v, ok := env["provider"]; ok {
		_ = json.Unmarshal(v, &req.Provider)
	}
	if v, ok := env["target_provider"]; ok {
		_ = json.Unmarshal(v, &req.TargetProvider)
	}
	if v, ok := env["no_fallback"]; ok {
		_ = json.Unmarshal(v, &req.NoFallback)
	}

	rawIn, hasInput := env["input"]
	if !hasInput || len(bytes.TrimSpace(rawIn)) == 0 || bytes.Equal(bytes.TrimSpace(rawIn), []byte("null")) {
		if rawState, hasState := env["state"]; hasState && len(bytes.TrimSpace(rawState)) > 0 && !bytes.Equal(bytes.TrimSpace(rawState), []byte("null")) {
			rawIn = rawState
			hasInput = true
			req.InboundStyle = "openrouter_state"
		}
	}
	if !hasInput || len(bytes.TrimSpace(rawIn)) == 0 || bytes.Equal(bytes.TrimSpace(rawIn), []byte("null")) {
		return DecisionRequest{}, errors.New("input (or state) is required")
	}
	req.RawInput = rawIn
	trimIn := bytes.TrimSpace(rawIn)
	switch trimIn[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimIn, &s); err != nil {
			return DecisionRequest{}, fmt.Errorf("invalid string input: %w", err)
		}
		req.InputText = s
		req.HasPlainString = true
	case '[':
		parts, plainFallback := parseDecisionInputArray(trimIn)
		if len(parts) > 0 {
			req.InputParts = parts
		} else {
			req.InputText = plainFallback
			req.HasPlainString = true
		}
	default:
		// Arbitrary JSON object / scalar state (e.g. structured order JSON in OpenAI / OpenRouter state).
		req.InputText = string(trimIn)
	}

	rawQ, hasQ := env["questions"]
	if !hasQ || len(bytes.TrimSpace(rawQ)) == 0 || bytes.Equal(bytes.TrimSpace(rawQ), []byte("null")) {
		return DecisionRequest{}, errors.New("questions is required")
	}
	trimQ := bytes.TrimSpace(rawQ)
	switch trimQ[0] {
	case '[':
		if req.InboundStyle == "" {
			req.InboundStyle = "openai_array"
		}
		qs, err := parseDecisionQuestionsArray(trimQ)
		if err != nil {
			return DecisionRequest{}, err
		}
		req.Questions = qs
	case '{':
		if req.InboundStyle == "" {
			req.InboundStyle = "gemini_map"
		}
		qs, err := parseDecisionQuestionsMap(trimQ)
		if err != nil {
			return DecisionRequest{}, err
		}
		req.Questions = qs
	default:
		return DecisionRequest{}, errors.New("questions must be an object map or array")
	}
	if len(req.Questions) == 0 {
		return DecisionRequest{}, errors.New("at least one decision question is required")
	}
	return req, nil
}

func parseDecisionInputArray(rawArr []byte) ([]DecisionInputPart, string) {
	var items []map[string]interface{}
	if err := json.Unmarshal(rawArr, &items); err != nil {
		return nil, string(rawArr)
	}
	var parts []DecisionInputPart
	for _, item := range items {
		tp, _ := item["type"].(string)
		tp = strings.ToLower(strings.TrimSpace(tp))
		// OpenAI message wrapper {"role": "user", "content": ...}
		if _, hasRole := item["role"]; hasRole && item["content"] != nil {
			switch cv := item["content"].(type) {
			case string:
				parts = append(parts, DecisionInputPart{Type: "text", Text: cv})
				continue
			case []interface{}:
				subBytes, _ := json.Marshal(cv)
				subParts, _ := parseDecisionInputArray(subBytes)
				parts = append(parts, subParts...)
				continue
			}
		}
		if txt, ok := item["text"].(string); ok && (tp == "" || tp == "text" || tp == "input_text") {
			parts = append(parts, DecisionInputPart{Type: "text", Text: txt})
			continue
		}
		if tp == "image_url" || tp == "input_image" || item["image_url"] != nil {
			u := ""
			switch iv := item["image_url"].(type) {
			case string:
				u = iv
			case map[string]interface{}:
				u, _ = iv["url"].(string)
			}
			if u != "" {
				parts = append(parts, DecisionInputPart{Type: "image", ImageURL: u})
				continue
			}
		}
		if tp == "image" || item["data"] != nil {
			d, _ := item["data"].(string)
			m, _ := item["mime_type"].(string)
			if m == "" {
				m, _ = item["mimeType"].(string)
			}
			if m == "" {
				m = "image/png"
			}
			if d != "" {
				parts = append(parts, DecisionInputPart{Type: "image", MimeType: m, DataB64: d})
				continue
			}
			if uri, _ := item["uri"].(string); uri != "" {
				parts = append(parts, DecisionInputPart{Type: "image", ImageURL: uri, MimeType: m})
				continue
			}
		}
	}
	return parts, string(rawArr)
}

func parseDecisionQuestionsArray(rawArr []byte) ([]DecisionQuestion, error) {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(rawArr, &items); err != nil {
		return nil, fmt.Errorf("invalid questions array: %w", err)
	}
	out := make([]DecisionQuestion, 0, len(items))
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		var name string
		if rawName, ok := item["name"]; ok {
			_ = json.Unmarshal(rawName, &name)
		}
		if name == "" {
			if rawID, ok := item["id"]; ok {
				_ = json.Unmarshal(rawID, &name)
			}
		}
		name = strings.TrimSpace(name)
		if name == "" {
			name = fmt.Sprintf("q_%d", i+1)
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate question name %q", name)
		}
		seen[name] = true
		q, err := parseSingleDecisionQuestion(name, item)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

func parseDecisionQuestionsMap(rawObj []byte) ([]DecisionQuestion, error) {
	// Preserve key appearance order via json.Decoder and reject duplicate keys.
	dec := json.NewDecoder(bytes.NewReader(rawObj))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("invalid questions object")
	}
	var out []DecisionQuestion
	seen := make(map[string]bool)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := keyTok.(string)
		name = strings.TrimSpace(name)
		var item map[string]json.RawMessage
		if err := dec.Decode(&item); err != nil {
			return nil, fmt.Errorf("invalid question %q: %w", name, err)
		}
		if name == "" {
			return nil, errors.New("question key must be non-empty")
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate question name %q", name)
		}
		seen[name] = true
		q, err := parseSingleDecisionQuestion(name, item)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

func parseSingleDecisionQuestion(name string, item map[string]json.RawMessage) (DecisionQuestion, error) {
	var rawType string
	if v, ok := item["type"]; ok {
		_ = json.Unmarshal(v, &rawType)
	}
	rawType = strings.ToLower(strings.TrimSpace(rawType))
	if rawType == "" {
		rawType = "noul"
	}
	canonType := rawType
	if canonType == "predicate" || canonType == "binary" || canonType == "boolean" || canonType == "yes_no" {
		canonType = "noul"
	}

	instructions := extractDecisionInstructions(item["instructions"])
	if instructions == "" {
		instructions = extractDecisionInstructions(item["question"])
	}
	if strings.TrimSpace(instructions) == "" {
		return DecisionQuestion{}, fmt.Errorf("question %q requires instructions", name)
	}

	q := DecisionQuestion{
		Name:         name,
		Type:         canonType,
		RawType:      rawType,
		Instructions: instructions,
	}

	// Parse OpenAI "choices" or "rubric" / "levels" AND Gemini/OpenRouter "criteria".
	if rawChoices, ok := item["choices"]; ok && len(bytes.TrimSpace(rawChoices)) > 0 {
		q.Choices = parseDecisionChoices(rawChoices)
	}
	if rawRubric, ok := item["rubric"]; ok && len(bytes.TrimSpace(rawRubric)) > 0 {
		q.Rubric = parseStringListOrMapRubric(rawRubric)
	}
	if len(q.Rubric) == 0 {
		if rawLevels, ok := item["levels"]; ok && len(bytes.TrimSpace(rawLevels)) > 0 {
			q.Rubric = parseStringListOrMapRubric(rawLevels)
		}
	}
	if rawCrit, ok := item["criteria"]; ok && len(bytes.TrimSpace(rawCrit)) > 0 {
		q.RawCriteria = rawCrit
		trimC := bytes.TrimSpace(rawCrit)
		switch canonType {
		case "choice":
			if len(q.Choices) == 0 {
				q.Choices = parseDecisionChoices(trimC)
			}
		case "score":
			if len(q.Rubric) == 0 {
				q.Rubric = parseStringListOrMapRubric(trimC)
			}
		case "noul":
			var binMap map[string]string
			if json.Unmarshal(trimC, &binMap) == nil {
				// Google Gemini Criteria uses true_description / false_description
				// (https://ai.google.dev/api/decisions#Criteria), while NVIDIA System One
				// uses "true" / "false". Accept both forms losslessly.
				q.BinaryTrue = firstNonEmptyString(binMap["true_description"], binMap["true"], binMap["yes"])
				q.BinaryFalse = firstNonEmptyString(binMap["false_description"], binMap["false"], binMap["no"])
			}
		}
	}

	if canonType == "choice" && len(q.Choices) < 2 {
		return DecisionQuestion{}, fmt.Errorf("choice question %q requires at least 2 options", name)
	}
	if canonType == "score" && len(q.Rubric) == 0 {
		// Provide sensible default 5-level rubric when an OpenAI score question omits explicit levels.
		q.Rubric = []string{"Level 0 (Lowest)", "Level 1", "Level 2", "Level 3", "Level 4 (Highest)"}
	}
	return q, nil
}

func extractDecisionInstructions(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		_ = json.Unmarshal(trimmed, &s)
		return s
	}
	if trimmed[0] == '[' {
		var blocks []map[string]interface{}
		if json.Unmarshal(trimmed, &blocks) == nil {
			var sb strings.Builder
			for _, b := range blocks {
				if t, _ := b["text"].(string); t != "" {
					if sb.Len() > 0 {
						sb.WriteByte('\n')
					}
					sb.WriteString(t)
				}
			}
			return sb.String()
		}
	}
	if trimmed[0] == '{' {
		var obj map[string]interface{}
		if json.Unmarshal(trimmed, &obj) == nil {
			if t, _ := obj["text"].(string); t != "" {
				return t
			}
		}
	}
	return ""
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func parseDecisionChoices(raw []byte) []DecisionChoiceOption {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '[' {
		var strList []string
		if json.Unmarshal(trimmed, &strList) == nil && len(strList) > 0 {
			out := make([]DecisionChoiceOption, 0, len(strList))
			for _, s := range strList {
				s = strings.TrimSpace(s)
				if s != "" {
					out = append(out, DecisionChoiceOption{Value: s})
				}
			}
			return out
		}
		var objList []map[string]interface{}
		if json.Unmarshal(trimmed, &objList) == nil {
			out := make([]DecisionChoiceOption, 0, len(objList))
			for _, obj := range objList {
				val, _ := obj["value"].(string)
				if val == "" {
					val, _ = obj["id"].(string)
				}
				if val == "" {
					val, _ = obj["name"].(string)
				}
				desc, _ := obj["description"].(string)
				val = strings.TrimSpace(val)
				if val != "" {
					out = append(out, DecisionChoiceOption{Value: val, Description: desc})
				}
			}
			return out
		}
	}
	if trimmed[0] == '{' {
		// Check OpenRouter {"options": ["a", "b"]} shorthand first.
		var optWrap struct {
			Options json.RawMessage `json:"options"`
		}
		if json.Unmarshal(trimmed, &optWrap) == nil && len(bytes.TrimSpace(optWrap.Options)) > 0 {
			if sub := parseDecisionChoices(optWrap.Options); len(sub) >= 2 {
				return sub
			}
		}
		// Preserve insertion order of Gemini criteria map {"opt_a": "desc", "opt_b": "desc"}.
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if tok, err := dec.Token(); err == nil && tok == json.Delim('{') {
			var out []DecisionChoiceOption
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					break
				}
				k, _ := kt.(string)
				var v interface{}
				if err := dec.Decode(&v); err != nil {
					break
				}
				desc, _ := v.(string)
				k = strings.TrimSpace(k)
				if k != "" {
					out = append(out, DecisionChoiceOption{Value: k, Description: desc})
				}
			}
			return out
		}
	}
	return nil
}

func parseStringListOrMapRubric(raw []byte) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '[' {
		var list []string
		if json.Unmarshal(trimmed, &list) == nil {
			out := make([]string, 0, len(list))
			for _, s := range list {
				if strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			return out
		}
		var objList []map[string]interface{}
		if json.Unmarshal(trimmed, &objList) == nil {
			out := make([]string, 0, len(objList))
			for _, o := range objList {
				lbl, _ := o["description"].(string)
				if lbl == "" {
					lbl, _ = o["label"].(string)
				}
				if lbl == "" {
					lbl, _ = o["text"].(string)
				}
				if strings.TrimSpace(lbl) != "" {
					out = append(out, strings.TrimSpace(lbl))
				}
			}
			return out
		}
	}
	if trimmed[0] == '{' {
		var m map[string]string
		if json.Unmarshal(trimmed, &m) == nil && len(m) > 0 {
			type kv struct {
				idx int
				key string
				val string
			}
			items := make([]kv, 0, len(m))
			for k, v := range m {
				n, err := strconv.Atoi(strings.TrimSpace(k))
				if err != nil {
					n = 999999
				}
				items = append(items, kv{idx: n, key: k, val: v})
			}
			sort.Slice(items, func(i, j int) bool {
				if items[i].idx != items[j].idx {
					return items[i].idx < items[j].idx
				}
				return items[i].key < items[j].key
			})
			out := make([]string, 0, len(items))
			for _, it := range items {
				if strings.TrimSpace(it.val) != "" {
					out = append(out, strings.TrimSpace(it.val))
				} else {
					out = append(out, it.key)
				}
			}
			return out
		}
	}
	return nil
}

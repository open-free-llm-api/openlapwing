package model

import (
	"encoding/json"
	"math"
	"testing"
)

func TestEmbeddingDataBase64RoundTripAndJSON(t *testing.T) {
	orig := []float64{0.25, -0.5, 0.125, 1.0}
	b64 := EncodeFloat32Base64(orig)
	if b64 == "" {
		t.Fatal("expected non-empty base64 string")
	}
	decoded, err := DecodeFloat32Base64(b64)
	if err != nil {
		t.Fatalf("DecodeFloat32Base64 failed: %v", err)
	}
	if len(decoded) != len(orig) {
		t.Fatalf("len=%d, want %d", len(decoded), len(orig))
	}
	for i := range orig {
		if math.Abs(decoded[i]-orig[i]) > 1e-6 {
			t.Fatalf("idx %d got %v, want %v", i, decoded[i], orig[i])
		}
	}

	// Invalid base64 & misaligned byte count
	if _, err := DecodeFloat32Base64("%%%not-base64%%%"); err == nil {
		t.Fatal("expected error on malformed base64")
	}
	if _, err := DecodeFloat32Base64("YWJj"); err == nil { // 3 bytes ("abc")
		t.Fatal("expected error on non-multiple-of-4 byte payload")
	}

	// Marshal/Unmarshal in both float and base64 modes
	d := EmbeddingData{Object: "embedding", Index: 2, Embedding: orig}
	if err := d.ApplyEncodingFormat("base64"); err != nil {
		t.Fatalf("ApplyEncodingFormat(base64): %v", err)
	}
	rawJSON, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("Marshal base64 EmbeddingData: %v", err)
	}
	var parsed EmbeddingData
	if err := json.Unmarshal(rawJSON, &parsed); err != nil {
		t.Fatalf("Unmarshal base64 EmbeddingData: %v", err)
	}
	if parsed.EmbeddingBase64 != b64 || parsed.Index != 2 {
		t.Fatalf("unexpected unmarshaled base64 EmbeddingData: %+v", parsed)
	}
	vals, err := parsed.FloatValues()
	if err != nil || len(vals) != 4 {
		t.Fatalf("FloatValues from base64 failed: %v %v", vals, err)
	}
	if err := parsed.ApplyEncodingFormat("float"); err != nil {
		t.Fatalf("ApplyEncodingFormat(float): %v", err)
	}
	rawFloatJSON, err := json.Marshal(parsed)
	if err != nil {
		t.Fatalf("Marshal float EmbeddingData: %v", err)
	}
	var parsedFloat EmbeddingData
	if err := json.Unmarshal(rawFloatJSON, &parsedFloat); err != nil {
		t.Fatalf("Unmarshal float EmbeddingData: %v", err)
	}
	if len(parsedFloat.Embedding) != 4 {
		t.Fatalf("expected 4 float values, got %+v", parsedFloat)
	}

	// Empty EmbeddingData marshals empty array and unmarshals null cleanly.
	emptyJSON, err := json.Marshal(EmbeddingData{})
	if err != nil || string(emptyJSON) != `{"object":"embedding","index":0,"embedding":[]}` {
		t.Fatalf("unexpected empty EmbeddingData JSON: %s %v", string(emptyJSON), err)
	}
	var nullEmb EmbeddingData
	if err := json.Unmarshal([]byte(`{"embedding":null}`), &nullEmb); err != nil {
		t.Fatalf("Unmarshal null embedding failed: %v", err)
	}
}

func TestParseEmbeddingRequestJSONFormatsAndValidation(t *testing.T) {
	// 1. Single string
	r1, err := ParseEmbeddingRequestJSON([]byte(`{"model":"gemini-embedding-2","input":"hello world","dimensions":1536,"encoding_format":"float","custom_opt":true}`))
	if err != nil {
		t.Fatalf("single string parse failed: %v", err)
	}
	if len(r1.Inputs) != 1 || r1.Inputs[0] != "hello world" || r1.Dimensions != 1536 || r1.Extra["custom_opt"] != true {
		t.Fatalf("unexpected single string request: %+v", r1)
	}

	// 2. Batch string array
	r2, err := ParseEmbeddingRequestJSON([]byte(`{"model":"text-embedding-3-small","input":["a","b","c"]}`))
	if err != nil || len(r2.Inputs) != 3 {
		t.Fatalf("batch string parse failed: %v %+v", err, r2)
	}

	// 3. Multimodal parts (OpenAI image_url + Gemini inline_data + uri)
	r3, err := ParseEmbeddingRequestJSON([]byte(`{
		"model":"gemini-embedding-2",
		"input":[
			{"type":"text","text":"caption"},
			{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}},
			{"type":"image","inline_data":{"mime_type":"image/jpeg","data":"BBBB"}},
			{"type":"image","uri":"https://example.com/pic.png"}
		]
	}`))
	if err != nil || len(r3.MultimodalParts) != 4 {
		t.Fatalf("multimodal embedding parse failed: %v %+v", err, r3)
	}

	// 4. Token integer array preserved in RawInput
	r4, err := ParseEmbeddingRequestJSON([]byte(`{"model":"text-embedding-3-small","input":[101,202,303]}`))
	if err != nil || len(r4.RawInput) == 0 || len(r4.Inputs) != 0 {
		t.Fatalf("token array parse failed: %v %+v", err, r4)
	}

	// 5. Validation errors
	badPayloads := []string{
		`{"model":"m"}`,
		`{"model":"m","input":null}`,
		`{"model":"m","input":[]}`,
		`{"model":"m","input":["ok", 123]}`,
		`{"model":"m","input":[{"type":"image_url","image_url":{}}]}`,
		`{"model":"m","input":[{"type":"unknown_block"}]}`,
	}
	for _, bad := range badPayloads {
		if _, err := ParseEmbeddingRequestJSON([]byte(bad)); err == nil {
			t.Fatalf("expected error for payload %s", bad)
		}
	}
}

func TestParseDecisionRequestJSONAllDialects(t *testing.T) {
	// 1. OpenAI POST /v1/decisions array format
	oaiReq, err := ParseDecisionRequestJSON([]byte(`{
		"model": "gpt-6-luna",
		"input": "Customer asks for a refund on broken screen.",
		"prompt_cache_key": "cache-1",
		"questions": [
			{"name": "wants_refund", "type": "predicate", "instructions": "Does the user ask for a refund?"},
			{"name": "dept", "type": "choice", "instructions": "Pick department", "choices": [{"value":"billing","description":"Money"},{"value":"tech"}]},
			{"name": "urgency", "type": "score", "instructions": "Rate urgency", "levels": {"0":"Low","1":"High"}}
		]
	}`))
	if err != nil {
		t.Fatalf("OpenAI decisions parse failed: %v", err)
	}
	if oaiReq.InboundStyle != "openai_array" || len(oaiReq.Questions) != 3 {
		t.Fatalf("unexpected OpenAI parsed request: %+v", oaiReq)
	}
	if oaiReq.Questions[0].Type != "noul" || oaiReq.Questions[0].RawType != "predicate" {
		t.Fatalf("expected predicate->noul normalization with RawType preserved: %+v", oaiReq.Questions[0])
	}
	if len(oaiReq.Questions[1].Choices) != 2 || len(oaiReq.Questions[2].Rubric) != 2 {
		t.Fatalf("choices/rubric mismatch: %+v", oaiReq.Questions)
	}

	// 2. Google Gemini POST /v1beta/decisions keyed map format (with true_description / false_description)
	gemReq, err := ParseDecisionRequestJSON([]byte(`{
		"model": "gemini-decision-2",
		"input": [
			{"type": "text", "text": "Ticket #42"},
			{"type": "image", "mime_type": "image/png", "data": "AAAA"}
		],
		"questions": {
			"first_q": {
				"type": "noul",
				"instructions": "Is it defective?",
				"criteria": {"true_description": "Broken", "false_description": "Intact"}
			},
			"second_q": {
				"type": "choice",
				"instructions": "Action?",
				"criteria": {"refund": "Money back", "replace": "Ship new"}
			},
			"third_q": {
				"type": "score",
				"instructions": "Churn risk?",
				"criteria": ["None", "Mild", "Severe"]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("Gemini decisions parse failed: %v", err)
	}
	if gemReq.InboundStyle != "gemini_map" || len(gemReq.InputParts) != 2 {
		t.Fatalf("unexpected Gemini input parts: %+v", gemReq)
	}
	if gemReq.Questions[0].Name != "first_q" || gemReq.Questions[1].Name != "second_q" || gemReq.Questions[2].Name != "third_q" {
		t.Fatalf("question key order not preserved: %+v", gemReq.Questions)
	}
	if gemReq.Questions[0].BinaryTrue != "Broken" || gemReq.Questions[0].BinaryFalse != "Intact" {
		t.Fatalf("Gemini Criteria true_description/false_description not parsed: %+v", gemReq.Questions[0])
	}

	// 3. OpenRouter / NVIDIA System One ("state" + options shorthand + "true"/"false" criteria)
	orReq, err := ParseDecisionRequestJSON([]byte(`{
		"model": "perplexity/pplx-decider-v1.3",
		"state": {"user_cmd": "rm -rf /"},
		"questions": {
			"safe": {"type": "noul", "instructions": "Safe?", "criteria": {"true": "Safe", "false": "Dangerous"}},
			"cat": {"type": "choice", "instructions": "Kind?", "criteria": {"options": ["destructive", "benign"]}}
		}
	}`))
	if err != nil {
		t.Fatalf("OpenRouter decisions parse failed: %v", err)
	}
	if orReq.InboundStyle != "openrouter_state" || orReq.Questions[0].BinaryFalse != "Dangerous" || len(orReq.Questions[1].Choices) != 2 {
		t.Fatalf("unexpected OpenRouter parsed request: %+v", orReq)
	}

	// 5. Rich input wrappers (OpenAI role/content messages, structured instructions array/object, object-list rubric)
	richReq, err := ParseDecisionRequestJSON([]byte(`{
		"model": "gpt-6-luna",
		"input": [
			{"role": "user", "content": "Hello"},
			{"role": "user", "content": [{"type": "input_text", "text": "Look"}, {"type": "image_url", "image_url": "https://example.com/img.png"}]},
			{"type": "image", "uri": "https://example.com/pic2.jpg"}
		],
		"questions": [
			{"type": "predicate", "question": [{"text": "Line 1"}, {"text": "Line 2"}]},
			{"id": "sev", "type": "score", "instructions": {"text": "Rate severity"}, "rubric": [{"description": "Low"}, {"label": "Med"}, {"text": "High"}]},
			{"name": "default_score", "type": "score", "instructions": "Default scale"},
			{"name": "str_choices", "type": "choice", "instructions": "Pick", "choices": ["alpha", "beta"]}
		]
	}`))
	if err != nil {
		t.Fatalf("rich decision parse failed: %v", err)
	}
	if len(richReq.InputParts) != 4 || richReq.Questions[0].Name != "q_1" || richReq.Questions[0].Instructions != "Line 1\nLine 2" {
		t.Fatalf("unexpected rich decision parsed result: %+v", richReq)
	}
	if len(richReq.Questions[1].Rubric) != 3 || len(richReq.Questions[2].Rubric) != 5 || len(richReq.Questions[3].Choices) != 2 {
		t.Fatalf("unexpected rubric/choices in rich decision: %+v", richReq.Questions)
	}

	// 6. Error cases
	invalidDecisionPayloads := []string{
		`{"model":"gemini-decision-2","questions":{"q":{"type":"noul","instructions":"ok"}}}`,
		`{"model":"gemini-decision-2","input":"hi"}`,
		`{"model":"gemini-decision-2","input":"hi","questions":{}}`,
		`{"model":"gemini-decision-2","input":"hi","questions":{"q":{"type":"noul"}}}`,
		`{"model":"gemini-decision-2","input":"hi","questions":{"q":{"type":"choice","instructions":"pick","criteria":{"only_one":""}}}}`,
		`{"model":"gpt-6-luna","input":"hi","questions":[{"name":"dup","type":"predicate","instructions":"a"},{"name":"dup","type":"predicate","instructions":"b"}]}`,
		`{"model":"gemini-decision-2","input":"hi","questions":{"dup":{"type":"noul","instructions":"a"},"dup":{"type":"noul","instructions":"b"}}}`,
	}
	for _, bad := range invalidDecisionPayloads {
		if _, err := ParseDecisionRequestJSON([]byte(bad)); err == nil {
			t.Fatalf("expected error for invalid decision payload: %s", bad)
		}
	}
}

package model

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestMediaHelpersAndOpenAIChatSerialization(t *testing.T) {
	if got := NormalizeImageMimeType("IMAGE/JPG; charset=binary"); got != "image/jpeg" {
		t.Fatalf("NormalizeImageMimeType(image/jpg) = %q, want image/jpeg", got)
	}
	if got := StripBase64Whitespace("iVBORw0K\nGgo=\r\n "); got != "iVBORw0KGgo=" {
		t.Fatalf("StripBase64Whitespace = %q", got)
	}

	rawPDFB64 := base64.StdEncoding.EncodeToString([]byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"))
	if !LooksLikeRawBase64Payload(rawPDFB64) {
		t.Fatalf("expected raw PDF base64 recognized")
	}
	for _, nonB64 := range []string{"file-abc123456789012345", "gs://my-bucket/report.pdf", "https://example.com/a.pdf", "files/12345"} {
		if LooksLikeRawBase64Payload(nonB64) {
			t.Fatalf("expected %q NOT to be treated as raw base64", nonB64)
		}
	}

	rawTextB64 := base64.StdEncoding.EncodeToString([]byte("# Heading\nHello markdown world\n"))
	parts := ConvertPartsToOpenAIChatContent([]map[string]interface{}{
		{
			"type":      "input_file",
			"filename":  "notes.md",
			"file_data": "data:text/markdown;base64," + rawTextB64,
		},
		{
			"type": "file",
			"file": map[string]interface{}{
				"filename":  "spec.pdf",
				"file_data": rawPDFB64,
			},
		},
		{
			"type":      "input_image",
			"image_url": "data:image/jpg;base64,iVBORw0K\nGgo=",
		},
	})
	if len(parts) != 3 {
		t.Fatalf("expected 3 converted parts, got %d: %+v", len(parts), parts)
	}
	// 1. Non-PDF UTF-8 text file must be inlined as "text" per OpenAI File Inputs spec.
	if parts[0]["type"] != "text" || !strings.Contains(parts[0]["text"].(string), "[File: notes.md]") || !strings.Contains(parts[0]["text"].(string), "Hello markdown world") {
		t.Fatalf("expected markdown attachment inlined as text block, got %+v", parts[0])
	}
	// 2. Raw base64 PDF must be wrapped in data:application/pdf;base64,... inside Chat file block.
	fileMap, _ := parts[1]["file"].(map[string]interface{})
	if parts[1]["type"] != "file" || fileMap["filename"] != "spec.pdf" || !strings.HasPrefix(fileMap["file_data"].(string), "data:application/pdf;base64,") {
		t.Fatalf("expected normalized PDF file block, got %+v", parts[1])
	}
	// 3. image/jpg + multiline base64 normalized to data:image/jpeg;base64,iVBORw0KGgo=
	imgMap, _ := parts[2]["image_url"].(map[string]interface{})
	if parts[2]["type"] != "image_url" || imgMap["url"] != "data:image/jpeg;base64,iVBORw0KGgo=" {
		t.Fatalf("expected normalized image_url block, got %+v", parts[2])
	}

	// Standard OpenAI tool message forbids image_url in role="tool", whereas AllowToolMediaParts=true (DeepSeek V4.1-Flash) permits it.
	stdTool := ChatMessage{
		Role:       "tool",
		ToolCallID: "call_1",
		Content:    "screenshot ready",
		Parts: []map[string]interface{}{
			{"type": "text", "text": "screenshot ready"},
			{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,iVBORw0KGgo="}},
		},
	}
	stdBytes, err := json.Marshal(stdTool)
	if err != nil {
		t.Fatalf("Marshal stdTool: %v", err)
	}
	if strings.Contains(string(stdBytes), "image_url") {
		t.Fatalf("standard OpenAI tool message must serialize string content without image_url: %s", string(stdBytes))
	}

	dsTool := stdTool
	dsTool.AllowToolMediaParts = true
	dsBytes, err := json.Marshal(dsTool)
	if err != nil {
		t.Fatalf("Marshal dsTool: %v", err)
	}
	if !strings.Contains(string(dsBytes), `"image_url"`) {
		t.Fatalf("AllowToolMediaParts=true must serialize multimodal array in role=tool: %s", string(dsBytes))
	}
	if cnt := strings.Count(string(dsBytes), "screenshot ready"); cnt != 1 {
		t.Fatalf("AllowToolMediaParts=true must not duplicate tool text content (got %d occurrences): %s", cnt, string(dsBytes))
	}

	// Refusal part extraction on UnmarshalJSON
	var msgWithRefusal ChatMessage
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":[{"type":"refusal","refusal":"Cannot fulfill request"}]}`), &msgWithRefusal); err != nil {
		t.Fatalf("Unmarshal refusal: %v", err)
	}
	if msgWithRefusal.Content != "Cannot fulfill request" {
		t.Fatalf("expected refusal text extracted into Content, got %q", msgWithRefusal.Content)
	}
}

package model

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// NormalizeImageMimeType canonicalizes common non-standard image MIME aliases
// (such as image/jpg -> image/jpeg) required by strict APIs like Anthropic Messages.
func NormalizeImageMimeType(mt string) string {
	clean := strings.ToLower(strings.TrimSpace(strings.Split(mt, ";")[0]))
	switch clean {
	case "image/jpg", "image/pjpeg":
		return "image/jpeg"
	case "image/x-png":
		return "image/png"
	default:
		return clean
	}
}

// StripBase64Whitespace removes ASCII whitespace/newlines inside base64 payloads.
func StripBase64Whitespace(b64 string) string {
	if !strings.ContainsAny(b64, " \t\r\n") {
		return b64
	}
	var b strings.Builder
	b.Grow(len(b64))
	for i := 0; i < len(b64); i++ {
		switch b64[i] {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			b.WriteByte(b64[i])
		}
	}
	return b.String()
}

// LooksLikeRawBase64Payload reports whether s looks like an inline base64 payload
// rather than a short file ID (e.g. "file-abc123"), URI ("gs://...", "https://..."), or path.
func LooksLikeRawBase64Payload(s string) bool {
	trimmed := StripBase64Whitespace(strings.TrimSpace(s))
	if len(trimmed) < 16 {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "gs://") ||
		strings.HasPrefix(lower, "file-") ||
		strings.HasPrefix(lower, "file_") ||
		strings.HasPrefix(lower, "files/") {
		return false
	}
	// Known binary magic headers in base64 (%PDF-, PNG, JPEG, GIF, WebP) are unambiguously base64 even if short in tests.
	for _, magic := range []string{"JVBERi0", "iVBORw0KGgo", "/9j/", "R0lGOD", "UklGR"} {
		if strings.HasPrefix(trimmed, magic) {
			return true
		}
	}
	if len(trimmed)%4 != 0 || len(trimmed) < 64 {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isB64 := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '+' || c == '/' || c == '=' || c == '-' || c == '_'
		if !isB64 {
			return false
		}
	}
	return true
}

// InferMimeFromFilenameAndBytes determines the MIME type from decoded bytes or filename extension.
func InferMimeFromFilenameAndBytes(filename string, raw []byte, fallback string) string {
	if len(raw) >= 5 && bytes.HasPrefix(raw, []byte("%PDF-")) {
		return "application/pdf"
	}
	if len(raw) >= 8 && bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	if len(raw) >= 3 && raw[0] == 0xff && raw[1] == 0xd8 && raw[2] == 0xff {
		return "image/jpeg"
	}
	if len(raw) >= 6 && (bytes.HasPrefix(raw, []byte("GIF87a")) || bytes.HasPrefix(raw, []byte("GIF89a"))) {
		return "image/gif"
	}
	if len(raw) >= 12 && bytes.HasPrefix(raw, []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch ext {
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".txt", ".log":
		return "text/plain"
	case ".md", ".markdown":
		return "text/markdown"
	case ".csv":
		return "text/csv"
	case ".tsv":
		return "text/tab-separated-values"
	case ".json", ".jsonl":
		return "application/json"
	case ".xml":
		return "application/xml"
	case ".yaml", ".yml":
		return "application/x-yaml"
	case ".html", ".htm":
		return "text/html"
	case ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".py", ".go", ".rs", ".java", ".c", ".cpp", ".h", ".sh", ".sql", ".toml", ".ini":
		return "text/plain"
	}
	if len(raw) > 0 && utf8.Valid(raw) && !bytes.ContainsRune(raw, 0) {
		return "text/plain"
	}
	return fallback
}

// DecodeBase64Flexible decodes standard or URL-safe base64 (padded or unpadded).
func DecodeBase64Flexible(b64 string) ([]byte, error) {
	clean := StripBase64Whitespace(strings.TrimSpace(b64))
	if data, err := base64.StdEncoding.DecodeString(clean); err == nil {
		return data, nil
	}
	if data, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(clean, "=")); err == nil {
		return data, nil
	}
	if data, err := base64.URLEncoding.DecodeString(clean); err == nil {
		return data, nil
	}
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(clean, "="))
}

// IsInlineTextMimeType reports whether mt represents a UTF-8 text document that OpenAI
// file/input_file blocks reject (OpenAI file blocks only accept application/pdf) and
// Anthropic document blocks require source.type="text".
func IsInlineTextMimeType(mt, filename string) bool {
	clean := strings.ToLower(strings.TrimSpace(strings.Split(mt, ";")[0]))
	if clean == "application/pdf" || strings.HasPrefix(clean, "image/") || strings.HasPrefix(clean, "audio/") || strings.HasPrefix(clean, "video/") {
		return false
	}
	if strings.HasPrefix(clean, "text/") {
		return true
	}
	switch clean {
	case "application/json", "application/ld+json", "application/xml", "application/xhtml+xml",
		"application/javascript", "application/typescript", "application/x-yaml", "application/yaml",
		"application/toml", "application/x-sh", "application/sql":
		return true
	}
	if clean == "" || clean == "application/octet-stream" {
		inferred := InferMimeFromFilenameAndBytes(filename, nil, "")
		return strings.HasPrefix(inferred, "text/") || inferred == "application/json" || inferred == "application/xml" || inferred == "application/x-yaml"
	}
	return false
}

// NormalizeDataURIOrRawBase64 inspects a data: URI or raw base64 string and returns:
// (normalizedDataURI, mimeType, cleanBase64, decodedTextIfUTF8TextDoc, isTextDoc, ok).
func NormalizeDataURIOrRawBase64(input, filename, defaultMime string) (dataURI, mimeType, cleanB64, textDoc string, isText bool, ok bool) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", "", "", "", false, false
	}
	if strings.HasPrefix(trimmed, "data:") {
		header, payload, found := strings.Cut(strings.TrimPrefix(trimmed, "data:"), ",")
		if !found || strings.TrimSpace(payload) == "" {
			return "", "", "", "", false, false
		}
		mt := strings.TrimSpace(strings.Split(header, ";")[0])
		isBase64 := strings.Contains(strings.ToLower(header), ";base64")
		if isBase64 {
			clean := StripBase64Whitespace(payload)
			raw, err := DecodeBase64Flexible(clean)
			if mt == "" || mt == "application/octet-stream" {
				mt = InferMimeFromFilenameAndBytes(filename, raw, defaultMime)
			}
			mt = NormalizeImageMimeType(mt)
			if err == nil && IsInlineTextMimeType(mt, filename) && utf8.Valid(raw) && !bytes.ContainsRune(raw, 0) {
				return fmt.Sprintf("data:%s;base64,%s", mt, clean), mt, clean, string(raw), true, true
			}
			if mt == "" {
				mt = defaultMime
			}
			return fmt.Sprintf("data:%s;base64,%s", mt, clean), mt, clean, "", false, true
		}
		// URL-encoded or plain data:text/...
		if mt == "" {
			mt = "text/plain"
		}
		if IsInlineTextMimeType(mt, filename) {
			return trimmed, mt, "", payload, true, true
		}
		b64 := base64.StdEncoding.EncodeToString([]byte(payload))
		return fmt.Sprintf("data:%s;base64,%s", mt, b64), mt, b64, "", false, true
	}

	if LooksLikeRawBase64Payload(trimmed) {
		clean := StripBase64Whitespace(trimmed)
		raw, err := DecodeBase64Flexible(clean)
		mt := InferMimeFromFilenameAndBytes(filename, raw, defaultMime)
		mt = NormalizeImageMimeType(mt)
		if mt == "" {
			mt = defaultMime
		}
		if err == nil && IsInlineTextMimeType(mt, filename) && utf8.Valid(raw) && !bytes.ContainsRune(raw, 0) {
			return fmt.Sprintf("data:%s;base64,%s", mt, clean), mt, clean, string(raw), true, true
		}
		return fmt.Sprintf("data:%s;base64,%s", mt, clean), mt, clean, "", false, true
	}
	return "", "", "", "", false, false
}

// FormatInlinedTextAttachment formats a decoded UTF-8 file attachment as a labeled text block.
func FormatInlinedTextAttachment(filename, content string) string {
	name := strings.TrimSpace(filename)
	if name == "" || name == "attachment" {
		return content
	}
	return fmt.Sprintf("[File: %s]\n%s", name, content)
}

// ExtractFileFieldsFromPart extracts filename, file_data, file_id, and file_url from either
// a flat Responses input_file part or a nested Chat Completions {"type":"file","file":{...}} part.
func ExtractFileFieldsFromPart(p map[string]interface{}) (filename, fileData, fileID, fileURL string) {
	filename, _ = p["filename"].(string)
	fileData, _ = p["file_data"].(string)
	fileID, _ = p["file_id"].(string)
	fileURL, _ = p["file_url"].(string)
	if fMap, ok := p["file"].(map[string]interface{}); ok {
		if strings.TrimSpace(filename) == "" {
			filename, _ = fMap["filename"].(string)
		}
		if strings.TrimSpace(fileData) == "" {
			fileData, _ = fMap["file_data"].(string)
		}
		if strings.TrimSpace(fileID) == "" {
			fileID, _ = fMap["file_id"].(string)
		}
		if strings.TrimSpace(fileURL) == "" {
			fileURL, _ = fMap["file_url"].(string)
		}
	}
	filename = strings.TrimSpace(filename)
	fileData = strings.TrimSpace(fileData)
	fileID = strings.TrimSpace(fileID)
	fileURL = strings.TrimSpace(fileURL)
	return
}

// ConvertPartsToOpenAIChatContent converts internal ChatMessage Parts into OpenAI Chat Completions
// content blocks, handling both "file" and "input_file", inlining UTF-8 text attachments (since
// OpenAI Chat "file" blocks only accept PDFs), and avoiding invalid "file_url" inside Chat "file" blocks.
func ConvertPartsToOpenAIChatContent(rawParts []map[string]interface{}) []map[string]interface{} {
	parts := make([]map[string]interface{}, 0, len(rawParts))
	for _, p := range rawParts {
		pType, _ := p["type"].(string)
		switch pType {
		case "input_text", "output_text", "text":
			textVal := ""
			if t, ok := p["text"].(string); ok {
				textVal = t
			} else if t, ok := p["input_text"].(string); ok {
				textVal = t
			}
			parts = append(parts, map[string]interface{}{"type": "text", "text": textVal})
		case "refusal":
			if rTxt, ok := p["refusal"].(string); ok && rTxt != "" {
				parts = append(parts, map[string]interface{}{"type": "text", "text": rTxt})
			}
		case "input_image", "image_url":
			var urlStr string
			var detail string
			if u, ok := p["image_url"].(string); ok {
				urlStr = u
			} else if uMap, ok := p["image_url"].(map[string]interface{}); ok {
				urlStr, _ = uMap["url"].(string)
				detail, _ = uMap["detail"].(string)
			} else if u, ok := p["url"].(string); ok {
				urlStr = u
			}
			if detail == "" {
				detail, _ = p["detail"].(string)
			}
			urlStr = strings.TrimSpace(urlStr)
			if dURI, mt, _, _, _, ok := NormalizeDataURIOrRawBase64(urlStr, "", "image/png"); ok && strings.HasPrefix(mt, "image/") {
				urlStr = dURI
			}
			imgObj := map[string]interface{}{"url": urlStr}
			if detail != "" {
				imgObj["detail"] = detail
			}
			parts = append(parts, map[string]interface{}{
				"type":      "image_url",
				"image_url": imgObj,
			})
		case "file", "input_file":
			filename, fileDataStr, fileID, fileURL := ExtractFileFieldsFromPart(p)
			if filename == "" {
				filename = "document.pdf"
			}
			sourceData := fileDataStr
			if sourceData == "" && strings.HasPrefix(fileURL, "data:") {
				sourceData = fileURL
			}
			if sourceData != "" {
				if dURI, mt, _, textDoc, isText, ok := NormalizeDataURIOrRawBase64(sourceData, filename, "application/pdf"); ok {
					if strings.HasPrefix(mt, "image/") {
						parts = append(parts, map[string]interface{}{
							"type":      "image_url",
							"image_url": map[string]interface{}{"url": dURI},
						})
					} else if isText {
						parts = append(parts, map[string]interface{}{
							"type": "text",
							"text": FormatInlinedTextAttachment(filename, textDoc),
						})
					} else {
						if !strings.Contains(filename, ".") && mt == "application/pdf" {
							filename += ".pdf"
						}
						parts = append(parts, map[string]interface{}{
							"type": "file",
							"file": map[string]interface{}{
								"filename":  filename,
								"file_data": dURI,
							},
						})
					}
					continue
				}
				if strings.HasPrefix(sourceData, "http://") || strings.HasPrefix(sourceData, "https://") {
					parts = append(parts, map[string]interface{}{
						"type": "text",
						"text": fmt.Sprintf("[Attached File: %s]", sourceData),
					})
					continue
				}
			}
			if fileID != "" {
				parts = append(parts, map[string]interface{}{
					"type": "file",
					"file": map[string]interface{}{"file_id": fileID},
				})
			} else if fileURL != "" {
				parts = append(parts, map[string]interface{}{
					"type": "text",
					"text": fmt.Sprintf("[Attached File: %s]", fileURL),
				})
			}
		default:
			parts = append(parts, p)
		}
	}
	return parts
}

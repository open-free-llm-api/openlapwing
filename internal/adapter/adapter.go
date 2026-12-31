package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

var (
	callSequence    atomic.Uint64
	mediaHTTPClient atomic.Pointer[http.Client]
)

// SetMediaHTTPClient sets a shared HTTP client (e.g. with proxy transport) for fetching remote media URLs.
func SetMediaHTTPClient(c *http.Client) {
	mediaHTTPClient.Store(c)
}

func nextCallID() string {
	return fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), callSequence.Add(1))
}

const (
	maxUpstreamResponseBytes int64 = 32 << 20
	maxUpstreamErrorBytes    int64 = 1 << 20
)

func readUpstreamBody(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = maxUpstreamResponseBytes
	}
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("upstream response body exceeds %d bytes", limit)
	}
	return b, nil
}

func readUpstreamErrorBody(r io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(r, maxUpstreamErrorBytes))
	if err != nil {
		return fmt.Sprintf("(failed to read error body: %v)", err)
	}
	return string(b)
}

func inferMimeTypeFromURI(uri string, fallback string) string {
	lower := strings.ToLower(strings.Split(uri, "?")[0])
	switch {
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".webp"):
		return "image/webp"
	case strings.HasSuffix(lower, ".gif"):
		return "image/gif"
	case strings.HasSuffix(lower, ".pdf"):
		return "application/pdf"
	case strings.HasSuffix(lower, ".mp3"):
		return "audio/mp3"
	case strings.HasSuffix(lower, ".wav"):
		return "audio/wav"
	case strings.HasSuffix(lower, ".ogg"):
		return "audio/ogg"
	case strings.HasSuffix(lower, ".flac"):
		return "audio/flac"
	case strings.HasSuffix(lower, ".mp4"):
		return "video/mp4"
	case strings.HasSuffix(lower, ".webm"):
		return "video/webm"
	case strings.HasSuffix(lower, ".txt"):
		return "text/plain"
	case strings.HasSuffix(lower, ".json"):
		return "application/json"
	default:
		if fallback != "" {
			return fallback
		}
		return "application/octet-stream"
	}
}

var (
	cgnatPrefix      = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix    = netip.MustParsePrefix("0.0.0.0/8")
	ietfProtoPrefix  = netip.MustParsePrefix("192.0.0.0/24")
	testNet1Prefix   = netip.MustParsePrefix("192.0.2.0/24")
	testNet2Prefix   = netip.MustParsePrefix("198.51.100.0/24")
	testNet3Prefix   = netip.MustParsePrefix("203.0.113.0/24")
	reservedV4Prefix = netip.MustParsePrefix("240.0.0.0/4")
	nat64WellKnown   = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local       = netip.MustParsePrefix("64:ff9b:1::/48")
)

func isSafePublicMediaIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return false
	}
	if addr.Is4() {
		if cgnatPrefix.Contains(addr) ||
			thisNetPrefix.Contains(addr) ||
			ietfProtoPrefix.Contains(addr) ||
			testNet1Prefix.Contains(addr) ||
			testNet2Prefix.Contains(addr) ||
			testNet3Prefix.Contains(addr) ||
			reservedV4Prefix.Contains(addr) {
			return false
		}
	}
	if addr.Is6() && (nat64WellKnown.Contains(addr) || nat64Local.Contains(addr)) {
		return false
	}
	// Keep 198.18.0.0/15 allowed for TUN Fake-IP DNS resolution (e.g., Clash/Surge).
	return true
}

func validateSafeMediaURL(u *url.URL) error {
	if u == nil {
		return errors.New("nil url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported media scheme: %s", u.Scheme)
	}
	host := strings.TrimRight(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" ||
		host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("blocked internal media host: %s", host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isSafePublicMediaIP(ip) {
			return fmt.Errorf("blocked non-public media IP: %s", ip.String())
		}
	}
	return nil
}

func checkHostDNSNotInternal(ctx context.Context, host string) error {
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(resolveCtx, "ip", host)
	if err != nil {
		return err
	}
	if len(ips) == 0 {
		return fmt.Errorf("no IP resolved for %s", host)
	}
	for _, ip := range ips {
		if !isSafePublicMediaIP(ip) {
			return fmt.Errorf("blocked non-public resolved IP %s for %s", ip.String(), host)
		}
	}
	return nil
}

func newSafeMediaDialContext(baseDialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if baseDialer == nil {
		baseDialer = &net.Dialer{Timeout: 3 * time.Second}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			if !isSafePublicMediaIP(ip) {
				return nil, fmt.Errorf("blocked non-public media IP: %s", ip.String())
			}
			return baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP resolved for %s", host)
		}
		for _, ip := range ips {
			if !isSafePublicMediaIP(ip) {
				return nil, fmt.Errorf("blocked non-public resolved IP %s for %s", ip.String(), host)
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, dialErr := baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func downloadURLAsInlineData(urlStr string) *model.GeminiPart {
	parsedURL, err := url.Parse(urlStr)
	if err != nil || validateSafeMediaURL(parsedURL) != nil {
		return &model.GeminiPart{Text: fmt.Sprintf("[Remote Media: %s]", urlStr)}
	}

	req, err := http.NewRequest("GET", urlStr, nil)
	if err != nil {
		return &model.GeminiPart{Text: fmt.Sprintf("[Remote Media: %s]", urlStr)}
	}

	var tr *http.Transport
	var customRT http.RoundTripper
	if shared := mediaHTTPClient.Load(); shared != nil && shared.Transport != nil {
		if dt, ok := shared.Transport.(*config.DynamicTransport); ok {
			if curTr := dt.Current(); curTr != nil {
				tr = curTr.Clone()
			}
		} else if sharedTr, ok := shared.Transport.(*http.Transport); ok {
			tr = sharedTr.Clone()
		} else {
			customRT = shared.Transport
		}
	}
	if tr == nil && customRT == nil {
		tr = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	if tr != nil {
		defer tr.CloseIdleConnections()
	}

	usesProxy := false
	if tr != nil && tr.Proxy != nil {
		if pURL, pErr := tr.Proxy(req); pErr == nil && pURL != nil {
			usesProxy = true
		}
	}

	if customRT != nil || usesProxy {
		// Pre-check DNS under proxy or custom transport to block locally resolved private/loopback IPs.
		if ip, parseErr := netip.ParseAddr(parsedURL.Hostname()); parseErr == nil && !isSafePublicMediaIP(ip) {
			return &model.GeminiPart{Text: fmt.Sprintf("[Remote Media: %s]", urlStr)}
		} else if parseErr != nil {
			if dnsErr := checkHostDNSNotInternal(req.Context(), parsedURL.Hostname()); dnsErr != nil && strings.HasPrefix(dnsErr.Error(), "blocked ") {
				return &model.GeminiPart{Text: fmt.Sprintf("[Remote Media: %s]", urlStr)}
			}
		}
	} else if tr != nil {
		tr.DialContext = newSafeMediaDialContext(&net.Dialer{Timeout: 3 * time.Second})
	}

	var activeRT http.RoundTripper = tr
	if customRT != nil {
		activeRT = customRT
	}

	client := &http.Client{
		Transport: activeRT,
		Timeout:   4 * time.Second,
		CheckRedirect: func(redirectReq *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if err := validateSafeMediaURL(redirectReq.URL); err != nil {
				return err
			}
			if usesProxy && tr != nil && tr.Proxy != nil {
				if pURL, pErr := tr.Proxy(redirectReq); pErr != nil || pURL == nil {
					return errors.New("blocked redirect bypassing media proxy")
				}
			}
			if customRT != nil || usesProxy {
				if dnsErr := checkHostDNSNotInternal(redirectReq.Context(), redirectReq.URL.Hostname()); dnsErr != nil && strings.HasPrefix(dnsErr.Error(), "blocked ") {
					return dnsErr
				}
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return &model.GeminiPart{Text: fmt.Sprintf("[Remote Media: %s]", urlStr)}
	}
	defer resp.Body.Close()

	const maxInlineBytes = 15 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInlineBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxInlineBytes {
		return &model.GeminiPart{Text: fmt.Sprintf("[Remote Media: %s]", urlStr)}
	}

	contentType := resp.Header.Get("Content-Type")
	mimeType := model.NormalizeImageMimeType(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	cleanPath := parsedURL.Path
	if mimeType == "" || mimeType == "application/octet-stream" {
		inferred := model.InferMimeFromFilenameAndBytes(cleanPath, data, "")
		if inferred == "" {
			inferred = inferMimeTypeFromURI(cleanPath, "")
		}
		if inferred == "" || inferred == "application/octet-stream" {
			sniffed := strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0])
			if sniffed != "" && sniffed != "application/octet-stream" {
				inferred = sniffed
			}
		}
		if inferred == "" || inferred == "application/octet-stream" {
			inferred = "image/jpeg"
		}
		mimeType = model.NormalizeImageMimeType(inferred)
	}
	// Gemini GenerateContent Part.text requires valid UTF-8 without NUL bytes
	// (https://ai.google.dev/api/caching#Part). If a remote server/CDN mislabels binary media
	// (such as PNG or PDF) with a text/* Content-Type, fall back to magic-byte MIME sniffing
	// and emit inlineData rather than corrupting Part.text with raw binary bytes.
	if model.IsInlineTextMimeType(mimeType, cleanPath) {
		if utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
			return &model.GeminiPart{
				Text: model.FormatInlinedTextAttachment(cleanPath, string(data)),
			}
		}
		mimeType = model.NormalizeImageMimeType(model.InferMimeFromFilenameAndBytes(cleanPath, data, "application/octet-stream"))
	}

	b64 := base64.StdEncoding.EncodeToString(data)
	return &model.GeminiPart{
		InlineData: map[string]string{
			"mimeType": mimeType,
			"data":     b64,
		},
	}
}

type UpstreamAdapter interface {
	Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error)
	ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error)
}

func NewRegistry() map[string]UpstreamAdapter {
	gcp := &GCPVertexAIAdapter{}
	studio := &GoogleAIStudioAdapter{}
	openai := &OpenAICompatibleAdapter{}
	openaiResp := &OpenAIResponsesAdapter{}
	anthropic := &AnthropicMessagesAdapter{}

	return map[string]UpstreamAdapter{
		"gcp_vertex_ai":        gcp,
		"vertex_ai":            gcp,
		"google_ai_studio":     studio,
		"ai_studio":            studio,
		"openai_compatible":    openai,
		"openai_chat":          openai,
		"openai_responses":     openaiResp,
		"openrouter":           openai,
		"nvidia":               openai,
		"seeapi":               openai,
		"see_api":              openai,
		"anthropic":            anthropic,
		"anthropic_messages":   anthropic,
		"anthropic_compatible": anthropic,
	}
}

func NormalizeModel(m string) string {
	return config.NormalizeModelID(m)
}

func ParseInputText(req model.CodexRequest) string {
	trimmed := strings.TrimSpace(string(req.Input))
	if len(req.Input) == 0 || trimmed == "" || trimmed == "null" {
		return "Hello"
	}
	var str string
	if err := json.Unmarshal(req.Input, &str); err == nil {
		return str
	}
	var arr []interface{}
	if err := json.Unmarshal(req.Input, &arr); err == nil {
		var parts []string
		for _, item := range arr {
			if m, ok := item.(map[string]interface{}); ok {
				if t, ok := m["text"].(string); ok && t != "" {
					parts = append(parts, t)
				} else if t, ok := m["input_text"].(string); ok && t != "" {
					parts = append(parts, t)
				} else if cStr, ok := m["content"].(string); ok && cStr != "" {
					parts = append(parts, cStr)
				} else if cArr, ok := m["content"].([]interface{}); ok {
					for _, sub := range cArr {
						if sm, ok := sub.(map[string]interface{}); ok {
							if st, ok := sm["text"].(string); ok && st != "" {
								parts = append(parts, st)
							} else if st, ok := sm["input_text"].(string); ok && st != "" {
								parts = append(parts, st)
							}
						}
					}
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return string(req.Input)
}

func SanitizeGeminiFunctionName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "fn_unnamed"
	}
	var b strings.Builder
	for i, r := range name {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := (r >= '0' && r <= '9')
		isAllowedSpecial := r == '_' || r == '.' || r == ':' || r == '-'

		if i == 0 {
			if isAlpha || r == '_' {
				b.WriteRune(r)
			} else if isDigit || isAllowedSpecial {
				b.WriteString("fn_")
				b.WriteRune(r)
			} else {
				b.WriteString("fn_")
			}
		} else {
			if isAlpha || isDigit || isAllowedSpecial {
				b.WriteRune(r)
			} else {
				b.WriteRune('_')
			}
		}
	}
	res := b.String()
	if len(res) > 128 {
		res = res[:128]
	}
	return res
}

func isGeminiServerSideToolPart(p model.GeminiPart) bool {
	return len(p.ToolCall) > 0 || len(p.ToolResponse) > 0 || len(p.ExecutableCode) > 0 || len(p.CodeExecutionResult) > 0
}

func isValidGeminiPart(p model.GeminiPart) bool {
	if strings.TrimSpace(p.Text) != "" {
		return true
	}
	if p.FunctionCall != nil && strings.TrimSpace(p.FunctionCall.Name) != "" {
		return true
	}
	if p.FunctionResponse != nil && strings.TrimSpace(p.FunctionResponse.Name) != "" {
		return true
	}
	if len(p.InlineData) > 0 && p.InlineData["data"] != "" {
		return true
	}
	if len(p.FileData) > 0 && p.FileData["fileUri"] != "" {
		return true
	}
	if isGeminiServerSideToolPart(p) {
		return true
	}
	return false
}

func cleanGeminiSchema(val interface{}) interface{} {
	var defs map[string]interface{}
	if rootMap, ok := val.(map[string]interface{}); ok {
		defs = make(map[string]interface{})
		if d, ok := rootMap["$defs"].(map[string]interface{}); ok {
			for k, v := range d {
				defs[k] = v
			}
		}
		if d, ok := rootMap["definitions"].(map[string]interface{}); ok {
			for k, v := range d {
				defs[k] = v
			}
		}
	}
	return cleanGeminiSchemaRecursive(val, defs, 0)
}

func cleanGeminiSchemaRecursive(val interface{}, defs map[string]interface{}, depth int) interface{} {
	if depth > 12 {
		return map[string]interface{}{"type": "string"}
	}
	switch v := val.(type) {
	case map[string]interface{}:
		localDefs := defs
		if d1, ok1 := v["$defs"].(map[string]interface{}); ok1 {
			mergedDefs := make(map[string]interface{}, len(defs)+len(d1))
			for k, dv := range defs {
				mergedDefs[k] = dv
			}
			for k, dv := range d1 {
				mergedDefs[k] = dv
			}
			localDefs = mergedDefs
		}
		if d2, ok2 := v["definitions"].(map[string]interface{}); ok2 {
			mergedDefs := make(map[string]interface{}, len(localDefs)+len(d2))
			for k, dv := range localDefs {
				mergedDefs[k] = dv
			}
			for k, dv := range d2 {
				mergedDefs[k] = dv
			}
			localDefs = mergedDefs
		}

		if ref, ok := v["$ref"].(string); ok && localDefs != nil {
			refName := strings.TrimPrefix(ref, "#/$defs/")
			refName = strings.TrimPrefix(refName, "#/definitions/")
			if target, exists := localDefs[refName]; exists {
				return cleanGeminiSchemaRecursive(target, localDefs, depth+1)
			}
		}

		res := make(map[string]interface{})
		var allOfMaps []map[string]interface{}
		var inferredConstType string
		for k, item := range v {
			switch k {
			case "properties":
				// Preserve user parameter names without filtering against JSON Schema keywords.
				if propsMap, ok := item.(map[string]interface{}); ok {
					cleanedProps := make(map[string]interface{}, len(propsMap))
					for propName, propSchema := range propsMap {
						cleanedProps[propName] = cleanGeminiSchemaRecursive(propSchema, localDefs, depth+1)
					}
					res["properties"] = cleanedProps
				}
				continue
			case "const":
				if item == nil {
					res["nullable"] = true
				} else if s, ok := item.(string); ok {
					res["enum"] = []string{s}
					inferredConstType = "string"
				} else {
					switch num := item.(type) {
					case bool:
						inferredConstType = "boolean"
					case int, int64, int32:
						inferredConstType = "integer"
					case float64:
						if float64(int64(num)) == num {
							inferredConstType = "integer"
						} else {
							inferredConstType = "number"
						}
					default:
						inferredConstType = "string"
					}
				}
				continue
			case "enum":
				switch rawEnum := item.(type) {
				case []string:
					if len(rawEnum) > 0 {
						res["enum"] = rawEnum
					}
				case []interface{}:
					var strVals []string
					nonString := false
					for _, ev := range rawEnum {
						if ev == nil {
							res["nullable"] = true
							continue
						}
						if s, ok := ev.(string); ok {
							strVals = append(strVals, s)
						} else {
							nonString = true
						}
					}
					if !nonString && len(strVals) > 0 {
						res["enum"] = strVals
					}
				}
				continue
			case "format":
				if fStr, ok := item.(string); ok {
					if fStr == "enum" || fStr == "date-time" {
						res["format"] = fStr
					}
				}
				continue
			case "type":
				if typeArr, ok := item.([]interface{}); ok {
					var primaryType string
					hasNull := false
					for _, t := range typeArr {
						if ts, ok := t.(string); ok {
							if ts == "null" {
								hasNull = true
							} else if primaryType == "" {
								primaryType = ts
							}
						}
					}
					if primaryType != "" {
						res["type"] = primaryType
					} else {
						res["type"] = "string"
					}
					if hasNull {
						res["nullable"] = true
					}
					continue
				}
				if ts, ok := item.(string); ok {
					if strings.EqualFold(ts, "null") {
						res["type"] = "string"
						res["nullable"] = true
					} else if ts != "" {
						res["type"] = ts
					}
				}
				continue
			case "allOf":
				if branches, ok := item.([]interface{}); ok {
					for _, br := range branches {
						if cleanedBr, ok := cleanGeminiSchemaRecursive(br, localDefs, depth+1).(map[string]interface{}); ok {
							allOfMaps = append(allOfMaps, cleanedBr)
						}
					}
				}
				continue
			case "anyOf", "oneOf":
				if branches, ok := item.([]interface{}); ok {
					var nonNull []interface{}
					hasNull := false
					for _, br := range branches {
						if brMap, ok := br.(map[string]interface{}); ok {
							if brType, _ := brMap["type"].(string); brType == "null" {
								hasNull = true
								continue
							}
							// Drop constraint-only branches (e.g. {"required": ["a"]}) lacking a type structure.
							isStructural := false
							for _, structKey := range []string{"type", "properties", "items", "enum", "const", "$ref", "anyOf", "oneOf", "allOf"} {
								if _, exists := brMap[structKey]; exists {
									isStructural = true
									break
								}
							}
							if !isStructural {
								continue
							}
						}
						nonNull = append(nonNull, cleanGeminiSchemaRecursive(br, localDefs, depth+1))
					}
					if hasNull {
						res["nullable"] = true
					}
					if len(nonNull) == 1 {
						if singleMap, ok := nonNull[0].(map[string]interface{}); ok {
							for sk, sv := range singleMap {
								if _, exists := res[sk]; !exists {
									res[sk] = sv
								}
							}
							continue
						}
					} else if len(nonNull) > 1 {
						res["anyOf"] = nonNull
						continue
					}
				}
				continue
			// Whitelist Gemini Schema protobuf fields to avoid 400 errors on unknown keywords.
			case "title", "description", "nullable", "items", "minItems", "maxItems",
				"propertyOrdering", "required", "minProperties", "maxProperties",
				"minimum", "maximum", "minLength", "maxLength", "pattern", "example":
				res[k] = cleanGeminiSchemaRecursive(item, localDefs, depth+1)
			default:
				continue
			}
		}
		if inferredConstType != "" {
			if _, hasType := res["type"]; !hasType {
				res["type"] = inferredConstType
			}
		}
		if len(allOfMaps) > 0 {
			var mergedReq []string
			seenReq := map[string]bool{}
			addReq := func(raw interface{}) {
				switch rList := raw.(type) {
				case []string:
					for _, rk := range rList {
						if !seenReq[rk] {
							seenReq[rk] = true
							mergedReq = append(mergedReq, rk)
						}
					}
				case []interface{}:
					for _, it := range rList {
						if rk, ok := it.(string); ok && !seenReq[rk] {
							seenReq[rk] = true
							mergedReq = append(mergedReq, rk)
						}
					}
				}
			}
			if existingReq, ok := res["required"]; ok {
				addReq(existingReq)
			}
			for _, brMap := range allOfMaps {
				if brProps, ok := brMap["properties"].(map[string]interface{}); ok && len(brProps) > 0 {
					dstProps, ok := res["properties"].(map[string]interface{})
					if !ok || dstProps == nil {
						dstProps = make(map[string]interface{})
						res["properties"] = dstProps
					}
					for pk, pv := range brProps {
						if _, exists := dstProps[pk]; !exists {
							dstProps[pk] = pv
						}
					}
					if _, hasType := res["type"]; !hasType {
						res["type"] = "object"
					}
				}
				if brReq, ok := brMap["required"]; ok {
					addReq(brReq)
				}
				for bk, bv := range brMap {
					if bk == "properties" || bk == "required" || bk == "_value" {
						continue
					}
					if _, exists := res[bk]; !exists {
						res[bk] = bv
					}
				}
			}
			// Drop placeholder _value injected for empty objects once real properties are merged.
			if dstProps, ok := res["properties"].(map[string]interface{}); ok && len(dstProps) > 1 {
				delete(dstProps, "_value")
			}
			if len(mergedReq) > 0 {
				res["required"] = mergedReq
			}
		}

		// Gemini Schema.enum only allows STRING values.
		if _, hasEnum := res["enum"]; hasEnum {
			if tStr, _ := res["type"].(string); tStr == "" {
				res["type"] = "string"
			} else if !strings.EqualFold(tStr, "string") {
				delete(res, "enum")
			}
		}
		if _, hasType := res["type"]; !hasType {
			if _, hasProps := res["properties"]; hasProps {
				res["type"] = "object"
			} else if _, hasItems := res["items"]; hasItems {
				res["type"] = "array"
			}
		}

		// Gemini rejects anyOf alongside properties or items; prefer concrete structure.
		if _, hasProps := res["properties"]; hasProps {
			delete(res, "anyOf")
		} else if _, hasItems := res["items"]; hasItems {
			delete(res, "anyOf")
		}

		if t, _ := res["type"].(string); strings.EqualFold(t, "object") {
			delete(res, "items")
			props, hasProps := res["properties"].(map[string]interface{})
			if !hasProps || len(props) == 0 {
				valSchema := map[string]interface{}{"type": "string"}
				if apMap, ok := v["additionalProperties"].(map[string]interface{}); ok {
					if cleanedAP, ok := cleanGeminiSchemaRecursive(apMap, localDefs, depth+1).(map[string]interface{}); ok && len(cleanedAP) > 0 {
						valSchema = cleanedAP
					}
				}
				props = map[string]interface{}{"_value": valSchema}
				res["properties"] = props
			}
			// Drop dangling required entries absent from properties to prevent 400 errors.
			if reqRaw, hasReq := res["required"]; hasReq {
				var validReq []string
				switch rList := reqRaw.(type) {
				case []string:
					for _, rk := range rList {
						if _, ok := props[rk]; ok {
							validReq = append(validReq, rk)
						}
					}
				case []interface{}:
					for _, item := range rList {
						if rk, ok := item.(string); ok {
							if _, exists := props[rk]; exists {
								validReq = append(validReq, rk)
							}
						}
					}
				}
				if len(validReq) > 0 {
					res["required"] = validReq
				} else {
					delete(res, "required")
				}
			}
		} else if strings.EqualFold(t, "array") {
			delete(res, "required")
			delete(res, "properties")
			if existingItemsMap, ok := res["items"].(map[string]interface{}); !ok || len(existingItemsMap) == 0 {
				itemSchema := map[string]interface{}{"type": "string"}
				if tupleItems, ok := res["items"].([]interface{}); ok && len(tupleItems) > 0 {
					if cleanedFirst, ok := cleanGeminiSchemaRecursive(tupleItems[0], localDefs, depth+1).(map[string]interface{}); ok && len(cleanedFirst) > 0 {
						itemSchema = cleanedFirst
					}
				} else if pItems, ok := v["prefixItems"].([]interface{}); ok && len(pItems) > 0 {
					if cleanedFirst, ok := cleanGeminiSchemaRecursive(pItems[0], localDefs, depth+1).(map[string]interface{}); ok && len(cleanedFirst) > 0 {
						itemSchema = cleanedFirst
					}
				}
				res["items"] = itemSchema
			}
		} else {
			delete(res, "required")
			delete(res, "properties")
			delete(res, "items")
		}

		// Default empty or typeless schemas to string to prevent Vertex AI 400 errors.
		if _, hasType := res["type"]; !hasType {
			if _, hasAnyOf := res["anyOf"]; !hasAnyOf {
				res["type"] = "string"
			}
		}
		return res
	case []interface{}:
		res := make([]interface{}, len(v))
		for i, item := range v {
			res[i] = cleanGeminiSchemaRecursive(item, defs, depth+1)
		}
		return res
	default:
		return val
	}
}

func BuildGeminiRequest(req model.CodexRequest) model.GeminiRequest {
	gReq, _ := BuildGeminiRequestWithOptions(req, req.Model, false)
	return gReq
}

func BuildGeminiRequestWithOptions(req model.CodexRequest, targetModel string, stripCallIDs bool) (model.GeminiRequest, map[string]string) {
	return BuildGeminiRequestForProvider(req, targetModel, stripCallIDs, "")
}

func isLegacyNonThinkingModel(effectiveModel string) bool {
	return strings.Contains(effectiveModel, "gemini-1.0") ||
		strings.Contains(effectiveModel, "gemini-1.5") ||
		(strings.Contains(effectiveModel, "gemini-2.0") && !strings.Contains(effectiveModel, "thinking"))
}

// isNonThinkingGeminiModel identifies open Gemma models, classifiers, and specialized media/live endpoints
// that reject thinkingConfig with HTTP 400.
func isNonThinkingGeminiModel(lower string) bool {
	if isLegacyNonThinkingModel(lower) {
		return true
	}
	for _, tok := range []string{
		"gemma", "decision", "image", "imagen", "banana",
		"tts", "embedding", "transcribe", "robotics",
		"veo", "lyria", "genie", "gemini-omni",
	} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return strings.HasSuffix(lower, "-live") || strings.Contains(lower, "-live-") || strings.HasPrefix(lower, "gemini-live")
}

func usesGeminiThinkingBudget(lower string) bool {
	return strings.Contains(lower, "gemini-2.5") ||
		(strings.Contains(lower, "gemini-2.0") && strings.Contains(lower, "thinking"))
}

// isModernGeminiThinkingModel reports whether the model uses Gemini 3/3.8/4/Helium thinkingLevel controls.
// Defaults to true for modern gemini-* chat models (including codenames like gemini-helium and *-latest aliases).
func isModernGeminiThinkingModel(lower string) bool {
	if isNonThinkingGeminiModel(lower) || usesGeminiThinkingBudget(lower) {
		return false
	}
	return strings.Contains(lower, "gemini")
}

// supportsGeminiMinimalThinking reports whether thinkingLevel="MINIMAL" is accepted without HTTP 400.
// Gemini 4 (Carbon/Neon/Hydrogen/Argon) and Gemini 3.6/3.8 Flash reject MINIMAL; Gemini Helium,
// Flash-Lite models, and earlier Gemini 3 Flash models support MINIMAL.
func supportsGeminiMinimalThinking(lower string) bool {
	if strings.Contains(lower, "helium") || strings.Contains(lower, "flash-lite") {
		return true
	}
	if strings.Contains(lower, "gemini-4") || strings.Contains(lower, "gemini-3.8") || strings.Contains(lower, "gemini-3.6") {
		return false
	}
	return strings.Contains(lower, "flash")
}

// supportsGeminiXHighThinking reports whether thinkingLevel="XHIGH" is accepted without HTTP 400.
// Supported on Gemini Helium, Gemini 4 Hydrogen, and Gemini 4 Neon (Carbon/Argon/Gemini 3 cap at HIGH).
func supportsGeminiXHighThinking(lower string) bool {
	return strings.Contains(lower, "helium") ||
		strings.Contains(lower, "gemini-4-hydrogen") ||
		strings.Contains(lower, "gemini-4-neon")
}

// supportsGeminiMultimodalFunctionResponse reports whether the Gemini model accepts
// nested FunctionResponse.parts (FunctionResponsePart inlineData / fileData inside functionResponse),
// defined for Gemini 3+ (3, 3.8, 4, Helium) per https://ai.google.dev/gemini-api/docs/function-calling#multimodal
// and https://ai.google.dev/api/caching#FunctionResponse.
func supportsGeminiMultimodalFunctionResponse(lower string) bool {
	return isModernGeminiThinkingModel(lower)
}

func hasFunctionCallPart(parts []model.GeminiPart) bool {
	for _, p := range parts {
		if p.FunctionCall != nil {
			return true
		}
	}
	return false
}

func hasFunctionResponsePart(parts []model.GeminiPart) bool {
	for _, p := range parts {
		if p.FunctionResponse != nil {
			return true
		}
	}
	return false
}

func BuildGeminiRequestForProvider(req model.CodexRequest, targetModel string, stripCallIDs bool, providerName string) (model.GeminiRequest, map[string]string) {
	var contents []model.GeminiContent
	sanitizedToOriginal := make(map[string]string)

	effectiveModel := strings.ToLower(NormalizeModel(targetModel))
	if effectiveModel == "" {
		effectiveModel = strings.ToLower(NormalizeModel(req.Model))
	}
	isLegacyNonThinking := isLegacyNonThinkingModel(effectiveModel)

	// Pre-compute unique sanitized names so declarations, call history, and toolConfig match.
	origToSanitized := make(map[string]string)
	usedSanitized := make(map[string]bool)
	var decls []model.OpenAIFunction
	hasWebSearch := false
	for _, t := range req.Tools {
		if t.Type == "web_search" || t.Type == "google_search" || t.Type == "web_search_preview" {
			hasWebSearch = true
			continue
		}
		fnName := strings.TrimSpace(t.Function.Name)
		if fnName == "" {
			continue
		}
		if _, dupOrig := origToSanitized[fnName]; dupOrig {
			continue
		}
		baseSan := SanitizeGeminiFunctionName(fnName)
		sanitized := baseSan
		for suffix := 2; usedSanitized[sanitized]; suffix++ {
			suffixStr := fmt.Sprintf("_%d", suffix)
			maxBase := 128 - len(suffixStr)
			trimmedBase := baseSan
			if len(trimmedBase) > maxBase {
				trimmedBase = trimmedBase[:maxBase]
			}
			sanitized = trimmedBase + suffixStr
		}
		usedSanitized[sanitized] = true
		origToSanitized[fnName] = sanitized
		if sanitized != fnName {
			sanitizedToOriginal[sanitized] = fnName
		}

		cleanFn := t.Function
		cleanFn.Name = sanitized
		if t.Type == "custom" && cleanFn.Parameters == nil {
			// Synthesize an input-string schema for Codex freeform/custom tools.
			cleanFn.Parameters = t.SynthesizedCustomParameters()
		} else if cleanFn.Parameters != nil {
			// Omit parameters for zero-arg object schemas to avoid injecting a placeholder property.
			rawProps, _ := cleanFn.Parameters["properties"].(map[string]interface{})
			ap := cleanFn.Parameters["additionalProperties"]
			_, apIsMap := ap.(map[string]interface{})
			apIsTrue, _ := ap.(bool)
			if rawType, _ := cleanFn.Parameters["type"].(string); strings.EqualFold(rawType, "object") && len(rawProps) == 0 && !apIsMap && !apIsTrue {
				cleanFn.Parameters = nil
			} else if cleaned, ok := cleanGeminiSchema(cleanFn.Parameters).(map[string]interface{}); ok {
				cleanFn.Parameters = cleaned
			}
		}
		decls = append(decls, cleanFn)
	}

	resolveGeminiFnName := func(raw string) string {
		trimmed := strings.TrimSpace(raw)
		if mapped, ok := origToSanitized[trimmed]; ok {
			return mapped
		}
		return SanitizeGeminiFunctionName(trimmed)
	}

	messages := RequestMessages(req)
	var systemParts []model.GeminiPart
	names := map[string]string{}
	for _, m := range messages {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" && tc.Function.Name != "" {
				names[tc.ID] = tc.Function.Name
			}
		}
	}

	// Pair assistant tool_calls 1:1 with adjacent tool responses so reused call_ids across turns
	// stay aligned and parallel Responses function_calls share the first turn's thoughtSignature.
	keptCallByMsg := make([]map[int]bool, len(messages))
	keptToolMsg := make([]bool, len(messages))
	pairedToolFnName := make([]string, len(messages))
	for start := 0; start < len(messages); {
		if messages[start].Role != "assistant" {
			start++
			continue
		}
		end := start
		for end < len(messages) && messages[end].Role == "assistant" {
			end++
		}
		toolEnd := end
		for toolEnd < len(messages) && (messages[toolEnd].Role == "tool" || messages[toolEnd].Role == "system" || messages[toolEnd].Role == "developer") {
			toolEnd++
		}

		groupCands := make([]map[int]bool, end-start)
		groupToolIndices := make([]int, 0)
		usedToolInWindow := make(map[int]bool)
		firstKeptHasSig := false
		foundFirstKept := false
		totalCands := 0

		for msgIdx := start; msgIdx < end; msgIdx++ {
			m := messages[msgIdx]
			if len(m.ToolCalls) == 0 {
				continue
			}
			cands := make(map[int]bool)
			for tcIdx, tc := range m.ToolCalls {
				if tc.ID == "" {
					continue
				}
				saved, savedProv, savedModel := recalledGeminiCallWithOrigin(tc.ID)
				if saved.FunctionCall == nil {
					if sig := extractThoughtSignatureFromExtra(tc.ExtraContent); sig != "" {
						saved = model.GeminiPart{
							ThoughtSignature: sig,
							FunctionCall:     &model.GeminiFunctionCall{ID: tc.ID, Name: resolveGeminiFnName(tc.Function.Name)},
						}
						savedProv = providerName
						savedModel = effectiveModel
					} else {
						continue
					}
				}
				if providerName != "" && savedProv != "" && savedProv != providerName {
					continue
				}
				if effectiveModel != "" && savedModel != "" && !strings.EqualFold(savedModel, effectiveModel) {
					continue
				}
				matchedToolIdx := -1
				for tIdx := end; tIdx < toolEnd; tIdx++ {
					if usedToolInWindow[tIdx] || messages[tIdx].Role != "tool" {
						continue
					}
					if messages[tIdx].ToolCallID == tc.ID {
						matchedToolIdx = tIdx
						break
					}
				}
				if matchedToolIdx < 0 {
					continue
				}
				usedToolInWindow[matchedToolIdx] = true
				groupToolIndices = append(groupToolIndices, matchedToolIdx)
				if tc.Function.Name != "" {
					pairedToolFnName[matchedToolIdx] = tc.Function.Name
				}
				cands[tcIdx] = true
				totalCands++
				if !foundFirstKept {
					foundFirstKept = true
					firstKeptHasSig = saved.ThoughtSignature != ""
				}
			}
			groupCands[msgIdx-start] = cands
		}
		if totalCands > 0 && (isLegacyNonThinking || firstKeptHasSig) {
			for offset, cands := range groupCands {
				if len(cands) == 0 {
					continue
				}
				keptCallByMsg[start+offset] = cands
			}
			for _, tIdx := range groupToolIndices {
				keptToolMsg[tIdx] = true
			}
		}
		start = end
	}

	nestToolMedia := supportsGeminiMultimodalFunctionResponse(effectiveModel)
	var deferredToolMedia []model.GeminiPart
	var deferredReminders []model.GeminiPart
	flushDeferredAfterToolRun := func() {
		if len(deferredToolMedia) > 0 {
			contents = append(contents, model.GeminiContent{
				Role:  "user",
				Parts: deferredToolMedia,
			})
			deferredToolMedia = nil
		}
		if len(deferredReminders) > 0 {
			contents = append(contents, model.GeminiContent{
				Role:  "user",
				Parts: deferredReminders,
			})
			deferredReminders = nil
		}
	}

	if len(messages) > 0 {
		for msgIdx, m := range messages {
			if m.Role != "tool" && m.Role != "system" && m.Role != "developer" {
				flushDeferredAfterToolRun()
			}
			if m.Role == "system" || m.Role == "developer" {
				sysText := strings.TrimSpace(m.Content)
				if sysText == "" && len(m.Parts) > 0 {
					var textParts []string
					for _, p := range m.Parts {
						if t, ok := p["text"].(string); ok && strings.TrimSpace(t) != "" {
							textParts = append(textParts, t)
						} else if t, ok := p["input_text"].(string); ok && strings.TrimSpace(t) != "" {
							textParts = append(textParts, t)
						}
					}
					sysText = strings.TrimSpace(strings.Join(textParts, "\n"))
				}
				if sysText != "" {
					if len(contents) == 0 {
						systemParts = append(systemParts, model.GeminiPart{Text: sysText})
					} else if hasFunctionCallPart(contents[len(contents)-1].Parts) || hasFunctionResponsePart(contents[len(contents)-1].Parts) || len(deferredToolMedia) > 0 {
						// Gemini Function Calling requires every parallel FunctionCall turn to be immediately followed
						// by a single contiguous FunctionResponse turn with a 1:1 response count
						// (https://ai.google.dev/gemini-api/docs/function-calling). Defer mid-tool-window
						// system/developer reminders (even between sibling tool results) until all FunctionResponses finish.
						deferredReminders = append(deferredReminders, model.GeminiPart{Text: "[System Instruction]\n" + sysText})
					} else {
						contents = append(contents, model.GeminiContent{
							Role:  "user",
							Parts: []model.GeminiPart{{Text: "[System Instruction]\n" + sysText}},
						})
					}
				}
				continue
			}
			role := "user"
			if m.Role == "assistant" {
				role = "model"
			}

			if m.Role == "tool" {
				originalID := ""
				name := pairedToolFnName[msgIdx]
				if name == "" {
					name = names[m.ToolCallID]
				}
				saved := recalledGeminiCall(m.ToolCallID)
				if saved.FunctionCall != nil {
					if originalID == "" {
						originalID = saved.FunctionCall.ID
					}
					if saved.FunctionCall.Name != "" {
						name = saved.FunctionCall.Name
					}
				}
				if stripCallIDs {
					originalID = ""
				}
				if name == "" {
					name = "tool_call"
				}
				if saved.FunctionCall == nil || saved.FunctionCall.Name == "" {
					name = resolveGeminiFnName(name)
				}

				respContent := m.Content
				if respContent == "" {
					respContent = "{}"
				}

				// Emit FunctionResponse only when paired 1:1 with a retained FunctionCall; otherwise degrade to text while keeping media parts.
				if !keptToolMsg[msgIdx] {
					fallbackParts := []model.GeminiPart{
						{Text: fmt.Sprintf("Earlier turn summary: the %s tool returned:\n%s", name, respContent)},
					}
					for _, extraPart := range m.Parts {
						if gp := convertMapToGeminiMediaPart(extraPart); gp != nil {
							fallbackParts = append(fallbackParts, *gp)
						}
					}
					contents = append(contents, model.GeminiContent{
						Role:  "user",
						Parts: fallbackParts,
					})
					continue
				}

				var nestedFRParts []model.GeminiPart
				for _, extraPart := range m.Parts {
					gp := convertMapToGeminiMediaPart(extraPart)
					if gp == nil {
						continue
					}
					// FunctionResponsePart only allows inlineData and fileData; fold text fallbacks into response.result.
					if len(gp.InlineData) > 0 || len(gp.FileData) > 0 {
						if nestToolMedia {
							nestedFRParts = append(nestedFRParts, *gp)
						} else {
							deferredToolMedia = append(deferredToolMedia, *gp)
						}
					} else if strings.TrimSpace(gp.Text) != "" {
						if respContent == "{}" {
							respContent = gp.Text
						} else {
							respContent = respContent + "\n" + gp.Text
						}
					}
				}

				contents = append(contents, model.GeminiContent{
					Role: "user",
					Parts: []model.GeminiPart{
						{
							FunctionResponse: &model.GeminiFunctionResponse{
								ID:   originalID,
								Name: name,
								Response: map[string]interface{}{
									"result": respContent,
								},
								Parts: nestedFRParts,
							},
						},
					},
				})
				continue
			}

			var parts []model.GeminiPart
			if len(m.Parts) > 0 {
				for _, part := range m.Parts {
					if text, ok := part["text"].(string); ok && strings.TrimSpace(text) != "" {
						parts = append(parts, model.GeminiPart{Text: text})
						continue
					}
					if text, ok := part["input_text"].(string); ok && strings.TrimSpace(text) != "" {
						parts = append(parts, model.GeminiPart{Text: text})
						continue
					}
					if gp := convertMapToGeminiMediaPart(part); gp != nil {
						parts = append(parts, *gp)
						continue
					}
				}
			} else if strings.TrimSpace(m.Content) != "" {
				parts = append(parts, model.GeminiPart{Text: m.Content})
			}
			for tcIdx, tc := range m.ToolCalls {
				saved := recalledGeminiCall(tc.ID)
				if saved.FunctionCall == nil {
					if sig := extractThoughtSignatureFromExtra(tc.ExtraContent); sig != "" {
						saved = model.GeminiPart{
							ThoughtSignature: sig,
							FunctionCall:     &model.GeminiFunctionCall{ID: tc.ID, Name: resolveGeminiFnName(tc.Function.Name)},
						}
					}
				}
				originalID := ""
				if saved.FunctionCall != nil && !stripCallIDs {
					originalID = saved.FunctionCall.ID
				}
				var args map[string]interface{}
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil || args == nil {
					args = make(map[string]interface{})
				}
				fnName := tc.Function.Name
				if saved.FunctionCall != nil && saved.FunctionCall.Name != "" {
					fnName = saved.FunctionCall.Name
				} else {
					if fnName == "" {
						fnName = "tool_call"
					}
					fnName = resolveGeminiFnName(fnName)
				}

				if keptCallByMsg[msgIdx] == nil || !keptCallByMsg[msgIdx][tcIdx] {
					callDesc := fmt.Sprintf("Earlier turn summary: invoked the %s tool with input %s.", fnName, tc.Function.Arguments)
					parts = append(parts, model.GeminiPart{Text: callDesc})
				} else {
					if prefix := recalledGeminiPrefixParts(tc.ID); len(prefix) > 0 {
						parts = append(parts, prefix...)
					}
					parts = append(parts, model.GeminiPart{
						ThoughtSignature: saved.ThoughtSignature,
						FunctionCall: &model.GeminiFunctionCall{
							ID:   originalID,
							Name: fnName,
							Args: args,
						},
					})
				}
			}

			// Drop empty parts to avoid GCP 400 on uninitialized oneof data fields.
			var validParts []model.GeminiPart
			for _, p := range parts {
				if isValidGeminiPart(p) {
					validParts = append(validParts, p)
				}
			}

			if len(validParts) > 0 {
				contents = append(contents, model.GeminiContent{
					Role:  role,
					Parts: validParts,
				})
			}
		}
		flushDeferredAfterToolRun()
	} else {
		prompt := ParseInputText(req)
		contents = append(contents, model.GeminiContent{
			Role: "user",
			Parts: []model.GeminiPart{
				{Text: prompt},
			},
		})
	}

	// Merge adjacent same-role turns, keeping functionResponse separate from plain text user turns
	// because Vertex AI / Gemini rejects mixed functionResponse + text user turns.
	var mergedContents []model.GeminiContent
	for _, c := range contents {
		var validParts []model.GeminiPart
		for _, p := range c.Parts {
			if isValidGeminiPart(p) {
				validParts = append(validParts, p)
			}
		}
		if len(validParts) == 0 {
			continue
		}

		var partChunks [][]model.GeminiPart
		if c.Role == "user" && hasFunctionResponsePart(validParts) {
			var frParts, restParts []model.GeminiPart
			for _, p := range validParts {
				if p.FunctionResponse != nil {
					frParts = append(frParts, p)
				} else {
					restParts = append(restParts, p)
				}
			}
			if len(frParts) > 0 {
				partChunks = append(partChunks, frParts)
			}
			if len(restParts) > 0 {
				partChunks = append(partChunks, restParts)
			}
		} else {
			partChunks = append(partChunks, validParts)
		}

		for _, ps := range partChunks {
			if n := len(mergedContents); n > 0 && mergedContents[n-1].Role == c.Role &&
				(c.Role != "user" || hasFunctionResponsePart(mergedContents[n-1].Parts) == hasFunctionResponsePart(ps)) {
				mergedContents[n-1].Parts = append(mergedContents[n-1].Parts, ps...)
			} else {
				mergedContents = append(mergedContents, model.GeminiContent{
					Role:  c.Role,
					Parts: ps,
				})
			}
		}
	}
	contents = mergedContents

	if len(contents) > 0 && contents[0].Role == "model" {
		contents = append([]model.GeminiContent{{
			Role:  "user",
			Parts: []model.GeminiPart{{Text: "Continue."}},
		}}, contents...)
	}

	if len(contents) == 0 {
		contents = append(contents, model.GeminiContent{
			Role: "user",
			Parts: []model.GeminiPart{
				{Text: "Hello"},
			},
		})
	} else if contents[len(contents)-1].Role == "model" {
		contents = append(contents, model.GeminiContent{
			Role: "user",
			Parts: []model.GeminiPart{
				{Text: "Continue"},
			},
		})
	}

	geminiReq := model.GeminiRequest{
		Contents:         contents,
		GenerationConfig: map[string]interface{}{},
	}

	if req.MaxOutputTokens > 0 {
		geminiReq.GenerationConfig["maxOutputTokens"] = req.MaxOutputTokens
	} else if req.MaxCompletionTokens > 0 {
		geminiReq.GenerationConfig["maxOutputTokens"] = req.MaxCompletionTokens
	} else if req.MaxTokens > 0 {
		geminiReq.GenerationConfig["maxOutputTokens"] = req.MaxTokens
	}
	if req.TopP != nil {
		geminiReq.GenerationConfig["topP"] = *req.TopP
	}
	if req.Temperature != nil {
		geminiReq.GenerationConfig["temperature"] = *req.Temperature
	}

	var stopSeqs []string
	if len(req.StopSequences) > 0 {
		stopSeqs = append(stopSeqs, req.StopSequences...)
	}
	if len(req.Stop) > 0 {
		var singleStop string
		var multiStop []string
		if json.Unmarshal(req.Stop, &singleStop) == nil && singleStop != "" {
			stopSeqs = append(stopSeqs, singleStop)
		} else if json.Unmarshal(req.Stop, &multiStop) == nil {
			stopSeqs = append(stopSeqs, multiStop...)
		}
	}
	if len(stopSeqs) > 0 {
		geminiReq.GenerationConfig["stopSequences"] = stopSeqs
	}

	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	if effort == "" && len(req.Reasoning) > 0 {
		var rObj struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(req.Reasoning, &rObj) == nil && rObj.Effort != "" {
			effort = strings.ToLower(strings.TrimSpace(rObj.Effort))
		}
	}
	if effort == "" && len(req.OutputConfig) > 0 {
		var oc struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(req.OutputConfig, &oc) == nil && oc.Effort != "" {
			effort = strings.ToLower(strings.TrimSpace(oc.Effort))
		}
	}
	if effort != "" {
		cfg := map[string]interface{}{}
		usesBudget := usesGeminiThinkingBudget(effectiveModel)
		isModernThinking := isModernGeminiThinkingModel(effectiveModel)

		if !isNonThinkingGeminiModel(effectiveModel) {
			if usesBudget {
				switch effort {
				case "none", "off", "0":
					if strings.Contains(effectiveModel, "gemini-2.5-pro") {
						cfg["thinkingBudget"] = 128
					} else {
						cfg["thinkingBudget"] = 0
					}
				case "minimal":
					cfg["thinkingBudget"] = 512
					cfg["includeThoughts"] = true
				case "low":
					cfg["thinkingBudget"] = 1024
					cfg["includeThoughts"] = true
				case "medium":
					cfg["thinkingBudget"] = 4096
					cfg["includeThoughts"] = true
				case "high":
					cfg["thinkingBudget"] = 8192
					cfg["includeThoughts"] = true
				case "xhigh", "max":
					cfg["thinkingBudget"] = 16384
					cfg["includeThoughts"] = true
				}
			} else if isModernThinking {
				canMinimal := supportsGeminiMinimalThinking(effectiveModel)
				canXHigh := supportsGeminiXHighThinking(effectiveModel)
				switch effort {
				case "minimal":
					if canMinimal {
						cfg["thinkingLevel"] = "MINIMAL"
					} else {
						cfg["thinkingLevel"] = "LOW"
					}
					cfg["includeThoughts"] = true
				case "low":
					cfg["thinkingLevel"] = "LOW"
					cfg["includeThoughts"] = true
				case "medium":
					cfg["thinkingLevel"] = "MEDIUM"
					cfg["includeThoughts"] = true
				case "high":
					cfg["thinkingLevel"] = "HIGH"
					cfg["includeThoughts"] = true
				case "xhigh", "max":
					if canXHigh {
						cfg["thinkingLevel"] = "XHIGH"
					} else {
						cfg["thinkingLevel"] = "HIGH"
					}
					cfg["includeThoughts"] = true
				case "none", "off", "0":
					if canMinimal {
						cfg["thinkingLevel"] = "MINIMAL"
					}
				}
			}
		}
		if len(cfg) > 0 {
			geminiReq.GenerationConfig["thinkingConfig"] = cfg
		}
	}

	var formatRaw json.RawMessage
	if len(req.ResponseFormat) > 0 {
		formatRaw = req.ResponseFormat
	} else if len(req.Text) > 0 {
		var textObj struct {
			Format json.RawMessage `json:"format"`
		}
		if json.Unmarshal(req.Text, &textObj) == nil && len(textObj.Format) > 0 {
			formatRaw = textObj.Format
		}
	} else if len(req.OutputConfig) > 0 {
		var oc struct {
			Format json.RawMessage `json:"format"`
		}
		if json.Unmarshal(req.OutputConfig, &oc) == nil && len(oc.Format) > 0 {
			formatRaw = oc.Format
		}
	}
	if len(formatRaw) > 0 {
		var fmtStr string
		var fmtObj struct {
			Type       string                 `json:"type"`
			JSONSchema map[string]interface{} `json:"json_schema"`
			Schema     map[string]interface{} `json:"schema"`
		}
		if json.Unmarshal(formatRaw, &fmtStr) == nil {
			if fmtStr == "json_object" {
				geminiReq.GenerationConfig["responseMimeType"] = "application/json"
			}
		} else if json.Unmarshal(formatRaw, &fmtObj) == nil {
			if fmtObj.Type == "json_object" {
				geminiReq.GenerationConfig["responseMimeType"] = "application/json"
			} else if fmtObj.Type == "json_schema" {
				geminiReq.GenerationConfig["responseMimeType"] = "application/json"
				targetSchema := fmtObj.JSONSchema
				if targetSchema == nil {
					targetSchema = fmtObj.Schema
				}
				if innerSchema, ok := targetSchema["schema"].(map[string]interface{}); ok {
					targetSchema = innerSchema
				}
				if targetSchema != nil {
					if cleaned, ok := cleanGeminiSchema(targetSchema).(map[string]interface{}); ok {
						geminiReq.GenerationConfig["responseSchema"] = cleaned
					}
				}
			}
		}
	}
	if len(systemParts) > 0 {
		var cleanSystemParts []model.GeminiPart
		for _, sp := range systemParts {
			if strings.TrimSpace(sp.Text) != "" {
				cleanSystemParts = append(cleanSystemParts, model.GeminiPart{Text: sp.Text})
			}
		}
		if len(cleanSystemParts) > 0 {
			geminiReq.SystemInstruction = &model.GeminiContent{Parts: cleanSystemParts}
		}
	}
	if len(decls) > 0 || hasWebSearch {
		// Apply toolConfig only when functionDeclarations exist; otherwise Gemini returns 400.
		if len(decls) > 0 && len(req.ToolChoice) > 0 {
			var choice string
			var named struct {
				Type     string `json:"type"`
				Name     string `json:"name"`
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			}
			cfg := map[string]interface{}{}
			if json.Unmarshal(req.ToolChoice, &choice) == nil {
				switch choice {
				case "auto":
					cfg["mode"] = "AUTO"
				case "none":
					cfg["mode"] = "NONE"
				case "required":
					cfg["mode"] = "ANY"
				}
			} else if json.Unmarshal(req.ToolChoice, &named) == nil {
				name := named.Name
				if name == "" {
					name = named.Function.Name
				}
				if name != "" {
					cfg["mode"] = "ANY"
					cfg["allowedFunctionNames"] = []string{resolveGeminiFnName(name)}
				} else {
					switch named.Type {
					case "auto":
						cfg["mode"] = "AUTO"
					case "none":
						cfg["mode"] = "NONE"
					case "required":
						cfg["mode"] = "ANY"
					}
				}
			}
			if len(cfg) > 0 {
				geminiReq.ToolConfig = map[string]interface{}{"functionCallingConfig": cfg}
			}
		}
		// Strip googleSearch when toolConfig mode is ANY or NONE to avoid Gemini 400 conflict.
		if len(decls) > 0 && hasWebSearch && geminiReq.ToolConfig != nil {
			if fcCfg, ok := geminiReq.ToolConfig["functionCallingConfig"].(map[string]interface{}); ok {
				if mode, _ := fcCfg["mode"].(string); mode == "ANY" || mode == "NONE" {
					hasWebSearch = false
				}
			}
		}
		// Gemini Developer API (AI Studio, stripCallIDs=false) requires includeServerSideToolInvocations=true
		// when mixing built-in tools (googleSearch) with functionDeclarations, and disallows explicit AUTO mode.
		// Vertex AI (stripCallIDs=true) rejects unknown field includeServerSideToolInvocations in v1 ToolConfig with HTTP 400.
		if len(decls) > 0 && hasWebSearch {
			if geminiReq.ToolConfig != nil {
				if fcCfg, ok := geminiReq.ToolConfig["functionCallingConfig"].(map[string]interface{}); ok {
					if mode, _ := fcCfg["mode"].(string); mode == "AUTO" {
						delete(fcCfg, "mode")
						if len(fcCfg) == 0 {
							delete(geminiReq.ToolConfig, "functionCallingConfig")
						}
					}
				}
			}
			if !stripCallIDs {
				if geminiReq.ToolConfig == nil {
					geminiReq.ToolConfig = map[string]interface{}{}
				}
				geminiReq.ToolConfig["includeServerSideToolInvocations"] = true
			} else if len(geminiReq.ToolConfig) == 0 {
				geminiReq.ToolConfig = nil
			}
		}
		var tools []model.GeminiTool
		if len(decls) > 0 {
			tools = append(tools, model.GeminiTool{FunctionDeclarations: decls})
		}
		if hasWebSearch {
			tools = append(tools, model.GeminiTool{GoogleSearch: &model.GeminiGoogleSearch{}})
		}
		var validTools []model.GeminiTool
		for _, tool := range tools {
			if len(tool.FunctionDeclarations) > 0 || tool.GoogleSearch != nil {
				validTools = append(validTools, tool)
			}
		}
		if len(validTools) > 0 {
			geminiReq.Tools = validTools
		}
	}

	return geminiReq, sanitizedToOriginal
}

func isGeminiFilesURI(uri string) bool {
	lower := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(lower, "gs://") ||
		strings.HasPrefix(lower, "files/") ||
		(strings.Contains(lower, "generativelanguage.googleapis.com/") && strings.Contains(lower, "/files/"))
}

func convertMapToGeminiMediaPart(part map[string]interface{}) *model.GeminiPart {
	if audioObj, ok := part["input_audio"].(map[string]interface{}); ok {
		data, _ := audioObj["data"].(string)
		format, _ := audioObj["format"].(string)
		data = model.StripBase64Whitespace(strings.TrimSpace(data))
		if data != "" {
			mimeType := "audio/wav"
			if format != "" {
				mimeType = "audio/" + strings.ToLower(strings.TrimPrefix(strings.TrimSpace(format), "audio/"))
			}
			return &model.GeminiPart{InlineData: map[string]string{"mimeType": mimeType, "data": data}}
		}
	}

	fileName, fileDataStr, fileID, fileURL := model.ExtractFileFieldsFromPart(part)
	fileCandidate := fileDataStr
	if fileCandidate == "" {
		fileCandidate = fileURL
	}
	if fileCandidate == "" {
		fileCandidate = fileID
	}
	if fileCandidate != "" {
		defaultMime := inferMimeTypeFromURI(fileName, "application/pdf")
		if _, mt, cleanB64, textDoc, isText, ok := model.NormalizeDataURIOrRawBase64(fileCandidate, fileName, defaultMime); ok {
			if isText {
				return &model.GeminiPart{Text: model.FormatInlinedTextAttachment(fileName, textDoc)}
			}
			return &model.GeminiPart{InlineData: map[string]string{"mimeType": mt, "data": cleanB64}}
		}
		if isGeminiFilesURI(fileCandidate) {
			mimeType := inferMimeTypeFromURI(fileCandidate, "")
			if mimeType == "application/octet-stream" && fileName != "" {
				mimeType = inferMimeTypeFromURI(fileName, "application/pdf")
			} else if mimeType == "application/octet-stream" {
				mimeType = "application/pdf"
			}
			return &model.GeminiPart{FileData: map[string]string{"mimeType": mimeType, "fileUri": fileCandidate}}
		}
		if strings.HasPrefix(fileCandidate, "http://") || strings.HasPrefix(fileCandidate, "https://") {
			return downloadURLAsInlineData(fileCandidate)
		}
		if strings.HasPrefix(strings.ToLower(fileCandidate), "file-") || strings.HasPrefix(strings.ToLower(fileCandidate), "file_") {
			return &model.GeminiPart{Text: fmt.Sprintf("[Attached File ID: %s]", fileCandidate)}
		}
		mimeType := inferMimeTypeFromURI(fileCandidate, "")
		if mimeType == "application/octet-stream" && fileName != "" {
			mimeType = inferMimeTypeFromURI(fileName, "application/pdf")
		}
		return &model.GeminiPart{FileData: map[string]string{"mimeType": mimeType, "fileUri": fileCandidate}}
	}

	var imgURL string
	if value, ok := part["image_url"].(string); ok {
		imgURL = value
	} else if value, ok := part["image_url"].(map[string]interface{}); ok {
		imgURL, _ = value["url"].(string)
	} else if value, ok := part["url"].(string); ok {
		imgURL = value
	}
	imgURL = strings.TrimSpace(imgURL)
	if imgURL != "" {
		if _, mt, cleanB64, _, _, ok := model.NormalizeDataURIOrRawBase64(imgURL, "", "image/jpeg"); ok {
			return &model.GeminiPart{InlineData: map[string]string{"mimeType": mt, "data": cleanB64}}
		}
		if isGeminiFilesURI(imgURL) {
			return &model.GeminiPart{FileData: map[string]string{
				"mimeType": inferMimeTypeFromURI(imgURL, "image/jpeg"),
				"fileUri":  imgURL,
			}}
		}
		if strings.HasPrefix(imgURL, "http://") || strings.HasPrefix(imgURL, "https://") {
			return downloadURLAsInlineData(imgURL)
		}
		return &model.GeminiPart{FileData: map[string]string{
			"mimeType": inferMimeTypeFromURI(imgURL, "image/jpeg"),
			"fileUri":  imgURL,
		}}
	}
	return nil
}

func restoreGeminiFunctionName(name string, nameMap map[string]string) string {
	if orig, ok := nameMap[name]; ok && orig != "" {
		return orig
	}
	return name
}

func ParseGeminiResponse(respBytes []byte, providerName string) (*model.ModelResult, error) {
	return ParseGeminiResponseWithNames(respBytes, providerName, nil)
}

func mapGeminiFinishReason(rawReason string) (mapped string, isErr bool) {
	upper := strings.ToUpper(strings.TrimSpace(rawReason))
	switch upper {
	case "", "STOP", "FINISH_REASON_UNSPECIFIED":
		return "stop", false
	case "MAX_TOKENS", "CONTINUATION":
		return "max_tokens", false
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return "content_filter", false
	default:
		return strings.ToLower(upper), true
	}
}

func ParseGeminiResponseWithNames(respBytes []byte, providerName string, nameMap map[string]string) (*model.ModelResult, error) {
	return ParseGeminiResponseWithOrigin(respBytes, providerName, "", nameMap)
}

func ParseGeminiResponseWithOrigin(respBytes []byte, providerName, modelName string, nameMap map[string]string) (*model.ModelResult, error) {
	if err := checkUpstreamJSON(respBytes); err != nil {
		return nil, err
	}
	var geminiResp model.GeminiResponse
	if err := json.Unmarshal(respBytes, &geminiResp); err != nil {
		return nil, fmt.Errorf("failed to parse Google response: %w", err)
	}

	if len(geminiResp.Candidates) == 0 && geminiResp.PromptFeedback != nil && geminiResp.PromptFeedback.BlockReason != "" {
		return nil, fmt.Errorf("upstream blocked prompt: %s", geminiResp.PromptFeedback.BlockReason)
	}

	reasoningTokens := geminiResp.UsageMetadata.ThoughtsTokenCount
	for _, d := range geminiResp.UsageMetadata.CandidatesTokensDetails {
		if strings.ToUpper(d.Modality) == "THOUGHT" || strings.ToUpper(d.Modality) == "REASONING" {
			reasoningTokens = d.TokenCount
			break
		}
	}
	finishReason := "stop"
	if len(geminiResp.Candidates) > 0 && geminiResp.Candidates[0].FinishReason != "" {
		mapped, isErr := mapGeminiFinishReason(geminiResp.Candidates[0].FinishReason)
		if isErr {
			return nil, fmt.Errorf("upstream stopped: %s", geminiResp.Candidates[0].FinishReason)
		}
		finishReason = mapped
	}

	// Gemini's candidatesTokenCount excludes thoughtsTokenCount, while OpenAI output_tokens includes reasoning.
	outputTokens := geminiResp.UsageMetadata.CandidatesTokenCount
	if reasoningTokens > 0 {
		outputTokens += reasoningTokens
	}

	result := &model.ModelResult{
		InputTokens:     geminiResp.UsageMetadata.PromptTokenCount,
		OutputTokens:    outputTokens,
		CachedTokens:    geminiResp.UsageMetadata.CachedContentTokenCount,
		ReasoningTokens: reasoningTokens,
		CacheHit:        geminiResp.UsageMetadata.CachedContentTokenCount > 0,
		FinishReason:    finishReason,
		ProviderUsed:    providerName,
	}

	if len(geminiResp.Candidates) > 0 {
		var pendingServerParts []model.GeminiPart
		for _, p := range geminiResp.Candidates[0].Content.Parts {
			if p.Thought {
				result.ReasoningText += p.Text
			} else if p.Text != "" {
				result.Text += p.Text
			}
			if isGeminiServerSideToolPart(p) {
				pendingServerParts = append(pendingServerParts, p)
			}
			if p.FunctionCall != nil {
				id := nextCallID()
				rememberGeminiCallWithPrefixOrigin(id, p, pendingServerParts, providerName, modelName)
				pendingServerParts = nil
				argsBytes, _ := json.Marshal(p.FunctionCall.Args)
				fnName := restoreGeminiFunctionName(p.FunctionCall.Name, nameMap)
				result.ToolCalls = append(result.ToolCalls, model.OpenAIToolCall{
					ID:   id,
					Type: "function",
					Function: model.OpenAIFunctionCallDesc{
						Name:      fnName,
						Arguments: string(argsBytes),
					},
				})
			}
		}
	}
	return result, nil
}

func ParseGeminiSSEStream(r io.Reader, providerName string, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	return ParseGeminiSSEStreamWithOrigin(r, providerName, "", nil, onChunk)
}

func ParseGeminiSSEStreamWithNames(r io.Reader, providerName string, nameMap map[string]string, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	return ParseGeminiSSEStreamWithOrigin(r, providerName, "", nameMap, onChunk)
}

func ParseGeminiSSEStreamWithOrigin(r io.Reader, providerName, modelName string, nameMap map[string]string, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	finalRes := &model.ModelResult{
		ProviderUsed: providerName,
	}

	completed := false
	var pendingServerParts []model.GeminiPart
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}

		if err := checkUpstreamJSON([]byte(raw)); err != nil {
			return nil, err
		}
		var gemResp model.GeminiResponse
		if err := json.Unmarshal([]byte(raw), &gemResp); err != nil {
			continue
		}

		chunk := model.StreamChunk{}

		if len(gemResp.Candidates) == 0 && gemResp.PromptFeedback != nil && gemResp.PromptFeedback.BlockReason != "" {
			return nil, fmt.Errorf("upstream blocked prompt: %s", gemResp.PromptFeedback.BlockReason)
		}

		for _, cand := range gemResp.Candidates {
			if cand.FinishReason != "" && !strings.EqualFold(strings.TrimSpace(cand.FinishReason), "FINISH_REASON_UNSPECIFIED") {
				mapped, isErr := mapGeminiFinishReason(cand.FinishReason)
				if isErr {
					return nil, fmt.Errorf("upstream stopped: %s", cand.FinishReason)
				}
				finalRes.FinishReason = mapped
				completed = true
			}
			for _, part := range cand.Content.Parts {
				if part.Thought {
					chunk.ReasoningText += part.Text
					finalRes.ReasoningText += part.Text
				} else if part.Text != "" {
					chunk.Text += part.Text
					finalRes.Text += part.Text
				}
				if isGeminiServerSideToolPart(part) {
					pendingServerParts = append(pendingServerParts, part)
				}
				if part.FunctionCall != nil {
					id := nextCallID()
					rememberGeminiCallWithPrefixOrigin(id, part, pendingServerParts, providerName, modelName)
					pendingServerParts = nil
					argsBytes, _ := json.Marshal(part.FunctionCall.Args)
					fnName := restoreGeminiFunctionName(part.FunctionCall.Name, nameMap)
					tc := model.OpenAIToolCall{
						Index: len(finalRes.ToolCalls),
						ID:    id,
						Type:  "function",
						Function: model.OpenAIFunctionCallDesc{
							Name:      fnName,
							Arguments: string(argsBytes),
						},
					}
					chunk.ToolCalls = append(chunk.ToolCalls, tc)
					finalRes.ToolCalls = append(finalRes.ToolCalls, tc)
				}
			}
		}

		if gemResp.UsageMetadata.TotalTokenCount > 0 || gemResp.UsageMetadata.PromptTokenCount > 0 {
			finalRes.InputTokens = gemResp.UsageMetadata.PromptTokenCount
			rToks := gemResp.UsageMetadata.ThoughtsTokenCount
			for _, d := range gemResp.UsageMetadata.CandidatesTokensDetails {
				if strings.ToUpper(d.Modality) == "THOUGHT" || strings.ToUpper(d.Modality) == "REASONING" {
					rToks = d.TokenCount
					break
				}
			}
			outToks := gemResp.UsageMetadata.CandidatesTokenCount
			if rToks > 0 {
				outToks += rToks
			}
			finalRes.OutputTokens = outToks
			finalRes.CachedTokens = gemResp.UsageMetadata.CachedContentTokenCount
			finalRes.ReasoningTokens = rToks
			finalRes.CacheHit = finalRes.CachedTokens > 0
			chunk.InputTokens = finalRes.InputTokens
			chunk.OutputTokens = finalRes.OutputTokens
			chunk.CachedTokens = finalRes.CachedTokens
			chunk.ReasoningTokens = rToks
		}

		if chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0 {
			if onChunk != nil {
				if err := onChunk(chunk); err != nil {
					return nil, err
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !completed {
		return nil, fmt.Errorf("upstream stream ended before finishReason")
	}
	return finalRes, nil
}

// RequestMessages translates Responses items while preserving tool result associations.
func RequestMessages(req model.CodexRequest) []model.ChatMessage {
	var messages []model.ChatMessage
	if req.Instructions != "" {
		messages = append(messages, model.ChatMessage{Role: "system", Content: req.Instructions})
	}
	if len(req.Messages) > 0 {
		return append(messages, req.Messages...)
	}
	trimmedInput := strings.TrimSpace(string(req.Input))
	if len(req.Input) == 0 || trimmedInput == "" || trimmedInput == "null" {
		return messages
	}
	var text string
	if json.Unmarshal(req.Input, &text) == nil {
		return append(messages, model.ChatMessage{Role: "user", Content: text})
	}
	var items []json.RawMessage
	if json.Unmarshal(req.Input, &items) != nil {
		return messages
	}
	for _, item := range items {
		var meta struct {
			ID        string `json:"id"`
			Type      string
			CallID    string `json:"call_id"`
			Name      string
			Arguments string
			Input     string
			Output    json.RawMessage
		}
		if json.Unmarshal(item, &meta) != nil {
			continue
		}
		if meta.CallID == "" && meta.ID != "" {
			meta.CallID = meta.ID
		}
		switch meta.Type {
		case "function_call":
			messages = append(messages, model.ChatMessage{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: meta.CallID, Type: "function", Function: model.OpenAIFunctionCallDesc{Name: meta.Name, Arguments: meta.Arguments}}}})
		case "custom_tool_call":
			argsBytes, _ := json.Marshal(map[string]string{"input": meta.Input})
			messages = append(messages, model.ChatMessage{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: meta.CallID, Type: "function", Function: model.OpenAIFunctionCallDesc{Name: meta.Name, Arguments: string(argsBytes)}}}})
		case "function_call_output", "custom_tool_call_output":
			var output string
			var extraParts []map[string]interface{}
			if json.Unmarshal(meta.Output, &output) != nil {
				var arr []map[string]interface{}
				if json.Unmarshal(meta.Output, &arr) == nil {
					var texts []string
					for _, p := range arr {
						pType, _ := p["type"].(string)
						switch pType {
						case "input_text", "output_text", "text":
							if t, ok := p["text"].(string); ok && t != "" {
								texts = append(texts, t)
							}
						case "input_image", "image_url", "input_file", "file":
							extraParts = append(extraParts, p)
						default:
							if t, ok := p["text"].(string); ok && t != "" {
								texts = append(texts, t)
							}
						}
					}
					if len(texts) > 0 {
						output = strings.Join(texts, "\n")
					} else if len(extraParts) > 0 {
						output = "[Media attached in tool output]"
					} else {
						output = string(meta.Output)
					}
				} else {
					output = string(meta.Output)
				}
			}
			messages = append(messages, model.ChatMessage{Role: "tool", ToolCallID: meta.CallID, Content: output, Parts: extraParts})
		case "reasoning":
			continue
		default:
			var rawMap map[string]interface{}
			if json.Unmarshal(item, &rawMap) == nil {
				itemType, _ := rawMap["type"].(string)
				if itemType == "input_text" || itemType == "input_image" || itemType == "image_url" || itemType == "input_file" || itemType == "file" {
					txt, _ := rawMap["text"].(string)
					if txt == "" {
						txt, _ = rawMap["input_text"].(string)
					}
					messages = append(messages, model.ChatMessage{
						Role:    "user",
						Content: txt,
						Parts:   []map[string]interface{}{rawMap},
					})
					continue
				}
			}
			var m model.ChatMessage
			if json.Unmarshal(item, &m) == nil && m.Role != "" {
				messages = append(messages, m)
			}
		}
	}
	return messages
}

func checkUpstreamJSON(data []byte) error {
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("invalid upstream JSON: %w", err)
	}
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		return fmt.Errorf("upstream error: %s", envelope.Error)
	}
	return nil
}

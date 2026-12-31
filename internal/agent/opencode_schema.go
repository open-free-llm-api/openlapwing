package agent

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

const (
	opencodeV1Package = "@ai-sdk/openai-compatible"
	opencodeV2Package = "@opencode/ai/providers/openai-compatible"
)

var (
	opencodeSemverMajorRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])v?(\d+)\.\d+(?:\.\d+)?\b`)

	opencodeVerMu       sync.Mutex
	opencodeVerCacheKey string
	opencodeVerCacheVal int

	// opencodeMajorVersionDetector can be overridden in unit tests.
	opencodeMajorVersionDetector = detectOpenCodeMajorVersionLive
)

func detectOpenCodeMajorVersion() int {
	if opencodeMajorVersionDetector == nil {
		return 0
	}
	return opencodeMajorVersionDetector()
}

func detectOpenCodeMajorVersionLive() int {
	if testing.Testing() {
		return 0
	}
	cliPath, ok := FindCLI("opencode")
	if !ok || strings.TrimSpace(cliPath) == "" {
		return 0
	}
	cacheKey := cliPath
	if st, err := os.Stat(cliPath); err == nil {
		cacheKey = cliPath + "|" + strconv.FormatInt(st.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(st.Size(), 10)
	}
	opencodeVerMu.Lock()
	if opencodeVerCacheKey == cacheKey && opencodeVerCacheVal > 0 {
		val := opencodeVerCacheVal
		opencodeVerMu.Unlock()
		return val
	}
	opencodeVerMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cliPath, "--version")
	if hostEnv := config.HostCommandEnv(); hostEnv != nil {
		cmd.Env = hostEnv
	}
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return 0
	}
	major := parseOpenCodeMajorVersion(string(out))
	if major > 0 {
		opencodeVerMu.Lock()
		opencodeVerCacheKey = cacheKey
		opencodeVerCacheVal = major
		opencodeVerMu.Unlock()
	}
	return major
}

func parseOpenCodeMajorVersion(raw string) int {
	m := opencodeSemverMajorRe.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) < 2 {
		return 0
	}
	major, err := strconv.Atoi(m[1])
	if err != nil || major <= 0 {
		return 0
	}
	return major
}

// shouldUseOpenCodeV2Schema returns true when OpenCode 2.x schema ("providers", "package", "settings")
// should be written. Prefers an existing v2 "providers" block, otherwise checks the installed CLI version.
func shouldUseOpenCodeV2Schema(existingMap map[string]interface{}) bool {
	if existingMap != nil {
		if pm, ok := existingMap["providers"].(map[string]interface{}); ok && pm != nil {
			return true
		}
	}
	return detectOpenCodeMajorVersion() >= 2
}

// extractOpenCodeModelString normalizes OpenCode's top-level "model" field across both v1/v2 string
// format ("lapwing/auto") and v2 object format ({"providerID":"lapwing","model":"auto"}).
func extractOpenCodeModelString(m map[string]interface{}) string {
	if m == nil {
		return ""
	}
	switch v := m["model"].(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]interface{}:
		pid, _ := v["providerID"].(string)
		mid, _ := v["model"].(string)
		pid = strings.TrimSpace(pid)
		mid = strings.TrimSpace(mid)
		if pid != "" && mid != "" {
			return pid + "/" + mid
		}
		return mid
	default:
		return ""
	}
}

func isManagedOpenCodeModelString(mod string) bool {
	mod = strings.TrimSpace(mod)
	return strings.HasPrefix(mod, opencodeProviderKey+"/") ||
		strings.HasPrefix(mod, legacyOpencodeProviderKey+"/") ||
		strings.HasPrefix(mod, opencodeDirectProviderKey+"/")
}

// extractOpenCodeProviderEntry looks up provKey across OpenCode v2 ("providers") and v1 ("provider")
// containers, returning the provider map and the container key where it was found.
func extractOpenCodeProviderEntry(m map[string]interface{}, provKey string) (map[string]interface{}, string) {
	if m == nil || provKey == "" {
		return nil, ""
	}
	for _, container := range []string{"providers", "provider"} {
		if pm, ok := m[container].(map[string]interface{}); ok && pm != nil {
			if entry, ok := pm[provKey].(map[string]interface{}); ok && entry != nil {
				return entry, container
			}
		}
	}
	return nil, ""
}

// extractOpenCodeEndpointAndKey reads baseURL and apiKey from either v2 ("settings") or v1 ("options")
// provider blocks, with fallback to legacy v1 top-level "api" field.
func extractOpenCodeEndpointAndKey(entry map[string]interface{}) (baseURL, apiKey string) {
	if entry == nil {
		return "", ""
	}
	for _, subKey := range []string{"settings", "options"} {
		if sub, ok := entry[subKey].(map[string]interface{}); ok && sub != nil {
			if baseURL == "" {
				if bu, _ := sub["baseURL"].(string); strings.TrimSpace(bu) != "" {
					baseURL = strings.TrimSpace(bu)
				}
			}
			if apiKey == "" {
				if ak, _ := sub["apiKey"].(string); strings.TrimSpace(ak) != "" {
					apiKey = strings.TrimSpace(ak)
				}
			}
		}
	}
	if baseURL == "" {
		if apiURL, _ := entry["api"].(string); strings.TrimSpace(apiURL) != "" {
			baseURL = strings.TrimSpace(apiURL)
		}
	}
	return baseURL, apiKey
}

// isLegacyOpenCodeConfigManaged reports whether legacy ~/.opencode/config.json already holds an active
// OpenLapwing takeover so existing legacy installations can still be detected/restored without hijacking
// modern OpenCode (>=1.x / 2.x) when an empty stub ~/.opencode/config.json is present.
func isLegacyOpenCodeConfigManaged(legacyPath string) bool {
	if !fileExists(legacyPath) {
		return false
	}
	raw, err := os.ReadFile(legacyPath)
	if err != nil {
		return false
	}
	var m map[string]interface{}
	if unmarshalJSONC(raw, &m) != nil || len(m) == 0 {
		return false
	}
	if isManagedOpenCodeModelString(extractOpenCodeModelString(m)) {
		return true
	}
	for _, pk := range []string{opencodeProviderKey, legacyOpencodeProviderKey, opencodeDirectProviderKey} {
		if entry, _ := extractOpenCodeProviderEntry(m, pk); entry != nil {
			return true
		}
	}
	if bu, _ := m["baseURL"].(string); strings.TrimSpace(bu) != "" && isLoopbackBaseURL(bu) {
		return true
	}
	return false
}

func buildOpenCodeGatewayProviderObject(
	useV2 bool,
	cleanGatewayURL string,
	bearerToken string,
	modelList []string,
	existingMap map[string]interface{},
) map[string]interface{} {
	prevGW, _ := extractOpenCodeProviderEntry(existingMap, opencodeProviderKey)
	var prevModels map[string]interface{}
	if prevGW != nil {
		prevModels, _ = prevGW["models"].(map[string]interface{})
	}

	if useV2 {
		settings := map[string]interface{}{
			"baseURL": cleanGatewayURL + "/v1",
			"apiKey":  bearerToken,
		}
		if prevGW != nil {
			if prevSettings, ok := prevGW["settings"].(map[string]interface{}); ok {
				for k, v := range prevSettings {
					if k != "baseURL" && k != "apiKey" {
						settings[k] = v
					}
				}
			} else if prevOpts, ok := prevGW["options"].(map[string]interface{}); ok {
				for _, keepKey := range []string{"timeout", "headerTimeout", "chunkTimeout"} {
					if v, exists := prevOpts[keepKey]; exists {
						settings[keepKey] = v
					}
				}
			}
		}

		modelsObj := make(map[string]interface{})
		for _, m := range modelList {
			mName := normalizeOpenCodeModelName(m)
			if mName == "" {
				continue
			}
			caps := map[string]interface{}{
				"input":  modelInputModalities(mName),
				"output": []string{"text"},
			}
			if inferModelSupportsReasoning(mName) {
				caps["reasoning"] = map[string]interface{}{
					"supported": true,
					"effort":    inferModelReasoningEfforts(mName),
				}
			}
			entry := map[string]interface{}{
				"name":         mName,
				"capabilities": caps,
			}
			if prevModels != nil {
				if prevM, ok := prevModels[mName].(map[string]interface{}); ok {
					for _, keepKey := range []string{"modelID", "type", "family", "releaseDate", "compatibility", "settings", "headers", "body", "capabilities", "variants", "cost", "disabled", "limit"} {
						if pv, exists := prevM[keepKey]; exists {
							entry[keepKey] = pv
						}
					}
				}
			}
			modelsObj[mName] = entry
		}

		// Conform strictly to OpenCode 2 Config.ProviderEncoded (additionalProperties: false).
		gwProvObj := map[string]interface{}{
			"package":  opencodeV2Package,
			"name":     "Lapwing",
			"settings": settings,
			"compatibility": map[string]interface{}{
				"reasoningField": "reasoning_content",
			},
			"discovery": map[string]interface{}{
				"format": "openai",
				"path":   "/v1/models",
			},
			"models": modelsObj,
		}
		if prevGW != nil {
			for _, keepKey := range []string{"canonical", "env", "compatibility", "headers", "body", "identity", "discovery"} {
				if pv, exists := prevGW[keepKey]; exists {
					gwProvObj[keepKey] = pv
				}
			}
		}
		return gwProvObj
	}

	gwOptions := map[string]interface{}{
		"baseURL": cleanGatewayURL + "/v1",
		"apiKey":  bearerToken,
	}
	gwProvObj := map[string]interface{}{
		"npm":  opencodeV1Package,
		"name": "Lapwing",
	}
	if prevGW != nil {
		for k, v := range prevGW {
			if k != "options" && k != "settings" && k != "models" && k != "npm" && k != "package" && k != "name" && k != "discovery" {
				gwProvObj[k] = v
			}
		}
		if prevOpts, ok := prevGW["options"].(map[string]interface{}); ok {
			for k, v := range prevOpts {
				if k != "baseURL" && k != "apiKey" {
					gwOptions[k] = v
				}
			}
		}
	}

	modelsObj := make(map[string]interface{})
	for _, m := range modelList {
		mName := normalizeOpenCodeModelName(m)
		if mName == "" {
			continue
		}
		entry := map[string]interface{}{
			"name":      mName,
			"reasoning": inferModelSupportsReasoning(mName),
			"tool_call": true,
			"modalities": map[string]interface{}{
				"input":  modelInputModalities(mName),
				"output": []string{"text"},
			},
		}
		if prevModels != nil {
			if prevM, ok := prevModels[mName].(map[string]interface{}); ok {
				for pk, pv := range prevM {
					if pk != "name" && pk != "capabilities" {
						entry[pk] = pv
					}
				}
			}
		}
		modelsObj[mName] = entry
	}
	gwProvObj["options"] = gwOptions
	gwProvObj["models"] = modelsObj
	return gwProvObj
}

func buildOpenCodeDirectProviderObject(
	useV2 bool,
	providerName string,
	effectiveBaseURL string,
	apiKey string,
	allModels []string,
) map[string]interface{} {
	modelsObj := make(map[string]interface{})
	for _, m := range allModels {
		mName := normalizeOpenCodeModelName(m)
		if mName == "" {
			continue
		}
		if _, exists := modelsObj[mName]; exists {
			continue
		}
		if useV2 {
			caps := map[string]interface{}{
				"input":  modelInputModalities(mName),
				"output": []string{"text"},
			}
			if inferModelSupportsReasoning(mName) {
				caps["reasoning"] = map[string]interface{}{
					"supported": true,
					"effort":    inferModelReasoningEfforts(mName),
				}
			}
			modelsObj[mName] = map[string]interface{}{
				"name":         mName,
				"capabilities": caps,
			}
		} else {
			modelsObj[mName] = map[string]interface{}{
				"name":      mName,
				"reasoning": inferModelSupportsReasoning(mName),
				"tool_call": true,
				"modalities": map[string]interface{}{
					"input":  modelInputModalities(mName),
					"output": []string{"text"},
				},
			}
		}
	}

	if useV2 {
		directObj := map[string]interface{}{
			"package": opencodeV2Package,
			"name":    providerName,
			"settings": map[string]interface{}{
				"baseURL": effectiveBaseURL,
				"apiKey":  strings.TrimSpace(apiKey),
			},
			"models": modelsObj,
		}
		host := ""
		if u, err := url.Parse(strings.TrimSpace(effectiveBaseURL)); err == nil {
			host = strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		}
		if host != "api.openai.com" {
			reqReasoning := host == "api.deepseek.com" || strings.HasSuffix(host, ".deepseek.com") ||
				strings.HasSuffix(host, ".volces.com") || strings.HasSuffix(host, ".bytepluses.com")
			directObj["compatibility"] = map[string]interface{}{
				"reasoningField":   "reasoning_content",
				"requireReasoning": reqReasoning,
			}
		}
		return directObj
	}

	return map[string]interface{}{
		"npm":  opencodeV1Package,
		"name": providerName,
		"options": map[string]interface{}{
			"baseURL": effectiveBaseURL,
			"apiKey":  strings.TrimSpace(apiKey),
		},
		"models": modelsObj,
	}
}

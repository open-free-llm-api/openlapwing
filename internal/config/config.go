package config

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// DefaultPort is the default gateway listen port, chosen to avoid common dev ports.
const DefaultPort = "8399"

type Config struct {
	Host             string           `json:"host" toml:"host"`
	Port             string           `json:"port" toml:"port"`
	ProxyURL         string           `json:"proxy_url" toml:"proxy_url"`
	DBPath           string           `json:"db_path" toml:"db_path"`
	APIKey           string           `json:"api_key" toml:"api_key,omitempty"`
	DefaultModel     string           `json:"default_model" toml:"default_model"`
	FallbackModel    string           `json:"fallback_model,omitempty" toml:"fallback_model,omitempty"`
	ActiveProviders  []string         `json:"active_providers" toml:"active_providers"`
	AffinityPolicy   string           `json:"affinity_policy" toml:"affinity_policy"`
	AllowLAN         bool             `json:"allow_lan" toml:"allow_lan"`
	AutoFallback     *bool            `json:"auto_fallback,omitempty" toml:"auto_fallback,omitempty"`
	LogRetentionDays *int             `json:"log_retention_days,omitempty" toml:"log_retention_days,omitempty"`
	VerboseLogging   bool             `json:"verbose_logging" toml:"verbose_logging"`
	LaunchAtLogin    *bool            `json:"launch_at_login,omitempty" toml:"launch_at_login,omitempty"`
	MinimizeToTray   *bool            `json:"minimize_to_tray,omitempty" toml:"minimize_to_tray,omitempty"`
	TelemetryEnabled *bool            `json:"telemetry_enabled,omitempty" toml:"telemetry_enabled,omitempty"`
	SetupCompleted   bool             `json:"setup_completed" toml:"setup_completed"` // first-run setup finished; travels with backups so a restored install counts as an existing user
	Providers        []ProviderConfig `json:"providers" toml:"providers"`
	Routes           []RouteConfig    `json:"routes,omitempty" toml:"routes,omitempty"`
}

func BoolPtr(v bool) *bool {
	return &v
}

func IntPtr(v int) *int {
	return &v
}

func (c *Config) EffectiveLogRetentionDays() int {
	if c == nil || c.LogRetentionDays == nil {
		return 365
	}
	if *c.LogRetentionDays <= 0 {
		return 0
	}
	return *c.LogRetentionDays
}

// EffectiveFallbackModel returns the explicitly preferred fallback model
// (legacy fallback_model if configured, otherwise a concrete default_model).
// Returns "" when relying on auto routing so unknown-model fallbacks pick from
// the live auto pool instead of hardcoding a specific vendor model.
func (c *Config) EffectiveFallbackModel() string {
	if c == nil {
		return ""
	}
	if fb := strings.TrimSpace(c.FallbackModel); fb != "" && !strings.EqualFold(fb, "auto") {
		return fb
	}
	if dm := strings.TrimSpace(c.DefaultModel); dm != "" && !strings.EqualFold(dm, "auto") {
		return dm
	}
	return ""
}

func (c *Config) IsAutoFallbackEnabled() bool {
	if c == nil || c.AutoFallback == nil {
		return true
	}
	return *c.AutoFallback
}

func (c *Config) IsLaunchAtLoginEnabled() bool {
	if c == nil || c.LaunchAtLogin == nil {
		return true
	}
	return *c.LaunchAtLogin
}

func (c *Config) IsMinimizeToTrayEnabled() bool {
	if c == nil || c.MinimizeToTray == nil {
		return true
	}
	return *c.MinimizeToTray
}

func (c *Config) IsTelemetryEnabled() bool {
	if c == nil || c.TelemetryEnabled == nil {
		return true
	}
	return *c.TelemetryEnabled
}

// Clone returns a deep copy of Config so concurrent routing reads and admin writes cannot race.
func (c *Config) Clone() *Config {
	if c == nil {
		return nil
	}
	cp := *c
	if c.AutoFallback != nil {
		v := *c.AutoFallback
		cp.AutoFallback = &v
	}
	if c.LogRetentionDays != nil {
		v := *c.LogRetentionDays
		cp.LogRetentionDays = &v
	}
	if c.LaunchAtLogin != nil {
		v := *c.LaunchAtLogin
		cp.LaunchAtLogin = &v
	}
	if c.MinimizeToTray != nil {
		v := *c.MinimizeToTray
		cp.MinimizeToTray = &v
	}
	if c.TelemetryEnabled != nil {
		v := *c.TelemetryEnabled
		cp.TelemetryEnabled = &v
	}
	if c.ActiveProviders != nil {
		cp.ActiveProviders = make([]string, len(c.ActiveProviders))
		copy(cp.ActiveProviders, c.ActiveProviders)
	}
	if c.Providers != nil {
		cp.Providers = make([]ProviderConfig, len(c.Providers))
		for i, p := range c.Providers {
			pCopy := p
			if p.Models != nil {
				pCopy.Models = make([]string, len(p.Models))
				copy(pCopy.Models, p.Models)
			}
			if p.ModelStatus != nil {
				pCopy.ModelStatus = make(map[string]ModelHealth, len(p.ModelStatus))
				for k, v := range p.ModelStatus {
					pCopy.ModelStatus[k] = v
				}
			}
			if p.QuotaSpec != nil {
				qCopy := *p.QuotaSpec
				pCopy.QuotaSpec = &qCopy
			}
			if p.ModelQuotas != nil {
				pCopy.ModelQuotas = make(map[string]QuotaSpec, len(p.ModelQuotas))
				for k, v := range p.ModelQuotas {
					pCopy.ModelQuotas[k] = v
				}
			}
			cp.Providers[i] = pCopy
		}
	}
	if c.Routes != nil {
		cp.Routes = make([]RouteConfig, len(c.Routes))
		for i, rc := range c.Routes {
			cp.Routes[i] = rc.Clone()
		}
	}
	return &cp
}

const (
	SourceManual            = "manual"
	SourceImported          = "imported"
	SourceFreeLLMVault      = "freellm_vault"
	SourceFreeLLMCurated    = "freellm_curated"
	LegacyUnclaimedOwnerUID = "__legacy_unclaimed__"
)

type QuotaSpec struct {
	QuotaType       string `json:"quota_type,omitempty" toml:"quota_type,omitempty"`
	Scope           string `json:"scope,omitempty" toml:"scope,omitempty"`
	PoolKey         string `json:"pool_key,omitempty" toml:"pool_key,omitempty"`
	RPM             int    `json:"rpm,omitempty" toml:"rpm,omitempty"`
	RPD             int    `json:"rpd,omitempty" toml:"rpd,omitempty"`
	TPM             int    `json:"tpm,omitempty" toml:"tpm,omitempty"`
	TPD             int    `json:"tpd,omitempty" toml:"tpd,omitempty"`
	MaxInputTokens  int    `json:"max_input_tokens,omitempty" toml:"max_input_tokens,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty" toml:"max_output_tokens,omitempty"`
	ResetTZ         string `json:"reset_tz,omitempty" toml:"reset_tz,omitempty"`
}

type ProviderConfig struct {
	Name            string                 `json:"name" toml:"name"`
	Label           string                 `json:"label,omitempty" toml:"label,omitempty"`
	Type            string                 `json:"type" toml:"type"`
	Source          string                 `json:"source,omitempty" toml:"source,omitempty"`
	CloudID         string                 `json:"cloud_id,omitempty" toml:"cloud_id,omitempty"`
	CloudOwnerUID   string                 `json:"cloud_owner_uid,omitempty" toml:"cloud_owner_uid,omitempty"`
	AuthType        string                 `json:"auth_type,omitempty" toml:"auth_type,omitempty"`
	BaseURL         string                 `json:"base_url,omitempty" toml:"base_url,omitempty"`
	ProjectID       string                 `json:"project_id,omitempty" toml:"project_id,omitempty"`
	Location        string                 `json:"location,omitempty" toml:"location,omitempty"`
	APIKey          string                 `json:"api_key" toml:"api_key"`
	CredentialsJSON string                 `json:"credentials_json,omitempty" toml:"credentials_json,omitempty"`
	Models          []string               `json:"models" toml:"models"`
	ModelStatus     map[string]ModelHealth `json:"model_status,omitempty" toml:"model_status,omitempty"`
	ModelsFetchedAt int64                  `json:"models_fetched_at,omitempty" toml:"models_fetched_at,omitempty"`
	QuotaSpec       *QuotaSpec             `json:"quota_spec,omitempty" toml:"quota_spec,omitempty"`
	ModelQuotas     map[string]QuotaSpec   `json:"model_quotas,omitempty" toml:"model_quotas,omitempty"`
}

func (p ProviderConfig) EffectiveSource() string {
	switch strings.ToLower(strings.TrimSpace(p.Source)) {
	case SourceImported:
		return SourceImported
	case SourceFreeLLMVault:
		return SourceFreeLLMVault
	case SourceFreeLLMCurated:
		return SourceFreeLLMCurated
	default:
		return SourceManual
	}
}

func (p ProviderConfig) IsCloudManaged() bool {
	s := p.EffectiveSource()
	return s == SourceFreeLLMVault || s == SourceFreeLLMCurated
}

// EffectiveCloudOwnerUID returns the owning user_id for cloud-managed providers.
// Purely local providers always return "".
func (p ProviderConfig) EffectiveCloudOwnerUID() string {
	if !p.IsCloudManaged() {
		return ""
	}
	if uid := strings.TrimSpace(p.CloudOwnerUID); uid != "" {
		return uid
	}
	if p.EffectiveSource() == SourceFreeLLMVault {
		return ExtractLegacyVaultOwnerUID(p.CloudID)
	}
	return ""
}

// ExtractLegacyVaultOwnerUID extracts the leading <uid>: segment from a vault CloudID.
// Generic prefixes like "vault:", "curated:", or "flm:" are ignored so they are never mistaken for a user ID.
func ExtractLegacyVaultOwnerUID(cloudID string) string {
	cid := strings.TrimSpace(cloudID)
	idx := strings.IndexByte(cid, ':')
	if idx <= 0 || idx >= len(cid)-1 {
		return ""
	}
	prefix := strings.TrimSpace(cid[:idx])
	if prefix == "" {
		return ""
	}
	switch strings.ToLower(prefix) {
	case "vault", "curated", "flm":
		return ""
	default:
		return prefix
	}
}

func (p ProviderConfig) EffectiveAuthType() string {
	if strings.EqualFold(strings.TrimSpace(p.AuthType), "credentials_json") {
		return "credentials_json"
	}
	if strings.EqualFold(strings.TrimSpace(p.AuthType), "api_key") {
		return "api_key"
	}
	if strings.TrimSpace(p.CredentialsJSON) != "" && strings.TrimSpace(p.APIKey) == "" {
		return "credentials_json"
	}
	return "api_key"
}

// IsLocalNoAuthEndpoint reports whether rawURL explicitly points to a local
// loopback / LAN-less runtime (e.g. Ollama, LM Studio, vLLM) that may
// legitimately serve requests without an API key.
func IsLocalNoAuthEndpoint(rawURL string) bool {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return false
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "localhost" ||
		host == "127.0.0.1" ||
		host == "0.0.0.0" ||
		host == "::1" ||
		host == "host.docker.internal" ||
		strings.HasSuffix(host, ".local")
}

// HasRequiredCredentials reports whether the provider has the credentials
// needed to be enabled and serve requests. Providers without required
// credentials (such as seeded placeholders or keyless curated imports)
// must never be active. Local loopback endpoints on non-GCP/non-AI-Studio
// providers are allowed without an API key.
func (p ProviderConfig) HasRequiredCredentials() bool {
	typ := strings.ToLower(strings.TrimSpace(p.Type))
	name := strings.ToLower(strings.TrimSpace(p.Name))
	isVertex := typ == "gcp_vertex_ai" || typ == "vertex_ai" || typ == "gcp" || name == "gcp" || strings.HasPrefix(name, "gcp-")
	if isVertex {
		if p.EffectiveAuthType() == "credentials_json" {
			return strings.TrimSpace(p.CredentialsJSON) != ""
		}
		return strings.TrimSpace(p.APIKey) != ""
	}
	if strings.TrimSpace(p.APIKey) != "" || strings.TrimSpace(p.CredentialsJSON) != "" {
		return true
	}
	if typ == "google_ai_studio" || typ == "ai_studio" {
		return false
	}
	return IsLocalNoAuthEndpoint(p.BaseURL)
}

// IsProviderNameActive reports whether providerName is enabled in ActiveProviders
// using case-insensitive matching. When ActiveProviders is nil, all providers are
// implicitly active.
func (c *Config) IsProviderNameActive(providerName string) bool {
	if c == nil || strings.TrimSpace(providerName) == "" {
		return false
	}
	if c.ActiveProviders == nil {
		return true
	}
	target := strings.TrimSpace(providerName)
	for _, name := range c.ActiveProviders {
		if strings.EqualFold(strings.TrimSpace(name), target) {
			return true
		}
	}
	return false
}

// IsChatCapableModelName reports whether a model ID is eligible for chat/auto
// routing (excluding embedding, TTS, transcription, image/video, music, and
// robotics models).
func IsChatCapableModelName(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	return DetectModelModality(name) == ModalityChat
}

// NormalizeModelID trims whitespace and strips common vendor/resource prefixes
// ("google/", "models/") so model comparisons align across config and routing.
func NormalizeModelID(m string) string {
	res := strings.TrimSpace(m)
	if len(res) >= len("google/") && strings.EqualFold(res[:len("google/")], "google/") {
		res = res[len("google/"):]
	}
	if len(res) >= len("models/") && strings.EqualFold(res[:len("models/")], "models/") {
		res = res[len("models/"):]
	}
	return res
}

// LookupModelStatus resolves a model's health entry across exact, trimmed,
// prefix-normalized ("google/", "models/"), and deterministic case-insensitive keys.
func LookupModelStatus(status map[string]ModelHealth, candidates ...string) (ModelHealth, bool) {
	if len(status) == 0 {
		return ModelHealth{}, false
	}
	for _, raw := range candidates {
		if raw == "" {
			continue
		}
		if st, ok := status[raw]; ok {
			return st, true
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if trimmed != raw {
			if st, ok := status[trimmed]; ok {
				return st, true
			}
		}
		norm := NormalizeModelID(trimmed)
		if norm != "" && norm != trimmed {
			if st, ok := status[norm]; ok {
				return st, true
			}
		}
		if lower := strings.ToLower(trimmed); lower != trimmed {
			if st, ok := status[lower]; ok {
				return st, true
			}
		}
		if norm != "" {
			if lowerNorm := strings.ToLower(norm); lowerNorm != norm {
				if st, ok := status[lowerNorm]; ok {
					return st, true
				}
			}
		}
		var bestTrimKey string
		var bestTrimVal ModelHealth
		hasTrimMatch := false
		var bestNormKey string
		var bestNormVal ModelHealth
		hasNormMatch := false
		for k, st := range status {
			kt := strings.TrimSpace(k)
			if strings.EqualFold(kt, trimmed) {
				if !hasTrimMatch || k < bestTrimKey {
					bestTrimKey = k
					bestTrimVal = st
					hasTrimMatch = true
				}
				continue
			}
			if norm != "" && strings.EqualFold(NormalizeModelID(kt), norm) {
				if !hasNormMatch || k < bestNormKey {
					bestNormKey = k
					bestNormVal = st
					hasNormMatch = true
				}
			}
		}
		if hasTrimMatch {
			return bestTrimVal, true
		}
		if hasNormMatch {
			return bestNormVal, true
		}
	}
	return ModelHealth{}, false
}

func providerImplicitlySupportsLegacySeed(p ProviderConfig) bool {
	typ := strings.ToLower(strings.TrimSpace(p.Type))
	name := strings.ToLower(strings.TrimSpace(p.Name))
	return typ == "gcp_vertex_ai" || typ == "vertex_ai" || typ == "gcp" || name == "gcp" || strings.HasPrefix(name, "gcp-") ||
		typ == "google_ai_studio" || typ == "ai_studio" || name == "aistudio" || strings.HasPrefix(name, "aistudio-")
}

// legacySeedDefaultModel is the pre-auto seeded default. Existing configs
// still carrying it with no usable provider for it are migrated to "auto".
const legacySeedDefaultModel = "gemini-3.8-flash"

// MigrateSeedDefaultModel rewrites a legacy seeded DefaultModel to "auto"
// when no enabled, credentialed provider has a usable legacy seed model and
// migrating will not break an existing untested setup. Manually chosen models,
// configs with a working Gemini provider (with the seed model not disabled or
// unavailable), setups where DEFAULT_MODEL is set in the environment, and
// active setups that only have untested models (since "auto" strictly requires
// at least one verified chat model) are left untouched.
// Returns true if the value changed.
func (c *Config) MigrateSeedDefaultModel() bool {
	if c == nil || os.Getenv("DEFAULT_MODEL") != "" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(c.DefaultModel), legacySeedDefaultModel) {
		return false
	}
	hasActiveUsableModel := false
	hasVerifiedAutoModel := false
	for _, p := range c.Providers {
		if !c.IsProviderNameActive(p.Name) || !p.HasRequiredCredentials() {
			continue
		}
		if len(p.Models) == 0 {
			if providerImplicitlySupportsLegacySeed(p) {
				if st, ok := LookupModelStatus(p.ModelStatus, legacySeedDefaultModel); !ok || !st.IsServingDisabled() {
					return false
				}
			}
			continue
		}
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" {
				continue
			}
			norm := NormalizeModelID(trimmed)
			st, hasStatus := LookupModelStatus(p.ModelStatus, m, trimmed, norm)
			if hasStatus && st.IsServingDisabled() {
				continue
			}
			if strings.EqualFold(trimmed, legacySeedDefaultModel) || strings.EqualFold(norm, legacySeedDefaultModel) {
				return false
			}
			hasActiveUsableModel = true
			if hasStatus && st.IsVerifiedHealthyAndEnabled() && IsChatCapableModelName(trimmed) {
				hasVerifiedAutoModel = true
			}
		}
	}
	if hasActiveUsableModel && !hasVerifiedAutoModel {
		return false
	}
	c.DefaultModel = "auto"
	return true
}

// SanitizeActiveProviders removes any provider lacking required credentials or
// no longer present in Providers from ActiveProviders, deduplicating and
// canonicalizing names. When ActiveProviders is nil (all implicitly active)
// and at least one provider lacks credentials, it materializes an explicit
// slice containing only credentialed providers. Returns true if changed.
func (c *Config) SanitizeActiveProviders() bool {
	if c == nil {
		return false
	}
	byLower := make(map[string]ProviderConfig, len(c.Providers))
	for _, p := range c.Providers {
		byLower[strings.ToLower(strings.TrimSpace(p.Name))] = p
	}
	if c.ActiveProviders == nil {
		hasUnconfigured := false
		for _, p := range c.Providers {
			if !p.HasRequiredCredentials() {
				hasUnconfigured = true
				break
			}
		}
		if !hasUnconfigured {
			return false
		}
		filtered := make([]string, 0, len(c.Providers))
		for _, p := range c.Providers {
			if p.HasRequiredCredentials() {
				filtered = append(filtered, p.Name)
			}
		}
		c.ActiveProviders = filtered
		return true
	}
	changed := false
	seen := make(map[string]bool, len(c.ActiveProviders))
	filtered := make([]string, 0, len(c.ActiveProviders))
	for _, name := range c.ActiveProviders {
		key := strings.ToLower(strings.TrimSpace(name))
		p, exists := byLower[key]
		if !exists || !p.HasRequiredCredentials() {
			changed = true
			continue
		}
		if seen[key] {
			changed = true
			continue
		}
		seen[key] = true
		if p.Name != name {
			changed = true
		}
		filtered = append(filtered, p.Name)
	}
	if changed {
		c.ActiveProviders = filtered
	}
	return changed
}

// DeactivateProvider removes providerName from ActiveProviders. When ActiveProviders
// is nil (all implicitly active), it materializes an explicit slice containing all
// other credentialed providers. Returns true if the provider was active and removed.
func (c *Config) DeactivateProvider(providerName string) bool {
	if c == nil || strings.TrimSpace(providerName) == "" {
		return false
	}
	if c.ActiveProviders == nil {
		matched := false
		filtered := make([]string, 0, len(c.Providers))
		for _, p := range c.Providers {
			if strings.EqualFold(p.Name, providerName) {
				matched = true
				continue
			}
			if p.HasRequiredCredentials() {
				filtered = append(filtered, p.Name)
			}
		}
		if !matched {
			return false
		}
		c.ActiveProviders = filtered
		return true
	}
	changed := false
	filtered := make([]string, 0, len(c.ActiveProviders))
	for _, name := range c.ActiveProviders {
		if strings.EqualFold(name, providerName) {
			changed = true
			continue
		}
		filtered = append(filtered, name)
	}
	if changed {
		c.ActiveProviders = filtered
	}
	return changed
}

type ModelHealth struct {
	Available      bool   `json:"available" toml:"available"`
	Disabled       bool   `json:"disabled,omitempty" toml:"disabled,omitempty"`
	LatencyMs      int64  `json:"latency_ms,omitempty" toml:"latency_ms,omitempty"`
	Error          string `json:"error,omitempty" toml:"error,omitempty"`
	UpdatedAt      int64  `json:"updated_at,omitempty" toml:"updated_at,omitempty"`
	SupportsVision *bool  `json:"supports_vision,omitempty" toml:"supports_vision,omitempty"`
}

// IsServingDisabled reports whether this model is excluded from routing/serving,
// either because the user explicitly deselected it (Disabled) or because its last
// health probe marked it unavailable (!Available).
func (h ModelHealth) IsServingDisabled() bool {
	return h.Disabled || !h.Available
}

// IsServingDisabledForModel reports whether this model should be treated as disabled
// for serving. Supported multimodal models cannot be verified with chat probes, so
// only explicit disables (Disabled=true) or cloud deprecations disable them; stale
// pre-multimodal skip records (!Available with empty error) and historical chat-probe
// errors do not block multimodal serving.
func (h ModelHealth) IsServingDisabledForModel(modelName string) bool {
	if IsSupportedMultimodalModelName(modelName) {
		if h.Disabled {
			return true
		}
		trimmedErr := strings.TrimSpace(h.Error)
		if !h.Available && strings.HasPrefix(trimmedErr, "cloud_deprecated:") {
			return true
		}
		return false
	}
	return h.IsServingDisabled()
}

// IsVerifiedHealthyAndEnabled reports whether this model passed a health probe
// and remains selected by the user for serving.
func (h ModelHealth) IsVerifiedHealthyAndEnabled() bool {
	return h.Available && !h.Disabled
}

const DefaultDirName = ".lapwing"

func getHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	return os.Getenv("USERPROFILE")
}

// GetDefaultDataDir returns the user data directory in priority order:
// GATEWAY_HOME / GATEWAY_DATA_DIR > development mode (GATEWAY_ENV=development -> ".") > ~/.lapwing.
func GetDefaultDataDir() string {
	for _, envKey := range []string{"GATEWAY_HOME", "GATEWAY_DATA_DIR"} {
		if custom := os.Getenv(envKey); custom != "" {
			_ = os.MkdirAll(custom, 0700)
			return custom
		}
	}
	if os.Getenv("GATEWAY_ENV") == "development" {
		return "."
	}
	home := getHomeDir()
	dir := filepath.Join(home, DefaultDirName)
	_ = os.MkdirAll(dir, 0700)
	_ = os.Chmod(dir, 0700)
	return dir
}

func GetDefaultConfigPath() string {
	if p := os.Getenv("GATEWAY_CONFIG"); p != "" {
		return p
	}
	dataDir := GetDefaultDataDir()
	if dataDir == "." {
		return "config.toml"
	}
	targetPath := filepath.Join(dataDir, "config.toml")

	// Auto-seed user config from a local config.toml on first launch.
	if _, err := os.Stat(targetPath); os.IsNotExist(err) {
		if localData, err := os.ReadFile("config.toml"); err == nil {
			_ = os.WriteFile(targetPath, localData, 0600)
		}
	}

	return targetPath
}

func ResolveConfigPath(path string) string {
	defaultPath := GetDefaultConfigPath()
	if path == "" || (path == "config.toml" && defaultPath != "config.toml") {
		return defaultPath
	}
	return path
}

func GetDefaultDBPath() string {
	if p := os.Getenv("DB_PATH"); p != "" {
		return p
	}
	dataDir := GetDefaultDataDir()
	if dataDir == "." {
		return "data/gateway.db"
	}
	return filepath.Join(dataDir, "gateway.db")
}

func GetDefaultLogPath() string {
	dataDir := GetDefaultDataDir()
	if dataDir == "." {
		return "data/gateway.log"
	}
	return filepath.Join(dataDir, "gateway.log")
}

// ResolveAssetPath locates static assets across working directory, CLI binary dir, and macOS .app bundles.
func ResolveAssetPath(relPath string) string {
	if relPath == "" {
		return ""
	}
	if _, err := os.Stat(relPath); err == nil {
		return relPath
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates := []string{
			filepath.Join(exeDir, relPath),
			filepath.Join(exeDir, "..", relPath),
			filepath.Join(exeDir, "..", "Resources", relPath),
			filepath.Join(exeDir, "..", "..", "..", relPath),
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return filepath.Clean(c)
			}
		}
	}
	return relPath
}

// BuildHTTPTransport builds a pooled http.Transport using proxyURL when explicitly set,
// otherwise automatically following environment and OS system proxy settings (direct if none).
func BuildHTTPTransport(proxyURL string) *http.Transport {
	proxyFunc := AutoProxyFunc
	if trimmed := strings.TrimSpace(proxyURL); trimmed != "" {
		if pURL, err := url.Parse(trimmed); err == nil && pURL.Scheme != "" && pURL.Host != "" {
			proxyFunc = http.ProxyURL(pURL)
		}
	}
	return &http.Transport{
		Proxy: proxyFunc,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          1000,
		MaxIdleConnsPerHost:   200,
		MaxConnsPerHost:       1000,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DisableKeepAlives:     false,
	}
}

// DynamicTransport is a data-race-free http.RoundTripper supporting hot proxy swaps.
type DynamicTransport struct {
	cur atomic.Pointer[http.Transport]
}

func NewDynamicTransport(proxyURL string) *DynamicTransport {
	dt := &DynamicTransport{}
	dt.cur.Store(BuildHTTPTransport(proxyURL))
	return dt
}

func (dt *DynamicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr := dt.cur.Load()
	if tr == nil {
		return http.DefaultTransport.RoundTrip(req)
	}
	return tr.RoundTrip(req)
}

func (dt *DynamicTransport) Swap(proxyURL string) {
	old := dt.cur.Swap(BuildHTTPTransport(proxyURL))
	if old != nil {
		old.CloseIdleConnections()
	}
}

func (dt *DynamicTransport) Current() *http.Transport {
	return dt.cur.Load()
}

func LoadConfig(path string) (*Config, error) {
	path = ResolveConfigPath(path)

	defaultProviders := []ProviderConfig{}
	if gcpKey, gcpProject := getEnv("GCP_API_KEY", ""), getEnv("GCP_PROJECT_ID", ""); gcpKey != "" || gcpProject != "" {
		defaultProviders = append(defaultProviders, ProviderConfig{
			Name:      "gcp",
			Type:      "gcp_vertex_ai",
			ProjectID: gcpProject,
			APIKey:    gcpKey,
			Models:    []string{"gemini-4-carbon", "gemini-4-argon", "gemini-3.8-flash"},
		})
	}
	if aiKey := getEnv("AI_STUDIO_KEY", ""); aiKey != "" {
		defaultProviders = append(defaultProviders, ProviderConfig{
			Name:   "aistudio",
			Type:   "google_ai_studio",
			APIKey: aiKey,
			Models: []string{"gemini-3.8-flash", "gemini-2.5-flash", "gemini-2.5-pro"},
		})
	}

	cfg := &Config{
		Host:         getEnv("HOST", "127.0.0.1"),
		Port:         getEnv("PORT", DefaultPort),
		ProxyURL:     getEnv("HTTP_PROXY_URL", ""),
		DBPath:       GetDefaultDBPath(),
		APIKey:       getEnv("GATEWAY_API_KEY", ""),
		DefaultModel: getEnv("DEFAULT_MODEL", "auto"),
		// No provider is enabled by default; fresh installs start clean without
		// credential-less placeholder providers unless explicitly supplied via env.
		ActiveProviders:  []string{},
		AffinityPolicy:   "sticky",
		AllowLAN:         os.Getenv("ALLOW_LAN") == "true",
		AutoFallback:     BoolPtr(true),
		LaunchAtLogin:    BoolPtr(true),
		MinimizeToTray:   BoolPtr(true),
		TelemetryEnabled: BoolPtr(true),
		Providers:        defaultProviders,
	}

	if path == "" {
		path = "config.toml"
	}

	if data, err := os.ReadFile(path); err == nil {
		var tomlCfg Config
		if err := toml.Unmarshal(data, &tomlCfg); err != nil {
			return nil, err
		}
		var rawMap map[string]interface{}
		_ = toml.Unmarshal(data, &rawMap)
		mergeConfig(cfg, tomlCfg, rawMap)
	} else if data, err := os.ReadFile("config.json"); err == nil {
		var jsonCfg Config
		if err := json.Unmarshal(data, &jsonCfg); err != nil {
			return nil, err
		}
		var rawMap map[string]interface{}
		_ = json.Unmarshal(data, &rawMap)
		mergeConfig(cfg, jsonCfg, rawMap)
	}

	return cfg, nil
}

func hasRawKey(raw map[string]interface{}, key string) bool {
	if raw == nil {
		return false
	}
	_, ok := raw[key]
	return ok
}

func mergeConfig(dst *Config, src Config, rawMaps ...map[string]interface{}) {
	var raw map[string]interface{}
	if len(rawMaps) > 0 {
		raw = rawMaps[0]
	}
	if os.Getenv("GATEWAY_API_KEY") == "" {
		if hasRawKey(raw, "api_key") || src.APIKey != "" {
			dst.APIKey = src.APIKey
		}
	}
	if src.Host != "" && os.Getenv("HOST") == "" {
		dst.Host = src.Host
	}
	if src.Port != "" && os.Getenv("PORT") == "" {
		dst.Port = src.Port
	}
	if os.Getenv("ALLOW_LAN") == "" {
		if hasRawKey(raw, "allow_lan") {
			dst.AllowLAN = src.AllowLAN
		} else if src.AllowLAN {
			dst.AllowLAN = true
		}
	}
	if os.Getenv("HTTP_PROXY_URL") == "" {
		if hasRawKey(raw, "proxy_url") {
			dst.ProxyURL = src.ProxyURL
		} else if src.ProxyURL != "" {
			dst.ProxyURL = src.ProxyURL
		}
	}
	if src.DefaultModel != "" && os.Getenv("DEFAULT_MODEL") == "" {
		dst.DefaultModel = src.DefaultModel
	}
	if hasRawKey(raw, "fallback_model") || src.FallbackModel != "" {
		dst.FallbackModel = src.FallbackModel
	}
	if src.LogRetentionDays != nil {
		dst.LogRetentionDays = IntPtr(*src.LogRetentionDays)
	}
	if src.DBPath != "" && os.Getenv("DB_PATH") == "" {
		// Migrate legacy relative data/gateway.db path into the user data directory.
		if filepath.ToSlash(src.DBPath) == "data/gateway.db" && GetDefaultDataDir() != "." {
			dst.DBPath = GetDefaultDBPath()
		} else {
			dst.DBPath = src.DBPath
		}
	}
	if hasRawKey(raw, "active_providers") || len(src.ActiveProviders) > 0 {
		dst.ActiveProviders = src.ActiveProviders
	}
	if src.AffinityPolicy != "" {
		dst.AffinityPolicy = src.AffinityPolicy
	}
	if src.AutoFallback != nil {
		dst.AutoFallback = BoolPtr(*src.AutoFallback)
	}
	if hasRawKey(raw, "verbose_logging") {
		dst.VerboseLogging = src.VerboseLogging
	}
	if hasRawKey(raw, "setup_completed") {
		dst.SetupCompleted = src.SetupCompleted
	}
	if src.LaunchAtLogin != nil {
		dst.LaunchAtLogin = BoolPtr(*src.LaunchAtLogin)
	}
	if src.MinimizeToTray != nil {
		dst.MinimizeToTray = BoolPtr(*src.MinimizeToTray)
	}
	if src.TelemetryEnabled != nil {
		dst.TelemetryEnabled = BoolPtr(*src.TelemetryEnabled)
	}
	if hasRawKey(raw, "providers") || len(src.Providers) > 0 {
		dst.Providers = src.Providers
	}
	if hasRawKey(raw, "routes") || len(src.Routes) > 0 {
		dst.Routes = NormalizeRoutes(src.Routes)
	}
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func (c *Config) GetListenAddr() string {
	port := c.Port
	if port == "" {
		port = DefaultPort
	}
	if c.AllowLAN || c.Host == "0.0.0.0" {
		return ":" + port
	}
	host := c.Host
	if host == "" {
		host = "127.0.0.1"
	}
	return host + ":" + port
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// SaveConfig persists non-sensitive device settings to config.toml; providers and API keys live in SQLite.
func SaveConfig(path string, cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("config cannot be nil")
	}
	if cfg.Port == "" && cfg.Host == "" {
		return fmt.Errorf("refusing to save empty or corrupted config")
	}

	path = ResolveConfigPath(path)

	diskCfg := *cfg.Clone()
	diskCfg.APIKey = ""
	diskCfg.Providers = nil
	diskCfg.ActiveProviders = nil

	data, err := toml.Marshal(&diskCfg)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0600)
}

// PersistDefaultModel updates only default_model in an existing config.toml on
// disk (scrubbing any legacy secret keys) so boot-time migration never bakes
// transient environment overrides such as PORT, HOST, or ALLOW_LAN into disk.
func PersistDefaultModel(path, defaultModel string) error {
	path = ResolveConfigPath(path)
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	rawMap := make(map[string]interface{})
	if len(bytes.TrimSpace(rawBytes)) > 0 {
		if err := toml.Unmarshal(rawBytes, &rawMap); err != nil {
			return err
		}
	}
	rawMap["default_model"] = defaultModel
	delete(rawMap, "api_key")
	delete(rawMap, "credentials_json")
	delete(rawMap, "providers")
	delete(rawMap, "active_providers")

	data, err := toml.Marshal(rawMap)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0600)
}

type UISettings struct {
	Language string `json:"language"` // "en", "zh", "zh-TW", "ru", "fr", "pt", "es", "ja", "tr", "de", "nl", "id", "fi"
}

// SupportedUILanguages lists the canonical UI language codes supported by the
// embedded web dashboard and desktop tray.
var SupportedUILanguages = []string{"en", "zh", "zh-TW", "ru", "fr", "pt", "es", "ja", "tr", "de", "nl", "id", "fi"}

// IsSupportedUILanguage reports whether lang is a canonical supported UI language code.
func IsSupportedUILanguage(lang string) bool {
	switch lang {
	case "en", "zh", "zh-TW", "ru", "fr", "pt", "es", "ja", "tr", "de", "nl", "id", "fi":
		return true
	default:
		return false
	}
}

func detectLanguageFromLocaleTag(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", false
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '@' || r == ' ' || r == '\t' || r == '"' || r == '\'' || r == ','
	})
	if len(parts) == 0 {
		return "", false
	}
	if parts[0] == "zh" {
		for _, sub := range parts[1:] {
			if sub == "hans" {
				return "zh", true
			}
		}
		for _, sub := range parts[1:] {
			switch sub {
			case "tw", "hk", "mo", "hant":
				return "zh-TW", true
			}
		}
		return "zh", true
	}
	if IsSupportedUILanguage(parts[0]) {
		return parts[0], true
	}
	return "", false
}

// NormalizeUILanguage maps a locale tag or language code to a canonical supported UI language,
// falling back to "en".
func NormalizeUILanguage(raw string) string {
	if lang, ok := detectLanguageFromLocaleTag(raw); ok {
		return lang
	}
	return "en"
}

func GetUISettingsPath() string {
	dataDir := GetDefaultDataDir()
	if dataDir == "." {
		return "data/ui_settings.json"
	}
	return filepath.Join(dataDir, "ui_settings.json")
}

// LoadUISettings loads UI preferences, falling back to the detected OS language.
func LoadUISettings() UISettings {
	p := GetUISettingsPath()
	var s UISettings
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if !IsSupportedUILanguage(s.Language) {
		s.Language = DetectSystemLanguage()
	}
	return s
}

func SaveUISettings(s UISettings) error {
	s.Language = NormalizeUILanguage(s.Language)
	p := GetUISettingsPath()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, b, 0600)
}

func DetectSystemLanguage() string {
	// Follow GNU gettext precedence: LC_ALL overrides all; LANGUAGE overrides LC_MESSAGES/LANG
	// unless LC_ALL or LANG explicitly selects the C/POSIX locale.
	if lcAll := strings.TrimSpace(os.Getenv("LC_ALL")); lcAll != "" {
		if lang, ok := detectLanguageFromLocaleTag(lcAll); ok {
			return lang
		}
	}
	isCPosix := func(v string) bool {
		lv := strings.ToLower(strings.TrimSpace(v))
		return lv == "c" || lv == "posix" || strings.HasPrefix(lv, "c.")
	}
	if !isCPosix(os.Getenv("LC_ALL")) && !isCPosix(os.Getenv("LANG")) {
		if language := strings.TrimSpace(os.Getenv("LANGUAGE")); language != "" {
			for _, entry := range strings.Split(language, ":") {
				if lang, ok := detectLanguageFromLocaleTag(entry); ok {
					return lang
				}
			}
		}
	}
	for _, env := range []string{"LC_MESSAGES", "LANG"} {
		if val := strings.TrimSpace(os.Getenv(env)); val != "" {
			if lang, ok := detectLanguageFromLocaleTag(val); ok {
				return lang
			}
		}
	}
	if runtime.GOOS == "darwin" {
		cmd := exec.Command("defaults", "read", "-g", "AppleLanguages")
		if out, err := cmd.Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || trimmed == "(" || trimmed == ")" {
					continue
				}
				if lang, ok := detectLanguageFromLocaleTag(trimmed); ok {
					return lang
				}
			}
		}
	}
	if runtime.GOOS == "windows" {
		for _, tag := range detectWindowsUILanguages() {
			if lang, ok := detectLanguageFromLocaleTag(tag); ok {
				return lang
			}
		}
	}
	return "en"
}

const macLaunchAgentLabel = "net.freellm.lapwing"

// buildDarwinLaunchAgentPlist generates the macOS LaunchAgent plist for login auto-start.
// Includes AssociatedBundleIdentifiers matching CFBundleIdentifier ("net.freellm.lapwing") per Apple's
// launchd.plist(5) & Background Task Management spec so macOS System Settings -> Login Items displays
// the OpenLapwing.app bundle name and AppIcon.icns instead of a generic Unix "exec" terminal icon.
func buildDarwinLaunchAgentPlist(exe string) (string, error) {
	var escExe bytes.Buffer
	if err := xml.EscapeText(&escExe, []byte(exe)); err != nil {
		return "", err
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>AssociatedBundleIdentifiers</key>
    <array>
        <string>%s</string>
    </array>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
</dict>
</plist>
`, macLaunchAgentLabel, macLaunchAgentLabel, escExe.String()), nil
}

func syncDarwinLaunchAtLogin(home, exe string, enabled bool) error {
	plistDir := filepath.Join(home, "Library", "LaunchAgents")
	plistPath := filepath.Join(plistDir, macLaunchAgentLabel+".plist")
	if !enabled {
		if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	plistContent, err := buildDarwinLaunchAgentPlist(exe)
	if err != nil {
		return err
	}
	desired := []byte(plistContent)
	if existing, err := os.ReadFile(plistPath); err == nil && bytes.Equal(existing, desired) {
		return nil
	}
	if err := os.MkdirAll(plistDir, 0755); err != nil {
		return err
	}
	return writeFileAtomic(plistPath, desired, 0644)
}

func buildLinuxAutostartDesktopEntry(exe string) string {
	escapedExe := strings.ReplaceAll(exe, "%", "%%")
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Lapwing
Exec=%q
X-GNOME-Autostart-enabled=true
`, escapedExe)
}

func syncLinuxLaunchAtLogin(home, xdgConfigHome, exe string, enabled bool) error {
	autostartDir := filepath.Join(home, ".config", "autostart")
	if xdg := strings.TrimSpace(xdgConfigHome); xdg != "" {
		autostartDir = filepath.Join(xdg, "autostart")
	}
	desktopPath := filepath.Join(autostartDir, "lapwing.desktop")
	if !enabled {
		if err := os.Remove(desktopPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	desired := []byte(buildLinuxAutostartDesktopEntry(exe))
	if existing, err := os.ReadFile(desktopPath); err == nil && bytes.Equal(existing, desired) {
		return nil
	}
	if err := os.MkdirAll(autostartDir, 0755); err != nil {
		return err
	}
	return writeFileAtomic(desktopPath, desired, 0644)
}

func resolveLaunchAtLoginExecutable(exe, goos, appImageEnv string) string {
	if goos == "linux" {
		if appImage := strings.TrimSpace(appImageEnv); appImage != "" && filepath.IsAbs(appImage) {
			return appImage
		}
	}
	return exe
}

func isBundledDarwinAppExecutable(exe string) bool {
	clean := filepath.ToSlash(strings.TrimSpace(exe))
	return strings.Contains(clean, ".app/Contents/MacOS/")
}

// SyncLaunchAtLogin updates OS auto-start configuration (macOS LaunchAgents, Windows Run registry, or Linux XDG autostart).
func SyncLaunchAtLogin(enabled bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.Contains(exe, ".test") {
		return nil
	}
	// Never overwrite the user's real OS login items from ephemeral/dev sessions (make run-desktop / make tmp-desktop).
	if strings.EqualFold(strings.TrimSpace(os.Getenv("GATEWAY_ENV")), "development") ||
		strings.TrimSpace(os.Getenv("GATEWAY_DATA_DIR")) != "" ||
		strings.TrimSpace(os.Getenv("GATEWAY_HOME")) != "" {
		return nil
	}
	home := getHomeDir()
	switch runtime.GOOS {
	case "darwin":
		// Skip registering bare CLI/dev binaries (e.g. ./bin/lapwing-desktop outside an .app bundle),
		// which lack Info.plist/AppIcon.icns and show up in macOS Login Items with a generic "exec" icon.
		if enabled && !isBundledDarwinAppExecutable(exe) {
			return nil
		}
		return syncDarwinLaunchAtLogin(home, exe, enabled)
	case "windows":
		return syncWindowsLaunchAtLogin(exe, enabled)
	case "linux":
		targetExe := resolveLaunchAtLoginExecutable(exe, runtime.GOOS, os.Getenv("APPIMAGE"))
		return syncLinuxLaunchAtLogin(home, os.Getenv("XDG_CONFIG_HOME"), targetExe, enabled)
	}
	return nil
}

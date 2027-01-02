package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

const (
	BackupFormat           = "lapwing-backup"
	BackupVersion          = 1
	BackupPBKDF2Iterations = 210000

	backupKDFName    = "pbkdf2-sha256"
	backupCipherName = "aes-256-gcm"
	backupSaltBytes  = 16
	backupKeyBytes   = 32
	minPBKDF2Iters   = 10000
	maxPBKDF2Iters   = 2000000
)

var (
	ErrPassphraseRequired = errors.New("passphrase is required to decrypt backup")
	ErrWrongPassphrase    = errors.New("invalid passphrase or corrupted backup")
	ErrInvalidBackup      = errors.New("invalid backup format")
)

type BackupEnvelope struct {
	Format         string         `json:"format"`
	Version        int            `json:"version"`
	CreatedAt      string         `json:"created_at"`
	Encrypted      bool           `json:"encrypted"`
	IncludeSecrets bool           `json:"include_secrets"`
	KDF            string         `json:"kdf,omitempty"`
	Iterations     int            `json:"iterations,omitempty"`
	Salt           string         `json:"salt,omitempty"`
	Cipher         string         `json:"cipher,omitempty"`
	Nonce          string         `json:"nonce,omitempty"`
	Ciphertext     string         `json:"ciphertext,omitempty"`
	Payload        *BackupPayload `json:"payload,omitempty"`
}

type BackupPayload struct {
	Host             string            `json:"host"`
	Port             string            `json:"port"`
	ProxyURL         string            `json:"proxy_url"`
	APIKey           string            `json:"api_key,omitempty"`
	DefaultModel     string            `json:"default_model"`
	FallbackModel    string            `json:"fallback_model,omitempty"`
	ActiveProviders  []string          `json:"active_providers"`
	AffinityPolicy   string            `json:"affinity_policy"`
	AllowLAN         bool              `json:"allow_lan"`
	AutoFallback     *bool             `json:"auto_fallback,omitempty"`
	LogRetentionDays *int              `json:"log_retention_days,omitempty"`
	VerboseLogging   bool              `json:"verbose_logging"`
	MinimizeToTray   *bool             `json:"minimize_to_tray,omitempty"`
	TelemetryEnabled *bool             `json:"telemetry_enabled,omitempty"`
	Providers        []ProviderConfig  `json:"providers"`
	Routes           []RouteConfig     `json:"routes,omitempty"`
	MCPServers       []model.MCPServer `json:"mcp_servers,omitempty"`
	SetupCompleted   bool              `json:"setup_completed,omitempty"` // source install had finished first-run setup; restoring must not restart it
}

func cloneProvider(p ProviderConfig) ProviderConfig {
	cp := p
	if p.Models != nil {
		cp.Models = make([]string, len(p.Models))
		copy(cp.Models, p.Models)
	} else {
		cp.Models = []string{}
	}
	if p.ModelStatus != nil {
		cp.ModelStatus = make(map[string]ModelHealth, len(p.ModelStatus))
		for k, v := range p.ModelStatus {
			cp.ModelStatus[k] = v
		}
	}
	return cp
}

func cloneProviders(src []ProviderConfig) []ProviderConfig {
	out := make([]ProviderConfig, len(src))
	for i, p := range src {
		out[i] = cloneProvider(p)
	}
	return out
}

func cloneStrings(src []string) []string {
	out := make([]string, len(src))
	copy(out, src)
	return out
}

func redactBackupMCPURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	changed := false
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.User(u.User.Username())
			changed = true
		} else if u.User.Username() != "" {
			// Strip username-only bearer tokens (e.g. https://ghp_secret@host/mcp).
			u.User = nil
			changed = true
		}
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "token") || strings.Contains(lk, "key") || strings.Contains(lk, "secret") ||
				strings.Contains(lk, "auth") || strings.Contains(lk, "pass") || strings.Contains(lk, "sig") ||
				strings.Contains(lk, "credential") || strings.Contains(lk, "bearer") {
				q.Set(k, "")
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	if !changed {
		return trimmed
	}
	return u.String()
}

func isSensitiveArgFlag(flag string) bool {
	lf := strings.ToLower(strings.TrimLeft(strings.TrimSpace(flag), "-"))
	for _, kw := range []string{"token", "key", "secret", "pass", "auth", "credential", "bearer"} {
		if strings.Contains(lf, kw) {
			return true
		}
	}
	return false
}

func redactEnvAssignment(val string) string {
	if eq := strings.IndexByte(val, '='); eq > 0 {
		return val[:eq+1]
	}
	return val
}

func redactHeaderValue(val string) string {
	if colon := strings.IndexByte(val, ':'); colon > 0 {
		return val[:colon+1]
	}
	return ""
}

func redactMCPArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out); i++ {
		a := out[i]
		la := strings.ToLower(strings.TrimSpace(a))
		if strings.HasPrefix(a, "-") {
			if eq := strings.IndexByte(a, '='); eq > 0 {
				flagName := strings.ToLower(a[:eq])
				if isSensitiveArgFlag(flagName) {
					out[i] = a[:eq+1]
				} else if flagName == "-e" || flagName == "--env" {
					out[i] = a[:eq+1] + redactEnvAssignment(a[eq+1:])
				} else if flagName == "-h" || flagName == "--header" {
					out[i] = a[:eq+1] + redactHeaderValue(a[eq+1:])
				}
				continue
			}
			if (la == "-e" || la == "--env") && i+1 < len(out) {
				out[i+1] = redactEnvAssignment(out[i+1])
				i++
				continue
			}
			if (la == "-h" || la == "--header") && i+1 < len(out) {
				out[i+1] = redactHeaderValue(out[i+1])
				i++
				continue
			}
			if isSensitiveArgFlag(a) && i+1 < len(out) && !strings.HasPrefix(out[i+1], "-") {
				out[i+1] = ""
				i++
			}
			continue
		}
		if strings.Contains(a, "://") {
			out[i] = redactBackupMCPURL(a)
		}
	}
	return out
}

func cloneMCPServersForBackup(src []model.MCPServer, includeSecrets bool) []model.MCPServer {
	if len(src) == 0 {
		return nil
	}
	out := make([]model.MCPServer, 0, len(src))
	for _, s := range src {
		cp := s
		if includeSecrets {
			cp.Args = append([]string(nil), s.Args...)
		} else {
			cp.Args = redactMCPArgs(s.Args)
		}
		if s.Env != nil {
			cp.Env = make(map[string]string, len(s.Env))
			for k, v := range s.Env {
				if includeSecrets {
					cp.Env[k] = v
				} else {
					cp.Env[k] = ""
				}
			}
		}
		if s.Headers != nil {
			cp.Headers = make(map[string]string, len(s.Headers))
			for k, v := range s.Headers {
				if includeSecrets {
					cp.Headers[k] = v
				} else {
					cp.Headers[k] = ""
				}
			}
		}
		if s.Agents != nil {
			cp.Agents = make(map[string]bool, len(s.Agents))
			for k, v := range s.Agents {
				cp.Agents[k] = v
			}
		}
		if !includeSecrets && cp.URL != "" {
			cp.URL = redactBackupMCPURL(cp.URL)
		}
		out = append(out, cp)
	}
	return out
}

// ExportEncryptedBackup exports cfg as an optionally encrypted JSON backup envelope.
func ExportEncryptedBackup(cfg *Config, passphrase string, includeSecrets bool) ([]byte, *BackupEnvelope, error) {
	return ExportEncryptedBackupWithExtras(cfg, nil, passphrase, includeSecrets)
}

// ExportEncryptedBackupWithExtras exports cfg plus optional SQLite-backed extras (MCP library servers).
func ExportEncryptedBackupWithExtras(cfg *Config, mcpServers []model.MCPServer, passphrase string, includeSecrets bool) ([]byte, *BackupEnvelope, error) {
	if cfg == nil {
		return nil, nil, errors.New("config cannot be nil")
	}

	trimmedPass := strings.TrimSpace(passphrase)
	if includeSecrets && len([]rune(trimmedPass)) < 4 {
		return nil, nil, errors.New("passphrase must be at least 4 characters when including secrets")
	}

	cloned := cfg.Clone()
	exportedProviders := make([]ProviderConfig, 0, len(cloned.Providers))
	excludedCloudLower := make(map[string]bool)
	for _, p := range cloned.Providers {
		if p.IsCloudManaged() {
			excludedCloudLower[strings.ToLower(strings.TrimSpace(p.Name))] = true
			continue
		}
		exportedProviders = append(exportedProviders, p)
	}
	var exportedActive []string
	if cloned.ActiveProviders != nil {
		exportedActive = make([]string, 0, len(cloned.ActiveProviders))
		for _, name := range cloned.ActiveProviders {
			if !excludedCloudLower[strings.ToLower(strings.TrimSpace(name))] {
				exportedActive = append(exportedActive, name)
			}
		}
	}
	payload := BackupPayload{
		Host:             cloned.Host,
		Port:             cloned.Port,
		ProxyURL:         cloned.ProxyURL,
		APIKey:           cloned.APIKey,
		DefaultModel:     cloned.DefaultModel,
		FallbackModel:    cloned.FallbackModel,
		ActiveProviders:  exportedActive,
		AffinityPolicy:   cloned.AffinityPolicy,
		AllowLAN:         cloned.AllowLAN,
		AutoFallback:     cloned.AutoFallback,
		LogRetentionDays: cloned.LogRetentionDays,
		VerboseLogging:   cloned.VerboseLogging,
		MinimizeToTray:   cloned.MinimizeToTray,
		TelemetryEnabled: cloned.TelemetryEnabled,
		Providers:        cloneProviders(exportedProviders),
		Routes:           NormalizeRoutes(cloned.Routes),
		MCPServers:       cloneMCPServersForBackup(mcpServers, includeSecrets),
		SetupCompleted:   cloned.SetupCompleted,
	}

	if !includeSecrets {
		payload.APIKey = ""
		if strings.TrimSpace(payload.ProxyURL) != "" {
			payload.ProxyURL = redactBackupMCPURL(payload.ProxyURL)
		}
		for i := range payload.Providers {
			payload.Providers[i].APIKey = ""
			payload.Providers[i].CredentialsJSON = ""
		}
	}

	env := &BackupEnvelope{
		Format:         BackupFormat,
		Version:        BackupVersion,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		IncludeSecrets: includeSecrets,
	}

	if trimmedPass != "" {
		plainJSON, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal backup payload: %w", err)
		}

		salt := make([]byte, backupSaltBytes)
		if _, err := io.ReadFull(rand.Reader, salt); err != nil {
			return nil, nil, fmt.Errorf("generate salt: %w", err)
		}

		key, err := pbkdf2.Key(sha256.New, passphrase, salt, BackupPBKDF2Iterations, backupKeyBytes)
		if err != nil {
			return nil, nil, fmt.Errorf("derive key: %w", err)
		}

		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, nil, fmt.Errorf("init aes cipher: %w", err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, nil, fmt.Errorf("init gcm: %w", err)
		}

		nonce := make([]byte, gcm.NonceSize())
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			return nil, nil, fmt.Errorf("generate nonce: %w", err)
		}

		ciphertext := gcm.Seal(nil, nonce, plainJSON, nil)

		env.Encrypted = true
		env.KDF = backupKDFName
		env.Iterations = BackupPBKDF2Iterations
		env.Salt = base64.StdEncoding.EncodeToString(salt)
		env.Cipher = backupCipherName
		env.Nonce = base64.StdEncoding.EncodeToString(nonce)
		env.Ciphertext = base64.StdEncoding.EncodeToString(ciphertext)
		env.Payload = nil
	} else {
		env.Encrypted = false
		env.Payload = &payload
	}

	raw, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("marshal backup envelope: %w", err)
	}
	return raw, env, nil
}

// ParseAndDecryptBackup validates the backup envelope and decrypts the payload using PBKDF2-SHA256 + AES-256-GCM when encrypted.
func ParseAndDecryptBackup(raw []byte, passphrase string) (*BackupEnvelope, *BackupPayload, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, nil, fmt.Errorf("%w: empty backup content", ErrInvalidBackup)
	}

	var env BackupEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidBackup, err)
	}
	if env.Format != BackupFormat {
		return nil, nil, fmt.Errorf("%w: unsupported format %q", ErrInvalidBackup, env.Format)
	}
	if env.Version != BackupVersion {
		return nil, nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidBackup, env.Version)
	}

	if !env.Encrypted {
		if env.Payload == nil {
			return nil, nil, fmt.Errorf("%w: missing payload", ErrInvalidBackup)
		}
		return &env, env.Payload, nil
	}

	if strings.TrimSpace(passphrase) == "" {
		return nil, nil, ErrPassphraseRequired
	}
	if env.KDF != backupKDFName {
		return nil, nil, fmt.Errorf("%w: unsupported kdf %q", ErrInvalidBackup, env.KDF)
	}
	if env.Cipher != backupCipherName {
		return nil, nil, fmt.Errorf("%w: unsupported cipher %q", ErrInvalidBackup, env.Cipher)
	}
	if env.Iterations < minPBKDF2Iters || env.Iterations > maxPBKDF2Iters {
		return nil, nil, fmt.Errorf("%w: invalid iterations %d", ErrInvalidBackup, env.Iterations)
	}

	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) == 0 {
		return nil, nil, fmt.Errorf("%w: invalid salt", ErrInvalidBackup)
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid nonce", ErrInvalidBackup)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ciphertext) == 0 {
		return nil, nil, fmt.Errorf("%w: invalid ciphertext", ErrInvalidBackup)
	}

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, env.Iterations, backupKeyBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("derive key: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("init gcm: %w", err)
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, nil, fmt.Errorf("%w: invalid nonce length", ErrInvalidBackup)
	}

	plainJSON, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, nil, ErrWrongPassphrase
	}

	var payload BackupPayload
	if err := json.Unmarshal(plainJSON, &payload); err != nil {
		return nil, nil, fmt.Errorf("%w: corrupted payload: %v", ErrInvalidBackup, err)
	}
	return &env, &payload, nil
}

func canonicalBackupProviderType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "openai_chat", "openai_compatible":
		return "openai_compatible"
	case "ai_studio", "google_ai_studio":
		return "google_ai_studio"
	case "gcp", "vertex_ai", "gcp_vertex_ai":
		return "gcp_vertex_ai"
	case "fal", "fal_ai":
		return "fal"
	case "kie", "kie_ai":
		return "kie"
	case "seeapi", "see_api":
		return "seeapi"
	case "anthropic", "anthropic_messages", "anthropic_compatible":
		return "anthropic"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func effectiveBackupProviderBaseURL(p ProviderConfig) string {
	b := strings.TrimRight(strings.ToLower(strings.TrimSpace(p.BaseURL)), "/")
	if b != "" {
		return b
	}
	switch canonicalBackupProviderType(p.Type) {
	case "openai_compatible", "openai_responses":
		return "https://api.openai.com/v1"
	case "openrouter":
		return "https://openrouter.ai/api/v1"
	case "nvidia":
		return "https://integrate.api.nvidia.com/v1"
	case "google_ai_studio":
		return "https://generativelanguage.googleapis.com"
	case "fal":
		return "https://queue.fal.run"
	case "kie":
		return "https://api.kie.ai"
	case "replicate":
		return "https://api.replicate.com/v1"
	case "seeapi":
		return "https://api.seeapi.com/v1"
	case "anthropic":
		return "https://api.anthropic.com"
	default:
		return ""
	}
}

func sameBackupProviderEndpoint(a, b ProviderConfig) bool {
	ta := canonicalBackupProviderType(a.Type)
	tb := canonicalBackupProviderType(b.Type)
	if ta != tb {
		return false
	}
	if effectiveBackupProviderBaseURL(a) != effectiveBackupProviderBaseURL(b) {
		return false
	}
	if ta == "gcp_vertex_ai" {
		if !strings.EqualFold(strings.TrimSpace(a.ProjectID), strings.TrimSpace(b.ProjectID)) {
			return false
		}
		locA := strings.ToLower(strings.TrimSpace(a.Location))
		locB := strings.ToLower(strings.TrimSpace(b.Location))
		if locA == "" {
			locA = "global"
		}
		if locB == "" {
			locB = "global"
		}
		if locA != locB {
			return false
		}
	}
	return true
}

// MergeImportedConfig applies imported onto current in "merge" or "replace" mode.
func MergeImportedConfig(current *Config, imported *BackupPayload, mode string, applyDeviceSettings bool) (*Config, error) {
	if imported == nil {
		return nil, errors.New("imported backup payload cannot be nil")
	}

	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode == "" {
		normMode = "merge"
	}
	if normMode != "merge" && normMode != "replace" {
		return nil, fmt.Errorf("invalid import mode %q: must be merge or replace", mode)
	}

	var base *Config
	if current != nil {
		base = current.Clone()
	} else {
		base = &Config{
			Host:             "127.0.0.1",
			Port:             DefaultPort,
			AutoFallback:     BoolPtr(true),
			MinimizeToTray:   BoolPtr(true),
			TelemetryEnabled: BoolPtr(true),
		}
	}

	// Never allow backup files to inject cloud-managed providers (vault or curated)
	// across accounts or devices.
	ignoredCloudNames := make(map[string]bool)
	filteredImportProviders := make([]ProviderConfig, 0, len(imported.Providers))
	for _, impP := range imported.Providers {
		if impP.IsCloudManaged() {
			ignoredCloudNames[strings.ToLower(strings.TrimSpace(impP.Name))] = true
			continue
		}
		cp := cloneProvider(impP)
		cp.Source = SourceManual
		if strings.EqualFold(strings.TrimSpace(impP.Source), SourceImported) {
			cp.Source = SourceImported
		}
		cp.CloudID = ""
		cp.CloudOwnerUID = ""
		filteredImportProviders = append(filteredImportProviders, cp)
	}
	filteredImportActive := make([]string, 0, len(imported.ActiveProviders))
	for _, a := range imported.ActiveProviders {
		if ignoredCloudNames[strings.ToLower(strings.TrimSpace(a))] {
			continue
		}
		filteredImportActive = append(filteredImportActive, a)
	}

	switch normMode {
	case "merge":
		indexByName := make(map[string]int, len(base.Providers))
		for i, p := range base.Providers {
			key := strings.ToLower(strings.TrimSpace(p.Name))
			if key != "" {
				indexByName[key] = i
			}
		}

		for _, impP := range filteredImportProviders {
			merged := cloneProvider(impP)
			key := strings.ToLower(strings.TrimSpace(merged.Name))
			if idx, ok := indexByName[key]; ok {
				oldP := base.Providers[idx]
				// Never let a backup overwrite or hijack an existing cloud-managed provider.
				if oldP.IsCloudManaged() {
					continue
				}
				// Preserve existing local credentials ONLY when provider type and endpoint match
				// (prevents a shared redacted backup from redirecting local keys to an attacker's base_url).
				if strings.TrimSpace(merged.APIKey) == "" && strings.TrimSpace(merged.CredentialsJSON) == "" &&
					sameBackupProviderEndpoint(merged, oldP) {
					merged.APIKey = oldP.APIKey
					merged.CredentialsJSON = oldP.CredentialsJSON
				}
				if merged.ModelStatus == nil && oldP.ModelStatus != nil {
					merged.ModelStatus = make(map[string]ModelHealth, len(oldP.ModelStatus))
					for mk, mv := range oldP.ModelStatus {
						merged.ModelStatus[mk] = mv
					}
				}
				base.Providers[idx] = merged
			} else {
				if key != "" {
					indexByName[key] = len(base.Providers)
				}
				base.Providers = append(base.Providers, merged)
			}
		}

		seenActive := make(map[string]bool, len(base.ActiveProviders)+len(filteredImportActive))
		mergedActive := make([]string, 0, len(base.ActiveProviders)+len(filteredImportActive))
		for _, a := range base.ActiveProviders {
			key := strings.ToLower(strings.TrimSpace(a))
			if key == "" || seenActive[key] {
				continue
			}
			seenActive[key] = true
			mergedActive = append(mergedActive, a)
		}
		for _, a := range filteredImportActive {
			key := strings.ToLower(strings.TrimSpace(a))
			if key == "" || seenActive[key] {
				continue
			}
			seenActive[key] = true
			mergedActive = append(mergedActive, a)
		}
		base.ActiveProviders = mergedActive

		if strings.TrimSpace(imported.DefaultModel) != "" {
			base.DefaultModel = imported.DefaultModel
		}
		if strings.TrimSpace(imported.FallbackModel) != "" {
			base.FallbackModel = imported.FallbackModel
		}
		if imported.LogRetentionDays != nil {
			base.LogRetentionDays = IntPtr(*imported.LogRetentionDays)
		}
		if strings.TrimSpace(imported.AffinityPolicy) != "" {
			base.AffinityPolicy = imported.AffinityPolicy
		}
		if strings.TrimSpace(imported.APIKey) != "" {
			base.APIKey = imported.APIKey
		}
		if len(imported.Routes) > 0 {
			routeIdx := make(map[string]int, len(base.Routes))
			for i, rc := range base.Routes {
				routeIdx[strings.ToLower(strings.TrimSpace(rc.ID))] = i
			}
			for _, impR := range NormalizeRoutes(imported.Routes) {
				key := strings.ToLower(impR.ID)
				if idx, ok := routeIdx[key]; ok {
					base.Routes[idx] = impR
				} else {
					routeIdx[key] = len(base.Routes)
					base.Routes = append(base.Routes, impR)
				}
			}
		}

	case "replace":
		// Replace only local (non-cloud-managed) providers in the active scope;
		// keep existing current-account cloud providers untouched.
		keptCloud := make([]ProviderConfig, 0)
		keptCloudLower := make(map[string]bool)
		for _, p := range base.Providers {
			if p.IsCloudManaged() {
				keptCloud = append(keptCloud, cloneProvider(p))
				keptCloudLower[strings.ToLower(strings.TrimSpace(p.Name))] = true
			}
		}
		keptCloudActive := make([]string, 0)
		for _, a := range base.ActiveProviders {
			if keptCloudLower[strings.ToLower(strings.TrimSpace(a))] {
				keptCloudActive = append(keptCloudActive, a)
			}
		}
		usedNamesLower := make(map[string]bool, len(filteredImportProviders)+len(keptCloud))
		localNamesLower := make(map[string]bool, len(filteredImportProviders))
		nextProviders := make([]ProviderConfig, 0, len(filteredImportProviders)+len(keptCloud))
		for _, p := range filteredImportProviders {
			low := strings.ToLower(strings.TrimSpace(p.Name))
			nextProviders = append(nextProviders, p)
			usedNamesLower[low] = true
			localNamesLower[low] = true
		}
		// Pre-populate all existing cloud names before resolving collisions so
		// "<Name> (FreeLLM)" never collides or cascades across kept cloud rows.
		for _, cp := range keptCloud {
			usedNamesLower[strings.ToLower(strings.TrimSpace(cp.Name))] = true
		}
		renamedCloud := make(map[string]string)
		for _, cp := range keptCloud {
			origLower := strings.ToLower(strings.TrimSpace(cp.Name))
			if localNamesLower[origLower] {
				newName := pickCloudCollisionName(cp.Name, usedNamesLower)
				renamedCloud[origLower] = newName
				cp.Name = newName
				usedNamesLower[strings.ToLower(strings.TrimSpace(newName))] = true
			}
			nextProviders = append(nextProviders, cp)
		}
		nextActive := make([]string, 0, len(filteredImportActive)+len(keptCloudActive))
		seenNextActive := make(map[string]bool)
		for _, a := range filteredImportActive {
			low := strings.ToLower(strings.TrimSpace(a))
			if low == "" || seenNextActive[low] {
				continue
			}
			seenNextActive[low] = true
			nextActive = append(nextActive, a)
		}
		for _, a := range keptCloudActive {
			name := a
			if mapped, ok := renamedCloud[strings.ToLower(strings.TrimSpace(a))]; ok {
				name = mapped
			}
			low := strings.ToLower(strings.TrimSpace(name))
			if low == "" || seenNextActive[low] {
				continue
			}
			seenNextActive[low] = true
			nextActive = append(nextActive, name)
		}
		base.Providers = nextProviders
		base.ActiveProviders = nextActive
		base.DefaultModel = imported.DefaultModel
		base.FallbackModel = imported.FallbackModel
		base.AffinityPolicy = imported.AffinityPolicy
		if imported.AutoFallback != nil {
			base.AutoFallback = BoolPtr(*imported.AutoFallback)
		}
		if imported.LogRetentionDays != nil {
			base.LogRetentionDays = IntPtr(*imported.LogRetentionDays)
		}
		base.VerboseLogging = imported.VerboseLogging
		if imported.MinimizeToTray != nil {
			base.MinimizeToTray = BoolPtr(*imported.MinimizeToTray)
		}
		if imported.TelemetryEnabled != nil {
			base.TelemetryEnabled = BoolPtr(*imported.TelemetryEnabled)
		}
		if strings.TrimSpace(imported.APIKey) != "" {
			base.APIKey = imported.APIKey
		}
		base.Routes = NormalizeRoutes(imported.Routes)
	}

	if imported.SetupCompleted {
		base.SetupCompleted = true
	}

	if applyDeviceSettings {
		if strings.TrimSpace(imported.Host) != "" {
			base.Host = imported.Host
		}
		if strings.TrimSpace(imported.Port) != "" {
			base.Port = imported.Port
		}
		base.ProxyURL = imported.ProxyURL
		base.AllowLAN = imported.AllowLAN
		if !base.AllowLAN && base.Host == "0.0.0.0" {
			base.Host = "127.0.0.1"
		}
	}

	return base, nil
}

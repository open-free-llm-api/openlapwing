package config

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const MaxDBBackups = 10

var backupSeq uint64

type providerSettingsPayload struct {
	Label           string                 `json:"label,omitempty"`
	Source          string                 `json:"source,omitempty"`
	CloudID         string                 `json:"cloud_id,omitempty"`
	CloudOwnerUID   string                 `json:"cloud_owner_uid,omitempty"`
	AuthType        string                 `json:"auth_type,omitempty"`
	BaseURL         string                 `json:"base_url,omitempty"`
	ProjectID       string                 `json:"project_id,omitempty"`
	Location        string                 `json:"location,omitempty"`
	APIKey          string                 `json:"api_key,omitempty"`
	CredentialsJSON string                 `json:"credentials_json,omitempty"`
	Models          []string               `json:"models"`
	ModelStatus     map[string]ModelHealth `json:"model_status,omitempty"`
	ModelsFetchedAt int64                  `json:"models_fetched_at,omitempty"`
	QuotaSpec       *QuotaSpec             `json:"quota_spec,omitempty"`
	ModelQuotas     map[string]QuotaSpec   `json:"model_quotas,omitempty"`
}

const cloudIsolationSchemaVersionKey = "cloud_isolation_schema_version"
const cloudIsolationSchemaVersion = "1"
const activeProvidersScopePrefix = "active_providers_scope:"

func NormalizeScopeUID(uid string) string {
	s := strings.TrimSpace(uid)
	if s == LegacyUnclaimedOwnerUID {
		return ""
	}
	return s
}

func activeProvidersScopeKey(scopeUID string) string {
	return activeProvidersScopePrefix + scopeUID
}

func providerRowID(name, ownerUID string, fallbackIdx int) string {
	base := strings.ToLower(strings.TrimSpace(name))
	if base == "" {
		base = fmt.Sprintf("provider_%d", fallbackIdx)
	}
	if ownerUID != "" {
		return "cloud:" + ownerUID + ":" + base
	}
	return base
}

func pickCloudCollisionName(base string, usedLower map[string]bool) string {
	cand := strings.TrimSpace(base)
	if cand == "" {
		cand = "freellm-provider"
	}
	if !usedLower[strings.ToLower(cand)] {
		return cand
	}
	withSuffix := cand + " (FreeLLM)"
	if !usedLower[strings.ToLower(withSuffix)] {
		return withSuffix
	}
	for i := 2; ; i++ {
		numbered := fmt.Sprintf("%s (FreeLLM %d)", cand, i)
		if !usedLower[strings.ToLower(numbered)] {
			return numbered
		}
	}
}

func tableHasColumn(db *sql.DB, tableName, columnName string) (bool, error) {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, tableName))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			continue
		}
		if strings.EqualFold(name, columnName) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func tableExists(tx *sql.Tx, tableName string) bool {
	var name string
	err := tx.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, tableName).Scan(&name)
	return err == nil && name != ""
}

func initStoreSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	schema := `
	CREATE TABLE IF NOT EXISTS providers (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		provider_type TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		sort_order INTEGER NOT NULL DEFAULT 0,
		settings_config TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		owner_uid TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS gateway_secrets (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	`
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	hasOwner, err := tableHasColumn(db, "providers", "owner_uid")
	if err != nil {
		return err
	}
	if !hasOwner {
		if _, err := db.Exec(`ALTER TABLE providers ADD COLUMN owner_uid TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_providers_owner_uid ON providers(owner_uid)`)
	return err
}

// MigrateCloudIsolationSchema performs a one-time idempotent migration that partitions
// cloud-managed providers by owner_uid, rewrites cloud primary keys to cloud:<owner_uid>:<lower(name)>,
// splits legacy active_providers per scope, and migrates legacy single-row cloud_catalog_state.
func MigrateCloudIsolationSchema(db *sql.DB, activeUID string) error {
	if db == nil {
		return nil
	}
	if err := initStoreSchema(db); err != nil {
		return fmt.Errorf("init credential store schema: %w", err)
	}
	var ver string
	_ = db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = ?`, cloudIsolationSchemaVersionKey).Scan(&ver)
	if ver == cloudIsolationSchemaVersion {
		return nil
	}

	now := time.Now().Unix()
	cleanActiveUID := NormalizeScopeUID(activeUID)

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS cloud_account_catalog_state (
		user_id TEXT PRIMARY KEY,
		version TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL
	)`); err != nil {
		return err
	}

	type legacyRow struct {
		id          string
		name        string
		pType       string
		enabled     int
		sortOrder   int
		settingsRaw string
		updatedAt   int64
		existingUID string
		payload     providerSettingsPayload
	}

	rows, err := tx.Query(`SELECT id, name, provider_type, enabled, sort_order, settings_config, updated_at, owner_uid FROM providers ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return err
	}
	var allRows []legacyRow
	vaultUIDSet := make(map[string]struct{})
	for rows.Next() {
		var r legacyRow
		if err := rows.Scan(&r.id, &r.name, &r.pType, &r.enabled, &r.sortOrder, &r.settingsRaw, &r.updatedAt, &r.existingUID); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(r.settingsRaw), &r.payload); err != nil {
			rows.Close()
			return fmt.Errorf("corrupted settings_config JSON for provider row %q: %w", r.id, err)
		}
		p := ProviderConfig{
			Name:          r.name,
			Source:        r.payload.Source,
			CloudID:       r.payload.CloudID,
			CloudOwnerUID: r.payload.CloudOwnerUID,
		}
		if p.EffectiveSource() == SourceFreeLLMVault {
			uid := strings.TrimSpace(r.existingUID)
			if uid == "" {
				uid = strings.TrimSpace(r.payload.CloudOwnerUID)
			}
			if uid == "" {
				uid = ExtractLegacyVaultOwnerUID(r.payload.CloudID)
			}
			if uid != "" && uid != LegacyUnclaimedOwnerUID {
				vaultUIDSet[uid] = struct{}{}
			}
		}
		allRows = append(allRows, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	// Determine owner for legacy owner-less curated providers (and legacy catalog state):
	// 1) active logged-in session UID (zero-breakage for logged-in users)
	// 2) unique vault UID if exactly one account ever imported vault keys
	// 3) fail-closed LegacyUnclaimedOwnerUID sentinel (never handed to a future new account)
	inferredCuratedOwner := LegacyUnclaimedOwnerUID
	if cleanActiveUID != "" {
		inferredCuratedOwner = cleanActiveUID
	} else if len(vaultUIDSet) == 1 {
		for onlyUID := range vaultUIDSet {
			inferredCuratedOwner = onlyUID
		}
	}

	var legacyActiveRaw string
	_ = tx.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'active_providers'`).Scan(&legacyActiveRaw)
	var legacyActive []string
	if legacyActiveRaw != "" {
		_ = json.Unmarshal([]byte(legacyActiveRaw), &legacyActive)
	}

	type migratedRow struct {
		newID     string
		newName   string
		pType     string
		enabled   int
		sortOrder int
		payload   providerSettingsPayload
		updatedAt int64
		ownerUID  string
	}
	var migrated []migratedRow
	seenIDs := make(map[string]bool, len(allRows))
	type ownerNameRef struct {
		ownerUID string
		name     string
	}
	oldNameToRefs := make(map[string][]ownerNameRef, len(allRows))
	scopeEnabledFallback := make(map[string][]string)
	seenCloudOwnerUIDs := make(map[string]struct{})

	for i, r := range allRows {
		p := ProviderConfig{
			Name:          r.name,
			Source:        r.payload.Source,
			CloudID:       r.payload.CloudID,
			CloudOwnerUID: r.payload.CloudOwnerUID,
		}
		ownerUID := ""
		if p.IsCloudManaged() {
			ownerUID = strings.TrimSpace(r.existingUID)
			if ownerUID == "" {
				ownerUID = strings.TrimSpace(r.payload.CloudOwnerUID)
			}
			if ownerUID == "" && p.EffectiveSource() == SourceFreeLLMVault {
				ownerUID = ExtractLegacyVaultOwnerUID(r.payload.CloudID)
			}
			if ownerUID == "" {
				ownerUID = inferredCuratedOwner
			}
			if ownerUID != "" && ownerUID != LegacyUnclaimedOwnerUID {
				seenCloudOwnerUIDs[ownerUID] = struct{}{}
			}
		}

		newName := r.name
		newID := providerRowID(newName, ownerUID, i)
		if seenIDs[newID] {
			suffix := 2
			for {
				candName := fmt.Sprintf("%s (%d)", strings.TrimSpace(r.name), suffix)
				candID := providerRowID(candName, ownerUID, i)
				if !seenIDs[candID] {
					newName = candName
					newID = candID
					break
				}
				suffix++
			}
		}
		seenIDs[newID] = true
		r.payload.CloudOwnerUID = ownerUID
		if r.payload.Models == nil {
			r.payload.Models = []string{}
		}
		updatedAt := r.updatedAt
		if updatedAt == 0 {
			updatedAt = now
		}
		migrated = append(migrated, migratedRow{
			newID:     newID,
			newName:   newName,
			pType:     r.pType,
			enabled:   r.enabled,
			sortOrder: r.sortOrder,
			payload:   r.payload,
			updatedAt: updatedAt,
			ownerUID:  ownerUID,
		})
		oldKey := strings.ToLower(strings.TrimSpace(r.name))
		oldNameToRefs[oldKey] = append(oldNameToRefs[oldKey], ownerNameRef{ownerUID: ownerUID, name: newName})
		if r.enabled == 1 {
			scopeEnabledFallback[ownerUID] = append(scopeEnabledFallback[ownerUID], newName)
		}
	}

	if _, err := tx.Exec(`DELETE FROM providers`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO providers (id, name, provider_type, enabled, sort_order, settings_config, updated_at, owner_uid) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	for _, mr := range migrated {
		settingsJSON, err := json.Marshal(mr.payload)
		if err != nil {
			_ = stmt.Close()
			return err
		}
		if _, err := stmt.Exec(mr.newID, mr.newName, mr.pType, mr.enabled, mr.sortOrder, string(settingsJSON), mr.updatedAt, mr.ownerUID); err != nil {
			_ = stmt.Close()
			return err
		}
	}
	_ = stmt.Close()

	// Split legacy active_providers by owner_uid.
	if legacyActiveRaw != "" && legacyActive != nil {
		localActive := make([]string, 0)
		cloudActiveByUID := make(map[string][]string, len(seenCloudOwnerUIDs))
		for uid := range seenCloudOwnerUIDs {
			cloudActiveByUID[uid] = make([]string, 0)
		}
		seenLocal := make(map[string]bool)
		seenCloud := make(map[string]map[string]bool)
		for _, rawName := range legacyActive {
			refs := oldNameToRefs[strings.ToLower(strings.TrimSpace(rawName))]
			for _, ref := range refs {
				if ref.ownerUID == "" {
					if !seenLocal[ref.name] {
						seenLocal[ref.name] = true
						localActive = append(localActive, ref.name)
					}
					continue
				}
				if ref.ownerUID == LegacyUnclaimedOwnerUID {
					continue
				}
				if seenCloud[ref.ownerUID] == nil {
					seenCloud[ref.ownerUID] = make(map[string]bool)
				}
				if !seenCloud[ref.ownerUID][ref.name] {
					seenCloud[ref.ownerUID][ref.name] = true
					cloudActiveByUID[ref.ownerUID] = append(cloudActiveByUID[ref.ownerUID], ref.name)
				}
			}
		}
		localJSON, _ := json.Marshal(localActive)
		if _, err := tx.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES ('active_providers', ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, string(localJSON), now); err != nil {
			return err
		}
		// Persist an explicit sentinel (including "[]") for every migrated cloud owner
		// so accounts with all-disabled providers never fall back to enabled=1 rows.
		for uid, list := range cloudActiveByUID {
			if uid == "" || uid == LegacyUnclaimedOwnerUID {
				continue
			}
			b, _ := json.Marshal(list)
			if _, err := tx.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, activeProvidersScopeKey(uid), string(b), now); err != nil {
				return err
			}
		}
	} else {
		for uid := range seenCloudOwnerUIDs {
			list := scopeEnabledFallback[uid]
			if list == nil {
				list = []string{}
			}
			b, _ := json.Marshal(list)
			if _, err := tx.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, activeProvidersScopeKey(uid), string(b), now); err != nil {
				return err
			}
		}
	}

	// Migrate legacy single-row cloud_catalog_state (id=1) into cloud_account_catalog_state.
	if tableExists(tx, "cloud_catalog_state") {
		var legacyCatalogVer string
		_ = tx.QueryRow(`SELECT version FROM cloud_catalog_state WHERE id = 1`).Scan(&legacyCatalogVer)
		legacyCatalogVer = strings.TrimSpace(legacyCatalogVer)
		if legacyCatalogVer != "" && inferredCuratedOwner != "" && inferredCuratedOwner != LegacyUnclaimedOwnerUID {
			if _, err := tx.Exec(`INSERT INTO cloud_account_catalog_state (user_id, version, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(user_id) DO UPDATE SET version = CASE WHEN excluded.version <> '' THEN excluded.version ELSE cloud_account_catalog_state.version END, updated_at = excluded.updated_at`,
				inferredCuratedOwner, legacyCatalogVer, now); err != nil {
				return err
			}
		}
		_, _ = tx.Exec(`DELETE FROM cloud_catalog_state`)
	}

	if _, err := tx.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		cloudIsolationSchemaVersionKey, cloudIsolationSchemaVersion, now); err != nil {
		return err
	}

	return tx.Commit()
}

// SyncStoreOnBoot reconciles the two-tier store on startup with an empty cloud scope (local-only).
func SyncStoreOnBoot(db *sql.DB, dbPath, configPath string, cfg *Config) error {
	return SyncStoreOnBootForScope(db, dbPath, configPath, cfg, "")
}

// SyncStoreOnBootForScope reconciles the two-tier store on startup for the given account scopeUID.
// Empty scopeUID loads only local (manual/imported) providers.
func SyncStoreOnBootForScope(db *sql.DB, dbPath, configPath string, cfg *Config, scopeUID string) error {
	if db == nil || cfg == nil {
		return nil
	}
	if err := initStoreSchema(db); err != nil {
		return fmt.Errorf("init credential store schema: %w", err)
	}
	cleanScope := NormalizeScopeUID(scopeUID)
	if err := MigrateCloudIsolationSchema(db, cleanScope); err != nil {
		return fmt.Errorf("migrate cloud isolation schema: %w", err)
	}

	var migrated string
	_ = db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'providers_migrated'`).Scan(&migrated)

	if migrated == "1" {
		if err := LoadSecretsAndProvidersForScope(db, cfg, cleanScope); err != nil {
			return err
		}
		if configPath != "" && fileHasLegacySecrets(configPath) {
			_ = backupLegacyConfigOnce(dbPath, configPath)
			_ = SaveConfig(configPath, cfg)
		}
		return nil
	}

	if err := SaveSecretsAndProvidersForScope(db, dbPath, cfg, cleanScope, true); err != nil {
		return fmt.Errorf("migrate provider credentials to SQLite: %w", err)
	}

	if configPath != "" && fileHasLegacySecrets(configPath) {
		_ = backupLegacyConfigOnce(dbPath, configPath)
		_ = SaveConfig(configPath, cfg)
	}
	return nil
}

func fileHasLegacySecrets(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var rawMap map[string]interface{}
	if err := toml.Unmarshal(b, &rawMap); err == nil {
		if provs, ok := rawMap["providers"].([]interface{}); ok && len(provs) > 0 {
			return true
		}
		if v, ok := rawMap["api_key"].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
		if v, ok := rawMap["credentials_json"].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
		return false
	}
	s := string(b)
	return strings.Contains(s, "[[providers]]")
}

func backupLegacyConfigOnce(dbPath, configPath string) error {
	b, err := os.ReadFile(configPath)
	if err != nil || len(b) == 0 {
		return err
	}
	backupsDir := GetBackupsDir(dbPath)
	if backupsDir == "" {
		return nil
	}
	_ = os.MkdirAll(backupsDir, 0700)
	bakPath := filepath.Join(backupsDir, "config.pre-sqlite.toml.bak")
	if _, err := os.Stat(bakPath); os.IsNotExist(err) {
		return os.WriteFile(bakPath, b, 0600)
	}
	return nil
}

func GetBackupsDir(dbPath string) string {
	if dbPath == "" || dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:") {
		return ""
	}
	return filepath.Join(filepath.Dir(dbPath), "backups")
}

// SaveSecretsAndProvidersToDB persists providers using the empty (local-only) scope.
// Prefer SaveSecretsAndProvidersForScope everywhere cloud-managed providers may exist.
func SaveSecretsAndProvidersToDB(db *sql.DB, dbPath string, cfg *Config, createBackup bool) error {
	return SaveSecretsAndProvidersForScope(db, dbPath, cfg, "", createBackup)
}

// SaveSecretsAndProvidersForScope atomically persists providers and active_providers strictly
// within the given scope (owner_uid = '' plus owner_uid = scopeUID when logged in).
// Rows belonging to any other cloud account are NEVER modified or deleted.
func SaveSecretsAndProvidersForScope(db *sql.DB, dbPath string, cfg *Config, scopeUID string, createBackup bool) error {
	if db == nil || cfg == nil {
		return nil
	}
	rawScope := strings.TrimSpace(scopeUID)
	if rawScope == LegacyUnclaimedOwnerUID {
		return fmt.Errorf("refusing to write providers to unclaimed legacy scope")
	}
	cleanScope := rawScope

	// Fail-closed ownership validation before touching SQLite.
	for _, p := range cfg.Providers {
		if !p.IsCloudManaged() {
			continue
		}
		if cleanScope == "" {
			return fmt.Errorf("refusing to save cloud-managed provider %q without an active cloud account scope", p.Name)
		}
		if existingOwner := p.EffectiveCloudOwnerUID(); existingOwner != "" && existingOwner != cleanScope {
			return fmt.Errorf("refusing cross-account write for provider %q (owner=%q scope=%q)", p.Name, existingOwner, cleanScope)
		}
	}

	if err := initStoreSchema(db); err != nil {
		return err
	}

	now := time.Now().Unix()
	activeSetLower := make(map[string]bool, len(cfg.ActiveProviders))
	for _, name := range cfg.ActiveProviders {
		if low := strings.ToLower(strings.TrimSpace(name)); low != "" {
			activeSetLower[low] = true
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if cleanScope == "" {
		if _, err := tx.Exec(`DELETE FROM providers WHERE owner_uid = ''`); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(`DELETE FROM providers WHERE owner_uid = '' OR owner_uid = ?`, cleanScope); err != nil {
			return err
		}
	}

	stmt, err := tx.Prepare(`INSERT INTO providers (id, name, provider_type, enabled, sort_order, settings_config, updated_at, owner_uid) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	localNamesLower := make(map[string]string)
	cloudNamesLower := make(map[string]string)
	seenIDs := make(map[string]bool, len(cfg.Providers))
	for i, p := range cfg.Providers {
		ownerUID := ""
		if p.IsCloudManaged() {
			ownerUID = cleanScope
		}
		id := providerRowID(p.Name, ownerUID, i)
		if seenIDs[id] {
			continue
		}
		seenIDs[id] = true
		low := strings.ToLower(strings.TrimSpace(p.Name))
		if ownerUID == "" {
			localNamesLower[low] = p.Name
		} else {
			cloudNamesLower[low] = p.Name
		}
		enabled := 0
		if activeSetLower[low] {
			enabled = 1
		}
		payload := providerSettingsPayload{
			Label:           p.Label,
			Source:          p.EffectiveSource(),
			CloudID:         p.CloudID,
			CloudOwnerUID:   ownerUID,
			AuthType:        p.AuthType,
			BaseURL:         p.BaseURL,
			ProjectID:       p.ProjectID,
			Location:        p.Location,
			APIKey:          p.APIKey,
			CredentialsJSON: p.CredentialsJSON,
			Models:          p.Models,
			ModelStatus:     p.ModelStatus,
			ModelsFetchedAt: p.ModelsFetchedAt,
			QuotaSpec:       p.QuotaSpec,
			ModelQuotas:     p.ModelQuotas,
		}
		if payload.Models == nil {
			payload.Models = []string{}
		}
		settingsJSON, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(id, p.Name, p.Type, enabled, i, string(settingsJSON), now, ownerUID); err != nil {
			return err
		}
	}

	localActive := make([]string, 0, len(cfg.ActiveProviders))
	cloudActive := make([]string, 0, len(cfg.ActiveProviders))
	seenLocal := make(map[string]bool)
	seenCloud := make(map[string]bool)
	for _, name := range cfg.ActiveProviders {
		low := strings.ToLower(strings.TrimSpace(name))
		if canonical, ok := localNamesLower[low]; ok && !seenLocal[low] {
			seenLocal[low] = true
			localActive = append(localActive, canonical)
		} else if canonical, ok := cloudNamesLower[low]; ok && !seenCloud[low] {
			seenCloud[low] = true
			cloudActive = append(cloudActive, canonical)
		}
	}

	localActiveJSON, _ := json.Marshal(localActive)
	secrets := map[string]string{
		"providers_migrated":             "1",
		cloudIsolationSchemaVersionKey:   cloudIsolationSchemaVersion,
		"gateway_api_key":                cfg.APIKey,
		"active_providers":               string(localActiveJSON),
	}
	if cleanScope != "" {
		cloudActiveJSON, _ := json.Marshal(cloudActive)
		secrets[activeProvidersScopeKey(cleanScope)] = string(cloudActiveJSON)
	}
	for k, v := range secrets {
		if _, err := tx.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, k, v, now); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	if dbPath != "" && dbPath != ":memory:" {
		_ = os.Chmod(dbPath, 0600)
	}
	if createBackup {
		_ = CreateConfigSnapshotBackup(dbPath, cfg)
	}
	return nil
}

// LoadSecretsAndProvidersFromDB loads only local (manual/imported) providers.
// Prefer LoadSecretsAndProvidersForScope everywhere cloud-managed providers may exist.
func LoadSecretsAndProvidersFromDB(db *sql.DB, cfg *Config) error {
	return LoadSecretsAndProvidersForScope(db, cfg, "")
}

// LoadSecretsAndProvidersForScope loads local providers (owner_uid = '') and, when scopeUID
// is non-empty, cloud providers belonging exclusively to scopeUID.
// If a restored cloud provider collides in name with a local provider (which always keeps its
// original name), the cloud provider is deterministically renamed to "<Name> (FreeLLM)" (or numbered)
// and updated in SQLite and active_providers_scope:<scopeUID>.
func LoadSecretsAndProvidersForScope(db *sql.DB, cfg *Config, scopeUID string) error {
	if db == nil || cfg == nil {
		return nil
	}
	if err := initStoreSchema(db); err != nil {
		return err
	}
	cleanScope := NormalizeScopeUID(scopeUID)

	if os.Getenv("GATEWAY_API_KEY") == "" {
		var gwKey string
		if err := db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'gateway_api_key'`).Scan(&gwKey); err == nil {
			cfg.APIKey = gwKey
		}
	}

	var (
		rows *sql.Rows
		err  error
	)
	if cleanScope == "" {
		rows, err = db.Query(`SELECT id, name, provider_type, enabled, settings_config, owner_uid FROM providers WHERE owner_uid = '' ORDER BY sort_order ASC, id ASC`)
	} else {
		rows, err = db.Query(`SELECT id, name, provider_type, enabled, settings_config, owner_uid FROM providers WHERE owner_uid = '' OR owner_uid = ? ORDER BY CASE WHEN owner_uid = '' THEN 0 ELSE 1 END ASC, sort_order ASC, id ASC`, cleanScope)
	}
	if err != nil {
		return err
	}
	defer rows.Close()

	type scannedRow struct {
		rowID    string
		ownerUID string
		enabled  int
		provider ProviderConfig
	}
	type rowUpdate struct {
		oldID   string
		newID   string
		newName string
	}

	var scanned []scannedRow
	localLowerNames := make(map[string]bool)
	usedLowerNames := make(map[string]bool)

	for rows.Next() {
		var rowID, name, pType, settingsRaw, ownerUID string
		var enabled int
		if err := rows.Scan(&rowID, &name, &pType, &enabled, &settingsRaw, &ownerUID); err != nil {
			return err
		}
		var payload providerSettingsPayload
		if err := json.Unmarshal([]byte(settingsRaw), &payload); err != nil {
			return fmt.Errorf("corrupted settings_config JSON for provider row %q: %w", rowID, err)
		}
		p := ProviderConfig{
			Name:            name,
			Label:           payload.Label,
			Source:          payload.Source,
			CloudID:         payload.CloudID,
			CloudOwnerUID:   ownerUID,
			Type:            pType,
			AuthType:        payload.AuthType,
			BaseURL:         payload.BaseURL,
			ProjectID:       payload.ProjectID,
			Location:        payload.Location,
			APIKey:          payload.APIKey,
			CredentialsJSON: payload.CredentialsJSON,
			Models:          payload.Models,
			ModelStatus:     payload.ModelStatus,
			ModelsFetchedAt: payload.ModelsFetchedAt,
			QuotaSpec:       payload.QuotaSpec,
			ModelQuotas:     payload.ModelQuotas,
		}
		low := strings.ToLower(strings.TrimSpace(p.Name))
		usedLowerNames[low] = true
		if ownerUID == "" {
			localLowerNames[low] = true
		}
		scanned = append(scanned, scannedRow{
			rowID:    rowID,
			ownerUID: ownerUID,
			enabled:  enabled,
			provider: p,
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	// Pass 2: resolve collisions ONLY where a cloud row shares a name with a local provider,
	// picking the next globally unused suffix against ALL pre-populated local + cloud names
	// so existing "<Name> (FreeLLM)" rows are never cascaded or hit by PK collisions.
	var providers []ProviderConfig
	localExistsLower := make(map[string]string)
	cloudExistsLower := make(map[string]string)
	var localEnabledFallback []string
	var cloudEnabledFallback []string
	renamedCloud := make(map[string]string) // oldLower -> newName
	var dbRenames []rowUpdate

	for i, sr := range scanned {
		p := sr.provider
		low := strings.ToLower(strings.TrimSpace(p.Name))
		if sr.ownerUID == "" {
			localExistsLower[low] = p.Name
			if sr.enabled == 1 {
				localEnabledFallback = append(localEnabledFallback, p.Name)
			}
		} else {
			if localLowerNames[low] {
				newName := pickCloudCollisionName(p.Name, usedLowerNames)
				newLower := strings.ToLower(strings.TrimSpace(newName))
				usedLowerNames[newLower] = true
				newID := providerRowID(newName, sr.ownerUID, i)
				p.Name = newName
				renamedCloud[low] = newName
				dbRenames = append(dbRenames, rowUpdate{
					oldID:   sr.rowID,
					newID:   newID,
					newName: newName,
				})
				low = newLower
			}
			cloudExistsLower[low] = p.Name
			if sr.enabled == 1 {
				cloudEnabledFallback = append(cloudEnabledFallback, p.Name)
			}
		}
		providers = append(providers, p)
	}

	// Merge active_providers for local scope and current cloud scope independently (case-insensitive).
	active := make([]string, 0)
	seenActive := make(map[string]bool)
	appendActive := func(name string) {
		low := strings.ToLower(strings.TrimSpace(name))
		if low == "" || seenActive[low] {
			return
		}
		seenActive[low] = true
		active = append(active, name)
	}

	var localActiveRaw string
	if err := db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'active_providers'`).Scan(&localActiveRaw); err == nil && localActiveRaw != "" {
		var savedLocal []string
		if json.Unmarshal([]byte(localActiveRaw), &savedLocal) == nil {
			for _, a := range savedLocal {
				if canonical, ok := localExistsLower[strings.ToLower(strings.TrimSpace(a))]; ok {
					appendActive(canonical)
				}
			}
		} else {
			for _, a := range localEnabledFallback {
				appendActive(a)
			}
		}
	} else {
		for _, a := range localEnabledFallback {
			appendActive(a)
		}
	}

	var updatedCloudActiveJSON string
	scopeKey := ""
	if cleanScope != "" {
		scopeKey = activeProvidersScopeKey(cleanScope)
		var cloudActiveRaw string
		if err := db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = ?`, scopeKey).Scan(&cloudActiveRaw); err == nil && cloudActiveRaw != "" {
			var savedCloud []string
			if json.Unmarshal([]byte(cloudActiveRaw), &savedCloud) == nil {
				resolvedCloud := make([]string, 0, len(savedCloud))
				changed := false
				for _, a := range savedCloud {
					low := strings.ToLower(strings.TrimSpace(a))
					if mapped, ok := renamedCloud[low]; ok {
						low = strings.ToLower(strings.TrimSpace(mapped))
						changed = true
					}
					if canonical, ok := cloudExistsLower[low]; ok {
						appendActive(canonical)
						resolvedCloud = append(resolvedCloud, canonical)
					}
				}
				if changed {
					b, _ := json.Marshal(resolvedCloud)
					updatedCloudActiveJSON = string(b)
				}
			} else {
				for _, a := range cloudEnabledFallback {
					appendActive(a)
				}
			}
		} else {
			for _, a := range cloudEnabledFallback {
				appendActive(a)
			}
		}
	}

	// Atomically persist any deterministic collision renames together with updated active_providers_scope:<uid>.
	if len(dbRenames) > 0 || updatedCloudActiveJSON != "" {
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin rename transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		now := time.Now().Unix()
		for _, upd := range dbRenames {
			if _, err := tx.Exec(`UPDATE providers SET id = ?, name = ?, updated_at = ? WHERE id = ?`, upd.newID, upd.newName, now, upd.oldID); err != nil {
				return fmt.Errorf("persist cloud provider rename %q -> %q: %w", upd.oldID, upd.newID, err)
			}
		}
		if updatedCloudActiveJSON != "" && scopeKey != "" {
			if _, err := tx.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, scopeKey, updatedCloudActiveJSON, now); err != nil {
				return fmt.Errorf("persist renamed active_providers scope: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit rename transaction: %w", err)
		}
	}

	cfg.Providers = providers
	cfg.ActiveProviders = active
	return nil
}

type configSnapshotBackup struct {
	SavedAt         int64            `json:"saved_at"`
	APIKey          string           `json:"api_key,omitempty"`
	ActiveProviders []string         `json:"active_providers"`
	Providers       []ProviderConfig `json:"providers"`
	DefaultModel    string           `json:"default_model,omitempty"`
	AffinityPolicy  string           `json:"affinity_policy,omitempty"`
	ProxyURL        string           `json:"proxy_url,omitempty"`
	Host            string           `json:"host,omitempty"`
	Port            string           `json:"port,omitempty"`
	AllowLAN        bool             `json:"allow_lan"`
}

// CreateConfigSnapshotBackup writes an atomic JSON snapshot of providers/config to backups/
// instead of copying the large requests table via VACUUM INTO, retaining the latest MaxDBBackups snapshots.
func CreateConfigSnapshotBackup(dbPath string, cfg *Config) error {
	backupsDir := GetBackupsDir(dbPath)
	if cfg == nil || backupsDir == "" {
		return nil
	}
	if err := os.MkdirAll(backupsDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(backupsDir, 0700)

	cp := cfg.Clone()
	// Strip FreeLLM Vault credentials from local JSON snapshots (cloud-backed keys can be re-synced).
	for i := range cp.Providers {
		if cp.Providers[i].EffectiveSource() == SourceFreeLLMVault {
			cp.Providers[i].APIKey = ""
			cp.Providers[i].CredentialsJSON = ""
		}
	}
	snap := configSnapshotBackup{
		SavedAt:         time.Now().Unix(),
		APIKey:          cp.APIKey,
		ActiveProviders: cp.ActiveProviders,
		Providers:       cp.Providers,
		DefaultModel:    cp.DefaultModel,
		AffinityPolicy:  cp.AffinityPolicy,
		ProxyURL:        cp.ProxyURL,
		Host:            cp.Host,
		Port:            cp.Port,
		AllowLAN:        cp.AllowLAN,
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}

	seq := atomic.AddUint64(&backupSeq, 1)
	ts := time.Now().Format("20060102-150405")
	backupFile := filepath.Join(backupsDir, fmt.Sprintf("providers-%s-%04d.json", ts, seq%10000))
	if err := writeFileAtomic(backupFile, data, 0600); err != nil {
		return err
	}

	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		return nil
	}
	var snaps []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "providers-") && strings.HasSuffix(e.Name(), ".json") {
			snaps = append(snaps, filepath.Join(backupsDir, e.Name()))
		}
	}
	sort.Strings(snaps)
	if len(snaps) > MaxDBBackups {
		for _, old := range snaps[:len(snaps)-MaxDBBackups] {
			_ = os.Remove(old)
		}
	}
	return nil
}

// CreateDBBackup creates an online SQLite backup via VACUUM INTO and retains the latest MaxDBBackups copies.
func CreateDBBackup(db *sql.DB, dbPath string) error {
	backupsDir := GetBackupsDir(dbPath)
	if db == nil || backupsDir == "" {
		return nil
	}
	if err := os.MkdirAll(backupsDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(backupsDir, 0700)

	seq := atomic.AddUint64(&backupSeq, 1)
	ts := time.Now().Format("20060102-150405")
	backupFile := filepath.Join(backupsDir, fmt.Sprintf("gateway-%s-%04d.db", ts, seq%10000))
	_ = os.Remove(backupFile)

	escaped := strings.ReplaceAll(backupFile, "'", "''")
	if _, err := db.Exec(fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return err
	}
	_ = os.Chmod(backupFile, 0600)

	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		return nil
	}
	var snaps []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "gateway-") && strings.HasSuffix(e.Name(), ".db") {
			snaps = append(snaps, filepath.Join(backupsDir, e.Name()))
		}
	}
	sort.Strings(snaps)
	if len(snaps) > MaxDBBackups {
		for _, old := range snaps[:len(snaps)-MaxDBBackups] {
			_ = os.Remove(old)
		}
	}
	return nil
}

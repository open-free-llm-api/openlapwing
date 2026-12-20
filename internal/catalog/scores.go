package catalog

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed baseline_model_scores.json
var embeddedBaselineScores []byte

const (
	DefaultScoresRemoteURL = "https://freellm.net/api/v1/model-scores.json"
	DefaultRefreshTTL      = 24 * time.Hour
	defaultRetryBackoff    = 1 * time.Hour
	defaultFetchTimeout    = 10 * time.Second
	cacheFileName          = "model_scores_cache.json"
	maxRemotePayloadBytes  = 2 << 20 // 2 MiB safety cap
)

// ModelScoreEntry represents public benchmark scores and objective capability
// categories for a single canonical chat model.
type ModelScoreEntry struct {
	Name           string   `json:"name,omitempty"`
	AAIntelligence *int     `json:"aa_intelligence,omitempty"`
	AACoding       *int     `json:"aa_coding,omitempty"`
	AAAgentic      *int     `json:"aa_agentic,omitempty"`
	AAEngineering  *int     `json:"aa_engineering,omitempty"`
	AASpeed        *int     `json:"aa_speed,omitempty"`
	AATTFT         *float64 `json:"aa_ttft,omitempty"`
	Tier           string   `json:"tier,omitempty"`
	Categories     []string `json:"categories,omitempty"`
	Context        int      `json:"context,omitempty"`
	Free           bool     `json:"free,omitempty"`
	FreeLLMPath    string   `json:"freellm_path,omitempty"`
}

func (e ModelScoreEntry) clone() ModelScoreEntry {
	out := e
	if e.AAIntelligence != nil {
		v := *e.AAIntelligence
		out.AAIntelligence = &v
	}
	if e.AACoding != nil {
		v := *e.AACoding
		out.AACoding = &v
	}
	if e.AAAgentic != nil {
		v := *e.AAAgentic
		out.AAAgentic = &v
	}
	if e.AAEngineering != nil {
		v := *e.AAEngineering
		out.AAEngineering = &v
	}
	if e.AASpeed != nil {
		v := *e.AASpeed
		out.AASpeed = &v
	}
	if e.AATTFT != nil {
		v := *e.AATTFT
		out.AATTFT = &v
	}
	if len(e.Categories) > 0 {
		out.Categories = append([]string(nil), e.Categories...)
	}
	return out
}

// ModelScoresCatalog is the wire format served by freellm.net/api/v1/model-scores.json
// and embedded as an offline baseline inside the OpenLapwing binary.
type ModelScoresCatalog struct {
	Version    string                     `json:"version"`
	Source     string                     `json:"source"`
	ModelCount int                        `json:"model_count"`
	Models     map[string]ModelScoreEntry `json:"models"`
	Aliases    map[string]string          `json:"aliases,omitempty"`
}

type diskScoreCache struct {
	ETag      string             `json:"etag,omitempty"`
	FetchedAt time.Time          `json:"fetched_at"`
	Catalog   ModelScoresCatalog `json:"catalog"`
}

// CatalogMeta describes the currently loaded score catalog snapshot.
type CatalogMeta struct {
	Version    string `json:"version"`
	Source     string `json:"source"`
	ModelCount int    `json:"model_count"`
}

// ScoreStore provides offline-first model score lookups backed by an embedded
// baseline snapshot, an optional local disk cache, and non-blocking 24h ETag
// refresh from freellm.net.
type ScoreStore struct {
	dataDir    string
	remoteURL  string
	client     *http.Client
	refreshTTL time.Duration
	nowFn      func() time.Time

	mu                sync.RWMutex
	catalog           ModelScoresCatalog
	normalizedAliases map[string]string
	etag              string
	lastSuccessAt     time.Time
	lastErrorAt       time.Time
	refreshing        bool
}

var (
	quantSuffixRe   = regexp.MustCompile(`(?i)(-fp8-fast|-fp8|-fp16|-bf16|-awq|-int8|-int4|-q4|-q8)$`)
	servingSuffixRe = regexp.MustCompile(`(?i)(-instruct|-it|-chat|-preview|-latest|-versatile)$`)
	nonKeyCharRe    = regexp.MustCompile(`[^a-z0-9.+-]+`)
	dateSuffixRe    = regexp.MustCompile(`(?:-\d{4}-\d{2}-\d{2}|-\d{8}|-\d{2}-\d{2}|-\d{4}|-00\d)$`)
)

// NormalizeScoreKey normalizes a provider-specific model ID into a canonical
// lookup key while preserving parameter sizes and tier qualifiers (70b, 32b,
// distill, mini, lite, nano, flash, pro, ultra) so small/distilled variants
// never falsely inherit flagship scores.
func NormalizeScoreKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "models/")
	s = strings.TrimSuffix(s, ":free")
	s = strings.TrimSuffix(s, "/free")
	s = strings.TrimPrefix(s, "@cf/")
	if idx := strings.LastIndex(s, "/"); idx >= 0 && idx < len(s)-1 {
		s = s[idx+1:]
	}
	s = quantSuffixRe.ReplaceAllString(s, "")
	s = servingSuffixRe.ReplaceAllString(s, "")
	s = unifyDecimalVersions(s)
	s = nonKeyCharRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	return s
}

func unifyDecimalVersions(s string) string {
	if !strings.ContainsRune(s, '.') {
		return s
	}
	b := []byte(s)
	for i := 1; i < len(b)-1; i++ {
		if b[i] == '.' && isASCIIDigit(b[i-1]) && isASCIIDigit(b[i+1]) {
			b[i] = '-'
		}
	}
	return string(b)
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func stripDateRevisionSuffix(norm string) string {
	if norm == "" {
		return ""
	}
	stripped := dateSuffixRe.ReplaceAllString(norm, "")
	if stripped == norm {
		return ""
	}
	stripped = servingSuffixRe.ReplaceAllString(stripped, "")
	stripped = strings.Trim(stripped, "-")
	if stripped == "" || stripped == norm {
		return ""
	}
	return stripped
}

func buildNormalizedAliasIndex(cat ModelScoresCatalog) map[string]string {
	idx := make(map[string]string, len(cat.Aliases)*2)
	for alias, target := range cat.Aliases {
		if _, ok := cat.Models[target]; !ok {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(alias))
		if lower != "" {
			idx[lower] = target
		}
		if norm := NormalizeScoreKey(alias); norm != "" {
			if _, exists := idx[norm]; !exists {
				idx[norm] = target
			}
		}
	}
	return idx
}

// NewScoreStore initializes a ScoreStore with the embedded baseline catalog and
// overlays a valid, same-or-newer local disk cache if present in dataDir.
// Pass remoteURL == "" to operate strictly offline (e.g., in unit tests).
func NewScoreStore(dataDir string, client *http.Client, remoteURL string) *ScoreStore {
	var baseline ModelScoresCatalog
	_ = json.Unmarshal(embeddedBaselineScores, &baseline)
	if baseline.Models == nil {
		baseline.Models = make(map[string]ModelScoreEntry)
	}
	if baseline.ModelCount == 0 {
		baseline.ModelCount = len(baseline.Models)
	}

	st := &ScoreStore{
		dataDir:           strings.TrimSpace(dataDir),
		remoteURL:         strings.TrimSpace(remoteURL),
		client:            client,
		refreshTTL:        DefaultRefreshTTL,
		nowFn:             time.Now,
		catalog:           baseline,
		normalizedAliases: buildNormalizedAliasIndex(baseline),
	}

	if st.dataDir != "" {
		st.loadDiskCache(baseline.Version)
	}
	return st
}

func (s *ScoreStore) cacheFilePath() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, cacheFileName)
}

func (s *ScoreStore) loadDiskCache(baselineVersion string) {
	path := s.cacheFilePath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > maxRemotePayloadBytes {
		return
	}
	var cached diskScoreCache
	if err := json.Unmarshal(raw, &cached); err != nil {
		return
	}
	if len(cached.Catalog.Models) == 0 {
		return
	}
	// Do not downgrade a newer embedded baseline with an empty-version or older on-disk cache.
	if baselineVersion != "" && (cached.Catalog.Version == "" || cached.Catalog.Version < baselineVersion) {
		return
	}
	if cached.Catalog.ModelCount == 0 {
		cached.Catalog.ModelCount = len(cached.Catalog.Models)
	}
	s.catalog = cached.Catalog
	s.normalizedAliases = buildNormalizedAliasIndex(cached.Catalog)
	s.etag = cached.ETag
	s.lastSuccessAt = cached.FetchedAt
}

func (s *ScoreStore) saveDiskCache(etag string, fetchedAt time.Time, cat ModelScoresCatalog) error {
	path := s.cacheFilePath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	payload, err := json.Marshal(diskScoreCache{
		ETag:      etag,
		FetchedAt: fetchedAt.UTC(),
		Catalog:   cat,
	})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Meta returns metadata about the active catalog snapshot.
func (s *ScoreStore) Meta() CatalogMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := s.catalog.ModelCount
	if count == 0 {
		count = len(s.catalog.Models)
	}
	return CatalogMeta{
		Version:    s.catalog.Version,
		Source:     s.catalog.Source,
		ModelCount: count,
	}
}

// Lookup finds the score entry for a raw provider model ID using strict,
// conservative matching that never conflates distilled/small variants with flagships.
func (s *ScoreStore) Lookup(rawModelID string) (ModelScoreEntry, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(rawModelID))
	if trimmed == "" {
		return ModelScoreEntry{}, false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	// 1. Direct exact key match.
	if e, ok := s.catalog.Models[trimmed]; ok {
		return e.clone(), true
	}

	// 2. Direct alias match (raw or lightly stripped prefix/suffix).
	aliasCand := strings.TrimSuffix(strings.TrimPrefix(trimmed, "models/"), ":free")
	for _, cand := range []string{trimmed, aliasCand} {
		if target, ok := s.catalog.Aliases[cand]; ok {
			if e, ok := s.catalog.Models[target]; ok {
				return e.clone(), true
			}
		}
	}

	// 3. Canonical normalized key match.
	norm := NormalizeScoreKey(trimmed)
	if norm == "" {
		return ModelScoreEntry{}, false
	}
	if e, ok := s.catalog.Models[norm]; ok {
		return e.clone(), true
	}
	if target, ok := s.normalizedAliases[norm]; ok {
		if e, ok := s.catalog.Models[target]; ok {
			return e.clone(), true
		}
	}

	// 4. Conservative date/revision suffix strip only (e.g. -preview-05-06, -2025-05-14, -001).
	if base := stripDateRevisionSuffix(norm); base != "" {
		if e, ok := s.catalog.Models[base]; ok {
			return e.clone(), true
		}
		if target, ok := s.normalizedAliases[base]; ok {
			if e, ok := s.catalog.Models[target]; ok {
				return e.clone(), true
			}
		}
	}

	return ModelScoreEntry{}, false
}

// ResolveMap resolves a batch of raw model IDs into a map keyed by each caller's
// original raw model ID (omitting models with no match).
func (s *ScoreStore) ResolveMap(modelIDs []string) map[string]ModelScoreEntry {
	out := make(map[string]ModelScoreEntry)
	for _, raw := range modelIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, already := out[id]; already {
			continue
		}
		if entry, ok := s.Lookup(id); ok {
			out[id] = entry
		}
	}
	return out
}

// MaybeRefreshAsync triggers a non-blocking background refresh at most once per
// refreshTTL (24h by default), honoring ETag 304 and backing off for 1h on errors.
func (s *ScoreStore) MaybeRefreshAsync() {
	s.mu.Lock()
	if s.remoteURL == "" || s.client == nil || s.refreshing {
		s.mu.Unlock()
		return
	}
	now := s.nowFn()
	if !s.lastSuccessAt.IsZero() && now.Sub(s.lastSuccessAt) < s.refreshTTL {
		s.mu.Unlock()
		return
	}
	if !s.lastErrorAt.IsZero() && now.Sub(s.lastErrorAt) < defaultRetryBackoff {
		s.mu.Unlock()
		return
	}
	s.refreshing = true
	s.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), defaultFetchTimeout)
		defer cancel()
		_ = s.refreshLockedFlagCleared(ctx)
	}()
}

// RefreshNow performs a synchronous remote catalog check using ETag validation.
// Primarily useful for deterministic tests or explicit refresh hooks.
func (s *ScoreStore) RefreshNow(ctx context.Context) error {
	s.mu.Lock()
	if s.remoteURL == "" || s.client == nil {
		s.mu.Unlock()
		return nil
	}
	if s.refreshing {
		s.mu.Unlock()
		return nil
	}
	s.refreshing = true
	s.mu.Unlock()
	return s.refreshLockedFlagCleared(ctx)
}

func (s *ScoreStore) refreshLockedFlagCleared(ctx context.Context) error {
	defer func() {
		s.mu.Lock()
		s.refreshing = false
		s.mu.Unlock()
	}()

	s.mu.RLock()
	remoteURL := s.remoteURL
	etag := s.etag
	client := s.client
	s.mu.RUnlock()

	u, err := url.Parse(remoteURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		s.recordRefreshError()
		return fmt.Errorf("invalid scores remote url")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, remoteURL, nil)
	if err != nil {
		s.recordRefreshError()
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "OpenLapwing/model-scores")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	safeClient := *client
	origURL := req.URL
	safeClient.CheckRedirect = func(nextReq *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if !strings.EqualFold(nextReq.URL.Scheme, origURL.Scheme) || !strings.EqualFold(nextReq.URL.Host, origURL.Host) {
			return fmt.Errorf("blocked cross-origin redirect on model scores refresh")
		}
		return nil
	}
	resp, err := safeClient.Do(req)
	if err != nil {
		s.recordRefreshError()
		return err
	}
	defer resp.Body.Close()

	now := s.nowFn()
	if resp.StatusCode == http.StatusNotModified {
		s.mu.Lock()
		s.lastSuccessAt = now
		s.lastErrorAt = time.Time{}
		cat := s.catalog
		curETag := s.etag
		s.mu.Unlock()
		_ = s.saveDiskCache(curETag, now, cat)
		return nil
	}

	if resp.StatusCode != http.StatusOK {
		s.recordRefreshError()
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRemotePayloadBytes+1))
	if err != nil {
		s.recordRefreshError()
		return err
	}
	if int64(len(body)) > maxRemotePayloadBytes {
		s.recordRefreshError()
		return fmt.Errorf("scores payload exceeds size cap")
	}

	var next ModelScoresCatalog
	if err := json.Unmarshal(body, &next); err != nil {
		s.recordRefreshError()
		return err
	}
	if len(next.Models) == 0 {
		s.recordRefreshError()
		return fmt.Errorf("scores catalog empty")
	}
	if next.ModelCount == 0 {
		next.ModelCount = len(next.Models)
	}

	newETag := strings.TrimSpace(resp.Header.Get("ETag"))
	nextIdx := buildNormalizedAliasIndex(next)

	s.mu.Lock()
	// Refuse remote downgrade if remote version is empty or older than current loaded snapshot.
	if s.catalog.Version != "" && (next.Version == "" || next.Version < s.catalog.Version) {
		s.lastSuccessAt = now
		s.lastErrorAt = time.Time{}
		s.mu.Unlock()
		return nil
	}
	s.catalog = next
	s.normalizedAliases = nextIdx
	if newETag != "" {
		s.etag = newETag
	}
	s.lastSuccessAt = now
	s.lastErrorAt = time.Time{}
	finalETag := s.etag
	s.mu.Unlock()

	_ = s.saveDiskCache(finalETag, now, next)
	return nil
}

func (s *ScoreStore) recordRefreshError() {
	s.mu.Lock()
	s.lastErrorAt = s.nowFn()
	s.mu.Unlock()
}

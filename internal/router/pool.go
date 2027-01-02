package router

import (
	"database/sql"
	"errors"
	"math"
	"net"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const (
	reliabilityHalfLife = 48 * time.Hour

	toolRejectionLimit  = 3
	toolRejectionWindow = 1 * time.Hour
	toolBenchDuration   = 2 * time.Hour

	// Escalating rate-limit freeze (Scheme C): tracks provider-level 429 hits
	// over a rolling 24h window and escalates 60s (model) -> 5m -> 30m -> 2h -> 24h.
	// Any successful request, manual unfreeze, probe pass, or credential update
	// immediately resets the ladder back to zero.
	rateLimitFreezeWindow      = 24 * time.Hour
	rateLimitDirectRetryMin    = 2 * time.Minute
	paymentRequiredFreezeDur   = 24 * time.Hour
	minDailyQuotaResetDuration = 5 * time.Minute
	maxRateLimitFreezeDuration = 24 * time.Hour
	localEndpointCooldown      = 5 * time.Second
	maxStoredRateLimitHits     = 8

	FreezeReasonRateLimit       = "rate_limit"
	FreezeReasonDailyQuota      = "daily_quota"
	FreezeReasonPaymentRequired = "payment_required"
)

var rateLimitFreezeLadder = []time.Duration{
	5 * time.Minute,  // Level 1 (2nd 429 in 24h, or dual-model 429 on same provider)
	30 * time.Minute, // Level 2 (3rd 429 in 24h)
	2 * time.Hour,    // Level 3 (4th 429 in 24h)
	24 * time.Hour,   // Level 4 (5th+ 429 in 24h)
}

type freezeEntry struct {
	Until  time.Time
	Reason string
	Level  int
}

type rateLimitOutcome struct {
	Froze    bool
	Duration time.Duration
	Reason   string
	Level    int
}

type cooldownEntry struct {
	Until  time.Time
	Reason string
}

type reliabilityBucket struct {
	Successes float64
	Failures  float64
	UpdatedAt time.Time
}

type poolState struct {
	mu                 sync.Mutex
	cooldowns          map[string]cooldownEntry
	reliability        map[string]reliabilityBucket
	inFlight           map[string]int
	rpmWindow          map[string][]time.Time
	dailyCounts        map[string]dailyBucket
	toolRejections     map[string][]time.Time
	toolBenchedUntil   map[string]time.Time
	rateLimit429s      map[string][]time.Time
	frozenUntil        map[string]freezeEntry
	providerFreezeKeys map[string]string // lower(displayName) -> scoped freeze key
	freezeKeyToName    map[string]string // scoped freeze key -> lower(displayName)
	scopeBound         bool
	store              *freezeStore
}

type dailyBucket struct {
	Day   string
	Count int
}

func newPoolState() *poolState {
	return &poolState{
		cooldowns:          make(map[string]cooldownEntry),
		reliability:        make(map[string]reliabilityBucket),
		inFlight:           make(map[string]int),
		rpmWindow:          make(map[string][]time.Time),
		dailyCounts:        make(map[string]dailyBucket),
		toolRejections:     make(map[string][]time.Time),
		toolBenchedUntil:   make(map[string]time.Time),
		rateLimit429s:      make(map[string][]time.Time),
		frozenUntil:        make(map[string]freezeEntry),
		providerFreezeKeys: make(map[string]string),
		freezeKeyToName:    make(map[string]string),
	}
}

func providerFreezeKey(p config.ProviderConfig) string {
	base := strings.ToLower(strings.TrimSpace(p.Name))
	if base == "" {
		return ""
	}
	if p.IsCloudManaged() {
		if uid := strings.TrimSpace(p.EffectiveCloudOwnerUID()); uid != "" {
			return "cloud:" + uid + ":" + base
		}
	}
	return base
}

func (ps *poolState) resolveFreezeKeyLocked(providerName string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(providerName))
	if lower == "" {
		return "", false
	}
	if mapped, ok := ps.providerFreezeKeys[lower]; ok && mapped != "" {
		return mapped, true
	}
	if ps.scopeBound {
		return "", false
	}
	return lower, true
}

func (ps *poolState) syncScope(cfg *config.Config) {
	if ps == nil {
		return
	}
	now := time.Now()
	nextNameToKey := make(map[string]string)
	nextKeyToName := make(map[string]string)
	if cfg != nil {
		for _, p := range cfg.Providers {
			lower := strings.ToLower(strings.TrimSpace(p.Name))
			if lower == "" {
				continue
			}
			fKey := providerFreezeKey(p)
			nextNameToKey[lower] = fKey
			nextKeyToName[fKey] = lower
		}
	}

	ps.mu.Lock()
	store := ps.store
	ps.providerFreezeKeys = nextNameToKey
	ps.freezeKeyToName = nextKeyToName
	ps.scopeBound = true
	// Clear in-memory freeze/rate-limit state that does not belong to the active scope
	// without deleting persisted rows belonging to other cloud accounts.
	for fk := range ps.frozenUntil {
		if _, ok := nextKeyToName[fk]; !ok {
			delete(ps.frozenUntil, fk)
		}
	}
	for fk := range ps.rateLimit429s {
		if _, ok := nextKeyToName[fk]; !ok {
			delete(ps.rateLimit429s, fk)
		}
	}
	ps.mu.Unlock()

	if store != nil {
		rows := store.loadAll(now)
		ps.mu.Lock()
		for _, row := range rows {
			if _, ok := ps.freezeKeyToName[row.ProviderKey]; !ok {
				continue
			}
			if len(row.HitTimes) > 0 {
				ps.rateLimit429s[row.ProviderKey] = row.HitTimes
			}
			if row.Until.After(now) {
				ps.frozenUntil[row.ProviderKey] = freezeEntry{
					Until:  row.Until,
					Reason: row.Reason,
					Level:  row.Level,
				}
			}
		}
		ps.mu.Unlock()
	}
}

func (ps *poolState) clearMemoryForProvider(providerName string) {
	if ps == nil {
		return
	}
	lower := strings.ToLower(strings.TrimSpace(providerName))
	if lower == "" {
		return
	}
	prefix := lower + "::"
	ps.mu.Lock()
	fk, hasFK := ps.resolveFreezeKeyLocked(providerName)
	for ck := range ps.cooldowns {
		if strings.HasPrefix(ck, prefix) {
			delete(ps.cooldowns, ck)
		}
	}
	for rk := range ps.reliability {
		if strings.HasPrefix(rk, prefix) {
			delete(ps.reliability, rk)
		}
	}
	for tk := range ps.toolRejections {
		if strings.HasPrefix(tk, prefix) {
			delete(ps.toolRejections, tk)
		}
	}
	for bk := range ps.toolBenchedUntil {
		if strings.HasPrefix(bk, prefix) {
			delete(ps.toolBenchedUntil, bk)
		}
	}
	for qk := range ps.rpmWindow {
		if strings.HasPrefix(qk, prefix) {
			delete(ps.rpmWindow, qk)
		}
	}
	for dk := range ps.dailyCounts {
		if strings.HasPrefix(dk, prefix) {
			delete(ps.dailyCounts, dk)
		}
	}
	if hasFK {
		delete(ps.frozenUntil, fk)
		delete(ps.rateLimit429s, fk)
	}
	ps.mu.Unlock()
}

func (ps *poolState) attachFreezeDB(db *sql.DB) {
	if ps == nil || db == nil {
		return
	}
	store := newFreezeStore(db)
	if store == nil {
		return
	}
	now := time.Now()
	rows := store.loadAll(now)
	ps.mu.Lock()
	ps.store = store
	for _, row := range rows {
		if ps.scopeBound {
			if _, ok := ps.freezeKeyToName[row.ProviderKey]; !ok {
				continue
			}
		}
		if len(row.HitTimes) > 0 {
			ps.rateLimit429s[row.ProviderKey] = row.HitTimes
		}
		if row.Until.After(now) {
			ps.frozenUntil[row.ProviderKey] = freezeEntry{
				Until:  row.Until,
				Reason: row.Reason,
				Level:  row.Level,
			}
		}
	}
	ps.mu.Unlock()
}

func poolMemberKey(providerName, modelName string) string {
	return strings.ToLower(strings.TrimSpace(providerName)) + "::" + strings.ToLower(strings.TrimSpace(modelName))
}

func providerCooldownKey(providerName string) string {
	return strings.ToLower(strings.TrimSpace(providerName)) + "::*"
}

func decayBucket(b reliabilityBucket, now time.Time) reliabilityBucket {
	if b.UpdatedAt.IsZero() || !now.After(b.UpdatedAt) {
		b.UpdatedAt = now
		return b
	}
	elapsed := now.Sub(b.UpdatedAt)
	factor := math.Pow(0.5, float64(elapsed)/float64(reliabilityHalfLife))
	b.Successes *= factor
	b.Failures *= factor
	b.UpdatedAt = now
	return b
}

func quotaBucketKey(prov config.ProviderConfig, modelName string) string {
	if prov.ModelQuotas != nil {
		if qs, ok := prov.ModelQuotas[modelName]; ok && strings.TrimSpace(qs.PoolKey) != "" {
			return strings.TrimSpace(qs.PoolKey)
		}
	}
	if prov.QuotaSpec != nil && strings.TrimSpace(prov.QuotaSpec.PoolKey) != "" {
		return strings.TrimSpace(prov.QuotaSpec.PoolKey)
	}
	return poolMemberKey(prov.Name, modelName)
}

func effectiveQuotaSpec(prov config.ProviderConfig, modelName string) *config.QuotaSpec {
	if prov.ModelQuotas != nil {
		if qs, ok := prov.ModelQuotas[modelName]; ok {
			cp := qs
			return &cp
		}
	}
	if prov.QuotaSpec != nil {
		cp := *prov.QuotaSpec
		return &cp
	}
	return nil
}

func (ps *poolState) acquireLease(prov config.ProviderConfig, modelName string) func() {
	if ps == nil {
		return func() {}
	}
	mKey := poolMemberKey(prov.Name, modelName)
	qKey := quotaBucketKey(prov, modelName)
	now := time.Now()
	day := now.UTC().Format("2006-01-02")

	ps.mu.Lock()
	ps.inFlight[mKey]++
	if qKey != mKey {
		ps.inFlight[qKey]++
	}
	ps.rpmWindow[qKey] = append(pruneOlderThan(ps.rpmWindow[qKey], now.Add(-1*time.Minute)), now)
	db := ps.dailyCounts[qKey]
	if db.Day != day {
		db = dailyBucket{Day: day}
	}
	db.Count++
	ps.dailyCounts[qKey] = db
	ps.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			ps.mu.Lock()
			if ps.inFlight[mKey] > 0 {
				ps.inFlight[mKey]--
			}
			if qKey != mKey && ps.inFlight[qKey] > 0 {
				ps.inFlight[qKey]--
			}
			ps.mu.Unlock()
		})
	}
}

func pruneOlderThan(ts []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(ts) && ts[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	out := make([]time.Time, len(ts)-idx)
	copy(out, ts[idx:])
	return out
}

func (ps *poolState) markSuccess(providerName, modelName string) {
	ps.markSuccessAt(providerName, modelName, time.Now())
}

// markModelSuccess updates only the model-scoped cooldown and reliability bucket,
// leaving provider-wide chat cooldowns and freeze ladders untouched.
func (ps *poolState) markModelSuccess(providerName, modelName string) {
	if ps == nil {
		return
	}
	now := time.Now()
	mKey := poolMemberKey(providerName, modelName)
	ps.mu.Lock()
	delete(ps.cooldowns, mKey)
	b := decayBucket(ps.reliability[mKey], now)
	b.Successes += 1.0
	ps.reliability[mKey] = b
	ps.mu.Unlock()
}

// markModelFailure records a failure strictly under the model-scoped key (never setting
// a provider-wide cooldown) so media quota/402/403 errors on dual-mode providers cannot
// degrade or cool down chat models.
func (ps *poolState) markModelFailure(prov config.ProviderConfig, modelName string, err error) {
	if ps == nil || err == nil {
		return
	}
	now := time.Now()
	dur, reason, _ := classifyCooldownForError(err)
	if isLocalProvider(prov) && dur > localEndpointCooldown {
		dur = localEndpointCooldown
	} else if !isLocalProvider(prov) && isQuotaExhausted(err) {
		if ra := extractRetryAfter(err); ra > dur {
			dur = ra
		}
	}
	mKey := poolMemberKey(prov.Name, modelName)
	ps.mu.Lock()
	if dur > 0 {
		newUntil := now.Add(dur)
		if existing, ok := ps.cooldowns[mKey]; !ok || newUntil.After(existing.Until) {
			ps.cooldowns[mKey] = cooldownEntry{
				Until:  newUntil,
				Reason: reason,
			}
		}
	}
	b := decayBucket(ps.reliability[mKey], now)
	b.Failures += 1.0
	ps.reliability[mKey] = b
	ps.mu.Unlock()
}

func (ps *poolState) markSuccessAt(providerName, modelName string, now time.Time) {
	if ps == nil {
		return
	}
	mKey := poolMemberKey(providerName, modelName)
	pKey := providerCooldownKey(providerName)
	ps.mu.Lock()
	delete(ps.cooldowns, mKey)
	delete(ps.cooldowns, pKey)
	provKey, hasKey := ps.resolveFreezeKeyLocked(providerName)
	var hadHits, hadFreeze bool
	if hasKey {
		_, hadHits = ps.rateLimit429s[provKey]
		_, hadFreeze = ps.frozenUntil[provKey]
		delete(ps.rateLimit429s, provKey)
		delete(ps.frozenUntil, provKey)
	}
	store := ps.store
	b := decayBucket(ps.reliability[mKey], now)
	b.Successes += 1.0
	ps.reliability[mKey] = b
	ps.mu.Unlock()
	if hasKey && (hadHits || hadFreeze) && store != nil {
		store.delete(provKey)
	}
}

func mentionsToolCapabilityError(lowerMsg string) bool {
	for _, kw := range []string{
		"tool", "function_call", "function_declarations", "functioncalling",
		"function calling", "failed_generation",
	} {
		if strings.Contains(lowerMsg, kw) {
			return true
		}
	}
	return false
}

func isHardToolUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Conditional parameter-combo rejections (e.g. tools + response_format/thinking)
	// do not mean the model lacks tool calling entirely; let them take the 3-strike
	// path instead of an immediate 2h tool bench.
	for _, cond := range []string{
		"with response_format",
		"with structured output",
		"with json mode",
		"with json_object",
		"with json_schema",
		"with thinking",
		"with reasoning",
		"with streaming",
		"in stream",
		"with web_search",
		"with google_search",
	} {
		if strings.Contains(msg, cond) {
			return false
		}
	}
	for _, kw := range []string{
		"does not support tools",
		"tools is not supported",
		"tools are not supported",
		"tool calling is not supported",
		"tool use is not supported",
		"function calling is not supported",
	} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

func isClientPayloadBadRequest(lowerMsg string) bool {
	for _, kw := range []string{
		"invalid image",
		"invalid_image",
		"invalid base64",
		"could not process image",
		"unsupported image",
		"invalid json schema",
		"duplicate call id",
	} {
		if strings.Contains(lowerMsg, kw) {
			return true
		}
	}
	return false
}

func classifyCooldownForError(err error) (time.Duration, string, bool) {
	if err == nil || isNonRetryableClientError(err) {
		return 0, "", false
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "http 401") || strings.Contains(msg, "401 unauthorized") || strings.Contains(msg, "invalid_api_key") || strings.Contains(msg, "invalid api key") || strings.Contains(msg, "authentication_error"):
		return 10 * time.Minute, "auth_invalid", true
	case strings.Contains(msg, "http 403") || strings.Contains(msg, "403 forbidden") || strings.Contains(msg, "permission_denied") || strings.Contains(msg, "account_suspended"):
		return 10 * time.Minute, "auth_forbidden", true
	case strings.Contains(msg, "http 402") || strings.Contains(msg, "payment required") || strings.Contains(msg, "insufficient_quota"):
		return 10 * time.Minute, "quota_revoked", true
	case strings.Contains(msg, "http 404") || strings.Contains(msg, "404 page not found") || strings.Contains(msg, "not found for account") || strings.Contains(msg, "specified function in account") || strings.Contains(msg, "http 410") || strings.Contains(msg, "410 gone") || strings.Contains(msg, "model_not_found") || strings.Contains(msg, "does not exist"):
		return 30 * time.Minute, "retired_or_not_found", false
	case strings.Contains(msg, "not in user,assistant") || strings.Contains(msg, "enum system not in") || strings.Contains(msg, "system role is not supported") || strings.Contains(msg, "system message is not supported") || strings.Contains(msg, "developer role is not supported") || (!mentionsToolCapabilityError(msg) && strings.Contains(msg, "function id ")) || strings.Contains(msg, "invalid extra_body") || strings.Contains(msg, "unsupported endpoint"):
		return 15 * time.Minute, "model_incompatible", false
	case isQuotaExhausted(err):
		return 60 * time.Second, "rate_limited", false
	case strings.Contains(msg, "http 405") || strings.Contains(msg, "http 500") || strings.Contains(msg, "http 502") || strings.Contains(msg, "http 503") || strings.Contains(msg, "http 504"):
		return 20 * time.Second, "upstream_5xx", false
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "dial tcp") || strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "tls handshake timeout") || strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "no such host") || strings.Contains(msg, "eof"):
		return 30 * time.Second, "transport_failure", false
	case (strings.Contains(msg, "http 400") || strings.Contains(msg, "http 422")) && !mentionsToolCapabilityError(msg) && !isClientPayloadBadRequest(msg):
		return 60 * time.Second, "bad_request_4xx", false
	default:
		return 0, "", false
	}
}

func extractRetryAfter(err error) time.Duration {
	if err == nil {
		return 0
	}
	var ra interface{ RetryAfterDuration() time.Duration }
	if errors.As(err, &ra) {
		d := ra.RetryAfterDuration()
		if d > maxRateLimitFreezeDuration {
			return maxRateLimitFreezeDuration
		}
		if d > 0 {
			return d
		}
	}
	return 0
}

func isLocalProvider(prov config.ProviderConfig) bool {
	raw := strings.TrimSpace(prov.BaseURL)
	if raw == "" {
		return false
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "host.docker.internal" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func isPaymentOrAccountQuotaError(err error) bool {
	if err == nil || isNonRetryableClientError(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "http 402") ||
		strings.Contains(msg, "402 payment required") ||
		strings.Contains(msg, "payment required") ||
		strings.Contains(msg, "insufficient_quota") ||
		strings.Contains(msg, "insufficient balance") ||
		strings.Contains(msg, "billing_hard_limit") ||
		strings.Contains(msg, "out of credits") ||
		strings.Contains(msg, "account_suspended") ||
		strings.Contains(msg, "account suspended")
}

func isDailyQuotaExhaustedError(err error) bool {
	if err == nil || isNonRetryableClientError(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	hasDailyScope := strings.Contains(msg, "daily") ||
		strings.Contains(msg, "per day") ||
		strings.Contains(msg, "per-day") ||
		strings.Contains(msg, "per_day") ||
		strings.Contains(msg, "today") ||
		strings.Contains(msg, "requestsperday") ||
		strings.Contains(msg, "tokensperday") ||
		strings.Contains(msg, "rpd")
	if !hasDailyScope {
		return false
	}
	return strings.Contains(msg, "quota") ||
		strings.Contains(msg, "limit") ||
		strings.Contains(msg, "exhaust") ||
		strings.Contains(msg, "allocation") ||
		strings.Contains(msg, "used up") ||
		strings.Contains(msg, "exceeded") ||
		strings.Contains(msg, "reached")
}

// nextDailyQuotaResetDuration returns how long until the provider's daily quota
// resets (midnight Pacific for Google AI Studio / Vertex AI, midnight UTC for
// other providers), plus a 1-minute skew buffer and bounded to [5m, 24h].
func nextDailyQuotaResetDuration(provType string, now time.Time) time.Duration {
	lowerType := strings.ToLower(strings.TrimSpace(provType))
	var resetAt time.Time
	if lowerType == "google_ai_studio" || lowerType == "gcp_vertex_ai" {
		loc, err := time.LoadLocation("America/Los_Angeles")
		if err != nil {
			loc = time.FixedZone("PST", -8*3600)
		}
		pt := now.In(loc)
		resetAt = time.Date(pt.Year(), pt.Month(), pt.Day()+1, 0, 1, 0, 0, loc)
	} else {
		utc := now.UTC()
		resetAt = time.Date(utc.Year(), utc.Month(), utc.Day()+1, 0, 1, 0, 0, time.UTC)
	}
	d := resetAt.Sub(now)
	if d < minDailyQuotaResetDuration {
		return minDailyQuotaResetDuration
	}
	if d > maxRateLimitFreezeDuration {
		return maxRateLimitFreezeDuration
	}
	return d
}

func (ps *poolState) markFailure(providerName, modelName string, err error) {
	ps.markFailureAt(providerName, modelName, err, time.Now())
}

func (ps *poolState) markProviderFailure(prov config.ProviderConfig, modelName string, err error) {
	ps.markProviderFailureAt(prov, modelName, err, time.Now())
}

func (ps *poolState) markFailureAt(providerName, modelName string, err error, now time.Time) {
	ps.markProviderFailureAt(config.ProviderConfig{Name: providerName}, modelName, err, now)
}

func (ps *poolState) markProviderFailureAt(prov config.ProviderConfig, modelName string, err error, now time.Time) {
	if ps == nil || err == nil {
		return
	}
	providerName := prov.Name
	dur, reason, providerWide := classifyCooldownForError(err)
	if isLocalProvider(prov) {
		if dur > localEndpointCooldown {
			dur = localEndpointCooldown
		}
		providerWide = false
	} else if isQuotaExhausted(err) {
		if ra := extractRetryAfter(err); ra > dur {
			dur = ra
		}
	}
	mKey := poolMemberKey(providerName, modelName)
	pKey := providerCooldownKey(providerName)
	cooldownKey := mKey
	if providerWide {
		cooldownKey = pKey
	}
	ps.mu.Lock()
	if dur > 0 {
		newUntil := now.Add(dur)
		// Never shorten an active longer cooldown when a shorter cooldown error occurs.
		if existing, ok := ps.cooldowns[cooldownKey]; !ok || newUntil.After(existing.Until) {
			ps.cooldowns[cooldownKey] = cooldownEntry{
				Until:  newUntil,
				Reason: reason,
			}
		}
	}
	// Attribute key/account errors to the provider scope so they do not poison model reliability.
	relKey := mKey
	if providerWide {
		relKey = pKey
	}
	b := decayBucket(ps.reliability[relKey], now)
	b.Failures += 1.0
	ps.reliability[relKey] = b
	ps.mu.Unlock()
}

func (ps *poolState) clearProviderCooldowns() {
	if ps == nil {
		return
	}
	ps.mu.Lock()
	for k := range ps.cooldowns {
		if strings.HasSuffix(k, "::*") {
			delete(ps.cooldowns, k)
		}
	}
	ps.mu.Unlock()
}

func (ps *poolState) clearCooldownsForProvider(providerName string) {
	if ps == nil {
		return
	}
	prefix := strings.ToLower(strings.TrimSpace(providerName)) + "::"
	if prefix == "::" {
		return
	}
	ps.mu.Lock()
	for k := range ps.cooldowns {
		if strings.HasPrefix(k, prefix) {
			delete(ps.cooldowns, k)
		}
	}
	ps.mu.Unlock()
}

func (ps *poolState) noteToolRejection(providerName, modelName string) {
	ps.noteToolRejectionAt(providerName, modelName, time.Now())
}

func (ps *poolState) benchToolImmediately(providerName, modelName string) {
	if ps == nil || providerName == "" || modelName == "" {
		return
	}
	mKey := poolMemberKey(providerName, modelName)
	ps.mu.Lock()
	ps.toolBenchedUntil[mKey] = time.Now().Add(toolBenchDuration)
	delete(ps.toolRejections, mKey)
	ps.mu.Unlock()
}

func (ps *poolState) noteToolRejectionAt(providerName, modelName string, now time.Time) {
	if ps == nil || providerName == "" || modelName == "" {
		return
	}
	mKey := poolMemberKey(providerName, modelName)
	ps.mu.Lock()
	defer ps.mu.Unlock()
	recent := pruneOlderThan(ps.toolRejections[mKey], now.Add(-toolRejectionWindow))
	recent = append(recent, now)
	if len(recent) >= toolRejectionLimit {
		ps.toolBenchedUntil[mKey] = now.Add(toolBenchDuration)
		delete(ps.toolRejections, mKey)
		return
	}
	ps.toolRejections[mKey] = recent
}

func (ps *poolState) clearToolRejections(providerName, modelName string) {
	if ps == nil || providerName == "" || modelName == "" {
		return
	}
	mKey := poolMemberKey(providerName, modelName)
	ps.mu.Lock()
	delete(ps.toolRejections, mKey)
	delete(ps.toolBenchedUntil, mKey)
	ps.mu.Unlock()
}

func (ps *poolState) isToolBenched(providerName, modelName string, now time.Time) bool {
	if ps == nil || providerName == "" || modelName == "" {
		return false
	}
	mKey := poolMemberKey(providerName, modelName)
	ps.mu.Lock()
	defer ps.mu.Unlock()
	until, ok := ps.toolBenchedUntil[mKey]
	if !ok {
		return false
	}
	if !until.After(now) {
		delete(ps.toolBenchedUntil, mKey)
		return false
	}
	return true
}

// noteRateLimit429 records one client-request-level 429 for a provider and
// applies the 24h escalating freeze ladder (60s model -> 5m -> 30m -> 2h -> 24h).
// Returns true when this call froze the provider.
func (ps *poolState) noteRateLimit429(providerName string) bool {
	return ps.noteProviderRateLimitAt(config.ProviderConfig{Name: providerName}, nil, false, time.Now()).Froze
}

func (ps *poolState) noteRateLimit429At(providerName string, now time.Time) bool {
	return ps.noteProviderRateLimitAt(config.ProviderConfig{Name: providerName}, nil, false, now).Froze
}

func (ps *poolState) noteProviderRateLimit(prov config.ProviderConfig, err error, forceEscalate bool) rateLimitOutcome {
	return ps.noteProviderRateLimitAt(prov, err, forceEscalate, time.Now())
}

func (ps *poolState) noteProviderRateLimitAt(prov config.ProviderConfig, err error, forceEscalate bool, now time.Time) rateLimitOutcome {
	if ps == nil || strings.TrimSpace(prov.Name) == "" {
		return rateLimitOutcome{}
	}
	// Local/LAN inference endpoints (Ollama, LM Studio, vLLM) have no external
	// quota; momentary 429s only get a 5s cooldown and never enter long freezes.
	if isLocalProvider(prov) {
		return rateLimitOutcome{}
	}

	retryAfter := extractRetryAfter(err)
	isPayment := isPaymentOrAccountQuotaError(err)
	isDaily := !isPayment && isDailyQuotaExhaustedError(err)
	directRetry := !isPayment && !isDaily && retryAfter >= rateLimitDirectRetryMin

	var (
		authoritativeDur    time.Duration
		authoritativeReason string
		authoritativeLevel  int
	)
	switch {
	case isPayment:
		authoritativeDur = paymentRequiredFreezeDur
		authoritativeReason = FreezeReasonPaymentRequired
		authoritativeLevel = len(rateLimitFreezeLadder)
	case isDaily:
		authoritativeDur = nextDailyQuotaResetDuration(prov.Type, now)
		if retryAfter > authoritativeDur {
			authoritativeDur = retryAfter
		}
		if authoritativeDur > maxRateLimitFreezeDuration {
			authoritativeDur = maxRateLimitFreezeDuration
		}
		authoritativeReason = FreezeReasonDailyQuota
		authoritativeLevel = len(rateLimitFreezeLadder)
	}

	var (
		outcome   rateLimitOutcome
		toPersist *persistedFreezeRow
		store     *freezeStore
	)

	ps.mu.Lock()
	key := providerFreezeKey(prov)
	if key == strings.ToLower(strings.TrimSpace(prov.Name)) {
		var ok bool
		key, ok = ps.resolveFreezeKeyLocked(prov.Name)
		if !ok {
			ps.mu.Unlock()
			return rateLimitOutcome{}
		}
	}
	store = ps.store
	existing, hasExisting := ps.frozenUntil[key]
	if hasExisting && existing.Until.After(now) {
		// While already frozen, ignore concurrent in-flight 429s so a parallel
		// burst cannot jump ladder steps — unless an authoritative/longer freeze
		// (payment/daily/Retry-After) needs to extend it.
		extDur := authoritativeDur
		extReason := authoritativeReason
		extLevel := authoritativeLevel
		if directRetry && retryAfter > extDur {
			extDur = retryAfter
			extReason = FreezeReasonRateLimit
			extLevel = existing.Level
			if extLevel < 1 {
				extLevel = 1
			}
		}
		if extDur > 0 && now.Add(extDur).After(existing.Until) {
			recent := pruneOlderThan(ps.rateLimit429s[key], now.Add(-rateLimitFreezeWindow))
			recent = appendBoundedHit(recent, now)
			ps.rateLimit429s[key] = recent
			ent := freezeEntry{Until: now.Add(extDur), Reason: extReason, Level: extLevel}
			ps.frozenUntil[key] = ent
			outcome = rateLimitOutcome{Froze: true, Duration: extDur, Reason: extReason, Level: extLevel}
			toPersist = &persistedFreezeRow{
				ProviderKey: key,
				Until:       ent.Until,
				Reason:      ent.Reason,
				Level:       ent.Level,
				HitTimes:    append([]time.Time(nil), recent...),
			}
		}
		ps.mu.Unlock()
		if toPersist != nil && store != nil {
			store.save(*toPersist, now)
		}
		return outcome
	}

	recent := pruneOlderThan(ps.rateLimit429s[key], now.Add(-rateLimitFreezeWindow))
	recent = appendBoundedHit(recent, now)
	if forceEscalate && len(recent) < 2 {
		recent = appendBoundedHit(recent, now)
	}
	ps.rateLimit429s[key] = recent

	if authoritativeDur > 0 {
		ent := freezeEntry{Until: now.Add(authoritativeDur), Reason: authoritativeReason, Level: authoritativeLevel}
		ps.frozenUntil[key] = ent
		outcome = rateLimitOutcome{Froze: true, Duration: authoritativeDur, Reason: authoritativeReason, Level: authoritativeLevel}
		toPersist = &persistedFreezeRow{
			ProviderKey: key,
			Until:       ent.Until,
			Reason:      ent.Reason,
			Level:       ent.Level,
			HitTimes:    append([]time.Time(nil), recent...),
		}
	} else if len(recent) >= 2 || directRetry {
		var dur time.Duration
		level := 1
		if len(recent) >= 2 {
			stepIdx := len(recent) - 2
			if stepIdx >= len(rateLimitFreezeLadder) {
				stepIdx = len(rateLimitFreezeLadder) - 1
			}
			dur = rateLimitFreezeLadder[stepIdx]
			level = stepIdx + 1
		}
		// Upstream Retry-After acts as a floor, never shortening an escalated step.
		if retryAfter > dur {
			dur = retryAfter
		}
		if dur > maxRateLimitFreezeDuration {
			dur = maxRateLimitFreezeDuration
		}
		ent := freezeEntry{Until: now.Add(dur), Reason: FreezeReasonRateLimit, Level: level}
		ps.frozenUntil[key] = ent
		outcome = rateLimitOutcome{Froze: true, Duration: dur, Reason: FreezeReasonRateLimit, Level: level}
		toPersist = &persistedFreezeRow{
			ProviderKey: key,
			Until:       ent.Until,
			Reason:      ent.Reason,
			Level:       ent.Level,
			HitTimes:    append([]time.Time(nil), recent...),
		}
	} else {
		// First 429 in 24h: only model-level 60s cooldown so far, persist hit
		// timestamp so a restart within 24h still escalates on the 2nd hit.
		toPersist = &persistedFreezeRow{
			ProviderKey: key,
			Reason:      FreezeReasonRateLimit,
			Level:       0,
			HitTimes:    append([]time.Time(nil), recent...),
		}
	}
	ps.mu.Unlock()

	if toPersist != nil && store != nil {
		store.save(*toPersist, now)
	}
	return outcome
}

func appendBoundedHit(hits []time.Time, now time.Time) []time.Time {
	hits = append(hits, now)
	if len(hits) > maxStoredRateLimitHits {
		out := make([]time.Time, maxStoredRateLimitHits)
		copy(out, hits[len(hits)-maxStoredRateLimitHits:])
		return out
	}
	return hits
}

// frozenRemaining returns how long the provider stays frozen (0 = not
// frozen). Expired freezes auto-unfreeze here.
func (ps *poolState) frozenRemaining(providerName string, now time.Time) time.Duration {
	if ps == nil || strings.TrimSpace(providerName) == "" {
		return 0
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	key, ok := ps.resolveFreezeKeyLocked(providerName)
	if !ok {
		return 0
	}
	ent, ok := ps.frozenUntil[key]
	if !ok {
		return 0
	}
	if !ent.Until.After(now) {
		delete(ps.frozenUntil, key)
		return 0
	}
	return ent.Until.Sub(now)
}

// unfreezeProvider manually lifts a freeze, resets the 24h escalation counter,
// and clears any active cooldowns on that provider so traffic resumes immediately.
// Returns true when the provider was actively frozen.
func (ps *poolState) unfreezeProvider(providerName string) bool {
	return ps.unfreezeProviderAt(providerName, time.Now())
}

func (ps *poolState) unfreezeProviderAt(providerName string, now time.Time) bool {
	if ps == nil || strings.TrimSpace(providerName) == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(providerName))
	prefix := lower + "::"
	ps.mu.Lock()
	key, ok := ps.resolveFreezeKeyLocked(providerName)
	if !ok {
		ps.mu.Unlock()
		return false
	}
	ent, ok := ps.frozenUntil[key]
	wasFrozen := ok && ent.Until.After(now)
	delete(ps.frozenUntil, key)
	delete(ps.rateLimit429s, key)
	for ck := range ps.cooldowns {
		if strings.HasPrefix(ck, prefix) {
			delete(ps.cooldowns, ck)
		}
	}
	store := ps.store
	ps.mu.Unlock()
	if store != nil {
		store.delete(key)
	}
	return wasFrozen
}

// unfreezeAllProviders lifts every active freeze, resets 24h counters, and
// clears cooldowns for frozen providers. Returns how many active freezes were lifted.
func (ps *poolState) unfreezeAllProviders() int {
	if ps == nil {
		return 0
	}
	now := time.Now()
	ps.mu.Lock()
	lifted := 0
	var deletedKeys []string
	scopeBound := ps.scopeBound
	for key, ent := range ps.frozenUntil {
		displayLower := key
		if scopeBound {
			mapped, ok := ps.freezeKeyToName[key]
			if !ok {
				continue
			}
			displayLower = mapped
		}
		if ent.Until.After(now) {
			lifted++
		}
		prefix := displayLower + "::"
		for ck := range ps.cooldowns {
			if strings.HasPrefix(ck, prefix) {
				delete(ps.cooldowns, ck)
			}
		}
		delete(ps.frozenUntil, key)
		deletedKeys = append(deletedKeys, key)
	}
	for key := range ps.rateLimit429s {
		if scopeBound {
			if _, ok := ps.freezeKeyToName[key]; !ok {
				continue
			}
		}
		delete(ps.rateLimit429s, key)
		deletedKeys = append(deletedKeys, key)
	}
	store := ps.store
	ps.mu.Unlock()
	if store != nil {
		if scopeBound {
			for _, k := range deletedKeys {
				store.delete(k)
			}
		} else {
			store.deleteAll()
		}
	}
	return lifted
}

type frozenProviderInfo struct {
	Name      string
	Remaining time.Duration
	Until     time.Time
	Reason    string
	Level     int
}

// frozenProviders lists currently frozen providers with remaining time and metadata.
// Names are the lowercased pool keys; callers map back to display names.
func (ps *poolState) frozenProviders(now time.Time) []frozenProviderInfo {
	if ps == nil {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	var out []frozenProviderInfo
	for key, ent := range ps.frozenUntil {
		if !ent.Until.After(now) {
			delete(ps.frozenUntil, key)
			continue
		}
		displayLower := key
		if ps.scopeBound {
			mapped, ok := ps.freezeKeyToName[key]
			if !ok {
				continue
			}
			displayLower = mapped
		}
		reason := ent.Reason
		if reason == "" {
			reason = FreezeReasonRateLimit
		}
		out = append(out, frozenProviderInfo{
			Name:      displayLower,
			Remaining: ent.Until.Sub(now),
			Until:     ent.Until,
			Reason:    reason,
			Level:     ent.Level,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func isToolRejectionError(err error, hasTools bool) bool {
	if !hasTools || err == nil {
		return false
	}
	if isNonRetryableClientError(err) || isQuotaExhausted(err) {
		return false
	}
	if dur, _, _ := classifyCooldownForError(err); dur > 0 {
		// Auth, payment, retired model, 5xx, rate-limit, and transport failures are not tool-capability rejections.
		return false
	}
	msg := strings.ToLower(err.Error())
	// Exclude in-band upstream server outages (e.g. HTTP 200 SSE {"error":{"message":"overloaded"}})
	// so they still go through normal markFailure reliability tracking.
	if strings.Contains(msg, "internal server error") ||
		strings.Contains(msg, "service unavailable") ||
		strings.Contains(msg, "temporarily unavailable") ||
		strings.Contains(msg, "overloaded") ||
		strings.Contains(msg, "bad gateway") ||
		strings.Contains(msg, `"type":"server_error"`) ||
		strings.Contains(msg, `"type": "server_error"`) {
		return false
	}
	if isHardToolUnsupportedError(err) ||
		strings.Contains(msg, "tool_use_failed") ||
		strings.Contains(msg, "tool choice is none") ||
		strings.Contains(msg, "failed_generation") ||
		strings.Contains(msg, "tool_choice") {
		return true
	}
	if (strings.Contains(msg, "http 400") || strings.Contains(msg, "http 422")) && mentionsToolCapabilityError(msg) {
		return true
	}
	return strings.Contains(msg, "upstream error:") &&
		(strings.Contains(msg, "invalid_request_error") || strings.Contains(msg, "invalid_argument")) &&
		mentionsToolCapabilityError(msg)
}

type routeOptions struct {
	wantWebSearch   bool
	wantTools       bool
	wantVision      bool
	leadAffinityKey string
}

func partContainsVisionImage(p map[string]interface{}) bool {
	pType, _ := p["type"].(string)
	switch pType {
	case "image_url", "input_image", "image":
		return true
	case "file", "input_file":
		filename, fileData, _, fileURL := model.ExtractFileFieldsFromPart(p)
		src := strings.ToLower(strings.TrimSpace(fileData))
		if strings.HasPrefix(src, "data:image/") {
			return true
		}
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp"} {
			if strings.HasSuffix(strings.ToLower(filename), ext) || strings.HasSuffix(strings.ToLower(strings.Split(fileURL, "?")[0]), ext) {
				return true
			}
		}
	}
	return false
}

func requestHasVisionMedia(req model.CodexRequest) bool {
	for _, m := range adapter.RequestMessages(req) {
		for _, p := range m.Parts {
			if partContainsVisionImage(p) {
				return true
			}
		}
	}
	return false
}

func requestHasWebSearch(req model.CodexRequest) bool {
	for _, t := range req.Tools {
		if t.Type == "web_search" || t.Type == "google_search" || strings.HasPrefix(t.Type, "web_search_preview") {
			return true
		}
	}
	return false
}

func requestHasFunctionTools(req model.CodexRequest) bool {
	for _, t := range req.Tools {
		if t.Type == "web_search" || t.Type == "google_search" || strings.HasPrefix(t.Type, "web_search_preview") {
			continue
		}
		if strings.TrimSpace(t.Function.Name) != "" {
			return true
		}
	}
	return false
}

func requestHasTools(req model.CodexRequest) bool {
	return len(req.Tools) > 0
}

func supportsNativeWebSearch(prov config.ProviderConfig, modelName string) bool {
	lowerType := strings.ToLower(strings.TrimSpace(prov.Type))
	lowerModel := strings.ToLower(strings.TrimSpace(modelName))
	switch lowerType {
	case "google_ai_studio", "gcp_vertex_ai":
		if lowerModel == "" {
			return true
		}
		return strings.Contains(lowerModel, "gemini") && !strings.Contains(lowerModel, "gemma") && isChatCapableModelName(modelName)
	case "openai_responses":
		return true
	case "anthropic", "anthropic_messages":
		return adapter.IsOfficialAnthropicBaseURL(prov.BaseURL)
	default:
		return false
	}
}

func (ps *poolState) cooldownRemaining(providerName, modelName string, now time.Time) time.Duration {
	if ps == nil {
		return 0
	}
	mKey := poolMemberKey(providerName, modelName)
	pKey := providerCooldownKey(providerName)
	ps.mu.Lock()
	defer ps.mu.Unlock()
	var maxRem time.Duration
	for _, key := range []string{mKey, pKey} {
		ent, ok := ps.cooldowns[key]
		if !ok {
			continue
		}
		if !ent.Until.After(now) {
			delete(ps.cooldowns, key)
			continue
		}
		if rem := ent.Until.Sub(now); rem > maxRem {
			maxRem = rem
		}
	}
	// A frozen provider reports its freeze remainder as cooldown so affinity,
	// route health splits, and pool preview all treat it as unavailable.
	if provKey, ok := ps.resolveFreezeKeyLocked(providerName); ok {
		if ent, ok := ps.frozenUntil[provKey]; ok {
			if !ent.Until.After(now) {
				delete(ps.frozenUntil, provKey)
			} else if rem := ent.Until.Sub(now); rem > maxRem {
				maxRem = rem
			}
		}
	}
	return maxRem
}

func (ps *poolState) reliabilityAt(providerName, modelName string, now time.Time) float64 {
	if ps == nil {
		return 1.0
	}
	mKey := poolMemberKey(providerName, modelName)
	ps.mu.Lock()
	b, ok := ps.reliability[mKey]
	ps.mu.Unlock()
	if !ok {
		return 1.0
	}
	b = decayBucket(b, now)
	return (b.Successes + 2.0) / (b.Successes + b.Failures + 2.0)
}

func (ps *poolState) scoreMember(prov config.ProviderConfig, modelName string, latencyMs int64, isDefaultModel bool) float64 {
	now := time.Now()
	day := now.UTC().Format("2006-01-02")
	mKey := poolMemberKey(prov.Name, modelName)
	qKey := quotaBucketKey(prov, modelName)
	qs := effectiveQuotaSpec(prov, modelName)

	ps.mu.Lock()
	inFlight := ps.inFlight[qKey]
	if inFlight < ps.inFlight[mKey] {
		inFlight = ps.inFlight[mKey]
	}
	rpmList := pruneOlderThan(ps.rpmWindow[qKey], now.Add(-1*time.Minute))
	ps.rpmWindow[qKey] = rpmList
	rpmUsed := len(rpmList)
	rpdUsed := 0
	if db, ok := ps.dailyCounts[qKey]; ok && db.Day == day {
		rpdUsed = db.Count
	}
	ps.mu.Unlock()

	score := 100.0
	if isDefaultModel {
		score += 15.0
	}

	// Headroom ramp: smoothly down-rank when remaining quota drops below 20%
	if qs != nil {
		if qs.RPM > 0 {
			rem := float64(qs.RPM-rpmUsed) / float64(qs.RPM)
			if rem < 0 {
				rem = 0
			}
			if rem < 0.20 {
				score -= (1.0 - rem/0.20) * 40.0
			}
		}
		if qs.RPD > 0 {
			rem := float64(qs.RPD-rpdUsed) / float64(qs.RPD)
			if rem < 0 {
				rem = 0
			}
			if rem < 0.20 {
				score -= (1.0 - rem/0.20) * 40.0
			}
		}
		if strings.EqualFold(qs.QuotaType, "credits") {
			// Prefer recurring free quotas before one-time credits
			score -= 10.0
		}
	}

	// Spread concurrent bursts across pooled keys/providers
	score -= float64(inFlight) * 18.0

	// Latency factor (prefer measured low-latency nodes)
	if latencyMs > 0 {
		latPenalty := float64(latencyMs) / 250.0
		if latPenalty > 25.0 {
			latPenalty = 25.0
		}
		score -= latPenalty
	}

	// Decayed reliability factor (recent failures lower rank; 48h half-life lets recovered nodes rebound)
	rel := ps.reliabilityAt(prov.Name, modelName, now)
	score -= (1.0 - rel) * 30.0

	return score
}

func isChatCapableModelName(name string) bool {
	return config.IsChatCapableModelName(name)
}

type pooledChoice struct {
	Provider         config.ProviderConfig
	Model            string
	Cooldown         time.Duration
	LatencyMs        int64
	Score            float64
	VisionCapable    bool
	WebSearchCapable bool
	ToolBenched      bool
	Frozen           bool
}

func poolChoiceBetter(a, b pooledChoice, opts routeOptions) bool {
	if (a.Cooldown == 0) != (b.Cooldown == 0) {
		return a.Cooldown == 0
	}
	if opts.wantVision && a.VisionCapable != b.VisionCapable {
		return a.VisionCapable
	}
	if opts.wantTools && a.ToolBenched != b.ToolBenched {
		return !a.ToolBenched
	}
	if opts.wantWebSearch && a.WebSearchCapable != b.WebSearchCapable {
		return a.WebSearchCapable
	}
	if a.Cooldown > 0 && b.Cooldown > 0 && a.Cooldown != b.Cooldown {
		return a.Cooldown < b.Cooldown
	}
	return a.Score > b.Score
}

// CountVerifiedAutoPool returns the count of active credentialed providers and
// verified chat-capable models eligible for the smart auto pool.
func CountVerifiedAutoPool(cfg *config.Config) (providers int, models int) {
	if cfg == nil {
		return 0, 0
	}
	providerByName := make(map[string]config.ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providerByName[p.Name] = p
	}
	for _, name := range effectiveActiveNames(cfg) {
		p, ok := providerByName[name]
		if !ok || providerMissingRequiredCredentials(p) || adapter.IsMediaOnlyProviderType(p.Type) {
			continue
		}
		provCount := 0
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" || !isChatCapableModelName(trimmed) || !isModelVerifiedAvailableOnProvider(p, trimmed) {
				continue
			}
			provCount++
		}
		if provCount > 0 {
			providers++
			models += provCount
		}
	}
	return providers, models
}

func (r *Router) rankPoolChoices(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, defaultTarget string) []pooledChoice {
	return r.rankPoolChoicesForOptions(cfg, activeNames, providerByName, defaultTarget, routeOptions{})
}

// rankAllPoolChoices returns every verified chat-capable (provider, model) pair across
// active credentialed providers, ranked in live auto-pool priority order.
func (r *Router) rankAllPoolChoices(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, defaultTarget string) []pooledChoice {
	now := time.Now()
	var choices []pooledChoice
	defProv, defModel := splitExplicitProviderModel(cfg, defaultTarget)
	if strings.EqualFold(defModel, "auto") {
		defModel = ""
	}
	opts := routeOptions{}

	for _, name := range activeNames {
		p, ok := providerByName[name]
		if !ok || providerMissingRequiredCredentials(p) || adapter.IsMediaOnlyProviderType(p.Type) {
			continue
		}
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" || !isChatCapableModelName(trimmed) || !isModelVerifiedAvailableOnProvider(p, m, trimmed) {
				continue
			}
			cd := r.pool.cooldownRemaining(p.Name, trimmed, now)
			lat := r.estimateProviderLatency(p, trimmed)
			isDef := defModel != "" && strings.EqualFold(trimmed, defModel) && (defProv == "" || p.Name == defProv)
			sc := r.pool.scoreMember(p, trimmed, lat, isDef)
			choices = append(choices, pooledChoice{
				Provider:         p,
				Model:            trimmed,
				Cooldown:         cd,
				LatencyMs:        lat,
				Score:            sc,
				WebSearchCapable: false,
				ToolBenched:      false,
				Frozen:           r.pool.frozenRemaining(p.Name, now) > 0,
			})
		}
	}

	sort.SliceStable(choices, func(i, j int) bool {
		return poolChoiceBetter(choices[i], choices[j], opts)
	})
	return choices
}

func (r *Router) rankPoolChoicesForOptions(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, defaultTarget string, opts routeOptions) []pooledChoice {
	now := time.Now()
	var choices []pooledChoice
	defProv, defModel := splitExplicitProviderModel(cfg, defaultTarget)
	if strings.EqualFold(defModel, "auto") {
		defModel = ""
	}

	for _, name := range activeNames {
		p, ok := providerByName[name]
		if !ok || providerMissingRequiredCredentials(p) || adapter.IsMediaOnlyProviderType(p.Type) {
			continue
		}
		// Frozen providers are skipped entirely by the auto pool, not merely
		// deprioritized, so a quota-exhausted key stops receiving traffic.
		if r.pool.frozenRemaining(p.Name, now) > 0 {
			continue
		}
		var candModels []string
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" || !isChatCapableModelName(trimmed) || !isModelVerifiedAvailableOnProvider(p, m, trimmed) {
				continue
			}
			candModels = append(candModels, trimmed)
		}
		if len(candModels) == 0 {
			continue
		}

		// Pick the best available model on this provider
		var bestChoice *pooledChoice
		for _, m := range candModels {
			cd := r.pool.cooldownRemaining(p.Name, m, now)
			lat := r.estimateProviderLatency(p, m)
			isDef := defModel != "" && strings.EqualFold(m, defModel) && (defProv == "" || p.Name == defProv)
			sc := r.pool.scoreMember(p, m, lat, isDef)
			c := pooledChoice{
				Provider:         p,
				Model:            m,
				Cooldown:         cd,
				Score:            sc,
				VisionCapable:    !opts.wantVision || config.InferModelSupportsVision(m),
				WebSearchCapable: opts.wantWebSearch && supportsNativeWebSearch(p, m),
				ToolBenched:      opts.wantTools && r.pool.isToolBenched(p.Name, m, now),
			}
			if bestChoice == nil {
				bestChoice = &c
				continue
			}
			if poolChoiceBetter(c, *bestChoice, opts) {
				bestChoice = &c
			}
		}
		if bestChoice != nil {
			choices = append(choices, *bestChoice)
		}
	}

	sort.SliceStable(choices, func(i, j int) bool {
		return poolChoiceBetter(choices[i], choices[j], opts)
	})
	return choices
}

func (r *Router) orderProvidersByCapabilities(cands []config.ProviderConfig, targetModel string, opts routeOptions) []config.ProviderConfig {
	if len(cands) <= 1 || (!opts.wantWebSearch && !opts.wantTools) {
		return cands
	}
	now := time.Now()
	reordered := make([]config.ProviderConfig, len(cands))
	copy(reordered, cands)
	sort.SliceStable(reordered, func(i, j int) bool {
		if opts.wantTools && r.pool != nil {
			bi := r.pool.isToolBenched(reordered[i].Name, targetModel, now)
			bj := r.pool.isToolBenched(reordered[j].Name, targetModel, now)
			if bi != bj {
				return !bi
			}
		}
		if opts.wantWebSearch {
			si := supportsNativeWebSearch(reordered[i], targetModel)
			sj := supportsNativeWebSearch(reordered[j], targetModel)
			if si != sj {
				return si
			}
		}
		return false
	})
	return reordered
}

func (r *Router) deprioritizeCooledDown(cands []config.ProviderConfig, targetModel string) []config.ProviderConfig {
	if len(cands) <= 1 || r.pool == nil {
		return cands
	}
	now := time.Now()
	// Frozen providers are dropped when any non-frozen candidate exists; when
	// all are frozen they stay so execution can fast-fail with Retry-After
	// instead of hitting upstream.
	anyUnfrozen := false
	for _, c := range cands {
		if r.pool.frozenRemaining(c.Name, now) == 0 {
			anyUnfrozen = true
			break
		}
	}
	var healthy []config.ProviderConfig
	var cooled []struct {
		p  config.ProviderConfig
		cd time.Duration
	}
	for _, c := range cands {
		if anyUnfrozen && r.pool.frozenRemaining(c.Name, now) > 0 {
			continue
		}
		if cd := r.pool.cooldownRemaining(c.Name, targetModel, now); cd > 0 {
			cooled = append(cooled, struct {
				p  config.ProviderConfig
				cd time.Duration
			}{p: c, cd: cd})
		} else {
			healthy = append(healthy, c)
		}
	}
	if len(cooled) == 0 {
		if len(healthy) == len(cands) {
			return cands
		}
		return healthy
	}
	sort.SliceStable(cooled, func(i, j int) bool {
		return cooled[i].cd < cooled[j].cd
	})
	out := make([]config.ProviderConfig, 0, len(cands))
	out = append(out, healthy...)
	for _, item := range cooled {
		out = append(out, item.p)
	}
	return out
}

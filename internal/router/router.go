package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/trace"
)

// AffinityRecord binds a session fingerprint to its recently used provider and model.
type AffinityRecord struct {
	ProviderName string
	ModelName    string
	UpdatedAt    time.Time
}

type Router struct {
	cfgMu       sync.RWMutex
	cfg         *config.Config
	client      *http.Client
	metrics     *metrics.Manager
	adapters    map[string]adapter.UpstreamAdapter
	pool        *poolState
	affinityMu  sync.RWMutex
	affinityMap map[string]AffinityRecord
	rrCounter   uint64
	routeRRMu   sync.Mutex
	routeRR     map[string]uint64
}

func NewRouter(cfg *config.Config, client *http.Client, m *metrics.Manager, adapters map[string]adapter.UpstreamAdapter) *Router {
	ps := newPoolState()
	ps.syncScope(cfg)
	if m != nil && m.DB() != nil {
		ps.attachFreezeDB(m.DB())
	}
	return &Router{
		cfg:         cfg.Clone(),
		client:      client,
		metrics:     m,
		adapters:    adapters,
		pool:        ps,
		affinityMap: make(map[string]AffinityRecord),
		routeRR:     make(map[string]uint64),
	}
}

// ClearAffinity drops all cached session-to-provider affinity records and round-robin counters.
// Must be called whenever the active cloud account scope changes.
func (r *Router) ClearAffinity() {
	if r == nil {
		return
	}
	r.affinityMu.Lock()
	r.affinityMap = make(map[string]AffinityRecord)
	r.affinityMu.Unlock()

	r.routeRRMu.Lock()
	r.routeRR = make(map[string]uint64)
	r.routeRRMu.Unlock()
}

func providerCredsChanged(prev, next config.ProviderConfig) bool {
	return strings.TrimSpace(prev.APIKey) != strings.TrimSpace(next.APIKey) ||
		strings.TrimSpace(prev.CredentialsJSON) != strings.TrimSpace(next.CredentialsJSON) ||
		strings.TrimSpace(prev.BaseURL) != strings.TrimSpace(next.BaseURL) ||
		strings.TrimSpace(prev.AuthType) != strings.TrimSpace(next.AuthType) ||
		strings.TrimSpace(prev.ProjectID) != strings.TrimSpace(next.ProjectID)
}

func (r *Router) UpdateConfig(cfg *config.Config) {
	r.cfgMu.Lock()
	prevCfg := r.cfg
	r.cfg = cfg.Clone()
	r.cfgMu.Unlock()
	if r.pool != nil {
		r.pool.clearProviderCooldowns()
		if prevCfg != nil {
			nextByFreezeKey := make(map[string]config.ProviderConfig)
			activeNextByFreezeKey := make(map[string]bool)
			if cfg != nil {
				activeNamesLower := make(map[string]bool)
				for _, name := range effectiveActiveNames(cfg) {
					activeNamesLower[strings.ToLower(strings.TrimSpace(name))] = true
				}
				for _, p := range cfg.Providers {
					fk := providerFreezeKey(p)
					nextByFreezeKey[fk] = p
					if activeNamesLower[strings.ToLower(strings.TrimSpace(p.Name))] {
						activeNextByFreezeKey[fk] = true
					}
				}
			}
			for _, oldP := range prevCfg.Providers {
				oldFK := providerFreezeKey(oldP)
				newP, exists := nextByFreezeKey[oldFK]
				if !exists {
					// Provider left the active scope (e.g. account switch / logout):
					// clear in-memory cooldowns and freeze cache without deleting another account's persisted freeze row.
					r.pool.clearMemoryForProvider(oldP.Name)
					continue
				}
				if !activeNextByFreezeKey[oldFK] || providerCredsChanged(oldP, newP) {
					r.pool.clearCooldownsForProvider(oldP.Name)
					r.pool.unfreezeProvider(oldP.Name)
				}
			}
		}
		r.pool.syncScope(cfg)
	}
}

func (r *Router) getConfig() *config.Config {
	r.cfgMu.RLock()
	defer r.cfgMu.RUnlock()
	return r.cfg
}

func fnv32(s string) uint32 {
	var h uint32 = 2166136261
	if len(s) <= 65536 {
		for i := 0; i < len(s); i++ {
			h ^= uint32(s[i])
			h *= 16777619
		}
		return h
	}
	// For inputs >64KB, sample head 32KB, length, and tail 32KB to stay O(1) while preserving tail entropy.
	for i := 0; i < 32768; i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	h ^= uint32(len(s))
	h *= 16777619
	for i := len(s) - 32768; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func extractFirstUserFromInput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil && strings.TrimSpace(str) != "" {
		return str
	}
	var items []map[string]interface{}
	if json.Unmarshal(raw, &items) == nil {
		for _, item := range items {
			role, _ := item["role"].(string)
			if role != "" && role != "user" {
				continue
			}
			if cStr, ok := item["content"].(string); ok && strings.TrimSpace(cStr) != "" {
				return cStr
			}
			if cArr, ok := item["content"].([]interface{}); ok {
				var parts []string
				for _, part := range cArr {
					if pm, ok := part.(map[string]interface{}); ok {
						if txt, ok := pm["text"].(string); ok && txt != "" {
							parts = append(parts, txt)
						} else if txt, ok := pm["input_text"].(string); ok && txt != "" {
							parts = append(parts, txt)
						}
					}
				}
				if len(parts) > 0 {
					return strings.Join(parts, "\n")
				}
			}
		}
	}
	return ""
}

// computeAffinityKey prefers an explicit client session ID when provided, and
// otherwise hashes system instructions and the first user message separately
// so long system prompts (>8KB) do not collide across distinct sessions.
func computeAffinityKey(req model.CodexRequest) string {
	key, _ := computeAffinityKeys(req)
	return key
}

func computeAffinityKeys(req model.CodexRequest) (affinityKey, leadKey string) {
	baseKey := ""
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		baseKey = fmt.Sprintf("%s:sid:%s", req.Client, sid)
		if sub := strings.TrimSpace(req.SubagentID); sub != "" {
			leadKey = baseKey
			baseKey = fmt.Sprintf("%s:sub:%s", baseKey, sub)
		}
	} else {
		var firstUser string
		for _, m := range req.Messages {
			if m.Role == "user" && len(m.Content) > 0 {
				firstUser = m.Content
				break
			}
		}
		if firstUser == "" && len(req.Input) > 0 {
			firstUser = extractFirstUserFromInput(req.Input)
		}

		if len(req.Instructions) > 20 {
			hInst := fnv32(req.Instructions)
			hUser := fnv32(firstUser)
			baseKey = fmt.Sprintf("%s:inst:%x:%x", req.Client, hInst, hUser)
		} else {
			for _, m := range req.Messages {
				if m.Role == "system" && len(m.Content) > 20 {
					hSys := fnv32(m.Content)
					hUser := fnv32(firstUser)
					baseKey = fmt.Sprintf("%s:sys:%x:%x", req.Client, hSys, hUser)
					break
				}
			}
		}
		if baseKey == "" {
			if firstUser != "" {
				h := fnv32(firstUser)
				baseKey = fmt.Sprintf("%s:first:%x", req.Client, h)
			} else if len(req.Input) > 2 {
				rawInput := strings.TrimSpace(string(req.Input))
				if rawInput != "" && rawInput != "null" {
					h := fnv32(rawInput)
					baseKey = fmt.Sprintf("%s:in:%x", req.Client, h)
				}
			}
		}
		if baseKey == "" {
			if req.Client != "" {
				baseKey = "client:" + req.Client
			} else {
				baseKey = "default"
			}
		}
	}

	// Keep pure web_search side-queries in a dedicated affinity bucket so routing a search
	// turn to a search-capable provider never evicts the main session's prompt-cache affinity,
	// while still inheriting the lead session's provider when that provider already supports search.
	if requestHasWebSearch(req) && !requestHasFunctionTools(req) {
		if leadKey == "" {
			leadKey = baseKey
		}
		return baseKey + ":search", leadKey
	}
	return baseKey, leadKey
}

func (r *Router) lookupAffinity(affinityKey, leadKey string) (AffinityRecord, bool) {
	if affinityKey != "" {
		if rec, ok := r.getAffinity(affinityKey); ok {
			return rec, true
		}
	}
	if leadKey != "" && leadKey != affinityKey {
		if rec, ok := r.getAffinity(leadKey); ok {
			return rec, true
		}
	}
	return AffinityRecord{}, false
}

func (r *Router) getAffinity(key string) (AffinityRecord, bool) {
	r.affinityMu.RLock()
	defer r.affinityMu.RUnlock()
	if r.affinityMap == nil {
		return AffinityRecord{}, false
	}
	rec, exists := r.affinityMap[key]
	if !exists {
		return AffinityRecord{}, false
	}
	if time.Since(rec.UpdatedAt) > 1*time.Hour {
		return AffinityRecord{}, false
	}
	return rec, true
}

func (r *Router) recordAffinity(key, providerName, modelName string) {
	if key == "" || providerName == "" {
		return
	}
	r.affinityMu.Lock()
	defer r.affinityMu.Unlock()
	if r.affinityMap == nil {
		r.affinityMap = make(map[string]AffinityRecord)
	}
	if len(r.affinityMap) > 5000 {
		for k := range r.affinityMap {
			delete(r.affinityMap, k)
			break
		}
	}
	r.affinityMap[key] = AffinityRecord{
		ProviderName: providerName,
		ModelName:    modelName,
		UpdatedAt:    time.Now(),
	}
}

func (r *Router) estimateProviderLatency(cand config.ProviderConfig, targetModel string) int64 {
	if r.metrics != nil {
		if lat := r.metrics.GetProviderLatencyMs(cand.Name); lat > 0 {
			return lat
		}
	}
	if cand.ModelStatus != nil {
		if st, ok := cand.ModelStatus[targetModel]; ok && st.LatencyMs > 0 {
			return st.LatencyMs
		}
		cleanModel := adapter.NormalizeModel(targetModel)
		if st, ok := cand.ModelStatus[cleanModel]; ok && st.LatencyMs > 0 {
			return st.LatencyMs
		}
	}
	return 0
}

// applyPolicyToCandidates orders candidate providers by the configured routing policy (sticky, lowest_latency, or round_robin).
func (r *Router) applyPolicyToCandidates(cfg *config.Config, candidates []config.ProviderConfig, targetModel, affinityKey string) []config.ProviderConfig {
	return r.applyPolicyToCandidatesWithLead(cfg, candidates, targetModel, affinityKey, "")
}

func (r *Router) applyPolicyToCandidatesWithLead(cfg *config.Config, candidates []config.ProviderConfig, targetModel, affinityKey, leadAffinityKey string) []config.ProviderConfig {
	if len(candidates) <= 1 {
		return candidates
	}
	policy := "sticky"
	if cfg != nil && cfg.AffinityPolicy != "" {
		policy = strings.ToLower(strings.TrimSpace(cfg.AffinityPolicy))
	}

	switch policy {
	case "round_robin":
		idx := int((atomic.AddUint64(&r.rrCounter, 1) - 1) % uint64(len(candidates)))
		if idx == 0 {
			return candidates
		}
		reordered := make([]config.ProviderConfig, 0, len(candidates))
		reordered = append(reordered, candidates[idx:]...)
		reordered = append(reordered, candidates[:idx]...)
		if cfg != nil && cfg.VerboseLogging {
			log.Printf("[Router] round-robin selected primary provider=%s", reordered[0].Name)
		}
		return reordered

	case "lowest_latency":
		reordered := make([]config.ProviderConfig, len(candidates))
		copy(reordered, candidates)
		sort.SliceStable(reordered, func(i, j int) bool {
			li := r.estimateProviderLatency(reordered[i], targetModel)
			lj := r.estimateProviderLatency(reordered[j], targetModel)
			if li > 0 && lj > 0 {
				return li < lj
			}
			// Prefer measured latency over unmeasured providers.
			if li > 0 && lj == 0 {
				return true
			}
			return false
		})
		if cfg != nil && cfg.VerboseLogging {
			log.Printf("[Router] lowest-latency selected primary provider=%s", reordered[0].Name)
		}
		return reordered

	default: // "sticky"
		if affinityKey == "" && leadAffinityKey == "" {
			return candidates
		}
		rec, ok := r.lookupAffinity(affinityKey, leadAffinityKey)
		if !ok {
			return candidates
		}
		hitIndex := -1
		for i, c := range candidates {
			if c.Name == rec.ProviderName {
				hitIndex = i
				break
			}
		}
		if hitIndex > 0 {
			reordered := make([]config.ProviderConfig, 0, len(candidates))
			reordered = append(reordered, candidates[hitIndex])
			for i, c := range candidates {
				if i != hitIndex {
					reordered = append(reordered, c)
				}
			}
			log.Printf("[Router] cache affinity hit key=%s provider=%s", affinityKey, rec.ProviderName)
			return reordered
		}
		return candidates
	}
}

func isModelDisabledOnProvider(prov config.ProviderConfig, candidates ...string) bool {
	if len(prov.ModelStatus) == 0 {
		return false
	}
	for _, m := range candidates {
		if m == "" {
			continue
		}
		if st, ok := config.LookupModelStatus(prov.ModelStatus, m); ok && st.IsServingDisabledForModel(m) {
			return true
		}
	}
	return false
}

// isModelVerifiedAvailableOnProvider reports whether a model has an explicit
// health probe status with Available == true and is not manually disabled.
// Untested models (absent from ModelStatus) return false and are never admitted
// into the smart auto pool.
func isModelVerifiedAvailableOnProvider(prov config.ProviderConfig, candidates ...string) bool {
	if st, ok := config.LookupModelStatus(prov.ModelStatus, candidates...); ok {
		return st.IsVerifiedHealthyAndEnabled()
	}
	return false
}

func providerExplicitlyOrImplicitlySupports(prov config.ProviderConfig, targetModel, cleanModel string) (bool, string) {
	for _, m := range prov.Models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		if trimmed == targetModel || adapter.NormalizeModel(trimmed) == cleanModel {
			return true, trimmed
		}
	}
	if len(prov.Models) > 0 {
		return false, ""
	}
	lowerName := strings.ToLower(prov.Name)
	if (prov.Type == "gcp_vertex_ai" || lowerName == "gcp" || strings.HasPrefix(lowerName, "gcp-")) && (strings.Contains(cleanModel, "gemini-4") || cleanModel == "gemini-3.8-flash") {
		return true, targetModel
	}
	if (prov.Type == "google_ai_studio" || lowerName == "aistudio" || strings.HasPrefix(lowerName, "aistudio-")) && (strings.Contains(cleanModel, "gemini-2.5") || strings.Contains(cleanModel, "gemini-3")) {
		return true, targetModel
	}
	return false, ""
}

func effectiveActiveNames(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	if cfg.ActiveProviders == nil {
		out := make([]string, 0, len(cfg.Providers))
		for _, p := range cfg.Providers {
			out = append(out, p.Name)
		}
		return out
	}
	byLower := make(map[string]string, len(cfg.Providers))
	for _, p := range cfg.Providers {
		byLower[strings.ToLower(strings.TrimSpace(p.Name))] = p.Name
	}
	seen := make(map[string]bool, len(cfg.ActiveProviders))
	out := make([]string, 0, len(cfg.ActiveProviders))
	for _, raw := range cfg.ActiveProviders {
		key := strings.ToLower(strings.TrimSpace(raw))
		canon, ok := byLower[key]
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, canon)
	}
	return out
}

func isExplicitDiagnosticProbeClient(client string) bool {
	c := strings.ToLower(strings.TrimSpace(client))
	return c == "model_test" || c == "provider_test" || c == "health_check"
}

// providerMissingRequiredCredentials reports whether a cloud-curated provider
// lacks credentials. (Config boot, POST /api/config, backup import, and cloud
// sync all enforce HasRequiredCredentials() on ActiveProviders for every
// provider type; this check provides additional defense-in-depth in routing.)
func providerMissingRequiredCredentials(p config.ProviderConfig) bool {
	return p.EffectiveSource() == config.SourceFreeLLMCurated &&
		strings.TrimSpace(p.APIKey) == "" &&
		strings.TrimSpace(p.CredentialsJSON) == ""
}

func (r *Router) findCandidatesForModel(cfg *config.Config, targetModel, cleanModel string, includeDisabled bool) []config.ProviderConfig {
	providerByName := make(map[string]config.ProviderConfig)
	for _, p := range cfg.Providers {
		providerByName[p.Name] = p
	}

	var candidates []config.ProviderConfig

	// Match providers in active_providers order; nil means all providers, empty slice means none.
	activeNames := effectiveActiveNames(cfg)
	for _, name := range activeNames {
		prov, exists := providerByName[name]
		if !exists || providerMissingRequiredCredentials(prov) || adapter.IsMediaOnlyProviderType(prov.Type) {
			continue
		}

		supports, matchedModel := providerExplicitlyOrImplicitlySupports(prov, targetModel, cleanModel)
		if supports && !includeDisabled && isModelDisabledOnProvider(prov, matchedModel, targetModel, cleanModel) {
			supports = false
		}

		if supports {
			candidates = append(candidates, prov)
		}
	}
	return candidates
}

func (r *Router) ResolveRouteWithAffinity(targetModel string) ([]config.ProviderConfig, error) {
	return r.ResolveRoute(targetModel, false)
}

func (r *Router) selectAutoPoolCandidates(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, preferredTarget string) ([]config.ProviderConfig, string) {
	return r.selectAutoPoolCandidatesForOptions(cfg, activeNames, providerByName, preferredTarget, routeOptions{})
}

func (r *Router) selectAutoPoolCandidatesForOptions(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, preferredTarget string, opts routeOptions) ([]config.ProviderConfig, string) {
	pooled := r.rankPoolChoicesForOptions(cfg, activeNames, providerByName, preferredTarget, opts)
	if len(pooled) == 0 {
		return nil, ""
	}
	primaryModel := pooled[0].Model
	cands := r.findCandidatesForModel(cfg, primaryModel, adapter.NormalizeModel(primaryModel), false)
	ordered := make([]config.ProviderConfig, 0, len(pooled))
	seen := make(map[string]bool)
	for _, pc := range pooled {
		if pc.Model == primaryModel && !seen[pc.Provider.Name] {
			seen[pc.Provider.Name] = true
			ordered = append(ordered, pc.Provider)
		}
	}
	normPrimary := adapter.NormalizeModel(primaryModel)
	for _, c := range cands {
		if !seen[c.Name] && isModelVerifiedAvailableOnProvider(c, primaryModel, normPrimary) {
			seen[c.Name] = true
			ordered = append(ordered, c)
		}
	}
	if len(ordered) == 0 {
		return nil, ""
	}
	ordered = r.orderProvidersByCapabilities(ordered, primaryModel, opts)
	ordered = r.deprioritizeCooledDown(ordered, primaryModel)
	return ordered, primaryModel
}

func (r *Router) tryResolveAutoPoolAffinity(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, preferredTarget, affinityKey string, opts routeOptions) ([]config.ProviderConfig, string, bool) {
	if cfg == nil || (cfg.AffinityPolicy != "" && !strings.EqualFold(cfg.AffinityPolicy, "sticky")) {
		return nil, "", false
	}
	rec, hasAff := r.lookupAffinity(affinityKey, opts.leadAffinityKey)
	if !hasAff || rec.ProviderName == "" || rec.ModelName == "" {
		return nil, "", false
	}
	isActive := false
	for _, ap := range activeNames {
		if ap == rec.ProviderName {
			isActive = true
			break
		}
	}
	if !isActive {
		return nil, "", false
	}
	p, exists := providerByName[rec.ProviderName]
	if !exists || providerMissingRequiredCredentials(p) {
		return nil, "", false
	}
	cleanRec := adapter.NormalizeModel(rec.ModelName)
	supports, matchedM := providerExplicitlyOrImplicitlySupports(p, rec.ModelName, cleanRec)
	now := time.Now()
	if !supports || !isChatCapableModelName(matchedM) || !isModelVerifiedAvailableOnProvider(p, matchedM, rec.ModelName, cleanRec) || r.pool.cooldownRemaining(p.Name, rec.ModelName, now) > 0 {
		return nil, "", false
	}
	needsVision := opts.wantVision && !config.InferModelSupportsVision(matchedM)
	needsBetterSearch := opts.wantWebSearch && !supportsNativeWebSearch(p, matchedM)
	needsUnbenchedTools := opts.wantTools && r.pool.isToolBenched(p.Name, rec.ModelName, now)
	if needsVision || needsBetterSearch || needsUnbenchedTools {
		pooled := r.rankPoolChoicesForOptions(cfg, activeNames, providerByName, preferredTarget, opts)
		for _, pc := range pooled {
			if pc.Cooldown > 0 {
				continue
			}
			if needsVision && pc.VisionCapable {
				return nil, "", false
			}
			if needsBetterSearch && pc.WebSearchCapable {
				return nil, "", false
			}
			if needsUnbenchedTools && !pc.ToolBenched {
				return nil, "", false
			}
		}
	}
	allCands := r.findCandidatesForModel(cfg, rec.ModelName, cleanRec, false)
	ordered := []config.ProviderConfig{p}
	for _, c := range allCands {
		if c.Name != p.Name && isModelVerifiedAvailableOnProvider(c, rec.ModelName, cleanRec) {
			ordered = append(ordered, c)
		}
	}
	ordered = r.deprioritizeCooledDown(ordered, rec.ModelName)
	return ordered, rec.ModelName, true
}

func (r *Router) ResolveRouteWithAffinityKey(targetModel string, noFallback bool, affinityKey string) ([]config.ProviderConfig, string, error) {
	return r.resolveRouteWithOptions(targetModel, noFallback, affinityKey, routeOptions{})
}

func (r *Router) resolveRouteWithOptions(targetModel string, noFallback bool, affinityKey string, opts routeOptions) ([]config.ProviderConfig, string, error) {
	cfg := r.getConfig()
	activeNames := effectiveActiveNames(cfg)
	providerByName := make(map[string]config.ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providerByName[p.Name] = p
	}

	if strings.EqualFold(targetModel, "auto") {
		autoTarget := strings.TrimSpace(cfg.DefaultModel)
		if strings.EqualFold(autoTarget, "auto") {
			autoTarget = ""
		}

		if ordered, stickyModel, ok := r.tryResolveAutoPoolAffinity(cfg, activeNames, providerByName, autoTarget, affinityKey, opts); ok {
			log.Printf("[Router] auto affinity hit provider=%s model=%s", ordered[0].Name, stickyModel)
			return ordered, stickyModel, nil
		}

		// Rank active providers and models by capability, quota headroom, in-flight load, cooldown, and latency.
		if ordered, primaryModel := r.selectAutoPoolCandidatesForOptions(cfg, activeNames, providerByName, autoTarget, opts); len(ordered) > 0 {
			log.Printf("[Router] auto pool selected model=%s primary_provider=%s", primaryModel, ordered[0].Name)
			return ordered, primaryModel, nil
		}

		// Distinguish "all verified auto-pool providers are currently frozen"
		// from "no verified models configured" so clients receive an honest
		// 429 + Retry-After instead of a misleading 502.
		if ferr := r.autoPoolAllFrozenError(cfg, activeNames, providerByName, time.Now()); ferr != nil {
			return nil, autoTarget, ferr
		}

		return nil, autoTarget, fmt.Errorf("no verified available model across active providers %v for auto routing; test models in Providers first", activeNames)
	}

	cleanModel := adapter.NormalizeModel(targetModel)
	candidates := r.findCandidatesForModel(cfg, targetModel, cleanModel, noFallback)
	if len(candidates) > 0 {
		candidates = r.applyPolicyToCandidatesWithLead(cfg, candidates, targetModel, affinityKey, opts.leadAffinityKey)
		candidates = r.orderProvidersByCapabilities(candidates, targetModel, opts)
		candidates = r.deprioritizeCooledDown(candidates, targetModel)
		return candidates, targetModel, nil
	}
	if !noFallback && cfg.IsAutoFallbackEnabled() {
		for _, sibling := range equivalentOfficialSiblingModels(cleanModel) {
			sibCands := r.findCandidatesForModel(cfg, sibling, sibling, false)
			if len(sibCands) > 0 {
				sibCands = r.applyPolicyToCandidatesWithLead(cfg, sibCands, sibling, affinityKey, opts.leadAffinityKey)
				sibCands = r.orderProvidersByCapabilities(sibCands, sibling, opts)
				sibCands = r.deprioritizeCooledDown(sibCands, sibling)
				return sibCands, sibling, nil
			}
		}
	}

	if noFallback || !cfg.IsAutoFallbackEnabled() {
		return nil, targetModel, fmt.Errorf("no active provider in %v supports model [%s]", activeNames, targetModel)
	}

	cheapFallback := cfg.EffectiveFallbackModel()
	var deferredCheapCands []config.ProviderConfig
	var deferredFrozenCheapCands []config.ProviderConfig
	now := time.Now()

	if cheapFallback != "" && targetModel != cheapFallback && cleanModel != adapter.NormalizeModel(cheapFallback) {
		fbCandidates := r.findCandidatesForModel(cfg, cheapFallback, adapter.NormalizeModel(cheapFallback), false)
		if len(fbCandidates) > 0 {
			fbCandidates = r.applyPolicyToCandidatesWithLead(cfg, fbCandidates, cheapFallback, affinityKey, opts.leadAffinityKey)
			fbCandidates = r.orderProvidersByCapabilities(fbCandidates, cheapFallback, opts)
			fbCandidates = r.deprioritizeCooledDown(fbCandidates, cheapFallback)
			if r.pool != nil && r.pool.frozenRemaining(fbCandidates[0].Name, now) > 0 {
				// All cheap-fallback providers are frozen; let the auto pool try
				// unfrozen providers before falling back to this frozen list.
				deferredFrozenCheapCands = fbCandidates
			} else if !opts.wantWebSearch || supportsNativeWebSearch(fbCandidates[0], cheapFallback) {
				log.Printf("[Router] unavailable model=%s, falling back to model=%s provider=%s", targetModel, cheapFallback, fbCandidates[0].Name)
				return fbCandidates, cheapFallback, nil
			} else {
				deferredCheapCands = fbCandidates
			}
		}
	}

	// Honor sticky session affinity before re-ranking the auto pool on unknown-model
	// fallback so multi-turn conversations stay on the working fallback provider/model
	// and preserve upstream prompt caches instead of repeatedly re-probing rank #1.
	if ordered, stickyModel, ok := r.tryResolveAutoPoolAffinity(cfg, activeNames, providerByName, cheapFallback, affinityKey, opts); ok {
		if len(deferredCheapCands) == 0 || supportsNativeWebSearch(ordered[0], stickyModel) {
			log.Printf("[Router] unknown model=%s, sticky auto-fallback hit provider=%s model=%s", targetModel, ordered[0].Name, stickyModel)
			return ordered, stickyModel, nil
		}
	}

	// Delegate unknown-model fallback to the live auto pool across active providers
	// rather than assuming a hardcoded vendor model exists.
	if ordered, poolModel := r.selectAutoPoolCandidatesForOptions(cfg, activeNames, providerByName, cheapFallback, opts); len(ordered) > 0 {
		if len(deferredCheapCands) == 0 || supportsNativeWebSearch(ordered[0], poolModel) {
			log.Printf("[Router] unknown model=%s, falling back via auto pool to provider=%s model=%s", targetModel, ordered[0].Name, poolModel)
			return ordered, poolModel, nil
		}
	}

	if len(deferredCheapCands) > 0 {
		log.Printf("[Router] unavailable model=%s, falling back to model=%s provider=%s", targetModel, cheapFallback, deferredCheapCands[0].Name)
		return deferredCheapCands, cheapFallback, nil
	}

	var firstFrozenProv *config.ProviderConfig
	var firstFrozenModel string
	for _, name := range activeNames {
		if firstProv, ok := providerByName[name]; ok && !providerMissingRequiredCredentials(firstProv) {
			if fallbackModel, okM := r.getCheapFallbackAvailableModel(cfg, firstProv); okM {
				if r.pool != nil && r.pool.frozenRemaining(firstProv.Name, now) > 0 {
					if firstFrozenProv == nil {
						cp := firstProv
						firstFrozenProv = &cp
						firstFrozenModel = fallbackModel
					}
					continue
				}
				log.Printf("[Router] unknown model=%s, falling back to provider=%s model=%s", targetModel, firstProv.Name, fallbackModel)
				return []config.ProviderConfig{firstProv}, fallbackModel, nil
			}
		}
	}

	if len(deferredFrozenCheapCands) > 0 {
		return deferredFrozenCheapCands, cheapFallback, nil
	}
	if firstFrozenProv != nil {
		return []config.ProviderConfig{*firstFrozenProv}, firstFrozenModel, nil
	}

	return nil, targetModel, fmt.Errorf("no active provider in %v supports model [%s] or all models are disabled", activeNames, targetModel)
}

func (r *Router) ResolveRoute(targetModel string, noFallback bool) ([]config.ProviderConfig, error) {
	cands, _, err := r.ResolveRouteWithAffinityKey(targetModel, noFallback, "")
	return cands, err
}

var http429Regex = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?|err(?:or)?)\s*[:=]?\s*429\b|\b429\s+too\s+many\s+requests\b`)

func isQuotaExhausted(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	return http429Regex.MatchString(msg) ||
		strings.Contains(lower, "too many requests") ||
		strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "resource exhausted") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "quota")
}

// RateLimitFrozenError is returned when every eligible candidate provider is
// frozen after repeated 429s / quota exhaustion. RetryAfter tells the client
// the soonest moment any frozen candidate resumes.
type RateLimitFrozenError struct {
	Providers     []string
	RetryAfter    time.Duration
	LocalFastFail bool
}

func (e *RateLimitFrozenError) Error() string {
	secs := int(e.RetryAfter.Round(time.Second).Seconds())
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("HTTP 429: rate limit freeze active for provider(s) %s; retry after %ds", strings.Join(e.Providers, ", "), secs)
}

// RetryAfterDuration lets the HTTP layer emit a Retry-After header.
func (e *RateLimitFrozenError) RetryAfterDuration() time.Duration { return e.RetryAfter }

// IsRateLimitFrozen identifies freeze errors for telemetry classification.
func (e *RateLimitFrozenError) IsRateLimitFrozen() bool { return true }

// IsLocalFrozenFastFail reports whether this error was rejected locally without
// making any upstream network call (so telemetry skips inflating upstream 429s).
func (e *RateLimitFrozenError) IsLocalFrozenFastFail() bool { return e.LocalFastFail }

func isFreezeBypassClient(client string) bool {
	return isExplicitDiagnosticProbeClient(client) || strings.EqualFold(strings.TrimSpace(client), "playground")
}

// autoPoolAllFrozenError checks whether the auto pool came back empty solely
// because every active credentialed provider with verified chat models is
// currently frozen. If so, it returns a local RateLimitFrozenError with the
// soonest resume time instead of a misleading "no verified available model".
func (r *Router) autoPoolAllFrozenError(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, now time.Time) *RateLimitFrozenError {
	if r == nil || r.pool == nil || cfg == nil {
		return nil
	}
	var frozenNames []string
	var minRem time.Duration
	for _, name := range activeNames {
		p, ok := providerByName[name]
		if !ok || providerMissingRequiredCredentials(p) || adapter.IsMediaOnlyProviderType(p.Type) {
			continue
		}
		hasVerified := false
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed != "" && isChatCapableModelName(trimmed) && isModelVerifiedAvailableOnProvider(p, m, trimmed) {
				hasVerified = true
				break
			}
		}
		if !hasVerified {
			continue
		}
		rem := r.pool.frozenRemaining(p.Name, now)
		if rem <= 0 {
			// At least one verified provider is not frozen.
			return nil
		}
		frozenNames = append(frozenNames, p.Name)
		if minRem == 0 || rem < minRem {
			minRem = rem
		}
	}
	if len(frozenNames) == 0 {
		return nil
	}
	sort.Strings(frozenNames)
	return &RateLimitFrozenError{
		Providers:     frozenNames,
		RetryAfter:    minRem,
		LocalFastFail: true,
	}
}

// markExecFailure records an upstream failure and feeds the 24h provider freeze
// ladder. Within one client request, counted429 deduplicates retries unless
// forceEscalate is set (used when an in-provider alt model also 429s, proving
// provider-wide exhaustion).
func (r *Router) markExecFailure(cand config.ProviderConfig, modelName string, err error, wantTools bool, counted429 map[string]bool, forceEscalate bool) {
	if isToolRejectionError(err, wantTools) {
		if isHardToolUnsupportedError(err) {
			r.pool.benchToolImmediately(cand.Name, modelName)
		} else {
			r.pool.noteToolRejection(cand.Name, modelName)
		}
		return
	}
	r.pool.markProviderFailure(cand, modelName, err)
	if isQuotaExhausted(err) || isPaymentOrAccountQuotaError(err) {
		key := strings.ToLower(strings.TrimSpace(cand.Name))
		if counted429 != nil && (!counted429[key] || forceEscalate) {
			counted429[key] = true
			if out := r.pool.noteProviderRateLimit(cand, err, forceEscalate); out.Froze {
				log.Printf("[Router] provider=%s frozen reason=%s level=%d duration=%s", cand.Name, out.Reason, out.Level, out.Duration.Round(time.Second))
			}
		}
	}
}

// filterFrozenCandidates drops frozen providers from an execution candidate
// list. Only interactive Playground and explicit diagnostic probes bypass the
// freeze; normal agent traffic (including provider/model pins) is protected so
// retry loops cannot bypass the circuit breaker.
func (r *Router) filterFrozenCandidates(cands []resolvedCandidate, req model.CodexRequest) ([]resolvedCandidate, error) {
	if r.pool == nil || len(cands) == 0 || isFreezeBypassClient(req.Client) {
		return cands, nil
	}
	now := time.Now()
	out := make([]resolvedCandidate, 0, len(cands))
	seenFrozen := make(map[string]bool)
	var frozenNames []string
	var minRem time.Duration
	for _, c := range cands {
		if rem := r.pool.frozenRemaining(c.Provider.Name, now); rem > 0 {
			lower := strings.ToLower(strings.TrimSpace(c.Provider.Name))
			if !seenFrozen[lower] {
				seenFrozen[lower] = true
				frozenNames = append(frozenNames, c.Provider.Name)
			}
			if minRem == 0 || rem < minRem {
				minRem = rem
			}
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, &RateLimitFrozenError{Providers: frozenNames, RetryAfter: minRem, LocalFastFail: true}
	}
	return out, nil
}

// FrozenProviderStatus is the API view of one frozen provider.
type FrozenProviderStatus struct {
	Provider    string `json:"provider"`
	Label       string `json:"label,omitempty"`
	RemainingMs int64  `json:"remaining_ms"`
	UntilUnixMs int64  `json:"until_unix_ms"`
	Reason      string `json:"reason"`
	Level       int    `json:"level"`
}

// FrozenProviders lists active configured providers currently frozen by 429s / quota exhaustion.
func (r *Router) FrozenProviders() []FrozenProviderStatus {
	if r == nil || r.pool == nil {
		return nil
	}
	cfg := r.getConfig()
	activeSet := make(map[string]bool)
	byLower := make(map[string]config.ProviderConfig)
	if cfg != nil {
		for _, name := range effectiveActiveNames(cfg) {
			activeSet[strings.ToLower(strings.TrimSpace(name))] = true
		}
		for _, p := range cfg.Providers {
			byLower[strings.ToLower(strings.TrimSpace(p.Name))] = p
		}
	}
	var out []FrozenProviderStatus
	for _, fp := range r.pool.frozenProviders(time.Now()) {
		if cfg != nil {
			if !activeSet[fp.Name] {
				continue
			}
		}
		name := fp.Name
		label := ""
		if p, ok := byLower[fp.Name]; ok {
			name = p.Name
			label = p.Label
		}
		out = append(out, FrozenProviderStatus{
			Provider:    name,
			Label:       label,
			RemainingMs: fp.Remaining.Milliseconds(),
			UntilUnixMs: fp.Until.UnixMilli(),
			Reason:      fp.Reason,
			Level:       fp.Level,
		})
	}
	return out
}

// FrozenRemainingMs returns the active freeze remainder in ms for a provider (0 if unfrozen).
func (r *Router) FrozenRemainingMs(providerName string) int64 {
	if r == nil || r.pool == nil {
		return 0
	}
	return r.pool.frozenRemaining(providerName, time.Now()).Milliseconds()
}

// UnfreezeProvider manually lifts a provider's rate-limit freeze and cooldowns.
func (r *Router) UnfreezeProvider(providerName string) bool {
	if r == nil || r.pool == nil {
		return false
	}
	return r.pool.unfreezeProvider(providerName)
}

// UnfreezeAllProviders lifts every active provider freeze and resets 24h counters.
func (r *Router) UnfreezeAllProviders() int {
	if r == nil || r.pool == nil {
		return 0
	}
	return r.pool.unfreezeAllProviders()
}

func isNonRetryableClientError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "blocked prompt") ||
		strings.Contains(msg, "content_filter") ||
		strings.Contains(msg, "context_length") ||
		strings.Contains(msg, "exceeds the maximum") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "token count exceeds")
}

func (r *Router) getInProviderFallbackModel(cand config.ProviderConfig, currentModel string, verifiedOnly bool) string {
	cleanCurrent := adapter.NormalizeModel(currentModel)
	var flashCandidate string
	var hydrogenCandidate string
	var otherCandidate string

	for _, m := range cand.Models {
		cleanM := adapter.NormalizeModel(m)
		if cleanM == cleanCurrent {
			continue
		}
		if verifiedOnly {
			if !isChatCapableModelName(m) || !isModelVerifiedAvailableOnProvider(cand, m, cleanM) {
				continue
			}
		} else if isModelDisabledOnProvider(cand, m, cleanM) {
			continue
		}
		if strings.Contains(cleanM, "flash") {
			if flashCandidate == "" {
				flashCandidate = m
			}
		} else if strings.Contains(cleanM, "hydrogen") {
			if hydrogenCandidate == "" {
				hydrogenCandidate = m
			}
		} else if otherCandidate == "" {
			otherCandidate = m
		}
	}

	// Step down to hydrogen first from higher tiers, then to flash when hydrogen is rate-limited.
	if !strings.Contains(cleanCurrent, "hydrogen") && hydrogenCandidate != "" {
		return hydrogenCandidate
	}
	if flashCandidate != "" {
		return flashCandidate
	}
	if hydrogenCandidate != "" {
		return hydrogenCandidate
	}
	return otherCandidate
}

// getCheapFallbackAvailableModel returns the lightest enabled chat model on cand, or ("", false) if none are available.
func (r *Router) getCheapFallbackAvailableModel(cfg *config.Config, cand config.ProviderConfig) (string, bool) {
	if adapter.IsMediaOnlyProviderType(cand.Type) {
		return "", false
	}
	preferredTarget := ""
	if cfg != nil {
		preferredTarget = cfg.EffectiveFallbackModel()
	}
	defProv, defModel := splitExplicitProviderModel(cfg, preferredTarget)
	if defModel != "" && (defProv == "" || cand.Name == defProv) && isChatCapableModelName(defModel) {
		for _, m := range cand.Models {
			if (m == defModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(defModel)) && isChatCapableModelName(m) && !isModelDisabledOnProvider(cand, m, defModel) {
				return m, true
			}
		}
	}
	for _, m := range cand.Models {
		if !isChatCapableModelName(m) || isModelDisabledOnProvider(cand, m) {
			continue
		}
		lower := strings.ToLower(m)
		if strings.Contains(lower, "flash") || strings.Contains(lower, "free") || strings.Contains(lower, "mini") {
			return m, true
		}
	}
	for i := len(cand.Models) - 1; i >= 0; i-- {
		m := cand.Models[i]
		if isChatCapableModelName(m) && !isModelDisabledOnProvider(cand, m) {
			return m, true
		}
	}
	if len(cand.Models) == 0 && preferredTarget != "" && isChatCapableModelName(preferredTarget) && !isModelDisabledOnProvider(cand, preferredTarget) {
		return preferredTarget, true
	}
	return "", false
}

func (r *Router) getCheapFallbackModel(cfg *config.Config, cand config.ProviderConfig) string {
	if m, ok := r.getCheapFallbackAvailableModel(cfg, cand); ok {
		return m
	}
	if cfg != nil {
		if preferred := cfg.EffectiveFallbackModel(); preferred != "" {
			return preferred
		}
	}
	if len(cand.Models) > 0 {
		return cand.Models[0]
	}
	return ""
}

func isEmptyModelResult(res *model.ModelResult) bool {
	return res == nil || (strings.TrimSpace(res.Text) == "" && strings.TrimSpace(res.ReasoningText) == "" && len(res.ToolCalls) == 0)
}

func (r *Router) mapToSupportedModel(cfg *config.Config, cand config.ProviderConfig, targetModel string) string {
	if strings.EqualFold(targetModel, "auto") || targetModel == "" {
		return r.getCheapFallbackModel(cfg, cand)
	}
	cleanModel := adapter.NormalizeModel(targetModel)
	for _, m := range cand.Models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		if (trimmed == targetModel || adapter.NormalizeModel(trimmed) == cleanModel) && !isModelDisabledOnProvider(cand, m, trimmed, targetModel, cleanModel) {
			return trimmed
		}
	}
	if len(cand.Models) > 0 {
		return r.getCheapFallbackModel(cfg, cand)
	}
	lowerName := strings.ToLower(cand.Name)
	if cand.Type == "gcp_vertex_ai" || lowerName == "gcp" || strings.HasPrefix(lowerName, "gcp-") {
		if (strings.Contains(cleanModel, "gemini-4") || cleanModel == "gemini-3.8-flash") && !isModelDisabledOnProvider(cand, targetModel, cleanModel) {
			return targetModel
		}
		return r.getCheapFallbackModel(cfg, cand)
	} else if cand.Type == "google_ai_studio" || lowerName == "aistudio" || strings.HasPrefix(lowerName, "aistudio-") {
		if (strings.Contains(cleanModel, "gemini-2.5") || strings.Contains(cleanModel, "gemini-3")) && !isModelDisabledOnProvider(cand, targetModel, cleanModel) {
			return targetModel
		}
		return r.getCheapFallbackModel(cfg, cand)
	}
	return r.getCheapFallbackModel(cfg, cand)
}

// getVerifiedFallbackAvailableModel returns the preferred verified chat model on cand,
// or ("", false) if cand has no verified available chat models.
func (r *Router) getVerifiedFallbackAvailableModel(cfg *config.Config, cand config.ProviderConfig) (string, bool) {
	if adapter.IsMediaOnlyProviderType(cand.Type) {
		return "", false
	}
	preferredTarget := ""
	if cfg != nil {
		preferredTarget = cfg.EffectiveFallbackModel()
	}
	defProv, defModel := splitExplicitProviderModel(cfg, preferredTarget)
	if defModel != "" && (defProv == "" || cand.Name == defProv) {
		for _, m := range cand.Models {
			if (m == defModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(defModel)) && isChatCapableModelName(m) && isModelVerifiedAvailableOnProvider(cand, m, defModel) {
				return m, true
			}
		}
	}
	for _, m := range cand.Models {
		if !isChatCapableModelName(m) || !isModelVerifiedAvailableOnProvider(cand, m) {
			continue
		}
		lower := strings.ToLower(m)
		if strings.Contains(lower, "flash") || strings.Contains(lower, "free") || strings.Contains(lower, "mini") {
			return m, true
		}
	}
	for i := len(cand.Models) - 1; i >= 0; i-- {
		m := cand.Models[i]
		if isChatCapableModelName(m) && isModelVerifiedAvailableOnProvider(cand, m) {
			return m, true
		}
	}
	return "", false
}

func (r *Router) getFallbackCandidates(cfg *config.Config, tried map[string]bool, verifiedOnly bool) []config.ProviderConfig {
	var remaining []config.ProviderConfig
	for _, provName := range effectiveActiveNames(cfg) {
		if tried[provName] {
			continue
		}
		for _, p := range cfg.Providers {
			if p.Name == provName {
				if providerMissingRequiredCredentials(p) || r.pool.frozenRemaining(p.Name, time.Now()) > 0 {
					break
				}
				if verifiedOnly {
					if _, ok := r.getVerifiedFallbackAvailableModel(cfg, p); ok {
						remaining = append(remaining, p)
					}
				} else if _, ok := r.getCheapFallbackAvailableModel(cfg, p); ok {
					remaining = append(remaining, p)
				}
				break
			}
		}
	}
	return remaining
}

func (r *Router) getFallbackCandidatesForOptions(cfg *config.Config, tried map[string]bool, verifiedOnly bool, opts routeOptions) []resolvedCandidate {
	raw := r.getFallbackCandidates(cfg, tried, verifiedOnly)
	if len(raw) == 0 {
		return nil
	}
	now := time.Now()
	preferredTarget := ""
	if cfg != nil {
		preferredTarget = cfg.EffectiveFallbackModel()
	}
	defProv, defModel := splitExplicitProviderModel(cfg, preferredTarget)
	if strings.EqualFold(defModel, "auto") {
		defModel = ""
	}
	isDefaultModel := func(provName, m string) bool {
		return defModel != "" && strings.EqualFold(m, defModel) && (defProv == "" || provName == defProv)
	}
	type scoredFallback struct {
		rc          resolvedCandidate
		cooldown    time.Duration
		score       float64
		hasVerified bool
		visionOK    bool
		webSearchOK bool
		toolBenched bool
	}
	items := make([]scoredFallback, 0, len(raw))
	for _, p := range raw {
		var modelName string
		var score float64
		hasVerified := false
		// Prefer latency/reliability-ranked verified models on this provider first
		// so cross-provider failover picks a fast healthy model rather than blindly
		// selecting the last untested/slow entry in p.Models.
		if ranked := r.rankPoolChoicesForOptions(cfg, []string{p.Name}, map[string]config.ProviderConfig{p.Name: p}, preferredTarget, opts); len(ranked) > 0 {
			modelName = ranked[0].Model
			score = ranked[0].Score
			hasVerified = true
		} else if verifiedOnly {
			var ok bool
			modelName, ok = r.getVerifiedFallbackAvailableModel(cfg, p)
			if !ok {
				continue
			}
			hasVerified = true
			score = r.pool.scoreMember(p, modelName, r.estimateProviderLatency(p, modelName), isDefaultModel(p.Name, modelName))
		} else {
			modelName = r.getCheapFallbackModel(cfg, p)
			score = r.pool.scoreMember(p, modelName, r.estimateProviderLatency(p, modelName), isDefaultModel(p.Name, modelName))
		}
		if opts.wantWebSearch && !supportsNativeWebSearch(p, modelName) {
			for _, m := range p.Models {
				if !supportsNativeWebSearch(p, m) || !isChatCapableModelName(m) {
					continue
				}
				if verifiedOnly {
					if !isModelVerifiedAvailableOnProvider(p, m) {
						continue
					}
				} else if isModelDisabledOnProvider(p, m) {
					continue
				}
				modelName = m
				hasVerified = isModelVerifiedAvailableOnProvider(p, m)
				score = r.pool.scoreMember(p, modelName, r.estimateProviderLatency(p, modelName), isDefaultModel(p.Name, modelName))
				break
			}
		}
		items = append(items, scoredFallback{
			rc:          resolvedCandidate{Provider: p, Model: modelName, FromRoute: false},
			cooldown:    r.pool.cooldownRemaining(p.Name, modelName, now),
			score:       score,
			hasVerified: hasVerified,
			visionOK:    !opts.wantVision || config.InferModelSupportsVision(modelName),
			webSearchOK: opts.wantWebSearch && supportsNativeWebSearch(p, modelName),
			toolBenched: opts.wantTools && r.pool.isToolBenched(p.Name, modelName, now),
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if (items[i].cooldown == 0) != (items[j].cooldown == 0) {
			return items[i].cooldown == 0
		}
		if opts.wantVision && items[i].visionOK != items[j].visionOK {
			return items[i].visionOK
		}
		if opts.wantTools && items[i].toolBenched != items[j].toolBenched {
			return !items[i].toolBenched
		}
		if opts.wantWebSearch && items[i].webSearchOK != items[j].webSearchOK {
			return items[i].webSearchOK
		}
		if items[i].cooldown > 0 && items[j].cooldown > 0 && items[i].cooldown != items[j].cooldown {
			return items[i].cooldown < items[j].cooldown
		}
		if items[i].hasVerified != items[j].hasVerified {
			return items[i].hasVerified
		}
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return false
	})
	out := make([]resolvedCandidate, 0, len(items))
	for _, item := range items {
		out = append(out, item.rc)
	}
	return out
}

func collectRedactSecrets(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	secrets := make([]string, 0, len(cfg.Providers)*2+1)
	if cfg.APIKey != "" {
		secrets = append(secrets, cfg.APIKey)
	}
	for _, p := range cfg.Providers {
		if p.APIKey != "" {
			secrets = append(secrets, p.APIKey)
			if esc := url.QueryEscape(p.APIKey); esc != p.APIKey {
				secrets = append(secrets, esc)
			}
		}
		if strings.TrimSpace(p.CredentialsJSON) != "" {
			var creds struct {
				PrivateKey   string `json:"private_key"`
				RefreshToken string `json:"refresh_token"`
				ClientSecret string `json:"client_secret"`
			}
			if json.Unmarshal([]byte(p.CredentialsJSON), &creds) == nil {
				if creds.PrivateKey != "" {
					secrets = append(secrets, creds.PrivateKey)
				}
				if creds.RefreshToken != "" {
					secrets = append(secrets, creds.RefreshToken)
				}
				if creds.ClientSecret != "" {
					secrets = append(secrets, creds.ClientSecret)
				}
			}
		}
	}
	return secrets
}

func splitExplicitProviderModel(cfg *config.Config, targetModel string) (string, string) {
	if cfg == nil || !strings.Contains(targetModel, "/") {
		return "", targetModel
	}
	idx := strings.IndexByte(targetModel, '/')
	if idx <= 0 || idx >= len(targetModel)-1 {
		return "", targetModel
	}
	prefix := strings.TrimSpace(targetModel[:idx])
	rest := strings.TrimSpace(targetModel[idx+1:])
	if prefix == "" || rest == "" {
		return "", targetModel
	}
	var matched *config.ProviderConfig
	for i := range cfg.Providers {
		if strings.EqualFold(strings.TrimSpace(cfg.Providers[i].Name), prefix) {
			matched = &cfg.Providers[i]
			break
		}
	}
	if matched == nil {
		return "", targetModel
	}
	if strings.EqualFold(rest, "auto") {
		return matched.Name, rest
	}
	if ok, _ := providerExplicitlyOrImplicitlySupports(*matched, rest, adapter.NormalizeModel(rest)); ok {
		return matched.Name, rest
	}
	// Do not hijack vendor-prefixed model IDs (e.g. "deepseek/deepseek-v4.1-flash")
	// when a provider shares the vendor prefix but lacks the stripped model and another
	// provider explicitly declares the full literal ID.
	trimmedTarget := strings.TrimSpace(targetModel)
	for _, p := range cfg.Providers {
		for _, m := range p.Models {
			if strings.EqualFold(strings.TrimSpace(m), trimmedTarget) {
				return "", targetModel
			}
		}
	}
	return matched.Name, rest
}

func summarizeAttemptError(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 200 {
		return s[:197] + "..."
	}
	return s
}

func classifyAttemptOutcome(err error) string {
	if err == nil {
		return "ok"
	}
	if isQuotaExhausted(err) {
		return "rate_limited"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "http 401") || strings.Contains(msg, "http 402") || strings.Contains(msg, "http 403") || strings.Contains(msg, "invalid_api_key") || strings.Contains(msg, "unauthorized"):
		return "auth_error"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded"):
		return "timeout"
	default:
		return "error"
	}
}

func appendAttempt(attempts []model.AttemptRecord, provider, modelName, outcome string, statusCode int, dur time.Duration, err error) []model.AttemptRecord {
	return append(attempts, model.AttemptRecord{
		Ordinal:      len(attempts) + 1,
		Provider:     provider,
		Model:        modelName,
		Outcome:      outcome,
		StatusCode:   statusCode,
		DurationMs:   dur.Milliseconds(),
		ErrorSummary: summarizeAttemptError(err),
	})
}

func applyToolCallRescue(res *model.ModelResult, tools []model.OpenAITool) (rescued bool, deadTurn bool) {
	if res == nil || len(tools) == 0 || len(res.ToolCalls) > 0 || strings.TrimSpace(res.Text) == "" {
		return false, false
	}
	out := adapter.RescueInlineToolCalls(res.Text, tools)
	if len(out.Calls) > 0 {
		res.Text = out.CleanText
		res.ToolCalls = out.Calls
		res.FinishReason = "tool_calls"
		return true, false
	}
	return false, out.Detected
}

// finalRecordTracker ensures exactly one request log row per user request:
// intermediate failover failures only feed provider health, and the final
// outcome (success row, or the last failure via recordFinal) is the sole
// row written, carrying the full attempts detail.
type finalRecordTracker struct {
	r       *Router
	pending *metrics.RecordOptions
}

func (t *finalRecordTracker) noteFailure(opt metrics.RecordOptions, feedHealth bool) {
	if feedHealth && t.r.metrics != nil {
		healthOnly := opt
		healthOnly.SuppressLog = true
		healthOnly.Attempts = nil
		t.r.metrics.RecordWithOptions(healthOnly)
	}
	cp := opt
	cp.Attempts = nil
	t.pending = &cp
}

// noteUnusableSuccess stashes an empty/dead-tool-call result as the pending
// final failure without feeding health (the upstream call itself succeeded).
func (t *finalRecordTracker) noteUnusableSuccess(client, reqModel, provider, modelName string, dur time.Duration, err error) {
	t.noteFailure(metrics.RecordOptions{
		Client: client, RequestedModel: reqModel, Provider: provider, Model: modelName,
		Duration: dur, StatusCode: http.StatusOK, Err: err,
	}, false)
}

func (t *finalRecordTracker) recordFinal(attempts []model.AttemptRecord) {
	if t.pending == nil {
		return
	}
	opt := *t.pending
	t.pending = nil
	if t.r.metrics == nil {
		return
	}
	opt.Attempts = attempts
	// Health was either already fed when the attempt failed (feedHealth=true)
	// or intentionally skipped for an unusable HTTP 200 (feedHealth=false).
	opt.SuppressHealth = true
	t.r.metrics.RecordWithOptions(opt)
}

func (t *finalRecordTracker) clear() { t.pending = nil }

// frozenErrorIfQuotaFrozen converts a final quota/payment failure into a
// RateLimitFrozenError only when EVERY tried provider is currently frozen,
// so the client receives an honest Retry-After (soonest resume time) instead
// of a false long backoff while an unfrozen sibling could still recover.
func (r *Router) frozenErrorIfQuotaFrozen(lastErr error, tried map[string]bool) error {
	if lastErr == nil || (!isQuotaExhausted(lastErr) && !isPaymentOrAccountQuotaError(lastErr)) || r.pool == nil || len(tried) == 0 {
		return nil
	}
	now := time.Now()
	var names []string
	var minRem time.Duration
	for name := range tried {
		rem := r.pool.frozenRemaining(name, now)
		if rem <= 0 {
			return nil
		}
		names = append(names, name)
		if minRem == 0 || rem < minRem {
			minRem = rem
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return &RateLimitFrozenError{Providers: names, RetryAfter: minRem, LocalFastFail: false}
}

func (r *Router) ExecuteWithRouting(ctx context.Context, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	cfg := r.getConfig()
	originalRequestedModel := targetModel
	hasEnabledRoute := false
	if route, ok := cfg.FindRoute(targetModel); ok && route.IsEnabled() {
		hasEnabledRoute = true
	}
	if req.TargetProvider == "" && !hasEnabledRoute {
		if explicitProv, explicitModel := splitExplicitProviderModel(cfg, targetModel); explicitProv != "" {
			req.TargetProvider = explicitProv
			targetModel = explicitModel
		}
	}
	affinityKey, leadAffinityKey := computeAffinityKeys(req)
	opts := routeOptions{
		wantWebSearch:   requestHasWebSearch(req),
		wantTools:       requestHasTools(req),
		wantVision:      requestHasVisionMedia(req),
		leadAffinityKey: leadAffinityKey,
	}
	var candidates []resolvedCandidate
	var fromRoute bool
	var err error
	if req.TargetProvider != "" {
		actualTargetModel := targetModel
		isProbe := isExplicitDiagnosticProbeClient(req.Client)
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.Name, req.TargetProvider) {
				if !isProbe && !cfg.IsProviderNameActive(p.Name) {
					return nil, fmt.Errorf("target provider [%s] is disabled", p.Name)
				}
				if actualTargetModel == "" || strings.EqualFold(actualTargetModel, "auto") {
					var ok bool
					actualTargetModel, ok = r.getCheapFallbackAvailableModel(cfg, p)
					if !ok {
						if isProbe {
							actualTargetModel = r.getCheapFallbackModel(cfg, p)
						} else {
							return nil, fmt.Errorf("target provider [%s] has no available models", p.Name)
						}
					}
				} else if !isProbe && isModelDisabledOnProvider(p, actualTargetModel, adapter.NormalizeModel(actualTargetModel)) {
					return nil, fmt.Errorf("model [%s] is disabled on provider [%s]", actualTargetModel, p.Name)
				}
				candidates = []resolvedCandidate{{Provider: p, Model: actualTargetModel, FromRoute: false}}
				break
			}
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("target provider [%s] not found", req.TargetProvider)
		}
	} else {
		candidates, fromRoute, err = r.resolveExecutionCandidatesForOptions(cfg, targetModel, req.NoFallback, affinityKey, opts)
		if err != nil {
			return nil, err
		}
	}

	redactSecrets := collectRedactSecrets(cfg)
	counted429 := make(map[string]bool)
	tried := make(map[string]bool)
	var attempts []model.AttemptRecord
	var lastErr error

	candidates, err = r.filterFrozenCandidates(candidates, req)
	if err != nil {
		var ferr *RateLimitFrozenError
		canCrossFallback := errors.As(err, &ferr) && !fromRoute && !req.NoFallback && cfg.IsAutoFallbackEnabled() && req.TargetProvider == "" && ctx.Err() == nil
		if canCrossFallback {
			for _, name := range ferr.Providers {
				tried[name] = true
			}
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			if len(r.getFallbackCandidatesForOptions(cfg, tried, verifiedOnly, opts)) > 0 {
				candidates = nil
				lastErr = ferr
			} else {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	bypassFreeze := isFreezeBypassClient(req.Client)
	tracker := &finalRecordTracker{r: r}
	for attempt, rc := range candidates {
		cand := rc.Provider
		actualTargetModel := rc.Model
		if attempt > 0 && !bypassFreeze && r.pool != nil && r.pool.frozenRemaining(cand.Name, time.Now()) > 0 {
			continue
		}
		tried[cand.Name] = true
		adp, exists := r.adapters[cand.Type]
		if !exists {
			adp = &adapter.OpenAICompatibleAdapter{}
		}

		var actualModel string
		if rc.FromRoute {
			actualModel = actualTargetModel
		} else if req.TargetProvider != "" || req.NoFallback {
			actualModel = actualTargetModel
			for _, m := range cand.Models {
				if m == actualTargetModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(actualTargetModel) {
					actualModel = m
					break
				}
			}
		} else {
			actualModel = r.mapToSupportedModel(cfg, cand, actualTargetModel)
		}
		if actualModel != targetModel {
			log.Printf("[Router] model mapped %s -> %s (provider=%s)", targetModel, actualModel, cand.Name)
		} else if cfg.VerboseLogging {
			log.Printf("[Router] dispatch client=%s model=%s provider=%s affinity=%s", req.Client, actualModel, cand.Name, affinityKey)
		}

		trace.Event(ctx, "upstream.start", map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel})
		adapter.TraceToolHistory(ctx, req)

		startTime := time.Now()
		releaseLease := r.pool.acquireLease(cand, actualModel)
		res, execErr := adp.Execute(ctx, r.client, cand, actualModel, req)
		releaseLease()
		dur := time.Since(startTime)
		execErr = trace.Redact(execErr, redactSecrets...)
		if execErr != nil {
			r.markExecFailure(cand, actualModel, execErr, opts.wantTools, counted429, false)
		}
		fields := map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel, "duration_ms": dur.Milliseconds(), "success": execErr == nil}
		if execErr != nil {
			fields["error"] = execErr.Error()
		}
		trace.Event(ctx, "upstream.end", fields)
		if res != nil {
			for _, tc := range res.ToolCalls {
				trace.Event(ctx, "tool.output", map[string]interface{}{"call_id": tc.ID, "provider": cand.Name})
			}
		}

		if execErr == nil {
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			hasFallback := attempt+1 < len(candidates) || (!fromRoute && cfg.IsAutoFallbackEnabled() && len(r.getFallbackCandidates(cfg, tried, verifiedOnly)) > 0)
			canFailover := hasFallback && req.TargetProvider == "" && !req.NoFallback && ctx.Err() == nil
			if isEmptyModelResult(res) && canFailover {
				lastErr = fmt.Errorf("[%s] returned empty response", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "empty_response", http.StatusOK, dur, nil)
				log.Printf("[Router] empty response from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, actualModel, dur, lastErr)
				continue
			}
			if _, deadTurn := applyToolCallRescue(res, req.Tools); deadTurn && canFailover {
				if opts.wantTools {
					r.pool.noteToolRejection(cand.Name, actualModel)
				}
				lastErr = fmt.Errorf("[%s] returned unparseable inline tool call", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "dead_tool_call", http.StatusOK, dur, nil)
				log.Printf("[Router] unparseable inline tool call from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, actualModel, dur, lastErr)
				continue
			}
			r.pool.markSuccess(cand.Name, actualModel)
			if opts.wantTools {
				r.pool.clearToolRejections(cand.Name, actualModel)
			}
			attempts = appendAttempt(attempts, cand.Name, actualModel, "ok", http.StatusOK, dur, nil)
			res.ProviderUsed = cand.Name
			res.ExecutedModel = actualModel
			res.FailoverUsed = len(attempts) > 1
			r.recordAffinity(affinityKey, cand.Name, actualModel)
			tracker.clear()
			if r.metrics != nil {
				r.metrics.RecordWithOptions(metrics.RecordOptions{
					Client:           req.Client,
					RequestedModel:   originalRequestedModel,
					Provider:         cand.Name,
					Model:            actualModel,
					PromptTokens:     res.InputTokens,
					CompletionTokens: res.OutputTokens,
					CachedTokens:     res.CachedTokens,
					ReasoningTokens:  res.ReasoningTokens,
					Duration:         dur,
					TTFTMs:           0,
					StatusCode:       http.StatusOK,
					Attempts:         attempts,
				})
			}
			return res, nil
		}

		statusCode := metrics.ExtractHTTPStatusCode(execErr)
		attempts = appendAttempt(attempts, cand.Name, actualModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
		tracker.noteFailure(metrics.RecordOptions{
			Client:         req.Client,
			RequestedModel: originalRequestedModel,
			Provider:       cand.Name,
			Model:          actualModel,
			Duration:       dur,
			TTFTMs:         0,
			StatusCode:     statusCode,
			Err:            execErr,
		}, true)
		lastErr = execErr
		if ctx.Err() != nil || req.TargetProvider != "" || req.NoFallback || isNonRetryableClientError(execErr) {
			tracker.recordFinal(attempts)
			if ctx.Err() == nil && !isNonRetryableClientError(execErr) && !bypassFreeze {
				if ferr := r.frozenErrorIfQuotaFrozen(execErr, tried); ferr != nil {
					return nil, ferr
				}
			}
			return nil, execErr
		}

		if !fromRoute && isQuotaExhausted(execErr) && cfg.IsAutoFallbackEnabled() && ctx.Err() == nil {
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			if altModel := r.getInProviderFallbackModel(cand, actualModel, verifiedOnly); altModel != "" && r.pool.frozenRemaining(cand.Name, time.Now()) == 0 {
				log.Printf("[Router] rate limited (429) on provider=%s model=%s, retrying with model=%s", cand.Name, actualModel, altModel)
				startTime2 := time.Now()
				res2, execErr2 := adp.Execute(ctx, r.client, cand, altModel, req)
				dur2 := time.Since(startTime2)
				execErr2 = trace.Redact(execErr2, redactSecrets...)
				if execErr2 == nil {
					r.pool.markSuccess(cand.Name, altModel)
					applyToolCallRescue(res2, req.Tools)
					attempts = appendAttempt(attempts, cand.Name, altModel, "ok", http.StatusOK, dur2, nil)
					res2.ProviderUsed = cand.Name
					res2.ExecutedModel = altModel
					res2.FailoverUsed = len(attempts) > 1
					r.recordAffinity(affinityKey, cand.Name, altModel)
					tracker.clear()
					if r.metrics != nil {
						r.metrics.RecordWithOptions(metrics.RecordOptions{
							Client:           req.Client,
							RequestedModel:   originalRequestedModel,
							Provider:         cand.Name,
							Model:            altModel,
							PromptTokens:     res2.InputTokens,
							CompletionTokens: res2.OutputTokens,
							CachedTokens:     res2.CachedTokens,
							ReasoningTokens:  res2.ReasoningTokens,
							Duration:         dur2,
							TTFTMs:           0,
							StatusCode:       http.StatusOK,
							Attempts:         attempts,
						})
					}
					return res2, nil
				}
				r.markExecFailure(cand, altModel, execErr2, opts.wantTools, counted429, isQuotaExhausted(execErr2))
				statusCode2 := metrics.ExtractHTTPStatusCode(execErr2)
				attempts = appendAttempt(attempts, cand.Name, altModel, classifyAttemptOutcome(execErr2), statusCode2, dur2, execErr2)
				tracker.noteFailure(metrics.RecordOptions{
					Client:         req.Client,
					RequestedModel: originalRequestedModel,
					Provider:       cand.Name,
					Model:          altModel,
					Duration:       dur2,
					TTFTMs:         0,
					StatusCode:     statusCode2,
					Err:            execErr2,
				}, true)
				lastErr = execErr2
				if ctx.Err() != nil || isNonRetryableClientError(execErr2) {
					tracker.recordFinal(attempts)
					return nil, execErr2
				}
			}
		}
	}

	if !fromRoute && !req.NoFallback && cfg.IsAutoFallbackEnabled() && req.TargetProvider == "" && ctx.Err() == nil {
		verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
		fallbackCands := r.getFallbackCandidatesForOptions(cfg, tried, verifiedOnly, opts)
		for fbIdx, fb := range fallbackCands {
			if ctx.Err() != nil {
				break
			}
			cand := fb.Provider
			fallbackModel := fb.Model
			tried[cand.Name] = true
			hasMoreFallback := fbIdx+1 < len(fallbackCands) && ctx.Err() == nil
			log.Printf("[Router] primary candidate failed (%v), failing over to provider=%s model=%s", lastErr, cand.Name, fallbackModel)
			adp, exists := r.adapters[cand.Type]
			if !exists {
				adp = &adapter.OpenAICompatibleAdapter{}
			}
			startTime := time.Now()
			releaseLease := r.pool.acquireLease(cand, fallbackModel)
			res, execErr := adp.Execute(ctx, r.client, cand, fallbackModel, req)
			releaseLease()
			dur := time.Since(startTime)
			execErr = trace.Redact(execErr, redactSecrets...)
			if execErr == nil {
				if isEmptyModelResult(res) && hasMoreFallback {
					lastErr = fmt.Errorf("[%s] returned empty fallback response", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "empty_response", http.StatusOK, dur, nil)
					log.Printf("[Router] empty fallback response from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, fallbackModel, dur, lastErr)
					continue
				}
				if _, deadTurn := applyToolCallRescue(res, req.Tools); deadTurn && hasMoreFallback {
					if opts.wantTools {
						r.pool.noteToolRejection(cand.Name, fallbackModel)
					}
					lastErr = fmt.Errorf("[%s] returned unparseable inline fallback tool call", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "dead_tool_call", http.StatusOK, dur, nil)
					log.Printf("[Router] unparseable inline fallback tool call from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, fallbackModel, dur, lastErr)
					continue
				}
				r.pool.markSuccess(cand.Name, fallbackModel)
				if opts.wantTools {
					r.pool.clearToolRejections(cand.Name, fallbackModel)
				}
				attempts = appendAttempt(attempts, cand.Name, fallbackModel, "ok", http.StatusOK, dur, nil)
				res.ProviderUsed = cand.Name
				res.ExecutedModel = fallbackModel
				res.FailoverUsed = len(attempts) > 1
				r.recordAffinity(affinityKey, cand.Name, fallbackModel)
				tracker.clear()
				if r.metrics != nil {
					r.metrics.RecordWithOptions(metrics.RecordOptions{
						Client:           req.Client,
						RequestedModel:   originalRequestedModel,
						Provider:         cand.Name,
						Model:            fallbackModel,
						PromptTokens:     res.InputTokens,
						CompletionTokens: res.OutputTokens,
						CachedTokens:     res.CachedTokens,
						ReasoningTokens:  res.ReasoningTokens,
						Duration:         dur,
						TTFTMs:           0,
						StatusCode:       http.StatusOK,
						Attempts:         attempts,
					})
				}
				return res, nil
			}
			r.markExecFailure(cand, fallbackModel, execErr, opts.wantTools, counted429, false)
			statusCode := metrics.ExtractHTTPStatusCode(execErr)
			attempts = appendAttempt(attempts, cand.Name, fallbackModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
			tracker.noteFailure(metrics.RecordOptions{
				Client:         req.Client,
				RequestedModel: originalRequestedModel,
				Provider:       cand.Name,
				Model:          fallbackModel,
				Duration:       dur,
				TTFTMs:         0,
				StatusCode:     statusCode,
				Err:            execErr,
			}, true)
			lastErr = execErr
			if ctx.Err() != nil || isNonRetryableClientError(execErr) {
				tracker.recordFinal(attempts)
				return nil, execErr
			}
		}
	}

	tracker.recordFinal(attempts)
	if ferr := r.frozenErrorIfQuotaFrozen(lastErr, tried); ferr != nil {
		return nil, ferr
	}
	return nil, fmt.Errorf("all candidate providers failed: %v", lastErr)
}

func (r *Router) ExecuteStreamWithRouting(ctx context.Context, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	cfg := r.getConfig()
	originalRequestedModel := targetModel
	hasEnabledRoute := false
	if route, ok := cfg.FindRoute(targetModel); ok && route.IsEnabled() {
		hasEnabledRoute = true
	}
	if req.TargetProvider == "" && !hasEnabledRoute {
		if explicitProv, explicitModel := splitExplicitProviderModel(cfg, targetModel); explicitProv != "" {
			req.TargetProvider = explicitProv
			targetModel = explicitModel
		}
	}
	affinityKey, leadAffinityKey := computeAffinityKeys(req)
	opts := routeOptions{
		wantWebSearch:   requestHasWebSearch(req),
		wantTools:       requestHasTools(req),
		wantVision:      requestHasVisionMedia(req),
		leadAffinityKey: leadAffinityKey,
	}
	var candidates []resolvedCandidate
	var fromRoute bool
	var err error
	if req.TargetProvider != "" {
		actualTargetModel := targetModel
		isProbe := isExplicitDiagnosticProbeClient(req.Client)
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.Name, req.TargetProvider) {
				if !isProbe && !cfg.IsProviderNameActive(p.Name) {
					return nil, fmt.Errorf("target provider [%s] is disabled", p.Name)
				}
				if actualTargetModel == "" || strings.EqualFold(actualTargetModel, "auto") {
					var ok bool
					actualTargetModel, ok = r.getCheapFallbackAvailableModel(cfg, p)
					if !ok {
						if isProbe {
							actualTargetModel = r.getCheapFallbackModel(cfg, p)
						} else {
							return nil, fmt.Errorf("target provider [%s] has no available models", p.Name)
						}
					}
				} else if !isProbe && isModelDisabledOnProvider(p, actualTargetModel, adapter.NormalizeModel(actualTargetModel)) {
					return nil, fmt.Errorf("model [%s] is disabled on provider [%s]", actualTargetModel, p.Name)
				}
				candidates = []resolvedCandidate{{Provider: p, Model: actualTargetModel, FromRoute: false}}
				break
			}
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("target provider [%s] not found", req.TargetProvider)
		}
	} else {
		candidates, fromRoute, err = r.resolveExecutionCandidatesForOptions(cfg, targetModel, req.NoFallback, affinityKey, opts)
		if err != nil {
			return nil, err
		}
	}

	redactSecrets := collectRedactSecrets(cfg)
	counted429 := make(map[string]bool)
	tried := make(map[string]bool)
	var attempts []model.AttemptRecord
	var lastErr error

	candidates, err = r.filterFrozenCandidates(candidates, req)
	if err != nil {
		var ferr *RateLimitFrozenError
		canCrossFallback := errors.As(err, &ferr) && !fromRoute && !req.NoFallback && cfg.IsAutoFallbackEnabled() && req.TargetProvider == "" && ctx.Err() == nil
		if canCrossFallback {
			for _, name := range ferr.Providers {
				tried[name] = true
			}
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			if len(r.getFallbackCandidatesForOptions(cfg, tried, verifiedOnly, opts)) > 0 {
				candidates = nil
				lastErr = ferr
			} else {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	bypassFreeze := isFreezeBypassClient(req.Client)
	tracker := &finalRecordTracker{r: r}
	for attempt, rc := range candidates {
		cand := rc.Provider
		actualTargetModel := rc.Model
		if attempt > 0 && !bypassFreeze && r.pool != nil && r.pool.frozenRemaining(cand.Name, time.Now()) > 0 {
			continue
		}
		tried[cand.Name] = true
		adp, exists := r.adapters[cand.Type]
		if !exists {
			adp = &adapter.OpenAICompatibleAdapter{}
		}

		var actualModel string
		if rc.FromRoute {
			actualModel = actualTargetModel
		} else if req.TargetProvider != "" || req.NoFallback {
			actualModel = actualTargetModel
			for _, m := range cand.Models {
				if m == actualTargetModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(actualTargetModel) {
					actualModel = m
					break
				}
			}
		} else {
			actualModel = r.mapToSupportedModel(cfg, cand, actualTargetModel)
		}
		if actualModel != targetModel {
			log.Printf("[Router] stream model mapped %s -> %s (provider=%s)", targetModel, actualModel, cand.Name)
		} else if cfg.VerboseLogging {
			log.Printf("[Router] stream dispatch client=%s model=%s provider=%s affinity=%s", req.Client, actualModel, cand.Name, affinityKey)
		}

		trace.Event(ctx, "upstream.start", map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel})
		adapter.TraceToolHistory(ctx, req)

		startTime := time.Now()
		var ttft time.Duration
		emitted := false
		chunksSent := 0
		verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
		hasFallback := attempt+1 < len(candidates) || (!fromRoute && cfg.IsAutoFallbackEnabled() && len(r.getFallbackCandidates(cfg, tried, verifiedOnly)) > 0)
		canFailover := hasFallback && req.TargetProvider == "" && !req.NoFallback && ctx.Err() == nil
		rescueStream := adapter.NewStreamCommitRescue(req.Tools, canFailover, func(chunk model.StreamChunk) error {
			hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
			if hasPayload {
				if ttft == 0 {
					ttft = time.Since(startTime)
				}
				emitted = true
			}
			chunk.ProviderUsed = cand.Name
			chunk.ExecutedModel = actualModel
			if onChunk != nil {
				return onChunk(chunk)
			}
			return nil
		})
		releaseLease := r.pool.acquireLease(cand, actualModel)
		res, execErr := adp.ExecuteStream(ctx, r.client, cand, actualModel, req, func(chunk model.StreamChunk) error {
			chunksSent++
			chunk.ProviderUsed = cand.Name
			chunk.ExecutedModel = actualModel
			return rescueStream.OnChunk(chunk)
		})
		releaseLease()
		canFailover = canFailover && ctx.Err() == nil
		deadTurn := false
		if execErr == nil {
			var finishErr error
			_, deadTurn, finishErr = rescueStream.Finish(res, canFailover)
			if finishErr != nil {
				execErr = finishErr
			}
		}
		dur := time.Since(startTime)
		execErr = trace.Redact(execErr, redactSecrets...)
		if execErr != nil {
			r.markExecFailure(cand, actualModel, execErr, opts.wantTools, counted429, false)
		}
		fields := map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel, "duration_ms": dur.Milliseconds(), "ttft_ms": ttft.Milliseconds(), "success": execErr == nil}
		if execErr != nil {
			fields["error"] = execErr.Error()
		}
		trace.Event(ctx, "upstream.end", fields)
		if res != nil {
			for _, tc := range res.ToolCalls {
				trace.Event(ctx, "tool.output", map[string]interface{}{"call_id": tc.ID, "provider": cand.Name})
			}
		}

		if execErr == nil {
			if chunksSent == 0 && isEmptyModelResult(res) && canFailover {
				lastErr = fmt.Errorf("[%s] returned empty stream response", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "empty_response", http.StatusOK, dur, nil)
				log.Printf("[Router] empty stream response from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, actualModel, dur, lastErr)
				continue
			}
			if deadTurn && canFailover {
				if opts.wantTools {
					r.pool.noteToolRejection(cand.Name, actualModel)
				}
				lastErr = fmt.Errorf("[%s] returned unparseable inline stream tool call", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "dead_tool_call", http.StatusOK, dur, nil)
				log.Printf("[Router] unparseable inline stream tool call from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, actualModel, dur, lastErr)
				continue
			}
			r.pool.markSuccess(cand.Name, actualModel)
			if opts.wantTools {
				r.pool.clearToolRejections(cand.Name, actualModel)
			}
			attempts = appendAttempt(attempts, cand.Name, actualModel, "ok", http.StatusOK, dur, nil)
			res.ProviderUsed = cand.Name
			res.ExecutedModel = actualModel
			res.FailoverUsed = len(attempts) > 1
			r.recordAffinity(affinityKey, cand.Name, actualModel)
			tracker.clear()
			if r.metrics != nil {
				r.metrics.RecordWithOptions(metrics.RecordOptions{
					Client:           req.Client,
					RequestedModel:   originalRequestedModel,
					Provider:         cand.Name,
					Model:            actualModel,
					PromptTokens:     res.InputTokens,
					CompletionTokens: res.OutputTokens,
					CachedTokens:     res.CachedTokens,
					ReasoningTokens:  res.ReasoningTokens,
					Duration:         dur,
					TTFTMs:           ttft.Milliseconds(),
					StatusCode:       http.StatusOK,
					Attempts:         attempts,
				})
			}
			return res, nil
		}

		statusCode := metrics.ExtractHTTPStatusCode(execErr)
		attempts = appendAttempt(attempts, cand.Name, actualModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
		tracker.noteFailure(metrics.RecordOptions{
			Client:         req.Client,
			RequestedModel: originalRequestedModel,
			Provider:       cand.Name,
			Model:          actualModel,
			Duration:       dur,
			TTFTMs:         ttft.Milliseconds(),
			StatusCode:     statusCode,
			Err:            execErr,
		}, true)
		if emitted || ctx.Err() != nil || req.TargetProvider != "" || req.NoFallback || isNonRetryableClientError(execErr) {
			tracker.recordFinal(attempts)
			if !emitted && ctx.Err() == nil && !isNonRetryableClientError(execErr) && !bypassFreeze {
				if ferr := r.frozenErrorIfQuotaFrozen(execErr, tried); ferr != nil {
					return nil, ferr
				}
			}
			return nil, execErr
		}
		lastErr = execErr

		if !fromRoute && isQuotaExhausted(execErr) && cfg.IsAutoFallbackEnabled() && !emitted && ctx.Err() == nil {
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			if altModel := r.getInProviderFallbackModel(cand, actualModel, verifiedOnly); altModel != "" && r.pool.frozenRemaining(cand.Name, time.Now()) == 0 {
				log.Printf("[Router] stream rate limited (429) on provider=%s model=%s, retrying with model=%s", cand.Name, actualModel, altModel)
				startTime2 := time.Now()
				var ttft2 time.Duration
				hasAfterInProv := attempt+1 < len(candidates) || len(r.getFallbackCandidates(cfg, tried, verifiedOnly)) > 0
				rescueStream2 := adapter.NewStreamCommitRescue(req.Tools, hasAfterInProv, func(chunk model.StreamChunk) error {
					hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
					if hasPayload {
						if ttft2 == 0 {
							ttft2 = time.Since(startTime2)
						}
						emitted = true
					}
					chunk.ProviderUsed = cand.Name
					chunk.ExecutedModel = altModel
					if onChunk != nil {
						return onChunk(chunk)
					}
					return nil
				})
				releaseLease2 := r.pool.acquireLease(cand, altModel)
				res2, execErr2 := adp.ExecuteStream(ctx, r.client, cand, altModel, req, func(chunk model.StreamChunk) error {
					chunk.ProviderUsed = cand.Name
					chunk.ExecutedModel = altModel
					return rescueStream2.OnChunk(chunk)
				})
				releaseLease2()
				if execErr2 == nil {
					if _, _, finishErr := rescueStream2.Finish(res2, false); finishErr != nil {
						execErr2 = finishErr
					}
				}
				dur2 := time.Since(startTime2)
				execErr2 = trace.Redact(execErr2, redactSecrets...)
				if execErr2 == nil {
					r.pool.markSuccess(cand.Name, altModel)
					if opts.wantTools {
						r.pool.clearToolRejections(cand.Name, altModel)
					}
					attempts = appendAttempt(attempts, cand.Name, altModel, "ok", http.StatusOK, dur2, nil)
					res2.ProviderUsed = cand.Name
					res2.ExecutedModel = altModel
					res2.FailoverUsed = len(attempts) > 1
					r.recordAffinity(affinityKey, cand.Name, altModel)
					tracker.clear()
					if r.metrics != nil {
						r.metrics.RecordWithOptions(metrics.RecordOptions{
							Client:           req.Client,
							RequestedModel:   originalRequestedModel,
							Provider:         cand.Name,
							Model:            altModel,
							PromptTokens:     res2.InputTokens,
							CompletionTokens: res2.OutputTokens,
							CachedTokens:     res2.CachedTokens,
							ReasoningTokens:  res2.ReasoningTokens,
							Duration:         dur2,
							TTFTMs:           ttft2.Milliseconds(),
							StatusCode:       http.StatusOK,
							Attempts:         attempts,
						})
					}
					return res2, nil
				}
				r.markExecFailure(cand, altModel, execErr2, opts.wantTools, counted429, isQuotaExhausted(execErr2))
				statusCode2 := metrics.ExtractHTTPStatusCode(execErr2)
				attempts = appendAttempt(attempts, cand.Name, altModel, classifyAttemptOutcome(execErr2), statusCode2, dur2, execErr2)
				tracker.noteFailure(metrics.RecordOptions{
					Client:         req.Client,
					RequestedModel: originalRequestedModel,
					Provider:       cand.Name,
					Model:          altModel,
					Duration:       dur2,
					TTFTMs:         ttft2.Milliseconds(),
					StatusCode:     statusCode2,
					Err:            execErr2,
				}, true)
				if emitted || ctx.Err() != nil || isNonRetryableClientError(execErr2) {
					tracker.recordFinal(attempts)
					return nil, execErr2
				}
				lastErr = execErr2
			}
		}
	}

	if !fromRoute && !req.NoFallback && cfg.IsAutoFallbackEnabled() && req.TargetProvider == "" && ctx.Err() == nil {
		verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
		fallbackCands := r.getFallbackCandidatesForOptions(cfg, tried, verifiedOnly, opts)
		for fbIdx, fb := range fallbackCands {
			if ctx.Err() != nil {
				break
			}
			cand := fb.Provider
			fallbackModel := fb.Model
			tried[cand.Name] = true
			hasMoreFallback := fbIdx+1 < len(fallbackCands) && ctx.Err() == nil
			log.Printf("[Router] primary stream candidate failed (%v), failing over to provider=%s model=%s", lastErr, cand.Name, fallbackModel)
			adp, exists := r.adapters[cand.Type]
			if !exists {
				adp = &adapter.OpenAICompatibleAdapter{}
			}
			startTime := time.Now()
			var ttft time.Duration
			emitted := false
			chunksSent := 0
			rescueStreamFB := adapter.NewStreamCommitRescue(req.Tools, hasMoreFallback, func(chunk model.StreamChunk) error {
				hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
				if hasPayload {
					if ttft == 0 {
						ttft = time.Since(startTime)
					}
					emitted = true
				}
				chunk.ProviderUsed = cand.Name
				chunk.ExecutedModel = fallbackModel
				if onChunk != nil {
					return onChunk(chunk)
				}
				return nil
			})
			releaseLease := r.pool.acquireLease(cand, fallbackModel)
			res, execErr := adp.ExecuteStream(ctx, r.client, cand, fallbackModel, req, func(chunk model.StreamChunk) error {
				chunksSent++
				chunk.ProviderUsed = cand.Name
				chunk.ExecutedModel = fallbackModel
				return rescueStreamFB.OnChunk(chunk)
			})
			releaseLease()
			deadTurn := false
			if execErr == nil {
				var finishErr error
				_, deadTurn, finishErr = rescueStreamFB.Finish(res, hasMoreFallback)
				if finishErr != nil {
					execErr = finishErr
				}
			}
			dur := time.Since(startTime)
			execErr = trace.Redact(execErr, redactSecrets...)
			if execErr == nil {
				if chunksSent == 0 && isEmptyModelResult(res) && hasMoreFallback {
					lastErr = fmt.Errorf("[%s] returned empty fallback stream response", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "empty_response", http.StatusOK, dur, nil)
					log.Printf("[Router] empty fallback stream response from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, fallbackModel, dur, lastErr)
					continue
				}
				if deadTurn && hasMoreFallback {
					if opts.wantTools {
						r.pool.noteToolRejection(cand.Name, fallbackModel)
					}
					lastErr = fmt.Errorf("[%s] returned unparseable inline fallback stream tool call", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "dead_tool_call", http.StatusOK, dur, nil)
					log.Printf("[Router] unparseable inline fallback stream tool call from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					tracker.noteUnusableSuccess(req.Client, originalRequestedModel, cand.Name, fallbackModel, dur, lastErr)
					continue
				}
				r.pool.markSuccess(cand.Name, fallbackModel)
				if opts.wantTools {
					r.pool.clearToolRejections(cand.Name, fallbackModel)
				}
				attempts = appendAttempt(attempts, cand.Name, fallbackModel, "ok", http.StatusOK, dur, nil)
				res.ProviderUsed = cand.Name
				res.ExecutedModel = fallbackModel
				res.FailoverUsed = len(attempts) > 1
				r.recordAffinity(affinityKey, cand.Name, fallbackModel)
				tracker.clear()
				if r.metrics != nil {
					r.metrics.RecordWithOptions(metrics.RecordOptions{
						Client:           req.Client,
						RequestedModel:   originalRequestedModel,
						Provider:         cand.Name,
						Model:            fallbackModel,
						PromptTokens:     res.InputTokens,
						CompletionTokens: res.OutputTokens,
						CachedTokens:     res.CachedTokens,
						ReasoningTokens:  res.ReasoningTokens,
						Duration:         dur,
						TTFTMs:           ttft.Milliseconds(),
						StatusCode:       http.StatusOK,
						Attempts:         attempts,
					})
				}
				return res, nil
			}
			r.markExecFailure(cand, fallbackModel, execErr, opts.wantTools, counted429, false)
			statusCode := metrics.ExtractHTTPStatusCode(execErr)
			attempts = appendAttempt(attempts, cand.Name, fallbackModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
			tracker.noteFailure(metrics.RecordOptions{
				Client:         req.Client,
				RequestedModel: originalRequestedModel,
				Provider:       cand.Name,
				Model:          fallbackModel,
				Duration:       dur,
				TTFTMs:         ttft.Milliseconds(),
				StatusCode:     statusCode,
				Err:            execErr,
			}, true)
			if emitted || ctx.Err() != nil || isNonRetryableClientError(execErr) {
				tracker.recordFinal(attempts)
				return nil, execErr
			}
			lastErr = execErr
		}
	}

	tracker.recordFinal(attempts)
	if ferr := r.frozenErrorIfQuotaFrozen(lastErr, tried); ferr != nil {
		return nil, ferr
	}
	return nil, fmt.Errorf("all candidate providers failed for stream request: %v", lastErr)
}

// equivalentOfficialSiblingModels returns official sibling IDs exposed for the
// same underlying model (e.g. Google AI Studio exposes both "gemini-helium" and
// "gemini-4-helium"). Exact IDs are always matched first so per-ID testing and
// enable/disable controls stay independent; siblings are checked only when no
// active provider has the exact requested ID enabled.
func equivalentOfficialSiblingModels(cleanModel string) []string {
	switch strings.ToLower(strings.TrimSpace(cleanModel)) {
	case "gemini-4-helium":
		return []string{"gemini-helium"}
	case "gemini-helium":
		return []string{"gemini-4-helium"}
	default:
		return nil
	}
}

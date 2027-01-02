package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

type RouteTargetStatus struct {
	Provider          string   `json:"provider,omitempty"`
	Model             string   `json:"model"`
	Enabled           bool     `json:"enabled"`
	Available         bool     `json:"available"`
	MatchedProviders  []string `json:"matched_providers,omitempty"`
	Reason            string   `json:"reason,omitempty"`
	LatencyMs         int64    `json:"latency_ms,omitempty"`
	Frozen            bool     `json:"frozen,omitempty"`
	FrozenRemainingMs int64    `json:"frozen_remaining_ms,omitempty"`
	FrozenUntilUnixMs int64    `json:"frozen_until_unix_ms,omitempty"`
	FrozenReason      string   `json:"frozen_reason,omitempty"`
}

type RouteStatusItem struct {
	ID                string              `json:"id"`
	Description       string              `json:"description,omitempty"`
	Strategy          string              `json:"strategy"`
	Enabled           bool                `json:"enabled"`
	Builtin           bool                `json:"builtin"`
	OverridesModel    bool                `json:"overrides_model"`
	Available         bool                `json:"available"`
	AllFrozen         bool                `json:"all_frozen,omitempty"`
	FrozenRemainingMs int64               `json:"frozen_remaining_ms,omitempty"`
	AvailableTargets  int                 `json:"available_targets"`
	EnabledTargets    int                 `json:"enabled_targets"`
	TotalTargets      int                 `json:"total_targets"`
	PoolProviders     int                 `json:"pool_providers,omitempty"`
	PoolModels        int                 `json:"pool_models,omitempty"`
	Modality          string              `json:"modality,omitempty"`
	Modalities        []string            `json:"modalities,omitempty"`
	Targets           []RouteTargetStatus `json:"targets"`
}

// MediaPoolStatus summarizes the live built-in "auto" pool for a single
// multimodal output modality (image, audio_tts, audio_stt, music, video).
type MediaPoolStatus struct {
	Modality        string              `json:"modality"`
	Endpoint        string              `json:"endpoint"`
	AvailableModels int                 `json:"available_models"`
	PoolProviders   int                 `json:"pool_providers"`
	Targets         []RouteTargetStatus `json:"targets"`
}

func inferRouteModalities(isAuto bool, strategy string, targets []RouteTargetStatus) (string, []string) {
	if isAuto && strategy == config.RouteStrategyAutoPool {
		return string(config.ModalityChat), []string{string(config.ModalityChat)}
	}
	collect := func(onlyEnabled bool) []string {
		seen := make(map[string]bool)
		out := make([]string, 0, len(targets))
		for _, t := range targets {
			if onlyEnabled && !t.Enabled {
				continue
			}
			m := strings.TrimSpace(t.Model)
			if m == "" {
				continue
			}
			mod := string(config.DetectModelModality(m))
			if !seen[mod] {
				seen[mod] = true
				out = append(out, mod)
			}
		}
		return out
	}
	mods := collect(true)
	if len(mods) == 0 {
		mods = collect(false)
	}
	if len(mods) == 0 {
		return string(config.ModalityChat), []string{string(config.ModalityChat)}
	}
	return mods[0], mods
}

func routeSupportsChatModality(ri RouteStatusItem) bool {
	if len(ri.Modalities) == 0 {
		return ri.Modality == "" || ri.Modality == string(config.ModalityChat)
	}
	for _, m := range ri.Modalities {
		if m == string(config.ModalityChat) {
			return true
		}
	}
	return false
}

func isProviderModelDisabled(p config.ProviderConfig, modelName string) bool {
	if p.ModelStatus == nil {
		return false
	}
	if st, ok := p.ModelStatus[modelName]; ok && st.IsServingDisabledForModel(modelName) {
		return true
	}
	clean := adapter.NormalizeModel(modelName)
	for k, st := range p.ModelStatus {
		if st.IsServingDisabledForModel(modelName) && (strings.EqualFold(k, modelName) || adapter.NormalizeModel(k) == clean) {
			return true
		}
	}
	return false
}

func providerOffersModel(p config.ProviderConfig, targetModel string) (bool, string) {
	cleanTarget := adapter.NormalizeModel(targetModel)
	for _, m := range p.Models {
		if m == targetModel || strings.EqualFold(m, targetModel) {
			return true, m
		}
	}
	for _, m := range p.Models {
		if adapter.NormalizeModel(m) == cleanTarget {
			return true, m
		}
	}
	return false, ""
}

func evaluateRoutesStatus(cfg *config.Config, autoPool ...router.AutoPoolCandidate) []RouteStatusItem {
	return evaluateRoutesStatusWithFrozen(cfg, autoPool, nil)
}

func evaluateRoutesStatusWithFrozen(cfg *config.Config, autoPool []router.AutoPoolCandidate, frozenList []router.FrozenProviderStatus) []RouteStatusItem {
	if cfg == nil {
		return nil
	}

	frozenByLower := make(map[string]router.FrozenProviderStatus, len(frozenList))
	for _, fp := range frozenList {
		frozenByLower[strings.ToLower(strings.TrimSpace(fp.Provider))] = fp
	}

	activeSet := make(map[string]bool)
	if cfg.ActiveProviders == nil {
		for _, p := range cfg.Providers {
			activeSet[strings.ToLower(p.Name)] = true
		}
	} else {
		for _, name := range cfg.ActiveProviders {
			activeSet[strings.ToLower(name)] = true
		}
	}

	providerByLower := make(map[string]config.ProviderConfig, len(cfg.Providers))
	realModelIDs := make(map[string]bool)
	for _, p := range cfg.Providers {
		lowerName := strings.ToLower(p.Name)
		providerByLower[lowerName] = p
		if !activeSet[lowerName] {
			continue
		}
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" || isProviderModelDisabled(p, trimmed) {
				continue
			}
			realModelIDs[strings.ToLower(trimmed)] = true
		}
	}
	activePoolProviders, activePoolModels := router.CountVerifiedAutoPool(cfg)

	effective := cfg.EffectiveRoutes()
	items := make([]RouteStatusItem, 0, len(effective))
	for _, rc := range effective {
		strategy := rc.EffectiveStrategy()
		isAuto := rc.IsAuto()
		targetStatuses := make([]RouteTargetStatus, 0, len(rc.Targets))
		enabledCount := 0
		availCount := 0

		for _, t := range rc.Targets {
			tEnabled := t.IsEnabled()
			ts := RouteTargetStatus{
				Provider: t.Provider,
				Model:    t.Model,
				Enabled:  tEnabled,
			}
			if !tEnabled {
				ts.Reason = "disabled"
				targetStatuses = append(targetStatuses, ts)
				continue
			}
			enabledCount++

			if t.Provider != "" {
				p, exists := providerByLower[strings.ToLower(t.Provider)]
				if !exists {
					ts.Reason = "provider_missing"
				} else if !activeSet[strings.ToLower(p.Name)] || !p.HasRequiredCredentials() {
					ts.Reason = "provider_inactive"
				} else if isProviderModelDisabled(p, t.Model) {
					ts.Reason = "model_disabled"
				} else if fp, isFrozen := frozenByLower[strings.ToLower(p.Name)]; isFrozen {
					ts.Available = false
					ts.MatchedProviders = []string{p.Name}
					ts.Reason = "frozen"
					ts.Frozen = true
					ts.FrozenRemainingMs = fp.RemainingMs
					ts.FrozenUntilUnixMs = fp.UntilUnixMs
					ts.FrozenReason = fp.Reason
				} else {
					ts.Available = true
					ts.MatchedProviders = []string{p.Name}
					availCount++
				}
			} else {
				var matched []string
				var unfrozen []string
				var minFrozen router.FrozenProviderStatus
				hasMinFrozen := false
				for _, p := range cfg.Providers {
					if !activeSet[strings.ToLower(p.Name)] || !p.HasRequiredCredentials() {
						continue
					}
					if ok, exact := providerOffersModel(p, t.Model); ok && !isProviderModelDisabled(p, exact) {
						matched = append(matched, p.Name)
						if fp, isFrozen := frozenByLower[strings.ToLower(p.Name)]; isFrozen {
							if !hasMinFrozen || fp.RemainingMs < minFrozen.RemainingMs {
								minFrozen = fp
								hasMinFrozen = true
							}
						} else {
							unfrozen = append(unfrozen, p.Name)
						}
					}
				}
				if len(unfrozen) > 0 {
					ts.Available = true
					ts.MatchedProviders = unfrozen
					availCount++
				} else if len(matched) > 0 && hasMinFrozen {
					ts.Available = false
					ts.MatchedProviders = matched
					ts.Reason = "frozen"
					ts.Frozen = true
					ts.FrozenRemainingMs = minFrozen.RemainingMs
					ts.FrozenUntilUnixMs = minFrozen.UntilUnixMs
					ts.FrozenReason = minFrozen.Reason
				} else {
					ts.Reason = "no_matching_provider"
				}
			}
			targetStatuses = append(targetStatuses, ts)
		}

		routeAvail := availCount > 0
		routeAllFrozen := false
		var routeFrozenRemMs int64
		if !routeAvail && enabledCount > 0 {
			frozenTargets := 0
			for _, ts := range targetStatuses {
				if ts.Enabled && ts.Frozen {
					frozenTargets++
					if routeFrozenRemMs == 0 || (ts.FrozenRemainingMs > 0 && ts.FrozenRemainingMs < routeFrozenRemMs) {
						routeFrozenRemMs = ts.FrozenRemainingMs
					}
				}
			}
			if frozenTargets > 0 && frozenTargets == enabledCount {
				routeAllFrozen = true
			}
		}
		poolProviders := 0
		poolModels := 0
		if isAuto && strategy == config.RouteStrategyAutoPool {
			poolProviders = activePoolProviders
			poolModels = activePoolModels
			targetStatuses = make([]RouteTargetStatus, 0, len(autoPool))
			enabledCount = len(autoPool)
			availCount = 0
			routeAllFrozen = false
			routeFrozenRemMs = 0
			if len(autoPool) > 0 {
				frozenTargets := 0
				for _, ap := range autoPool {
					isAvail := ap.CooldownMs <= 0 && !ap.Frozen
					reason := ""
					var fRem, fUntil int64
					var fReason string
					if isAvail {
						availCount++
					} else if ap.Frozen {
						reason = "frozen"
						frozenTargets++
						fRem = ap.CooldownMs
						if fp, ok := frozenByLower[strings.ToLower(strings.TrimSpace(ap.Provider))]; ok {
							fRem = fp.RemainingMs
							fUntil = fp.UntilUnixMs
							fReason = fp.Reason
						}
						if routeFrozenRemMs == 0 || (fRem > 0 && fRem < routeFrozenRemMs) {
							routeFrozenRemMs = fRem
						}
					} else {
						reason = "cooldown"
					}
					targetStatuses = append(targetStatuses, RouteTargetStatus{
						Provider:          ap.Provider,
						Model:             ap.Model,
						Enabled:           true,
						Available:         isAvail,
						MatchedProviders:  []string{ap.Provider},
						Reason:            reason,
						LatencyMs:         ap.LatencyMs,
						Frozen:            ap.Frozen,
						FrozenRemainingMs: fRem,
						FrozenUntilUnixMs: fUntil,
						FrozenReason:      fReason,
					})
				}
				if availCount == 0 && frozenTargets == len(autoPool) {
					routeAvail = false
					routeAllFrozen = true
				} else {
					routeAvail = availCount > 0 || activePoolModels > 0
				}
			} else {
				routeAvail = activePoolModels > 0
			}
		}

		primaryMod, mods := inferRouteModalities(isAuto, strategy, targetStatuses)
		items = append(items, RouteStatusItem{
			ID:                rc.ID,
			Description:       rc.Description,
			Strategy:          strategy,
			Enabled:           rc.IsEnabled(),
			Builtin:           isAuto,
			OverridesModel:    !isAuto && realModelIDs[strings.ToLower(rc.ID)],
			Available:         routeAvail,
			AllFrozen:         routeAllFrozen,
			FrozenRemainingMs: routeFrozenRemMs,
			AvailableTargets:  availCount,
			EnabledTargets:    enabledCount,
			TotalTargets:      len(targetStatuses),
			PoolProviders:     poolProviders,
			PoolModels:        poolModels,
			Modality:          primaryMod,
			Modalities:        mods,
			Targets:           targetStatuses,
		})
	}
	return items
}

func buildRouteModelEntry(item RouteStatusItem, now int64, activeProviders []string) map[string]interface{} {
	providers := make([]string, 0)
	seen := make(map[string]bool)
	if item.Builtin && item.Strategy == config.RouteStrategyAutoPool {
		for _, t := range item.Targets {
			if !t.Enabled || (item.Available && !t.Available) {
				continue
			}
			for _, mp := range t.MatchedProviders {
				if !seen[mp] {
					seen[mp] = true
					providers = append(providers, mp)
				}
			}
			if len(t.MatchedProviders) == 0 && t.Provider != "" && !seen[t.Provider] {
				seen[t.Provider] = true
				providers = append(providers, t.Provider)
			}
		}
	} else {
		for _, t := range item.Targets {
			if !t.Enabled {
				continue
			}
			if item.Available && !t.Available {
				continue
			}
			for _, mp := range t.MatchedProviders {
				if !seen[mp] {
					seen[mp] = true
					providers = append(providers, mp)
				}
			}
			if !item.Available && len(t.MatchedProviders) == 0 && t.Provider != "" && !seen[t.Provider] {
				seen[t.Provider] = true
				providers = append(providers, t.Provider)
			}
		}
	}

	desc := item.Description
	if desc == "" {
		if item.Builtin && item.Strategy == config.RouteStrategyAutoPool {
			desc = "Automatic routing that selects the best model and provider based on context and cache affinity"
		} else {
			parts := make([]string, 0, len(item.Targets))
			for _, t := range item.Targets {
				if !t.Enabled {
					continue
				}
				if t.Provider != "" {
					parts = append(parts, t.Provider+"/"+t.Model)
				} else {
					parts = append(parts, t.Model)
				}
			}
			desc = fmt.Sprintf("Route (%s): %s", item.Strategy, strings.Join(parts, " -> "))
		}
	}

	ownedBy := "route"
	if item.Builtin {
		ownedBy = "gateway"
	}

	routeModality := item.Modality
	routeModalities := item.Modalities
	if routeModality == "" || len(routeModalities) == 0 {
		routeModality, routeModalities = inferRouteModalities(item.Builtin, item.Strategy, item.Targets)
	}

	entry := map[string]interface{}{
		"id":              item.ID,
		"object":          "model",
		"type":            "model",
		"display_name":    item.ID,
		"created":         now,
		"created_at":      time.Unix(now, 0).UTC().Format(time.RFC3339),
		"owned_by":        ownedBy,
		"providers":       providers,
		"root":            item.ID,
		"description":     desc,
		"available":       item.Available,
		"latency_ms":      int64(0),
		"is_route":        true,
		"route_strategy":  item.Strategy,
		"overrides_model": item.OverridesModel,
		"modality":        routeModality,
		"modalities":      routeModalities,
	}
	if item.Builtin {
		entry["is_auto"] = true
	}
	return entry
}

func (s *Server) persistRoutes(nextRoutes []config.RouteConfig) (*config.Config, error) {
	curCfg := s.GetConfig()
	updated := curCfg.Clone()
	updated.Routes = config.NormalizeRoutes(nextRoutes)

	if err := config.ValidateRoutes(updated.Routes); err != nil {
		return nil, err
	}
	if err := config.SaveConfig(s.getConfigPath(), updated); err != nil {
		return nil, fmt.Errorf("failed to save config: %w", err)
	}

	s.mu.Lock()
	s.cfg = updated.Clone()
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}
	return updated, nil
}

func (s *Server) currentRoutesStatus(cfg *config.Config) []RouteStatusItem {
	var pool []router.AutoPoolCandidate
	var frozen []router.FrozenProviderStatus
	if s.router != nil {
		pool = s.router.PreviewAutoPool()
		frozen = s.router.FrozenProviders()
	}
	return evaluateRoutesStatusWithFrozen(cfg, pool, frozen)
}

func (s *Server) currentMediaPools(cfg *config.Config) map[string]MediaPoolStatus {
	specs := []struct {
		mod      config.ModelModality
		endpoint string
	}{
		{config.ModalityImage, "/v1/images/generations"},
		{config.ModalityAudioTTS, "/v1/audio/speech"},
		{config.ModalityAudioSTT, "/v1/audio/transcriptions"},
		{config.ModalityMusic, "/v1/audio/music"},
		{config.ModalityVideo, "/v1/videos"},
		{config.ModalityEmbedding, "/v1/embeddings"},
		{config.ModalityDecision, "/v1/decisions"},
	}

	frozenByLower := make(map[string]router.FrozenProviderStatus)
	for _, fp := range s.frozenProviders() {
		frozenByLower[strings.ToLower(strings.TrimSpace(fp.Provider))] = fp
	}

	pools := make(map[string]MediaPoolStatus, len(specs))
	for _, sp := range specs {
		var cands []router.AutoPoolCandidate
		if s.router != nil {
			cands = s.router.ListMediaAutoPool(sp.mod)
		}
		targets := make([]RouteTargetStatus, 0, len(cands))
		provSeen := make(map[string]bool)
		availCount := 0
		for _, c := range cands {
			ts := RouteTargetStatus{
				Provider:         c.Provider,
				Model:            c.Model,
				Enabled:          true,
				Available:        true,
				MatchedProviders: []string{c.Provider},
			}
			if fp, isFrozen := frozenByLower[strings.ToLower(strings.TrimSpace(c.Provider))]; isFrozen {
				ts.Available = false
				ts.Reason = "frozen"
				ts.Frozen = true
				ts.FrozenRemainingMs = fp.RemainingMs
				ts.FrozenUntilUnixMs = fp.UntilUnixMs
				ts.FrozenReason = fp.Reason
			} else {
				availCount++
				provSeen[strings.ToLower(c.Provider)] = true
			}
			targets = append(targets, ts)
		}
		pools[string(sp.mod)] = MediaPoolStatus{
			Modality:        string(sp.mod),
			Endpoint:        sp.endpoint,
			AvailableModels: availCount,
			PoolProviders:   len(provSeen),
			Targets:         targets,
		}
	}
	return pools
}

func (s *Server) handleAPIRoutes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodGet:
		cfg := s.GetConfig()
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"routes":           s.currentRoutesStatus(cfg),
			"media_pools":      s.currentMediaPools(cfg),
			"frozen_providers": s.frozenProviders(),
		})
		return

	case http.MethodPost:
		var incoming config.RouteConfig
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&incoming); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
			return
		}
		incoming = config.NormalizeRoute(incoming)
		if incoming.IsAuto() {
			writeJSONError(w, http.StatusBadRequest, "Built-in route \"auto\" already exists; use PUT to update it")
			return
		}
		if err := config.ValidateRoute(incoming); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		s.configWriteMu.Lock()
		curCfg := s.GetConfig()
		for _, existing := range curCfg.Routes {
			if strings.EqualFold(strings.TrimSpace(existing.ID), incoming.ID) {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusConflict, fmt.Sprintf("route id %q already exists", incoming.ID))
				return
			}
		}

		next := append([]config.RouteConfig{}, curCfg.Routes...)
		next = append(next, incoming)
		updated, err := s.persistRoutes(next)
		s.configWriteMu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		syncedRunning := s.syncConfiguredAgentsWithPrev(curCfg, updated)
		s.trackRouteSaved(incoming.EffectiveStrategy(), len(incoming.Targets))
		w.WriteHeader(http.StatusCreated)
		resp := map[string]interface{}{
			"status": "ok",
			"routes": s.currentRoutesStatus(updated),
		}
		if len(syncedRunning) > 0 {
			resp["synced_running_agents"] = syncedRunning
		}
		_ = json.NewEncoder(w).Encode(resp)
		return

	case http.MethodPut:
		var payload struct {
			OriginalID string             `json:"original_id"`
			Route      config.RouteConfig `json:"route"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
			return
		}

		incoming := config.NormalizeRoute(payload.Route)
		origID := strings.TrimSpace(payload.OriginalID)
		if origID == "" {
			origID = incoming.ID
		}
		if strings.EqualFold(origID, "auto") && !incoming.IsAuto() {
			writeJSONError(w, http.StatusBadRequest, "Built-in route \"auto\" cannot be renamed")
			return
		}
		if !strings.EqualFold(origID, "auto") && incoming.IsAuto() {
			writeJSONError(w, http.StatusBadRequest, "Cannot rename a custom route to reserved id \"auto\"")
			return
		}
		if err := config.ValidateRoute(incoming); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		s.configWriteMu.Lock()
		curCfg := s.GetConfig()
		next := make([]config.RouteConfig, 0, len(curCfg.Routes)+1)
		replaced := false
		for _, existing := range curCfg.Routes {
			if strings.EqualFold(strings.TrimSpace(existing.ID), origID) {
				next = append(next, incoming)
				replaced = true
				continue
			}
			if strings.EqualFold(strings.TrimSpace(existing.ID), incoming.ID) {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusConflict, fmt.Sprintf("route id %q already exists", incoming.ID))
				return
			}
			next = append(next, existing)
		}
		if !replaced {
			if incoming.IsAuto() {
				next = append([]config.RouteConfig{incoming}, next...)
			} else {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusNotFound, fmt.Sprintf("route %q not found", origID))
				return
			}
		}

		updated, err := s.persistRoutes(next)
		s.configWriteMu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		syncedRunning := s.syncConfiguredAgentsWithPrev(curCfg, updated)
		s.trackRouteSaved(incoming.EffectiveStrategy(), len(incoming.Targets))
		resp := map[string]interface{}{
			"status": "ok",
			"routes": s.currentRoutesStatus(updated),
		}
		if len(syncedRunning) > 0 {
			resp["synced_running_agents"] = syncedRunning
		}
		_ = json.NewEncoder(w).Encode(resp)
		return

	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			writeJSONError(w, http.StatusBadRequest, "Missing route id")
			return
		}
		if strings.EqualFold(id, "auto") {
			writeJSONError(w, http.StatusBadRequest, "Built-in route \"auto\" cannot be deleted")
			return
		}

		s.configWriteMu.Lock()
		curCfg := s.GetConfig()
		next := make([]config.RouteConfig, 0, len(curCfg.Routes))
		removed := false
		for _, existing := range curCfg.Routes {
			if strings.EqualFold(strings.TrimSpace(existing.ID), id) {
				removed = true
				continue
			}
			next = append(next, existing)
		}
		if !removed {
			s.configWriteMu.Unlock()
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("route %q not found", id))
			return
		}

		updated, err := s.persistRoutes(next)
		s.configWriteMu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		syncedRunning := s.syncConfiguredAgentsWithPrev(curCfg, updated)
		resp := map[string]interface{}{
			"status": "ok",
			"routes": s.currentRoutesStatus(updated),
		}
		if len(syncedRunning) > 0 {
			resp["synced_running_agents"] = syncedRunning
		}
		_ = json.NewEncoder(w).Encode(resp)
		return

	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (s *Server) frozenProviders() []router.FrozenProviderStatus {
	if s.router == nil {
		return nil
	}
	return s.router.FrozenProviders()
}

// handleAPIProviderUnfreeze manually lifts one or all providers' rate-limit
// freezes (and clears any lingering cooldowns). Localhost only, like other
// admin endpoints.
func (s *Server) handleAPIProviderUnfreeze(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !isLocalRequest(r) {
		writeJSONError(w, http.StatusForbidden, "local requests only")
		return
	}
	var body struct {
		Provider string `json:"provider"`
		All      bool   `json:"all"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	prov := strings.TrimSpace(body.Provider)
	unfreezeAll := body.All || prov == "*"
	if !unfreezeAll && prov == "" {
		writeJSONError(w, http.StatusBadRequest, "provider is required")
		return
	}
	if !unfreezeAll {
		cfg := s.GetConfig()
		found := false
		if cfg != nil {
			for _, p := range cfg.Providers {
				if strings.EqualFold(strings.TrimSpace(p.Name), prov) {
					prov = p.Name
					found = true
					break
				}
			}
		}
		if !found {
			writeJSONError(w, http.StatusNotFound, "provider not found")
			return
		}
	}
	wasFrozen := false
	unfrozenCount := 0
	if s.router != nil {
		if unfreezeAll {
			unfrozenCount = s.router.UnfreezeAllProviders()
			wasFrozen = unfrozenCount > 0
		} else {
			wasFrozen = s.router.UnfreezeProvider(prov)
			if wasFrozen {
				unfrozenCount = 1
			}
		}
	}
	if s.metrics != nil {
		cfg := s.GetConfig()
		for _, p := range cfg.Providers {
			if unfreezeAll || strings.EqualFold(p.Name, prov) {
				s.metrics.SyncProviderHealthFromModelStatus(p)
			}
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":           "ok",
		"was_frozen":       wasFrozen,
		"unfrozen_count":   unfrozenCount,
		"frozen_providers": s.frozenProviders(),
	})
}

package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/trace"
)

func (r *Router) mediaAdapterFor(prov config.ProviderConfig) (adapter.MediaAdapter, bool) {
	reg := adapter.NewMediaRegistry()
	a, ok := reg[strings.ToLower(strings.TrimSpace(prov.Type))]
	return a, ok
}

func (r *Router) supportsModalityAdapter(prov config.ProviderConfig, modality config.ModelModality) bool {
	a, ok := r.mediaAdapterFor(prov)
	if !ok {
		return false
	}
	switch modality {
	case config.ModalityEmbedding:
		_, ok = a.(adapter.EmbeddingGenerator)
		return ok
	case config.ModalityDecision:
		_, ok = a.(adapter.DecisionEvaluator)
		return ok
	default:
		return true
	}
}

func newLocalTaskID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("task_%d", time.Now().UnixNano())
	}
	return "task_" + hex.EncodeToString(b[:])
}

func providerOwnsLiteralModel(p config.ProviderConfig, rawModel string) bool {
	for _, m := range p.Models {
		if strings.EqualFold(strings.TrimSpace(m), rawModel) {
			return true
		}
	}
	if _, ok := config.LookupModelStatus(p.ModelStatus, rawModel); ok {
		return true
	}
	return false
}

func splitMediaProviderPrefix(rawModel, targetProvider string, cfg *config.Config) (provName, modelName string) {
	m := strings.TrimSpace(rawModel)
	tp := strings.TrimSpace(targetProvider)
	if tp != "" && !strings.EqualFold(tp, "auto") {
		if strings.Contains(m, "/") {
			parts := strings.SplitN(m, "/", 2)
			if strings.EqualFold(strings.TrimSpace(parts[0]), tp) && strings.TrimSpace(parts[1]) != "" {
				// Preserve vendor-namespaced IDs like "fal-ai/flux/schnell" when the provider
				// named "fal-ai" literally lists that full model ID.
				if cfg != nil {
					for _, p := range cfg.Providers {
						if strings.EqualFold(p.Name, tp) && providerOwnsLiteralModel(p, m) {
							return p.Name, m
						}
					}
				}
				return tp, strings.TrimSpace(parts[1])
			}
		}
		return tp, m
	}
	if cfg != nil && strings.Contains(m, "/") {
		parts := strings.SplitN(m, "/", 2)
		prefix := strings.TrimSpace(parts[0])
		rest := strings.TrimSpace(parts[1])
		if prefix != "" && rest != "" {
			for _, p := range cfg.Providers {
				if strings.EqualFold(p.Name, prefix) {
					if providerOwnsLiteralModel(p, m) {
						return p.Name, m
					}
					if !providerOwnsLiteralModel(p, rest) {
						for _, other := range cfg.Providers {
							if !strings.EqualFold(other.Name, p.Name) && providerOwnsLiteralModel(other, m) {
								return "", m
							}
						}
					}
					return p.Name, rest
				}
			}
		}
	}
	return "", m
}

func isMediaModelAvailableOnProvider(p config.ProviderConfig, modelName string) bool {
	st, ok := config.LookupModelStatus(p.ModelStatus, modelName, adapter.NormalizeModel(modelName))
	if ok && st.IsServingDisabledForModel(modelName) {
		return false
	}
	return true
}

// isDualModeDecisionChatModel identifies general chat models (such as OpenAI's gpt-6-luna)
// whose primary modality is ModalityChat (/v1/responses & /v1/chat/completions) while also
// natively supporting POST /v1/decisions on official OpenAI endpoints.
func isDualModeDecisionChatModel(modelName string) bool {
	lm := strings.ToLower(strings.TrimSpace(modelName))
	return lm == "gpt-6-luna" || strings.HasSuffix(lm, "/gpt-6-luna") || strings.HasPrefix(lm, "gpt-6-luna-20")
}

func supportsDualDecisionEndpoint(p config.ProviderConfig) bool {
	raw := strings.TrimSpace(p.BaseURL)
	if raw == "" {
		pt := strings.ToLower(strings.TrimSpace(p.Type))
		return pt == "openai_chat" || pt == "openai_responses" || pt == "openai_compatible"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "api.openai.com" || strings.HasSuffix(host, ".openai.com") {
		return true
	}
	// Allow local httptest / loopback endpoints in tests and local proxies.
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func isProviderModelDualDecisionReady(p config.ProviderConfig, modelName string) bool {
	// Only official OpenAI endpoints (not third-party chat-only relays like opencode.ai/llm7.io)
	// expose POST /v1/decisions for dual-mode gpt-6-luna.
	if !supportsDualDecisionEndpoint(p) {
		return false
	}
	// Untested gpt-6-luna (no ModelStatus entry) or verified healthy gpt-6-luna is allowed,
	// whereas explicitly disabled, cloud-deprecated, or failed-probe (!Available) entries are skipped.
	return isMediaModelAvailableOnProvider(p, modelName)
}

func (r *Router) resolveMediaCandidates(modality config.ModelModality, requestedModel, targetProvider string, noFallback bool) ([]resolvedCandidate, error) {
	return r.resolveMediaCandidatesForClient(modality, requestedModel, targetProvider, noFallback, "")
}

func (r *Router) resolveMediaCandidatesForClient(modality config.ModelModality, requestedModel, targetProvider string, noFallback bool, client string) ([]resolvedCandidate, error) {
	cfg := r.getConfig()
	if cfg == nil {
		return nil, errors.New("gateway config unavailable")
	}
	provOverride, cleanReqModel := splitMediaProviderPrefix(requestedModel, targetProvider, cfg)
	isAuto := cleanReqModel == "" || strings.EqualFold(cleanReqModel, "auto")
	isProbe := isExplicitDiagnosticProbeClient(client)

	activeNames := effectiveActiveNames(cfg)
	activeSet := make(map[string]bool, len(activeNames))
	for _, n := range activeNames {
		activeSet[strings.ToLower(strings.TrimSpace(n))] = true
	}

	candidates := make([]resolvedCandidate, 0)
	seen := make(map[string]bool)
	addCand := func(p config.ProviderConfig, modelName string, fromRoute bool) {
		if !p.HasRequiredCredentials() {
			return
		}
		if !r.supportsModalityAdapter(p, modality) {
			return
		}
		key := strings.ToLower(p.Name) + "\x00" + strings.ToLower(modelName)
		if seen[key] {
			return
		}
		seen[key] = true
		candidates = append(candidates, resolvedCandidate{
			Provider:  p,
			Model:     modelName,
			FromRoute: fromRoute,
		})
	}

	// Custom virtual route chain takes priority when no explicit provider pin is set.
	if provOverride == "" && !isAuto {
		if rc, found := cfg.FindRoute(cleanReqModel); found && !rc.IsAuto() && rc.IsEnabled() {
			// Always pass includeDisabled=false so no_fallback=true never resurrects disabled models.
			routeCands, err := r.expandRouteTargets(cfg, rc, false, "")
			if err == nil && len(routeCands) > 0 {
				for _, c := range routeCands {
					if !r.supportsModalityAdapter(c.Provider, modality) {
						continue
					}
					cMod := config.DetectModelModality(c.Model)
					pt := strings.ToLower(strings.TrimSpace(c.Provider.Type))
					isGeminiSTT := modality == config.ModalityAudioSTT && cMod == config.ModalityChat &&
						(pt == "google_ai_studio" || pt == "ai_studio" || pt == "gcp_vertex_ai" || pt == "vertex_ai" || pt == "gcp")
					isDualDecision := modality == config.ModalityDecision && isDualModeDecisionChatModel(c.Model)
					if cMod != modality && !isGeminiSTT && !isDualDecision {
						continue
					}
					addCand(c.Provider, c.Model, true)
				}
			}
			if len(candidates) == 0 {
				return nil, fmt.Errorf("route %q has no active %s targets", rc.ID, modality)
			}
			ordered := r.orderHealthyMediaCandidates(candidates)
			if noFallback && len(ordered) > 1 {
				ordered = ordered[:1]
			}
			return ordered, nil
		}
	}

	// Explicit provider pin: honor active providers (or inactive providers only for diagnostic probes).
	if provOverride != "" {
		foundProv := false
		for _, p := range cfg.Providers {
			if !strings.EqualFold(p.Name, provOverride) {
				continue
			}
			foundProv = true
			if !isProbe && !activeSet[strings.ToLower(p.Name)] {
				return nil, fmt.Errorf("provider %q is disabled", p.Name)
			}
			if !p.HasRequiredCredentials() {
				return nil, fmt.Errorf("provider %q is missing required credentials", p.Name)
			}
			if isAuto {
				for _, m := range p.Models {
					if config.DetectModelModality(m) == modality && isMediaModelAvailableOnProvider(p, m) {
						addCand(p, m, false)
					}
				}
				if len(candidates) == 0 && modality == config.ModalityAudioSTT {
					for _, m := range p.Models {
						pt := strings.ToLower(p.Type)
						if (pt == "google_ai_studio" || pt == "ai_studio" || pt == "gcp_vertex_ai" || pt == "vertex_ai" || pt == "gcp") &&
							config.DetectModelModality(m) == config.ModalityChat && isMediaModelAvailableOnProvider(p, m) {
							addCand(p, m, false)
						}
					}
				}
				if len(candidates) == 0 && modality == config.ModalityDecision {
					for _, m := range p.Models {
						if isDualModeDecisionChatModel(m) && isProviderModelDualDecisionReady(p, m) {
							addCand(p, m, false)
						}
					}
				}
			} else {
				matched := matchModelOnProvider(p, cleanReqModel)
				if isMediaModelAvailableOnProvider(p, matched) {
					addCand(p, matched, false)
				}
			}
			break
		}
		if !foundProv {
			return nil, fmt.Errorf("provider %q not found", provOverride)
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("no matching %s model found on provider %q", modality, provOverride)
		}
		return r.orderHealthyMediaCandidates(candidates), nil
	}

	// Search across all active credentialed providers.
	for _, p := range cfg.Providers {
		if !activeSet[strings.ToLower(p.Name)] || !p.HasRequiredCredentials() {
			continue
		}
		if isAuto {
			for _, m := range p.Models {
				if config.DetectModelModality(m) == modality && isMediaModelAvailableOnProvider(p, m) {
					addCand(p, m, false)
				}
			}
		} else {
			for _, m := range p.Models {
				if (strings.EqualFold(m, cleanReqModel) || adapter.NormalizeModel(m) == adapter.NormalizeModel(cleanReqModel)) &&
					isMediaModelAvailableOnProvider(p, m) {
					addCand(p, m, false)
					break
				}
			}
		}
	}

	// Fallback for audio_stt: allow Gemini general multimodal models when no dedicated Whisper model is configured.
	if len(candidates) == 0 && isAuto && modality == config.ModalityAudioSTT {
		for _, p := range cfg.Providers {
			if !activeSet[strings.ToLower(p.Name)] || !p.HasRequiredCredentials() {
				continue
			}
			pt := strings.ToLower(p.Type)
			if pt != "google_ai_studio" && pt != "ai_studio" && pt != "gcp_vertex_ai" && pt != "vertex_ai" && pt != "gcp" {
				continue
			}
			for _, m := range p.Models {
				if config.DetectModelModality(m) == config.ModalityChat && isMediaModelAvailableOnProvider(p, m) {
					addCand(p, m, false)
					break
				}
			}
		}
	}

	// Fallback for decision: OpenAI gpt-6-luna is primarily a general chat model (ModalityChat)
	// that also serves OpenAI's POST /v1/decisions endpoint directly.
	if len(candidates) == 0 && isAuto && modality == config.ModalityDecision {
		for _, p := range cfg.Providers {
			if !activeSet[strings.ToLower(p.Name)] || !p.HasRequiredCredentials() {
				continue
			}
			for _, m := range p.Models {
				if isDualModeDecisionChatModel(m) && isProviderModelDualDecisionReady(p, m) {
					addCand(p, m, false)
					break
				}
			}
		}
	}

	// If caller specified a concrete model ID not yet listed in any provider's Models slice,
	// only fall back to vendor-scoped providers (never re-adding explicitly disabled models,
	// and never broadcasting arbitrary unknown models to every generic OpenAI/OpenRouter channel).
	if len(candidates) == 0 && !isAuto && !noFallback {
		for _, p := range cfg.Providers {
			if !activeSet[strings.ToLower(p.Name)] || !p.HasRequiredCredentials() {
				continue
			}
			// Never re-enable a model explicitly disabled on this provider.
			if st, ok := config.LookupModelStatus(p.ModelStatus, cleanReqModel); ok && st.IsServingDisabledForModel(cleanReqModel) {
				continue
			}
			pt := strings.ToLower(p.Type)
			if pt == "fal" || pt == "fal_ai" || pt == "replicate" {
				if strings.Contains(cleanReqModel, "/") {
					addCand(p, cleanReqModel, false)
				}
				continue
			}
			if pt == "kie" || pt == "kie_ai" {
				if strings.Contains(strings.ToLower(cleanReqModel), "suno") ||
					strings.Contains(strings.ToLower(cleanReqModel), "veo") ||
					strings.Contains(strings.ToLower(cleanReqModel), "kling") ||
					strings.Contains(strings.ToLower(cleanReqModel), "seedream") ||
					strings.Contains(strings.ToLower(cleanReqModel), "nano-banana") {
					addCand(p, cleanReqModel, false)
				}
				continue
			}
			if pt == "google_ai_studio" || pt == "ai_studio" || pt == "gcp_vertex_ai" || pt == "vertex_ai" || pt == "gcp" {
				lm := strings.ToLower(cleanReqModel)
				if strings.Contains(lm, "imagen") || strings.Contains(lm, "veo") || strings.Contains(lm, "lyria") || strings.Contains(lm, "gemini") || strings.Contains(lm, "text-embedding") || strings.Contains(lm, "multimodalembedding") {
					addCand(p, cleanReqModel, false)
				}
				continue
			}
			if (pt == "openai_chat" || pt == "openai_responses" || pt == "openai_compatible") &&
				(strings.TrimSpace(p.BaseURL) == "" || strings.Contains(strings.ToLower(p.BaseURL), "api.openai.com")) {
				lm := strings.ToLower(cleanReqModel)
				if lm == "gpt-6-luna" || strings.HasPrefix(lm, "text-embedding-3-") {
					addCand(p, cleanReqModel, false)
				}
				continue
			}
		}
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("no active provider supports %s model %q", modality, requestedModel)
	}
	ordered := r.orderHealthyMediaCandidates(candidates)
	if noFallback && len(ordered) > 1 {
		ordered = ordered[:1]
	}
	return ordered, nil
}

// ListMediaAutoPool returns the ordered live auto-routing candidates for a supported
// multimodal modality (image, audio_tts, audio_stt, music, video) using the exact same
// resolution and passive-health ordering as live media requests.
func (r *Router) ListMediaAutoPool(modality config.ModelModality) []AutoPoolCandidate {
	if r == nil {
		return nil
	}
	cands, err := r.resolveMediaCandidates(modality, "auto", "", false)
	if err != nil || len(cands) == 0 {
		return nil
	}
	out := make([]AutoPoolCandidate, 0, len(cands))
	for _, c := range cands {
		out = append(out, AutoPoolCandidate{
			Provider: c.Provider.Name,
			Model:    c.Model,
		})
	}
	return out
}

func interleaveCandidatesByProvider(in []resolvedCandidate) []resolvedCandidate {
	if len(in) <= 2 {
		return in
	}
	// Preserve exact target order for custom virtual route chains.
	for _, c := range in {
		if c.FromRoute {
			return in
		}
	}
	var provOrder []string
	buckets := make(map[string][]resolvedCandidate)
	for _, c := range in {
		k := strings.ToLower(strings.TrimSpace(c.Provider.Name))
		if _, exists := buckets[k]; !exists {
			provOrder = append(provOrder, k)
		}
		buckets[k] = append(buckets[k], c)
	}
	if len(provOrder) <= 1 {
		return in
	}
	out := make([]resolvedCandidate, 0, len(in))
	for round := 0; len(out) < len(in); round++ {
		added := false
		for _, k := range provOrder {
			if round < len(buckets[k]) {
				out = append(out, buckets[k][round])
				added = true
			}
		}
		if !added {
			break
		}
	}
	return out
}

func (r *Router) orderHealthyMediaCandidates(in []resolvedCandidate) []resolvedCandidate {
	in = interleaveCandidatesByProvider(in)
	if len(in) == 0 || r.pool == nil {
		return in
	}
	healthy := make([]resolvedCandidate, 0, len(in))
	cooled := make([]resolvedCandidate, 0)
	now := time.Now()
	for _, c := range in {
		if r.pool.frozenRemaining(c.Provider.Name, now) > 0 || r.pool.cooldownRemaining(c.Provider.Name, c.Model, now) > 0 {
			cooled = append(cooled, c)
		} else {
			healthy = append(healthy, c)
		}
	}
	// If non-frozen healthy candidates exist, exclude frozen/cooled providers instead of retrying them immediately.
	if len(healthy) > 0 {
		return healthy
	}
	return cooled
}

func (r *Router) recordMediaMetricWithTokens(client, reqModel, provName, execModel string, modality config.ModelModality, mediaCount, promptTokens int, taskID string, dur time.Duration, err error, attempts []model.AttemptRecord) {
	if r.metrics == nil {
		return
	}
	r.metrics.RecordWithOptions(metrics.RecordOptions{
		Client:         client,
		RequestedModel: reqModel,
		Provider:       provName,
		Model:          execModel,
		PromptTokens:   promptTokens,
		Duration:       dur,
		Err:            err,
		Attempts:       attempts,
		Modality:       string(modality),
		MediaCount:     mediaCount,
		TaskID:         taskID,
	})
}

func (r *Router) recordMediaMetric(client, reqModel, provName, execModel string, modality config.ModelModality, mediaCount int, taskID string, dur time.Duration, err error, attempts []model.AttemptRecord) {
	r.recordMediaMetricWithTokens(client, reqModel, provName, execModel, modality, mediaCount, 0, taskID, dur, err, attempts)
}

func (r *Router) redactMediaErr(err error) error {
	if err == nil {
		return nil
	}
	return trace.Redact(err, collectRedactSecrets(r.getConfig())...)
}

func isDedicatedMediaProviderType(provType string) bool {
	switch strings.ToLower(strings.TrimSpace(provType)) {
	case "fal", "fal_ai", "kie", "kie_ai", "replicate":
		return true
	default:
		return false
	}
}

func (r *Router) filterFrozenMediaCandidates(in []resolvedCandidate, client string) ([]resolvedCandidate, error) {
	if len(in) == 0 || r.pool == nil || isFreezeBypassClient(client) {
		return in, nil
	}
	now := time.Now()
	unfrozen := make([]resolvedCandidate, 0, len(in))
	frozenSet := make(map[string]bool)
	var frozenNames []string
	var minRem time.Duration
	for _, c := range in {
		if isDedicatedMediaProviderType(c.Provider.Type) {
			if rem := r.pool.frozenRemaining(c.Provider.Name, now); rem > 0 {
				key := strings.ToLower(strings.TrimSpace(c.Provider.Name))
				if !frozenSet[key] {
					frozenSet[key] = true
					frozenNames = append(frozenNames, c.Provider.Name)
				}
				if minRem == 0 || rem < minRem {
					minRem = rem
				}
				continue
			}
		}
		unfrozen = append(unfrozen, c)
	}
	if len(unfrozen) > 0 {
		return unfrozen, nil
	}
	if len(frozenNames) > 0 {
		sort.Strings(frozenNames)
		return nil, &RateLimitFrozenError{
			Providers:     frozenNames,
			RetryAfter:    minRem,
			LocalFastFail: true,
		}
	}
	return in, nil
}

func (r *Router) recordMediaPoolOutcome(prov config.ProviderConfig, modelName string, dur time.Duration, err error, counted429 map[string]bool) {
	if r.pool == nil {
		return
	}
	if isDedicatedMediaProviderType(prov.Type) {
		if err == nil {
			r.pool.markSuccess(prov.Name, modelName)
			return
		}
		r.markExecFailure(prov, modelName, err, false, counted429, false)
		return
	}
	// Dual-mode chat+media providers: keep media health strictly model-scoped so a
	// media quota/402/403 never cools down chat models, and media success never lifts
	// an active chat daily-quota/429 freeze.
	if err == nil {
		r.pool.markModelSuccess(prov.Name, modelName)
		return
	}
	r.pool.markModelFailure(prov, modelName, err)
}

func (r *Router) ExecuteImageGen(ctx context.Context, req model.ImageGenRequest) (*model.ImageGenResponse, error) {
	cands, err := r.resolveMediaCandidatesForClient(config.ModalityImage, req.Model, effectiveTargetProvider(req.TargetProvider, req.Provider), req.NoFallback, req.Client)
	if err != nil {
		return nil, err
	}
	cands, err = r.filterFrozenMediaCandidates(cands, req.Client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var lastCand resolvedCandidate
	var lastDur time.Duration
	counted429 := map[string]bool{}
	attempts := make([]model.AttemptRecord, 0, len(cands))
	for i, c := range cands {
		a, ok := r.mediaAdapterFor(c.Provider)
		if !ok {
			continue
		}
		start := time.Now()
		resp, callErr := a.GenerateImages(ctx, r.client, c.Provider, c.Model, req)
		dur := time.Since(start)
		callErr = r.redactMediaErr(callErr)
		r.recordMediaPoolOutcome(c.Provider, c.Model, dur, callErr, counted429)
		if callErr == nil && resp != nil {
			resp.ProviderUsed = c.Provider.Name
			resp.ExecutedModel = c.Model
			resp.FailoverUsed = i > 0
			taskID := ""
			if resp.Task != nil {
				if resp.Task.ID == "" {
					resp.Task.ID = newLocalTaskID()
				}
				resp.Task.Client = req.Client
				resp.Task.FillURLAliases()
				taskID = resp.Task.ID
				if r.metrics != nil {
					_ = r.metrics.SaveMediaTask(resp.Task)
				}
			}
			attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "success", DurationMs: dur.Milliseconds()})
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityImage, len(resp.Data), taskID, dur, nil, attempts)
			return resp, nil
		}
		lastErr = callErr
		lastCand = c
		lastDur = dur
		attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "error", DurationMs: dur.Milliseconds(), ErrorSummary: errString(callErr)})
		if req.NoFallback || ctx.Err() != nil {
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityImage, 0, "", dur, callErr, attempts)
			return nil, callErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no image generation adapter succeeded")
	}
	r.recordMediaMetric(req.Client, req.Model, lastCand.Provider.Name, lastCand.Model, config.ModalityImage, 0, "", lastDur, lastErr, attempts)
	return nil, lastErr
}

func (r *Router) ExecuteSpeechGen(ctx context.Context, req model.SpeechRequest) (*model.SpeechResponse, error) {
	cands, err := r.resolveMediaCandidatesForClient(config.ModalityAudioTTS, req.Model, effectiveTargetProvider(req.TargetProvider, req.Provider), req.NoFallback, req.Client)
	if err != nil {
		return nil, err
	}
	cands, err = r.filterFrozenMediaCandidates(cands, req.Client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var lastCand resolvedCandidate
	var lastDur time.Duration
	counted429 := map[string]bool{}
	attempts := make([]model.AttemptRecord, 0, len(cands))
	for i, c := range cands {
		a, ok := r.mediaAdapterFor(c.Provider)
		if !ok {
			continue
		}
		start := time.Now()
		resp, callErr := a.GenerateSpeech(ctx, r.client, c.Provider, c.Model, req)
		dur := time.Since(start)
		callErr = r.redactMediaErr(callErr)
		r.recordMediaPoolOutcome(c.Provider, c.Model, dur, callErr, counted429)
		if callErr == nil && resp != nil {
			resp.ProviderUsed = c.Provider.Name
			resp.ExecutedModel = c.Model
			resp.FailoverUsed = i > 0
			taskID := ""
			if resp.Task != nil {
				if resp.Task.ID == "" {
					resp.Task.ID = newLocalTaskID()
				}
				resp.Task.Client = req.Client
				resp.Task.FillURLAliases()
				taskID = resp.Task.ID
				if r.metrics != nil {
					_ = r.metrics.SaveMediaTask(resp.Task)
				}
			}
			attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "success", DurationMs: dur.Milliseconds()})
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityAudioTTS, 1, taskID, dur, nil, attempts)
			return resp, nil
		}
		lastErr = callErr
		lastCand = c
		lastDur = dur
		attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "error", DurationMs: dur.Milliseconds(), ErrorSummary: errString(callErr)})
		if req.NoFallback || ctx.Err() != nil {
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityAudioTTS, 0, "", dur, callErr, attempts)
			return nil, callErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no speech synthesis adapter succeeded")
	}
	r.recordMediaMetric(req.Client, req.Model, lastCand.Provider.Name, lastCand.Model, config.ModalityAudioTTS, 0, "", lastDur, lastErr, attempts)
	return nil, lastErr
}

func (r *Router) ExecuteTranscribe(ctx context.Context, req model.AudioTranscribeRequest) (*model.AudioTranscribeResponse, error) {
	cands, err := r.resolveMediaCandidatesForClient(config.ModalityAudioSTT, req.Model, effectiveTargetProvider(req.TargetProvider, req.Provider), req.NoFallback, req.Client)
	if err != nil {
		return nil, err
	}
	cands, err = r.filterFrozenMediaCandidates(cands, req.Client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var lastCand resolvedCandidate
	var lastDur time.Duration
	counted429 := map[string]bool{}
	attempts := make([]model.AttemptRecord, 0, len(cands))
	for i, c := range cands {
		a, ok := r.mediaAdapterFor(c.Provider)
		if !ok {
			continue
		}
		start := time.Now()
		resp, callErr := a.TranscribeAudio(ctx, r.client, c.Provider, c.Model, req)
		dur := time.Since(start)
		callErr = r.redactMediaErr(callErr)
		r.recordMediaPoolOutcome(c.Provider, c.Model, dur, callErr, counted429)
		if callErr == nil && resp != nil {
			resp.ProviderUsed = c.Provider.Name
			resp.ExecutedModel = c.Model
			resp.FailoverUsed = i > 0
			attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "success", DurationMs: dur.Milliseconds()})
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityAudioSTT, 1, "", dur, nil, attempts)
			return resp, nil
		}
		lastErr = callErr
		lastCand = c
		lastDur = dur
		attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "error", DurationMs: dur.Milliseconds(), ErrorSummary: errString(callErr)})
		if req.NoFallback || ctx.Err() != nil {
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityAudioSTT, 0, "", dur, callErr, attempts)
			return nil, callErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no audio transcription adapter succeeded")
	}
	r.recordMediaMetric(req.Client, req.Model, lastCand.Provider.Name, lastCand.Model, config.ModalityAudioSTT, 0, "", lastDur, lastErr, attempts)
	return nil, lastErr
}

func (r *Router) ExecuteMusicGen(ctx context.Context, req model.MusicGenRequest) (*model.MusicGenResponse, error) {
	cands, err := r.resolveMediaCandidatesForClient(config.ModalityMusic, req.Model, effectiveTargetProvider(req.TargetProvider, req.Provider), req.NoFallback, req.Client)
	if err != nil {
		return nil, err
	}
	cands, err = r.filterFrozenMediaCandidates(cands, req.Client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var lastCand resolvedCandidate
	var lastDur time.Duration
	counted429 := map[string]bool{}
	attempts := make([]model.AttemptRecord, 0, len(cands))
	for i, c := range cands {
		a, ok := r.mediaAdapterFor(c.Provider)
		if !ok {
			continue
		}
		start := time.Now()
		resp, callErr := a.GenerateMusic(ctx, r.client, c.Provider, c.Model, req)
		dur := time.Since(start)
		callErr = r.redactMediaErr(callErr)
		r.recordMediaPoolOutcome(c.Provider, c.Model, dur, callErr, counted429)
		if callErr == nil && resp != nil {
			resp.ProviderUsed = c.Provider.Name
			resp.ExecutedModel = c.Model
			resp.FailoverUsed = i > 0
			taskID := ""
			if resp.Task != nil {
				if resp.Task.ID == "" {
					resp.Task.ID = newLocalTaskID()
				}
				resp.Task.Client = req.Client
				resp.Task.FillURLAliases()
				taskID = resp.Task.ID
				if r.metrics != nil {
					_ = r.metrics.SaveMediaTask(resp.Task)
				}
			}
			attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "success", DurationMs: dur.Milliseconds()})
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityMusic, 1, taskID, dur, nil, attempts)
			return resp, nil
		}
		lastErr = callErr
		lastCand = c
		lastDur = dur
		attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "error", DurationMs: dur.Milliseconds(), ErrorSummary: errString(callErr)})
		if req.NoFallback || ctx.Err() != nil {
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityMusic, 0, "", dur, callErr, attempts)
			return nil, callErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no music generation adapter succeeded")
	}
	r.recordMediaMetric(req.Client, req.Model, lastCand.Provider.Name, lastCand.Model, config.ModalityMusic, 0, "", lastDur, lastErr, attempts)
	return nil, lastErr
}

func (r *Router) ExecuteCreateMediaTask(ctx context.Context, req model.MediaTaskRequest) (*model.MediaTask, error) {
	mod := config.ModelModality(strings.ToLower(strings.TrimSpace(req.Modality)))
	if mod == "" {
		mod = config.ModalityVideo
	}
	req.Modality = string(mod)
	cands, err := r.resolveMediaCandidatesForClient(mod, req.Model, effectiveTargetProvider(req.TargetProvider, req.Provider), req.NoFallback, req.Client)
	if err != nil {
		return nil, err
	}
	cands, err = r.filterFrozenMediaCandidates(cands, req.Client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var lastCand resolvedCandidate
	var lastDur time.Duration
	counted429 := map[string]bool{}
	attempts := make([]model.AttemptRecord, 0, len(cands))
	for i, c := range cands {
		a, ok := r.mediaAdapterFor(c.Provider)
		if !ok {
			continue
		}
		start := time.Now()
		task, callErr := a.CreateTask(ctx, r.client, c.Provider, c.Model, req)
		dur := time.Since(start)
		callErr = r.redactMediaErr(callErr)
		r.recordMediaPoolOutcome(c.Provider, c.Model, dur, callErr, counted429)
		if callErr == nil && task != nil {
			if task.ID == "" {
				task.ID = newLocalTaskID()
			}
			task.Provider = c.Provider.Name
			task.Model = c.Model
			task.Modality = string(mod)
			task.Client = req.Client
			if task.PromptSummary == "" {
				task.PromptSummary = req.Prompt
			}
			task.FillURLAliases()
			if r.metrics != nil {
				_ = r.metrics.SaveMediaTask(task)
			}
			attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "success", DurationMs: dur.Milliseconds()})
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, mod, 1, task.ID, dur, nil, attempts)
			return task, nil
		}
		lastErr = callErr
		lastCand = c
		lastDur = dur
		attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "error", DurationMs: dur.Milliseconds(), ErrorSummary: errString(callErr)})
		if req.NoFallback || ctx.Err() != nil {
			r.recordMediaMetric(req.Client, req.Model, c.Provider.Name, c.Model, mod, 0, "", dur, callErr, attempts)
			return nil, callErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no media task adapter succeeded")
	}
	r.recordMediaMetric(req.Client, req.Model, lastCand.Provider.Name, lastCand.Model, mod, 0, "", lastDur, lastErr, attempts)
	return nil, lastErr
}

// RefreshMediaTask queries the upstream provider on demand (never on a background timer).
func (r *Router) RefreshMediaTask(ctx context.Context, task *model.MediaTask) (*model.MediaTask, error) {
	if task == nil || task.IsTerminal() || strings.TrimSpace(task.UpstreamTaskID) == "" {
		return task, nil
	}
	cfg := r.getConfig()
	if cfg == nil {
		return task, nil
	}
	var prov *config.ProviderConfig
	for i := range cfg.Providers {
		if strings.EqualFold(cfg.Providers[i].Name, task.Provider) {
			prov = &cfg.Providers[i]
			break
		}
	}
	if prov == nil {
		return task, fmt.Errorf("provider %q no longer configured", task.Provider)
	}
	a, ok := r.mediaAdapterFor(*prov)
	if !ok {
		return task, fmt.Errorf("provider %q does not support media task queries", prov.Name)
	}
	updated, err := a.GetTask(ctx, r.client, *prov, task)
	if err != nil {
		return task, r.redactMediaErr(err)
	}
	if updated != nil {
		updated.FillURLAliases()
		if r.metrics != nil {
			_ = r.metrics.SaveMediaTask(updated)
		}
		return updated, nil
	}
	return task, nil
}

func (r *Router) OpenMediaTaskContent(ctx context.Context, task *model.MediaTask) (io.ReadCloser, string, error) {
	if task == nil {
		return nil, "", errors.New("nil task")
	}
	cfg := r.getConfig()
	if cfg == nil {
		return nil, "", errors.New("gateway config unavailable")
	}
	var prov *config.ProviderConfig
	for i := range cfg.Providers {
		if strings.EqualFold(cfg.Providers[i].Name, task.Provider) {
			prov = &cfg.Providers[i]
			break
		}
	}
	if prov == nil {
		if task.OutputURL != "" {
			return adapter.OpenSafeMediaStream(ctx, r.client, task.OutputURL, adapter.MaxMediaDownloadBytes, nil)
		}
		return nil, "", fmt.Errorf("provider %q no longer configured", task.Provider)
	}
	a, ok := r.mediaAdapterFor(*prov)
	if !ok {
		if task.OutputURL != "" {
			return adapter.OpenSafeMediaStream(ctx, r.client, task.OutputURL, adapter.MaxMediaDownloadBytes, nil)
		}
		return nil, "", fmt.Errorf("provider %q does not support media content fetch", prov.Name)
	}
	rc, ct, err := a.FetchTaskContent(ctx, r.client, *prov, task)
	if err != nil {
		return nil, "", r.redactMediaErr(err)
	}
	return rc, ct, nil
}

func effectiveTargetProvider(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

const syncStructuredFailoverTimeout = 8 * time.Second

func (r *Router) ExecuteEmbeddings(ctx context.Context, req model.EmbeddingRequest) (*model.EmbeddingResponse, error) {
	cands, err := r.resolveMediaCandidatesForClient(config.ModalityEmbedding, req.Model, effectiveTargetProvider(req.TargetProvider, req.Provider), req.NoFallback, req.Client)
	if err != nil {
		return nil, err
	}
	cands, err = r.filterFrozenMediaCandidates(cands, req.Client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var lastCand resolvedCandidate
	var lastDur time.Duration
	counted429 := map[string]bool{}
	attempts := make([]model.AttemptRecord, 0, len(cands))
	for i, c := range cands {
		a, ok := r.mediaAdapterFor(c.Provider)
		if !ok {
			continue
		}
		eg, ok := a.(adapter.EmbeddingGenerator)
		if !ok {
			continue
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if !req.NoFallback && i < len(cands)-1 {
			attemptCtx, cancel = context.WithTimeout(ctx, syncStructuredFailoverTimeout)
		}
		start := time.Now()
		resp, callErr := eg.GenerateEmbeddings(attemptCtx, r.client, c.Provider, c.Model, req)
		if cancel != nil {
			cancel()
		}
		dur := time.Since(start)
		callErr = r.redactMediaErr(callErr)
		r.recordMediaPoolOutcome(c.Provider, c.Model, dur, callErr, counted429)
		if callErr == nil && resp != nil {
			resp.ProviderUsed = c.Provider.Name
			resp.ExecutedModel = c.Model
			resp.FailoverUsed = i > 0
			attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "success", DurationMs: dur.Milliseconds()})
			r.recordMediaMetricWithTokens(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityEmbedding, len(resp.Data), resp.Usage.PromptTokens, "", dur, nil, attempts)
			return resp, nil
		}
		lastErr = callErr
		lastCand = c
		lastDur = dur
		attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "error", DurationMs: dur.Milliseconds(), ErrorSummary: errString(callErr)})
		if req.NoFallback || ctx.Err() != nil {
			r.recordMediaMetricWithTokens(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityEmbedding, 0, 0, "", dur, callErr, attempts)
			return nil, callErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no embedding adapter succeeded")
	}
	r.recordMediaMetricWithTokens(req.Client, req.Model, lastCand.Provider.Name, lastCand.Model, config.ModalityEmbedding, 0, 0, "", lastDur, lastErr, attempts)
	return nil, lastErr
}

func (r *Router) ExecuteDecisions(ctx context.Context, req model.DecisionRequest) (*model.DecisionResponse, error) {
	cands, err := r.resolveMediaCandidatesForClient(config.ModalityDecision, req.Model, effectiveTargetProvider(req.TargetProvider, req.Provider), req.NoFallback, req.Client)
	if err != nil {
		return nil, err
	}
	cands, err = r.filterFrozenMediaCandidates(cands, req.Client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var lastCand resolvedCandidate
	var lastDur time.Duration
	counted429 := map[string]bool{}
	attempts := make([]model.AttemptRecord, 0, len(cands))
	for i, c := range cands {
		a, ok := r.mediaAdapterFor(c.Provider)
		if !ok {
			continue
		}
		de, ok := a.(adapter.DecisionEvaluator)
		if !ok {
			continue
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if !req.NoFallback && i < len(cands)-1 {
			attemptCtx, cancel = context.WithTimeout(ctx, syncStructuredFailoverTimeout)
		}
		start := time.Now()
		resp, callErr := de.EvaluateDecisions(attemptCtx, r.client, c.Provider, c.Model, req)
		if cancel != nil {
			cancel()
		}
		dur := time.Since(start)
		callErr = r.redactMediaErr(callErr)
		r.recordMediaPoolOutcome(c.Provider, c.Model, dur, callErr, counted429)
		if callErr == nil && resp != nil {
			resp.ProviderUsed = c.Provider.Name
			resp.ExecutedModel = c.Model
			resp.FailoverUsed = i > 0
			attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "success", DurationMs: dur.Milliseconds()})
			r.recordMediaMetricWithTokens(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityDecision, len(resp.Answers), resp.Usage.TotalInputTokens, "", dur, nil, attempts)
			return resp, nil
		}
		lastErr = callErr
		lastCand = c
		lastDur = dur
		attempts = append(attempts, model.AttemptRecord{Ordinal: i + 1, Provider: c.Provider.Name, Model: c.Model, Outcome: "error", DurationMs: dur.Milliseconds(), ErrorSummary: errString(callErr)})
		if req.NoFallback || ctx.Err() != nil {
			r.recordMediaMetricWithTokens(req.Client, req.Model, c.Provider.Name, c.Model, config.ModalityDecision, 0, 0, "", dur, callErr, attempts)
			return nil, callErr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no decision evaluation adapter succeeded")
	}
	r.recordMediaMetricWithTokens(req.Client, req.Model, lastCand.Provider.Name, lastCand.Model, config.ModalityDecision, 0, 0, "", lastDur, lastErr, attempts)
	return nil, lastErr
}

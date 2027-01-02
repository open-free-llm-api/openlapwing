package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/telemetry"
	"github.com/open-free-llm-api/lapwing/internal/trace"
)

var urlUserInfoPattern = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/\s@]+@`)

func (s *Server) sanitizeCloudCallbackError(err error) string {
	if err == nil {
		return ""
	}
	var secrets []string
	if cfg := s.GetConfig(); cfg != nil && strings.TrimSpace(cfg.ProxyURL) != "" {
		if u, parseErr := url.Parse(strings.TrimSpace(cfg.ProxyURL)); parseErr == nil && u.User != nil {
			if pw, ok := u.User.Password(); ok && pw != "" {
				secrets = append(secrets, pw, url.QueryEscape(pw))
			}
		}
	}
	msg := trace.Redact(err, secrets...).Error()
	return urlUserInfoPattern.ReplaceAllString(msg, "${1}[REDACTED]@")
}

func (s *Server) Cloud() *cloud.Manager {
	return s.cloud
}

// EnqueueDeepLink parses a lapwing:// URL and queues it for explicit user confirmation in the UI.
func (s *Server) EnqueueDeepLink(rawURL string) error {
	req, err := cloud.ParseDeepLink(rawURL)
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	req.ID = hex.EncodeToString(nonce[:])
	s.deepLinkMu.Lock()
	s.pendingDeepLink = req
	s.deepLinkMu.Unlock()
	return nil
}

func (s *Server) getActiveScopeUID() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeScopeUID
}

func (s *Server) effectiveCloudScopeUID() string {
	if s == nil || s.cloud == nil {
		return ""
	}
	st := s.cloud.Status()
	if !st.LoggedIn {
		return ""
	}
	return config.NormalizeScopeUID(st.UserID)
}

func (s *Server) onCloudSessionCleared(prevUID string) {
	if s == nil {
		return
	}
	if err := s.reconcileAccountScope("session_revoked"); err != nil {
		log.Printf("[Cloud] failed to reconcile account scope after session revocation (prev=%q): %v", prevUID, err)
	}
}

func (s *Server) reconcileAccountScope(reason string) error {
	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()
	return s.reconcileAccountScopeLocked(reason)
}

// reconcileAccountScopeLocked switches the active in-memory config, router, health cache,
// direct-mode agent credentials, and gateway-mode agent model lists to the current cloud scope.
// Caller must hold s.configWriteMu.
func (s *Server) reconcileAccountScopeLocked(reason string) error {
	prevCfg := s.GetConfig()
	targetUID := s.effectiveCloudScopeUID()

	nextCfg, err := config.LoadConfig(s.getConfigPath())
	if err != nil {
		// Fall back to cloning the non-provider device fields if config file is unavailable (e.g. pure in-memory tests).
		if prevCfg != nil {
			nextCfg = prevCfg.Clone()
			nextCfg.Providers = nil
			nextCfg.ActiveProviders = nil
		} else {
			return fmt.Errorf("load config for account scope reconcile: %w", err)
		}
	}
	if prevCfg != nil {
		if nextCfg.DBPath == "" {
			nextCfg.DBPath = prevCfg.DBPath
		}
		if nextCfg.APIKey == "" && prevCfg.APIKey != "" {
			nextCfg.APIKey = prevCfg.APIKey
		}
	}

	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.LoadSecretsAndProvidersForScope(s.metrics.DB(), nextCfg, targetUID); err != nil {
			return fmt.Errorf("load providers for scope %q: %w", targetUID, err)
		}
		if nextCfg.SanitizeActiveProviders() {
			_ = config.SaveSecretsAndProvidersForScope(s.metrics.DB(), nextCfg.DBPath, nextCfg, targetUID, false)
		}
	} else {
		// No DB attached (minimal unit test): drop cloud providers belonging to other scopes.
		if prevCfg != nil {
			kept := make([]config.ProviderConfig, 0, len(prevCfg.Providers))
			keptNames := make(map[string]bool)
			for _, p := range prevCfg.Providers {
				if !p.IsCloudManaged() || (targetUID != "" && p.EffectiveCloudOwnerUID() == targetUID) {
					kept = append(kept, p)
					keptNames[p.Name] = true
				}
			}
			nextCfg.Providers = kept
			if prevCfg.ActiveProviders != nil {
				active := make([]string, 0, len(prevCfg.ActiveProviders))
				for _, a := range prevCfg.ActiveProviders {
					if keptNames[a] {
						active = append(active, a)
					}
				}
				nextCfg.ActiveProviders = active
			}
		}
		nextCfg.SanitizeActiveProviders()
	}

	// Identify every cloud provider leaving the active view (or changing owner under the same name).
	nextByLower := make(map[string]config.ProviderConfig, len(nextCfg.Providers))
	for _, p := range nextCfg.Providers {
		nextByLower[strings.ToLower(strings.TrimSpace(p.Name))] = p
	}
	var revokedCloudNames []string
	var healthResetNames []string
	if prevCfg != nil {
		for _, oldP := range prevCfg.Providers {
			if !oldP.IsCloudManaged() {
				continue
			}
			newP, stillPresent := nextByLower[strings.ToLower(strings.TrimSpace(oldP.Name))]
			sameOwner := stillPresent && newP.IsCloudManaged() &&
				newP.EffectiveCloudOwnerUID() == oldP.EffectiveCloudOwnerUID() &&
				newP.EffectiveSource() == oldP.EffectiveSource()
			if !sameOwner {
				revokedCloudNames = append(revokedCloudNames, oldP.Name)
				healthResetNames = append(healthResetNames, oldP.Name)
			}
		}
	}

	// Revoke plaintext keys written by Direct Mode coding agents before publishing the new scope.
	if len(revokedCloudNames) > 0 {
		s.revokeDirectAgentsForProviders(revokedCloudNames)
	}

	s.mu.Lock()
	s.cfg = nextCfg.Clone()
	s.activeScopeUID = targetUID
	if s.metrics != nil {
		for _, name := range healthResetNames {
			s.metrics.ClearProviderHealth(name)
		}
	}
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()

	if s.router != nil {
		s.router.ClearAffinity()
		s.router.UpdateConfig(cfgSnapshot)
	}

	s.syncConfiguredAgentsWithPrev(prevCfg, cfgSnapshot)
	log.Printf("[Cloud] reconciled account scope (reason=%s scope_present=%t providers=%d revoked_cloud=%d)",
		reason, targetUID != "", len(cfgSnapshot.Providers), len(revokedCloudNames))
	return nil
}

func (s *Server) applyCloudConfigChange(nextCfg *config.Config, scopeUID string) error {
	// Never persist or route providers missing required credentials as active.
	nextCfg.SanitizeActiveProviders()
	cleanScope := config.NormalizeScopeUID(scopeUID)
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersForScope(s.metrics.DB(), nextCfg.DBPath, nextCfg, cleanScope, true); err != nil {
			return err
		}
	}
	if err := config.SaveConfig(s.getConfigPath(), nextCfg); err != nil {
		return err
	}

	s.mu.Lock()
	s.cfg = nextCfg.Clone()
	s.activeScopeUID = cleanScope
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()

	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}

	s.syncConfiguredAgents(cfgSnapshot)
	return nil
}

func (s *Server) performCloudSync(ctx context.Context) (cloud.SyncResult, error) {
	if s.cloud == nil {
		return cloud.SyncResult{}, errors.New("cloud manager not initialized")
	}
	s.cloudSyncMu.Lock()
	defer s.cloudSyncMu.Unlock()

	// Pin (uid, authEpoch) BEFORE the first upstream call so concurrent account switches
	// cannot write account A's Plus catalog into account B's partition or overwrite B's catalog version.
	rawPinnedUID, _, pinnedEpoch, loggedIn, _ := s.cloud.AuthSnapshot()
	pinnedUID := config.NormalizeScopeUID(rawPinnedUID)
	if !loggedIn || pinnedUID == "" {
		return cloud.SyncResult{}, cloud.ErrNotLoggedIn
	}

	state, err := s.cloud.RefreshAccount(ctx)
	if err != nil {
		return cloud.SyncResult{}, err
	}
	curUID, _, curEpoch, curLoggedIn, curIsPro := s.cloud.AuthSnapshot()
	if !curLoggedIn || config.NormalizeScopeUID(curUID) != pinnedUID || curEpoch != pinnedEpoch {
		return cloud.SyncResult{}, cloud.ErrSessionRevoked
	}
	if !curIsPro {
		return cloud.SyncResult{}, proRequiredErrorFromAccountState(state)
	}
	// Update the public directory and only Vault entries previously selected by this account.
	catalog, err := s.cloud.ImportResources(ctx, "catalog", "update", nil)
	if err != nil {
		return cloud.SyncResult{}, err
	}
	curCfgForSync := s.GetConfig()
	if s.getActiveScopeUID() != pinnedUID {
		return cloud.SyncResult{}, cloud.ErrSessionRevoked
	}
	if err := cloud.ValidateCatalogSyncShrinkage(curCfgForSync, catalog.Providers); err != nil {
		log.Printf("[Cloud] %v", err)
		return cloud.SyncResult{}, err
	}
	var ids []string
	for _, p := range curCfgForSync.Providers {
		if remoteID, ok := cloud.ExtractVaultRemoteID(p, pinnedUID); ok {
			ids = append(ids, remoteID)
		}
	}
	if len(ids) > 0 {
		preview, err := s.cloud.PreviewResources(ctx, "vault")
		if err != nil {
			return cloud.SyncResult{}, err
		}
		available := map[string]bool{}
		for _, p := range preview.Providers {
			available[p.ID] = true
		}
		var selected []string
		for _, id := range ids {
			if available[id] {
				selected = append(selected, id)
			}
		}
		const maxBatch = 100
		for start := 0; start < len(selected); start += maxBatch {
			end := start + maxBatch
			if end > len(selected) {
				end = len(selected)
			}
			vault, err := s.cloud.ImportResources(ctx, "vault", "", selected[start:end])
			if err != nil {
				return cloud.SyncResult{}, err
			}
			catalog.Providers = append(catalog.Providers, vault.Providers...)
		}
	}

	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()
	curUID, _, curEpoch, curLoggedIn, _ = s.cloud.AuthSnapshot()
	if !curLoggedIn || config.NormalizeScopeUID(curUID) != pinnedUID || curEpoch != pinnedEpoch || s.getActiveScopeUID() != pinnedUID {
		return cloud.SyncResult{}, cloud.ErrSessionRevoked
	}
	next, result := cloud.UpsertImportedProviders(s.GetConfig(), catalog.Providers, pinnedUID)
	if err := s.applyCloudConfigChange(next, pinnedUID); err != nil {
		return cloud.SyncResult{}, err
	}
	if !s.cloud.MarkImportedIfMatch(rawPinnedUID, pinnedEpoch, catalog.CatalogVersion, true) {
		return cloud.SyncResult{}, cloud.ErrSessionRevoked
	}
	result.NotModified = catalog.NotModified
	result.SyncedAt = s.cloud.Status().LastSyncAt
	return result, nil
}

func (s *Server) handleAPICloudStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		_ = json.NewEncoder(w).Encode(cloud.Session{})
		return
	}
	_ = json.NewEncoder(w).Encode(s.cloud.Status())
}

func (s *Server) handleAPICloudLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	s.mu.RLock()
	port := s.listenPort
	s.mu.RUnlock()
	if port == "" {
		port = config.DefaultPort
	}
	authURL, err := s.cloud.StartLogin(port)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		OpenBrowser bool `json:"open_browser"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.OpenBrowser {
		if err := openExternalStarter(authURL); err != nil {
			log.Printf("[Cloud] failed to open external browser for OAuth login: %v", err)
		}
	}
	s.trackCloudSync("login_started")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"auth_url": authURL,
	})
}

func (s *Server) handleAPICloudCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		http.Error(w, "cloud manager not initialized", http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	code := q.Get("code")
	state := q.Get("state")
	if oauthErr := strings.TrimSpace(q.Get("error")); oauthErr != "" {
		s.cloud.DiscardPendingAuth(state)
		s.trackCloudSync("login_failed")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		msg := "FreeLLM.net authorization was cancelled. Close this window and try again."
		if oauthErr != "access_denied" {
			msg = "FreeLLM.net returned an error: " + html.EscapeString(oauthErr)
		}
		fmt.Fprintf(w, `<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding:60px"><h2>FreeLLM.net Not Authorized</h2><p>%s</p></body></html>`, msg)
		return
	}

	_, err := s.cloud.HandleCallback(r.Context(), code, state)
	if err != nil {
		s.trackCloudSync("login_failed")
		safeErrText := html.EscapeString(s.sanitizeCloudCallbackError(err))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		if errors.Is(err, cloud.ErrCallbackRetryable) {
			fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>FreeLLM.net Authorization Failed</title></head><body style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;text-align:center;padding:56px 24px;color:#1e293b;max-width:560px;margin:0 auto;line-height:1.6"><h2 style="margin-bottom:12px">FreeLLM.net Authorization Failed</h2><p style="color:#b91c1c;background:#fef2f2;border:1px solid #fecaca;border-radius:10px;padding:10px 14px;font-family:monospace;font-size:13px;word-break:break-word">%s</p><p style="font-size:14px;color:#475569;margin-top:16px">Your browser signed in to FreeLLM.net, but the local OpenLapwing service could not reach FreeLLM.net directly (for example, if your ISP blocks certain Cloudflare edge IPs or your browser uses a separate VPN extension / DNS-over-HTTPS).</p><p style="font-size:13px;color:#64748b">You can click <b>Retry Token Exchange</b> below, or configure a local proxy in <b>OpenLapwing &rarr; Settings &rarr; Upstream HTTP / SOCKS5 Proxy URL</b> (e.g. <code>http://127.0.0.1:7890</code>) and then click Retry without signing in again.</p><div style="margin-top:22px;display:flex;gap:12px;justify-content:center"><button onclick="window.location.reload()" style="padding:10px 20px;border-radius:10px;border:none;background:#7c3aed;color:#fff;font-weight:600;font-size:14px;cursor:pointer">Retry Token Exchange</button><a href="/" style="padding:10px 18px;border-radius:10px;border:1px solid #cbd5e1;color:#334155;text-decoration:none;font-size:14px">Open Dashboard</a></div></body></html>`, safeErrText)
			return
		}
		fmt.Fprintf(w, `<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding:60px"><h2>FreeLLM.net Authorization Failed</h2><p>%s</p></body></html>`, safeErrText)
		return
	}

	s.trackCloudSync("login_succeeded")
	if err := s.reconcileAccountScope("cloud_login"); err != nil {
		log.Printf("[Cloud] failed to reconcile account scope on login: %v", err)
	}
	s.mu.RLock()
	onLoginComplete := s.onCloudLoginComplete
	s.mu.RUnlock()
	if onLoginComplete != nil {
		onLoginComplete()
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding:60px"><h2>Sign-In Successful</h2><p>Connected to FreeLLM.net. You can return to Lapwing.</p><script>if(window.history&&window.history.replaceState){window.history.replaceState(null,"","/api/cloud/callback");}setTimeout(function(){window.close()},1200);</script></body></html>`))
}

func (s *Server) handleAPICloudSync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	res, err := s.performCloudSync(r.Context())
	if err != nil {
		code := "sync_failed"
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, cloud.ErrNotLoggedIn):
			code = "not_logged_in"
			status = http.StatusUnauthorized
		case errors.Is(err, cloud.ErrProRequired):
			code = "pro_required"
			status = http.StatusPaymentRequired
			s.trackCloudSync("pro_gate_hit")
		case errors.Is(err, cloud.ErrSessionRevoked):
			code = "session_revoked"
			status = http.StatusUnauthorized
		}
		writeCloudErrorPayload(w, status, code, err, true)
		return
	}
	s.trackCloudSync("sync")
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleAPICloudLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	s.configWriteMu.Lock()
	wasLoggedIn := s.cloud != nil && s.cloud.Status().LoggedIn
	var revokeBaseURL, revokeToken string
	if s.cloud != nil {
		revokeBaseURL, revokeToken = s.cloud.LogoutLocal()
	}
	if err := s.reconcileAccountScopeLocked("cloud_logout"); err != nil {
		log.Printf("[Cloud] failed to reconcile account scope on logout: %v", err)
	}
	s.configWriteMu.Unlock()

	// Perform remote token revocation AFTER releasing s.configWriteMu so slow/unreachable
	// upstream networks cannot delay local isolation or block concurrent config writes.
	if s.cloud != nil && revokeToken != "" {
		s.cloud.RevokeToken(r.Context(), revokeBaseURL, revokeToken)
	}
	if wasLoggedIn {
		s.trackCloudSync("logout")
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

var (
	allowedCloudFunnelEventTypes = map[string]struct{}{
		"paywall_impression": {},
		"paywall_cta_click":  {},
	}
	allowedCloudFunnelSurfaces = map[string]struct{}{
		"vault_limit":      {},
		"catalog_update":   {},
		"plus_provider":    {},
		"auto_sync":        {},
		"settings_upgrade": {},
		"account_menu":     {},
	}
)

// WaitFunnelEvents blocks until all in-flight detached funnel-event goroutines finish
// or ctx expires. Used by tests for deterministic assertions without sleeps.
func (s *Server) WaitFunnelEvents(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.funnelWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Server) handleAPICloudFunnelEvent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	var body struct {
		EventType      string `json:"event_type"`
		TriggerSurface string `json:"trigger_surface"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	body.EventType = strings.TrimSpace(body.EventType)
	body.TriggerSurface = strings.TrimSpace(body.TriggerSurface)
	if _, ok := allowedCloudFunnelEventTypes[body.EventType]; !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, ok := allowedCloudFunnelSurfaces[body.TriggerSurface]; !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Respect both Settings telemetry toggle and DO_NOT_TRACK / LAPWING_TELEMETRY=0.
	if !s.isTelemetryConfigEnabled() || telemetry.IsEnvDisabled() {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Logged-in Free users ONLY. Pin auth token and epoch before spawning the async goroutine
	// so a concurrent logout/account switch can never misattribute telemetry to a different account.
	if s.cloud == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_, pinnedToken, pinnedEpoch, loggedIn, isPro := s.cloud.AuthSnapshot()
	if !loggedIn || pinnedToken == "" || isPro {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	st := s.cloud.Status()

	// Acquire non-blocking 2-slot semaphore + in-memory UTC-day dedupe.
	// Only mark dedupeKey when a semaphore slot is acquired so backpressure does not
	// permanently suppress a distinct event for the entire UTC day.
	s.funnelSentMu.Lock()
	nowFn := s.funnelNow
	if nowFn == nil {
		nowFn = time.Now
	}
	dayUTC := nowFn().UTC().Format("2006-01-02")
	actor := strings.TrimSpace(st.UserID)
	if actor == "" {
		actor = strings.TrimSpace(st.Email)
	}
	if actor == "" {
		actor = "session"
	}
	dedupeKey := actor + "|" + dayUTC + "|" + body.EventType + "|" + body.TriggerSurface

	if s.funnelSem == nil {
		s.funnelSem = make(chan struct{}, 2)
	}
	sem := s.funnelSem
	if s.funnelSent == nil || s.funnelSentDay != dayUTC || len(s.funnelSent) > 256 {
		s.funnelSent = make(map[string]struct{})
		s.funnelSentDay = dayUTC
	}
	if _, dup := s.funnelSent[dedupeKey]; dup {
		s.funnelSentMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	select {
	case sem <- struct{}{}:
		s.funnelSent[dedupeKey] = struct{}{}
	default:
		s.funnelSentMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.funnelSentMu.Unlock()

	// Increment WaitGroup before returning 204 so WaitFunnelEvents cannot race
	// with a client observing the completed response over a real socket.
	s.funnelWG.Add(1)
	w.WriteHeader(http.StatusNoContent)

	go func(tok string, epoch uint64, evType, surface string, slotSem chan struct{}) {
		defer s.funnelWG.Done()
		defer func() { <-slotSem }()
		bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.cloud.ReportFunnelEventWithAuth(bgCtx, tok, epoch, evType, surface)
	}(pinnedToken, pinnedEpoch, body.EventType, body.TriggerSurface, sem)
}

func (s *Server) handleAPIDeepLinkPending(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	s.deepLinkMu.Lock()
	pending := s.pendingDeepLink
	s.deepLinkMu.Unlock()
	if pending == nil {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"pending": nil})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"pending": pending})
}

func (s *Server) handleAPIDeepLinkDismiss(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	s.deepLinkMu.Lock()
	s.pendingDeepLink = nil
	s.deepLinkMu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func (s *Server) handleAPIDeepLinkConfirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	var req struct {
		ID        string `json:"id"`
		APIKey    string `json:"api_key"`
		AccountID string `json:"account_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()

	s.deepLinkMu.Lock()
	pending := s.pendingDeepLink
	s.deepLinkMu.Unlock()
	if pending == nil {
		writeJSONError(w, http.StatusNotFound, "no pending deep link import")
		return
	}

	curCfg := s.GetConfig()
	var nextCfg *config.Config
	var importedName string

	if req.ID == "" || req.ID != pending.ID {
		writeJSONError(w, http.StatusConflict, "import changed; review the current import")
		return
	}
	resolvedBaseURL := pending.BaseURL
	if _, isCF, cfErr := resolveCloudflareWorkersAIModelsURL(resolvedBaseURL); isCF && cfErr != "" {
		acctID := strings.TrimSpace(req.AccountID)
		candidate := "https://api.cloudflare.com/client/v4/accounts/" + acctID + "/ai/v1"
		if _, okCF, candErr := resolveCloudflareWorkersAIModelsURL(candidate); !okCF || candErr != "" {
			writeJSONError(w, http.StatusBadRequest, "Cloudflare Account ID is required to complete this import")
			return
		}
		resolvedBaseURL = candidate
	}
	nextCfg = curCfg.Clone()
	if nextCfg == nil {
		nextCfg = &config.Config{}
	}
	name := strings.TrimSpace(pending.Name)
	// Never replace an existing provider or reuse its credentials for a new endpoint.
	baseName := name
	for suffix := 2; ; suffix++ {
		found := false
		for _, p := range nextCfg.Providers {
			if strings.EqualFold(p.Name, name) {
				found = true
				break
			}
		}
		if !found {
			break
		}
		name = fmt.Sprintf("%s (%d)", baseName, suffix)
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		apiKey = pending.APIKey
	}

	newProv := config.ProviderConfig{
		Name:     name,
		Label:    pending.Label,
		Type:     pending.ProviderType,
		Source:   config.SourceImported,
		AuthType: "api_key",
		BaseURL:  resolvedBaseURL,
		APIKey:   apiKey,
		Models:   pending.Models,
	}
	nextCfg.Providers = append(nextCfg.Providers, newProv)
	if newProv.HasRequiredCredentials() && nextCfg.ActiveProviders != nil {
		hasActive := false
		for _, a := range nextCfg.ActiveProviders {
			if strings.EqualFold(a, name) {
				hasActive = true
				break
			}
		}
		if !hasActive {
			nextCfg.ActiveProviders = append(nextCfg.ActiveProviders, name)
		}
	}
	importedName = name

	if err := s.applyCloudConfigChange(nextCfg, s.getActiveScopeUID()); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.deepLinkMu.Lock()
	if s.pendingDeepLink == pending {
		s.pendingDeepLink = nil
	}
	s.deepLinkMu.Unlock()

	s.trackCloudSync("deeplink_import")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"name":    importedName,
	})
}

func proRequiredErrorFromAccountState(state *cloud.AccountState) error {
	if state == nil {
		return cloud.ErrProRequired
	}
	return &cloud.ProRequiredError{
		Code:                     "pro_required",
		Message:                  cloud.ErrProRequired.Error(),
		CatalogVersion:           state.CatalogVersion,
		LastCatalogSyncAt:        state.LastCatalogSyncAt,
		CanFreeSync:              state.CanFreeSync,
		HasCatalogChanges:        state.HasCatalogChanges,
		AddedProvidersCount:      state.AddedProvidersCount,
		AddedModelsCount:         state.AddedModelsCount,
		DeprecatedModelsCount:    state.DeprecatedModelsCount,
		DeprecatedProvidersCount: state.DeprecatedProvidersCount,
		FreeCatalogSlugs:         state.FreeCatalogSlugs,
		FreeProviderCount:        state.FreeProviderCount,
		PlusProviderCount:        state.PlusProviderCount,
		TotalProviderCount:       state.TotalProviderCount,
		TotalModelCount:          state.TotalModelCount,
		VaultRequiresPlus:        state.VaultRequiresPlus,
		VaultFreeLimit:           state.VaultFreeLimit,
		VaultImportedIDs:         state.VaultImportedIDs,
	}
}

func writeCloudErrorPayload(w http.ResponseWriter, status int, code string, err error, includeSuccess bool) {
	payload := map[string]any{
		"error": err.Error(),
		"code":  code,
	}
	if includeSuccess {
		payload["success"] = false
	}
	var proErr *cloud.ProRequiredError
	if errors.As(err, &proErr) && proErr != nil {
		if proErr.Reason != "" {
			payload["reason"] = proErr.Reason
		}
		if proErr.CatalogVersion != "" {
			payload["catalog_version"] = proErr.CatalogVersion
		}
		if proErr.LastCatalogSyncAt != "" {
			payload["last_catalog_sync_at"] = proErr.LastCatalogSyncAt
		}
		if proErr.CanFreeSync != nil {
			payload["can_free_sync"] = *proErr.CanFreeSync
		}
		if proErr.HasCatalogChanges != nil {
			payload["has_catalog_changes"] = *proErr.HasCatalogChanges
		}
		if proErr.AddedProvidersCount > 0 {
			payload["added_providers_count"] = proErr.AddedProvidersCount
		}
		if proErr.AddedModelsCount > 0 {
			payload["added_models_count"] = proErr.AddedModelsCount
		}
		if proErr.DeprecatedModelsCount > 0 {
			payload["deprecated_models_count"] = proErr.DeprecatedModelsCount
		}
		if proErr.DeprecatedProvidersCount > 0 {
			payload["deprecated_providers_count"] = proErr.DeprecatedProvidersCount
		}
		if len(proErr.FreeCatalogSlugs) > 0 {
			payload["free_catalog_slugs"] = proErr.FreeCatalogSlugs
		}
		if proErr.FreeProviderCount > 0 {
			payload["free_provider_count"] = proErr.FreeProviderCount
		}
		if proErr.PlusProviderCount > 0 {
			payload["plus_provider_count"] = proErr.PlusProviderCount
		}
		if proErr.TotalProviderCount > 0 {
			payload["total_provider_count"] = proErr.TotalProviderCount
		}
		if proErr.TotalModelCount > 0 {
			payload["total_model_count"] = proErr.TotalModelCount
		}
		if proErr.VaultRequiresPlus != nil {
			payload["vault_requires_plus"] = *proErr.VaultRequiresPlus
		}
		if proErr.VaultFreeLimit > 0 {
			payload["vault_free_limit"] = proErr.VaultFreeLimit
		}
		if len(proErr.VaultImportedIDs) > 0 {
			payload["vault_imported_ids"] = proErr.VaultImportedIDs
		}
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func cloudAPIError(w http.ResponseWriter, err error) {
	status, code := http.StatusBadGateway, "cloud_failed"
	switch {
	case errors.Is(err, cloud.ErrProRequired):
		status, code = http.StatusPaymentRequired, "pro_required"
	case errors.Is(err, cloud.ErrNotLoggedIn), errors.Is(err, cloud.ErrSessionRevoked):
		status, code = http.StatusUnauthorized, "not_logged_in"
	}
	writeCloudErrorPayload(w, status, code, err, false)
}
func (s *Server) handleAPICloudAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writeJSONError(w, 405, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	state, err := s.cloud.RefreshAccount(r.Context())
	if err != nil {
		cloudAPIError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"session": s.cloud.Status(), "account_state": state})
}
func (s *Server) handleAPICloudResources(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeJSONError(w, 405, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	if r.Method == http.MethodGet {
		kind := r.URL.Query().Get("kind")
		restoreParam := strings.TrimSpace(r.URL.Query().Get("restore"))
		restore := restoreParam == "1" || strings.EqualFold(restoreParam, "true")
		st := s.cloud.Status()
		var (
			preview *cloud.ResourcePreview
			err     error
		)
		if !st.LoggedIn && kind == "catalog" && !restore {
			preview, err = s.cloud.FetchPublicCatalog(r.Context())
		} else {
			preview, err = s.cloud.PreviewResourcesWithOptions(r.Context(), kind, restore)
		}
		if err != nil {
			if errors.Is(err, cloud.ErrProRequired) {
				s.trackCloudSync("pro_gate_hit")
			}
			cloudAPIError(w, err)
			return
		}
		st = s.cloud.Status()
		if !st.LoggedIn {
			cloud.AnnotateResourcePreview(preview, s.GetConfig(), "", "")
		} else {
			cloud.AnnotateResourcePreview(preview, s.GetConfig(), st.UserID, st.CatalogVersion)
		}
		_ = json.NewEncoder(w).Encode(preview)
		return
	}
	var body struct {
		Kind string   `json:"kind"`
		Mode string   `json:"mode"`
		IDs  []string `json:"ids"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body) != nil {
		writeJSONError(w, 400, "Invalid request")
		return
	}
	if (body.Kind != "vault" && body.Kind != "catalog") ||
		(body.Kind == "vault" && (len(body.IDs) == 0 || len(body.IDs) > 100)) ||
		(body.Kind == "catalog" && body.Mode != "claim" && body.Mode != "update" && body.Mode != "restore") {
		writeJSONError(w, 400, "Invalid selection")
		return
	}
	rawExpectedUID, _, expectedEpoch, loggedIn, _ := s.cloud.AuthSnapshot()
	expectedUID := config.NormalizeScopeUID(rawExpectedUID)
	if !loggedIn || expectedUID == "" {
		cloudAPIError(w, cloud.ErrNotLoggedIn)
		return
	}
	payload, err := s.cloud.ImportResources(r.Context(), body.Kind, body.Mode, body.IDs)
	if err != nil {
		if errors.Is(err, cloud.ErrProRequired) {
			s.trackCloudSync("pro_gate_hit")
		}
		cloudAPIError(w, err)
		return
	}

	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()
	curUID, _, curEpoch, curLoggedIn, _ := s.cloud.AuthSnapshot()
	if !curLoggedIn || config.NormalizeScopeUID(curUID) != expectedUID || curEpoch != expectedEpoch || s.getActiveScopeUID() != expectedUID {
		cloudAPIError(w, cloud.ErrSessionRevoked)
		return
	}
	providersToImport := payload.Providers
	if body.Kind == "catalog" && len(body.IDs) > 0 {
		selectedSet := make(map[string]bool, len(body.IDs))
		for _, id := range body.IDs {
			selectedSet[id] = true
		}
		filtered := make([]cloud.CloudProvider, 0, len(body.IDs))
		for _, p := range payload.Providers {
			if selectedSet[p.CloudID] || selectedSet[p.Slug] || selectedSet[p.Name] {
				filtered = append(filtered, p)
			}
		}
		providersToImport = filtered
	}
	next, result := cloud.UpsertImportedProviders(s.GetConfig(), providersToImport, expectedUID)
	if err := s.applyCloudConfigChange(next, expectedUID); err != nil {
		cloudAPIError(w, err)
		return
	}
	version := ""
	if body.Kind == "catalog" {
		version = payload.CatalogVersion
	}
	s.cloud.MarkImportedIfMatch(rawExpectedUID, expectedEpoch, version, body.Kind == "catalog" && (body.Mode == "claim" || body.Mode == "update"))
	result.NotModified = payload.NotModified
	result.SyncedAt = s.cloud.Status().LastSyncAt
	switch {
	case body.Kind == "vault":
		s.trackCloudSync("vault_import")
	case body.Kind == "catalog" && body.Mode == "claim":
		s.trackCloudSync("catalog_claim")
	case body.Kind == "catalog" && body.Mode == "update":
		s.trackCloudSync("catalog_update")
	case body.Kind == "catalog" && body.Mode == "restore":
		s.trackCloudSync("catalog_restore")
	default:
		s.trackCloudSync("sync")
	}
	_ = json.NewEncoder(w).Encode(result)
}
func (s *Server) handleAPICloudPreferences(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, 405, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	var body struct {
		AutoSync bool `json:"auto_sync"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		writeJSONError(w, 400, "Invalid request")
		return
	}
	if body.AutoSync {
		if _, err := s.cloud.RefreshAccount(r.Context()); err != nil {
			if errors.Is(err, cloud.ErrProRequired) {
				s.trackCloudSync("pro_gate_hit")
			}
			cloudAPIError(w, err)
			return
		}
	}
	if err := s.cloud.SetAutoSync(body.AutoSync); err != nil {
		if errors.Is(err, cloud.ErrProRequired) {
			s.trackCloudSync("pro_gate_hit")
		}
		cloudAPIError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(s.cloud.Status())
}

const (
	cloudAutoSyncInterval   = 24 * time.Hour
	cloudAutoSyncRetryDelay = time.Hour
)

func shouldRunCloudAutoSync(session cloud.Session, lastFailedAttempt, now time.Time) bool {
	if !session.LoggedIn || !session.AutoSync {
		return false
	}
	if session.LastSyncAt > 0 {
		if now.Sub(time.Unix(session.LastSyncAt, 0)) < cloudAutoSyncInterval {
			return false
		}
	}
	if !lastFailedAttempt.IsZero() && now.Sub(lastFailedAttempt) < cloudAutoSyncRetryDelay {
		return false
	}
	return true
}

// RunCloudAutoSync is owned by the gateway lifecycle, not a browser tab.
// It syncs at most once every 24 hours after the last successful sync (persisted across restarts)
// to avoid fixed-clock traffic spikes, and backs off for 1 hour after transient errors.
func (s *Server) RunCloudAutoSync(ctx context.Context) {
	if s.cloud == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var lastFailedAttempt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			if !shouldRunCloudAutoSync(s.cloud.Status(), lastFailedAttempt, now) {
				continue
			}
			if _, err := s.performCloudSync(ctx); err != nil {
				lastFailedAttempt = now
			} else {
				lastFailedAttempt = time.Time{}
			}
		}
	}
}

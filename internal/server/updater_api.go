package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/updater"
)

func (s *Server) usesCustomUpdateEndpoint() bool {
	if s.updateEndpointURL != "" {
		return true
	}
	if strings.TrimSpace(os.Getenv("LAPWING_UPDATE_URL")) != "" {
		return true
	}
	return strings.TrimSpace(UpdateFeedURL) != ""
}

func (s *Server) detectSelfUpdateSupport() updater.SupportInfo {
	s.updateMu.Lock()
	override := s.updaterSupportOverride
	s.updateMu.Unlock()
	if override != nil {
		return *override
	}
	return updater.DetectSupport(updater.DetectOptions{
		AppMode:        s.getAppMode(),
		AllowCLIWebUI:  false, // Web UI self-update is strictly disabled in CLI/server mode.
		CurrentVersion: Version,
	})
}

func (s *Server) applySelfUpdateMetadata(res *UpdateCheckResult, support updater.SupportInfo, assets []ReleaseAsset) {
	if res == nil {
		return
	}
	res.SelfUpdateSupported = support.Supported
	res.SelfUpdateReason = support.Reason
	res.SelfUpdateDetail = support.Detail
	if !support.Supported {
		return
	}
	assetName := updater.ExpectedAssetName(s.getAppMode(), runtime.GOOS, runtime.GOARCH)
	if assetName == "" {
		return
	}
	res.AssetName = assetName
	if len(assets) == 0 {
		return
	}
	if asset, ok := FindReleaseAsset(assets, assetName); ok {
		res.AssetSize = asset.Size
	} else if res.UpdateAvailable {
		// Older releases published before macOS .zip packaging cannot be applied in-app;
		// gracefully fall back to manual download rather than failing mid-update.
		res.SelfUpdateSupported = false
		res.SelfUpdateReason = "asset_unavailable"
		res.SelfUpdateDetail = assetName
		return
	}
	if _, ok := FindReleaseAsset(assets, "checksums.sha256"); !ok && res.UpdateAvailable {
		res.SelfUpdateSupported = false
		res.SelfUpdateReason = "asset_unavailable"
		res.SelfUpdateDetail = "checksums.sha256"
	}
}

func (s *Server) getUpdater() *updater.Manager {
	support := s.detectSelfUpdateSupport()
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if s.selfUpdater == nil {
		mgr := updater.NewManager(Version, support)
		mgr.SetDBProvider(func() (*sql.DB, string) {
			s.mu.RLock()
			m := s.metrics
			cfg := s.cfg
			s.mu.RUnlock()
			if m == nil || cfg == nil {
				return nil, ""
			}
			return m.DB(), cfg.DBPath
		})
		if s.onUpdateRestart != nil {
			mgr.SetOnRestart(s.onUpdateRestart)
		}
		s.selfUpdater = mgr
	} else {
		s.selfUpdater.SetSupport(support)
	}
	return s.selfUpdater
}

// SetOnUpdateRestartRequest registers the desktop shutdown callback used right
// after an in-app update replaces the binary and spawns the new version.
func (s *Server) SetOnUpdateRestartRequest(cb func()) {
	s.updateMu.Lock()
	s.onUpdateRestart = cb
	mgr := s.selfUpdater
	s.updateMu.Unlock()
	if mgr != nil {
		mgr.SetOnRestart(cb)
	}
}

func (s *Server) syncUpdaterSupport() {
	s.updateMu.Lock()
	mgr := s.selfUpdater
	s.updateMu.Unlock()
	if mgr != nil {
		mgr.SetSupport(s.detectSelfUpdateSupport())
	}
}

func (s *Server) handleAPIUpdateStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	mgr := s.getUpdater()
	_ = json.NewEncoder(w).Encode(mgr.Status())
}

func (s *Server) handleAPIUpdateDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.getAppMode() == "cli" {
		writeJSONError(w, http.StatusForbidden, "in-app update via web UI is disabled in CLI mode; run 'lapwing upgrade' on the host")
		return
	}

	mgr := s.getUpdater()
	support := mgr.Support()
	if !support.Supported {
		writeJSONError(w, http.StatusBadRequest, "in-app self-update is not supported ("+support.Reason+")")
		return
	}

	// Ensure we have up-to-date release metadata & assets cached.
	s.updateMu.Lock()
	cached := s.updateCache
	assets := append([]ReleaseAsset(nil), s.updateAssets...)
	s.updateMu.Unlock()

	var checkRes UpdateCheckResult
	if cached == nil || !cached.UpdateAvailable || len(assets) == 0 {
		checkRes = s.CheckForUpdates(r.Context(), true)
		s.updateMu.Lock()
		assets = append([]ReleaseAsset(nil), s.updateAssets...)
		s.updateMu.Unlock()
	} else {
		checkRes = *cached
	}

	if checkRes.Status != "update_available" || !checkRes.UpdateAvailable || checkRes.LatestVersion == "" {
		writeJSONError(w, http.StatusConflict, "no newer version is currently available")
		return
	}

	meta := &LatestReleaseMetadata{
		Version:         checkRes.LatestVersion,
		ReleaseURL:      checkRes.ReleaseURL,
		DownloadURL:     checkRes.DownloadURL,
		Assets:          assets,
		AllowCustomHost: s.usesCustomUpdateEndpoint(),
	}
	target, err := ResolveReleaseTargetForMode(meta, s.getAppMode(), runtime.GOOS, runtime.GOARCH)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	primaryClient := s.updateClient()
	directClient, _ := s.updateDirectFallbackClient()
	status, err := mgr.StartDownload(target, primaryClient, directClient)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(status)
}

func (s *Server) handleAPIUpdateCancel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	mgr := s.getUpdater()
	_ = json.NewEncoder(w).Encode(mgr.Cancel())
}

func (s *Server) handleAPIUpdateApply(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.getAppMode() == "cli" {
		writeJSONError(w, http.StatusForbidden, "in-app update via web UI is disabled in CLI mode; run 'lapwing upgrade' on the host")
		return
	}
	mgr := s.getUpdater()
	status, err := mgr.ApplyAndRestart(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(status)
}

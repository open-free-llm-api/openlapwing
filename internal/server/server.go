package server

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	stdpath "path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/catalog"
	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/mcphub"
	"github.com/open-free-llm-api/lapwing/internal/media"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
	"github.com/open-free-llm-api/lapwing/internal/telemetry"
	"github.com/open-free-llm-api/lapwing/internal/trace"
	"github.com/open-free-llm-api/lapwing/internal/updater"
	"github.com/open-free-llm-api/lapwing/web"
)

const (
	MaxRequestBodyBytes      int64 = 64 << 20
	MaxDecompressedBodyBytes int64 = 128 << 20 // Cap decompressed payload to block zstd/gzip bombs.
)

var (
	Version             = "0.1.0"
	Commit              = ""
	BuildTime           = ""
	syncLaunchAtLoginFn = config.SyncLaunchAtLogin
	openExternalStarter = defaultOpenExternal
)

func FullVersion() string {
	v := Version
	if Commit != "" {
		v += " (" + Commit + ")"
	}
	return v
}

type Server struct {
	cfg                    *config.Config
	activeScopeUID         string // strictly reflects the cloud owner_uid currently projected in cfg
	configPath             string
	listenPort             string
	listenAllowLAN         bool
	router                 *router.Router
	metrics                *metrics.Manager
	mediaStore             *media.Store
	scoreStore             *catalog.ScoreStore
	scoreRemoteURL         string
	scoreRemoteURLSet      bool
	mcpHub                 *mcphub.Hub
	cloud                  *cloud.Manager
	telemetry              *telemetry.Client
	appMode                string
	upgradedFrom           string
	uiLanguage             string
	client                 *http.Client
	adapters               map[string]adapter.UpstreamAdapter
	paused                 bool
	onLanguageChange       func(lang string)
	onStopRequest          func()
	onCloudLoginComplete   func()
	clipboardWriter        func(text string) error
	quitRestoreOnce        sync.Once
	configWriteMu          sync.Mutex
	cloudSyncMu            sync.Mutex
	deepLinkMu             sync.Mutex
	pendingDeepLink        *cloud.DeepLinkImportRequest
	updateMu               sync.Mutex
	updateCache            *UpdateCheckResult
	updateAssets           []ReleaseAsset
	updateCheckedAt        time.Time
	updateHTTPClient       *http.Client
	updateEndpointURL      string
	updateFallbackURL      string
	selfUpdater            *updater.Manager
	updaterSupportOverride *updater.SupportInfo
	onUpdateRestart        func()
	proxyLimiter           *proxyRateLimiter
	frozenBackoff          *frozenWallBackoff
	funnelSem              chan struct{}
	funnelSentMu           sync.Mutex
	funnelSentDay          string
	funnelSent             map[string]struct{}
	funnelWG               sync.WaitGroup
	funnelNow              func() time.Time
	mu                     sync.RWMutex
}

func (s *Server) SetConfigPath(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.configPath = strings.TrimSpace(path)
}

func (s *Server) getConfigPath() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configPath
}

func (s *Server) GetConfig() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Clone()
}

func (s *Server) SetOnLanguageChange(cb func(lang string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onLanguageChange = cb
}

func (s *Server) SetOnStopRequest(cb func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onStopRequest = cb
}

func (s *Server) SetOnCloudLoginComplete(cb func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onCloudLoginComplete = cb
}

func (s *Server) SetClipboardWriter(fn func(text string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clipboardWriter = fn
}

// SetActiveScopeUID explicitly aligns the server's tracked projected cloud scope
// with the config loaded during boot (e.g. gateway.SetupWithOptions).
func (s *Server) SetActiveScopeUID(uid string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.activeScopeUID = config.NormalizeScopeUID(uid)
	s.mu.Unlock()
}

func (s *Server) AttachMetrics(m *metrics.Manager) {
	s.mu.Lock()
	s.metrics = m
	c := s.cloud
	tc := s.telemetry
	cfg := s.cfg
	s.mu.Unlock()
	if c != nil && m != nil {
		c.AttachDB(m.DB())
		c.SetOnSessionCleared(s.onCloudSessionCleared)
		if m.DB() != nil {
			scope := config.NormalizeScopeUID(cloud.LoadActiveSessionUID(m.DB()))
			s.mu.Lock()
			s.activeScopeUID = scope
			s.mu.Unlock()
		}
	}
	if tc != nil && m != nil {
		tc.AttachDB(m.DB())
	}
	if m != nil && cfg != nil {
		m.SetRetentionDays(cfg.EffectiveLogRetentionDays())
		if days := cfg.EffectiveLogRetentionDays(); days > 0 {
			go func(d int) {
				if st := s.ensureMediaStore(); st != nil {
					_ = st.PruneOlderThan(time.Duration(d) * 24 * time.Hour)
				}
			}(days)
		}
	}
}

func NewServer(cfg *config.Config, r *router.Router, m *metrics.Manager, client *http.Client, adapters map[string]adapter.UpstreamAdapter, configPath string) *Server {
	if client != nil {
		adapter.SetMediaHTTPClient(client)
	}
	allowLAN := false
	port := config.DefaultPort
	if cfg != nil {
		allowLAN = cfg.AllowLAN || cfg.Host == "0.0.0.0"
		if cfg.Port != "" {
			port = cfg.Port
		}
	}
	if m != nil && cfg != nil {
		m.SetRetentionDays(cfg.EffectiveLogRetentionDays())
	}
	// Run initial SQLite SSOT migration when callers (such as unit tests) invoke NewServer directly,
	// preserving any explicit non-empty cfg.APIKey in memory.
	initialScopeUID := ""
	if m != nil && m.DB() != nil && cfg != nil {
		explicitKey := cfg.APIKey
		if cfg.DBPath == "" {
			cfg.DBPath = m.DBPath()
		}
		initialScopeUID = config.NormalizeScopeUID(cloud.LoadActiveSessionUID(m.DB()))
		_ = config.SyncStoreOnBootForScope(m.DB(), cfg.DBPath, strings.TrimSpace(configPath), cfg, initialScopeUID)
		if explicitKey != "" {
			cfg.APIKey = explicitKey
		}
		if r != nil {
			r.UpdateConfig(cfg)
		}
	}
	var dbPtr = func() *cloud.Manager {
		if m != nil {
			return cloud.NewManager(m.DB(), client)
		}
		return cloud.NewManager(nil, client)
	}()
	srv := &Server{
		cfg:            cfg,
		activeScopeUID: initialScopeUID,
		configPath:     strings.TrimSpace(configPath),
		listenPort:     port,
		listenAllowLAN: allowLAN,
		router:         r,
		metrics:        m,
		cloud:          dbPtr,
		appMode:        "cli",
		client:         client,
		adapters:       adapters,
		proxyLimiter:   newProxyRateLimiter(defaultProxyRateLimitFromEnv()),
		frozenBackoff:  newFrozenWallBackoff(defaultFrozenWallDelay),
		funnelSem:      make(chan struct{}, 2),
		funnelSent:     make(map[string]struct{}),
		funnelNow:      time.Now,
	}
	srv.telemetry = srv.newTelemetryClient()
	if dbPtr != nil {
		dbPtr.SetOnSessionCleared(srv.onCloudSessionCleared)
	}
	if m != nil && cfg != nil {
		if days := cfg.EffectiveLogRetentionDays(); days > 0 {
			go func(d int) {
				if st := srv.ensureMediaStore(); st != nil {
					_ = st.PruneOlderThan(time.Duration(d) * 24 * time.Hour)
				}
			}(days)
		}
	}
	return srv
}

func isAllowedHostHeader(hostHeader string, allowLAN bool) bool {
	if hostHeader == "" {
		return true
	}
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if host == "127.0.0.1" || host == "localhost" || host == "::1" || host == "example.com" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			return true
		}
		if allowLAN && ip.IsPrivate() {
			return true
		}
	}
	return false
}

// isAllowedAdminOrigin allows only same-origin hosts and desktop WebViews (wails://, app://), rejecting other localhost ports and Origin: null.
func isAllowedAdminOrigin(origin, hostHeader string, allowLAN bool) bool {
	if origin == "" {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(origin))
	if lower == "null" {
		return false
	}
	if strings.HasPrefix(lower, "wails://") || strings.HasPrefix(lower, "app://") {
		return true
	}
	u, err := url.Parse(lower)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	// Admin routes only permit origins matching the gateway's r.Host port to block cross-port local sites from reading config or secrets.
	originPort := u.Port()
	hostLower := strings.ToLower(strings.TrimSpace(hostHeader))
	if hostLower != "" {
		if !isAllowedHostHeader(hostHeader, allowLAN) {
			return false
		}
		if u.Host == hostLower {
			return true
		}
		_, hostPort, splitErr := net.SplitHostPort(hostLower)
		if splitErr == nil && originPort != "" && originPort == hostPort && isLoopback(u.Hostname()) && isLoopback(hostLower) {
			return true
		}
		return false
	}
	return false
}

// isAllowedProxyOrigin allows local dev origins (e.g. :5173) on /v1/* proxy routes.
func isAllowedProxyOrigin(origin, hostHeader string, allowLAN bool) bool {
	if isAllowedAdminOrigin(origin, hostHeader, allowLAN) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(origin))
	return strings.HasPrefix(lower, "http://127.0.0.1:") || lower == "http://127.0.0.1" ||
		strings.HasPrefix(lower, "http://localhost:") || lower == "http://localhost" ||
		strings.HasPrefix(lower, "http://[::1]:") || lower == "http://[::1]"
}

func setContentTypeByPath(w http.ResponseWriter, path string) {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(lower, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(lower, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(lower, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	case strings.HasSuffix(lower, ".png"):
		w.Header().Set("Content-Type", "image/png")
	case strings.HasSuffix(lower, ".ico"):
		w.Header().Set("Content-Type", "image/x-icon")
	case strings.HasSuffix(lower, ".json"):
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
}

// setRetryAfterHeader emits Retry-After when the router fast-failed because
// every candidate provider is frozen after repeated 429s.
func setRetryAfterHeader(w http.ResponseWriter, err error) {
	var ra interface{ RetryAfterDuration() time.Duration }
	if errors.As(err, &ra) {
		secs := int(ra.RetryAfterDuration().Round(time.Second).Seconds())
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
	}
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func writeOpenAIError(w http.ResponseWriter, status int, errType, errCode, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"error": map[string]interface{}{
			"message": message,
			"type":    errType,
			"code":    errCode,
		},
	})
}

func isProxyInferenceOrModelEndpoint(p string) bool {
	return strings.HasPrefix(p, "/v1/") ||
		strings.HasPrefix(p, "/v1beta/") ||
		p == "/responses" ||
		p == "/chat/completions" ||
		p == "/messages" ||
		p == "/messages/count_tokens" ||
		p == "/embeddings" ||
		p == "/decisions" ||
		p == "/models" ||
		strings.HasPrefix(p, "/models/") ||
		p == "/mcp" ||
		strings.HasPrefix(p, "/mcp/")
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/playground/responses", s.handleResponses)
	mux.HandleFunc("/v1/responses", s.handleResponses)
	mux.HandleFunc("/responses", s.handleResponses)
	mux.HandleFunc("/api/playground/chat", s.handleChatCompletions)
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/v1/messages", s.handleAnthropicMessages)
	mux.HandleFunc("/messages", s.handleAnthropicMessages)
	mux.HandleFunc("/v1/messages/count_tokens", s.handleAnthropicCountTokens)
	mux.HandleFunc("/messages/count_tokens", s.handleAnthropicCountTokens)
	mux.HandleFunc("/v1/models", s.handleModels)
	mux.HandleFunc("/v1/models/", s.handleModels)
	mux.HandleFunc("/v1beta/models", s.handleGeminiEndpoint)
	mux.HandleFunc("/v1beta/models/", s.handleGeminiEndpoint)
	mux.HandleFunc("/models", s.handleModels)
	mux.HandleFunc("/models/", s.handleModels)
	mux.HandleFunc("/api/models", s.handleModels)
	mux.HandleFunc("/api/models/", s.handleModels)

	// Multimodal generation & async task relay endpoints
	mux.HandleFunc("/v1/images/generations", s.handleImageGenerations)
	mux.HandleFunc("/api/playground/images", s.handleImageGenerations)
	mux.HandleFunc("/v1/audio/speech", s.handleAudioSpeech)
	mux.HandleFunc("/api/playground/audio/speech", s.handleAudioSpeech)
	mux.HandleFunc("/v1/audio/transcriptions", s.handleAudioTranscriptions)
	mux.HandleFunc("/api/playground/audio/transcriptions", s.handleAudioTranscriptions)
	mux.HandleFunc("/v1/audio/music", s.handleAudioMusic)
	mux.HandleFunc("/api/playground/audio/music", s.handleAudioMusic)
	mux.HandleFunc("/v1/videos", s.handleVideos)
	mux.HandleFunc("/v1/videos/", s.handleVideos)
	mux.HandleFunc("/v1/video/generations", s.handleVideos)
	mux.HandleFunc("/v1/video/generations/", s.handleVideos)
	mux.HandleFunc("/api/playground/videos", s.handleVideos)
	mux.HandleFunc("/api/playground/videos/", s.handleVideos)
	mux.HandleFunc("/v1/tasks/", s.handleMediaTasks)
	mux.HandleFunc("/api/playground/tasks/", s.handleMediaTasks)
	mux.HandleFunc("/v1/media/", s.handleServeLocalMedia)
	mux.HandleFunc("/api/media/", s.handleServeLocalMedia)
	mux.HandleFunc("/api/media-tasks", s.handleAPIMediaTasksList)
	mux.HandleFunc("/v1/embeddings", s.handleEmbeddings)
	mux.HandleFunc("/embeddings", s.handleEmbeddings)
	mux.HandleFunc("/v1beta/openai/embeddings", s.handleEmbeddings)
	mux.HandleFunc("/api/playground/embeddings", s.handleEmbeddings)
	mux.HandleFunc("/v1/decisions", s.handleDecisions)
	mux.HandleFunc("/decisions", s.handleDecisions)
	mux.HandleFunc("/v1beta/openai/decisions", s.handleDecisions)
	mux.HandleFunc("/v1beta/decisions", s.handleDecisions)
	mux.HandleFunc("/api/playground/decisions", s.handleDecisions)

	// Built-in Streamable HTTP MCP server & agent MCP config endpoints
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("/mcp/lapwing", s.handleMCP)
	mux.HandleFunc("/api/mcp/rpc", s.handleMCP)
	mux.HandleFunc("/api/agents/mcp/status", s.handleAPIMCPAgentStatus)
	mux.HandleFunc("/api/agents/mcp/apply", s.handleAPIMCPAgentApply)
	mux.HandleFunc("/api/agents/mcp/remove", s.handleAPIMCPAgentRemove)
	mux.HandleFunc("/mcp/hub", s.handleMCPHub)
	mux.HandleFunc("/api/mcp/library", s.handleAPIMCPLibrary)
	mux.HandleFunc("/api/mcp/library/delete", s.handleAPIMCPLibraryDelete)
	mux.HandleFunc("/api/mcp/library/toggle", s.handleAPIMCPLibraryToggle)
	mux.HandleFunc("/api/mcp/library/sync", s.handleAPIMCPLibrarySync)
	mux.HandleFunc("/api/mcp/library/resolve", s.handleAPIMCPLibraryResolve)
	mux.HandleFunc("/api/mcp/library/import", s.handleAPIMCPLibraryImport)
	mux.HandleFunc("/api/mcp/library/add-hub", s.handleAPIMCPLibraryAddHub)
	mux.HandleFunc("/api/mcp/templates", s.handleAPIMCPTemplates)
	mux.HandleFunc("/api/mcp/registry/search", s.handleAPIMCPRegistrySearch)
	mux.HandleFunc("/api/skills", s.handleAPISkills)
	mux.HandleFunc("/api/skills/toggle", s.handleAPISkillsToggle)
	mux.HandleFunc("/api/skills/relink", s.handleAPISkillsRelink)
	mux.HandleFunc("/api/skills/search", s.handleAPISkillsSearch)
	mux.HandleFunc("/api/skills/preview", s.handleAPISkillsPreview)
	mux.HandleFunc("/api/skills/install", s.handleAPISkillsInstall)
	mux.HandleFunc("/api/skills/update", s.handleAPISkillsUpdate)
	mux.HandleFunc("/api/skills/uninstall", s.handleAPISkillsUninstall)

	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusFound)
	})
	mux.HandleFunc("/api/health", s.handleAPIHealth)
	mux.HandleFunc("/api/update/check", s.handleAPIUpdateCheck)
	mux.HandleFunc("/api/update/status", s.handleAPIUpdateStatus)
	mux.HandleFunc("/api/update/download", s.handleAPIUpdateDownload)
	mux.HandleFunc("/api/update/cancel", s.handleAPIUpdateCancel)
	mux.HandleFunc("/api/update/apply", s.handleAPIUpdateApply)
	mux.HandleFunc("/api/proxy/test", s.handleAPIProxyTest)
	mux.HandleFunc("/api/stats", s.handleAPIStats)
	mux.HandleFunc("/api/chart", s.handleAPIChart)
	mux.HandleFunc("/api/check-health", s.handleAPICheckHealth)
	mux.HandleFunc("/api/logs", s.handleAPILogs)
	mux.HandleFunc("/api/logs/analytics", s.handleAPILogsAnalytics)
	mux.HandleFunc("/api/logs/sync", s.handleAPILogsSync)
	mux.HandleFunc("/api/logs/clear", s.handleAPILogsClear)
	mux.HandleFunc("/api/config", s.handleAPIConfig)
	mux.HandleFunc("/api/routes", s.handleAPIRoutes)
	mux.HandleFunc("/api/backup/export", s.handleAPIBackupExport)
	mux.HandleFunc("/api/backup/preview", s.handleAPIBackupPreview)
	mux.HandleFunc("/api/backup/import", s.handleAPIBackupImport)
	mux.HandleFunc("/api/agents", s.handleAPIAgents)
	mux.HandleFunc("/api/agents/apply", s.handleAPIAgentApply)
	mux.HandleFunc("/api/agents/apply-provider", s.handleAPIAgentApplyProvider)
	mux.HandleFunc("/api/agents/config-only", s.handleAPIAgentConfigOnly)
	mux.HandleFunc("/api/agents/restore", s.handleAPIAgentRestore)
	mux.HandleFunc("/api/agents/test", s.handleAPIAgentTest)
	mux.HandleFunc("/api/agents/launch-terminal", s.handleAPIAgentLaunchTerminal)
	mux.HandleFunc("/api/providers/test", s.handleAPIProviderTest)
	mux.HandleFunc("/api/providers/unfreeze", s.handleAPIProviderUnfreeze)
	mux.HandleFunc("/api/providers/secret", s.handleAPIProviderSecret)
	mux.HandleFunc("/api/providers/gcp-local-adc", s.handleAPIGCPLocalADC)
	mux.HandleFunc("/api/providers/fetch-models", s.handleAPIFetchModels)
	mux.HandleFunc("/api/providers/models/status", s.handleAPIProviderModelsStatus)
	mux.HandleFunc("/api/models/test", s.handleAPIModelTest)
	mux.HandleFunc("/api/models/scores", s.handleAPIModelScores)
	mux.HandleFunc("/api/ui/settings", s.handleAPIUISettings)
	mux.HandleFunc("/api/telemetry/preview", s.handleAPITelemetryPreview)
	mux.HandleFunc("/api/telemetry/reset-id", s.handleAPITelemetryResetID)
	mux.HandleFunc("/api/open-external", s.handleAPIOpenExternal)
	mux.HandleFunc("/api/gateway/reload", s.handleAPIGatewayReload)
	mux.HandleFunc("/api/gateway/toggle", s.handleAPIGatewayToggle)
	mux.HandleFunc("/api/gateway/stop", s.handleAPIGatewayStop)
	mux.HandleFunc("/api/gateway/protocol-check", s.handleAPIGatewayProtocolCheck)
	mux.HandleFunc("/api/clipboard", s.handleAPIClipboardWrite)
	mux.HandleFunc("/api/cloud/status", s.handleAPICloudStatus)
	mux.HandleFunc("/api/cloud/account", s.handleAPICloudAccount)
	mux.HandleFunc("/api/cloud/resources", s.handleAPICloudResources)
	mux.HandleFunc("/api/cloud/preferences", s.handleAPICloudPreferences)
	mux.HandleFunc("/api/cloud/login", s.handleAPICloudLogin)
	mux.HandleFunc("/api/cloud/callback", s.handleAPICloudCallback)
	mux.HandleFunc("/api/cloud/sync", s.handleAPICloudSync)
	mux.HandleFunc("/api/cloud/logout", s.handleAPICloudLogout)
	mux.HandleFunc("/api/cloud/funnel-event", s.handleAPICloudFunnelEvent)
	mux.HandleFunc("/api/cloud/deeplink/pending", s.handleAPIDeepLinkPending)
	mux.HandleFunc("/api/cloud/deeplink/confirm", s.handleAPIDeepLinkConfirm)
	mux.HandleFunc("/api/cloud/deeplink/dismiss", s.handleAPIDeepLinkDismiss)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "\\") {
			http.NotFound(w, r)
			return
		}
		reqPath := strings.TrimPrefix(stdpath.Clean("/"+r.URL.Path), "/")

		// Prefer local disk assets during development for live frontend reloads.
		distDir := config.ResolveAssetPath("web/dist")
		if _, err := os.Stat(distDir); err == nil {
			if reqPath == "" || reqPath == "index.html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				if b, err := os.ReadFile(filepath.Join(distDir, "index.html")); err == nil {
					w.Header().Set("Content-Length", strconv.Itoa(len(b)))
					w.Write(b)
					return
				}
			}
			targetFile := filepath.Join(distDir, filepath.FromSlash(reqPath))
			relPath, relErr := filepath.Rel(distDir, targetFile)
			if relErr == nil && relPath != ".." && !strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
				if info, err := os.Stat(targetFile); err == nil && !info.IsDir() {
					if data, err := os.ReadFile(targetFile); err == nil {
						setContentTypeByPath(w, targetFile)
						w.Header().Set("Content-Length", strconv.Itoa(len(data)))
						w.Write(data)
						return
					}
				}
			}
			// SPA fallback; never mask unmatched API routes with index.html.
			if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/v1/") && !strings.HasPrefix(r.URL.Path, "/v1beta/") {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				if b, err := os.ReadFile(filepath.Join(distDir, "index.html")); err == nil {
					w.Header().Set("Content-Length", strconv.Itoa(len(b)))
					w.Write(b)
					return
				}
			}
		}

		// Fall back to embedded FS for standalone single-binary deployments.
		embeddedDist := web.GetDistFS()
		if reqPath == "" || reqPath == "index.html" {
			if data, err := fs.ReadFile(embeddedDist, "index.html"); err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.Write(data)
				return
			}
		}

		cleanPath := stdpath.Clean(reqPath)
		if data, err := fs.ReadFile(embeddedDist, cleanPath); err == nil {
			setContentTypeByPath(w, cleanPath)
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Write(data)
			return
		}

		if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/v1/") && !strings.HasPrefix(r.URL.Path, "/v1beta/") {
			if data, err := fs.ReadFile(embeddedDist, "index.html"); err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.Write(data)
				return
			}
		}

		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte("<h2>Lapwing Dashboard</h2>"))
			return
		}
		http.NotFound(w, r)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := trace.NewContext(r.Context())
		w.Header().Set("X-Request-ID", trace.ID(ctx))
		rewriteRequestPath(r)

		isProxyEndpoint := isProxyInferenceOrModelEndpoint(r.URL.Path)
		isMCPEndpoint := r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/")
		isAdminOrDashboard := !isProxyEndpoint

		s.mu.RLock()
		listenAllowLAN := s.listenAllowLAN
		s.mu.RUnlock()

		// Restrict dashboard UI and /api/* admin endpoints to loopback; LAN only exposes inference and model endpoints.
		if !isLocalRequest(r) {
			if isAdminOrDashboard {
				writeJSONError(w, http.StatusForbidden, "dashboard and admin API are restricted to localhost")
				return
			}
			if !listenAllowLAN && r.RemoteAddr != "192.0.2.1:1234" {
				writeJSONError(w, http.StatusForbidden, "LAN access is disabled")
				return
			}
		}

		if origin := r.Header.Get("Origin"); origin != "" {
			originAllowLAN := isProxyEndpoint && listenAllowLAN
			originAllowed := false
			if isAdminOrDashboard || isMCPEndpoint {
				// MCP endpoints execute privileged local tools/upstream calls: block arbitrary cross-port localhost origins.
				originAllowed = isAllowedAdminOrigin(origin, r.Host, isMCPEndpoint && listenAllowLAN)
			} else {
				originAllowed = isAllowedProxyOrigin(origin, r.Host, originAllowLAN)
			}
			if originAllowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
			} else {
				if r.Method == http.MethodOptions {
					writeJSONError(w, http.StatusForbidden, "forbidden cross-origin preflight")
					return
				}
				if isAdminOrDashboard {
					writeJSONError(w, http.StatusForbidden, "forbidden cross-origin admin request")
					return
				}
				writeJSONError(w, http.StatusForbidden, "forbidden cross-origin request")
				return
			}
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, x-api-key, x-goog-api-key, anthropic-version, anthropic-beta, x-opencode-session, X-Target-Provider, X-Provider, X-Gateway-Provider, X-Codex-Version, X-No-Fallback, X-Test, Mcp-Session-Id, MCP-Protocol-Version, Accept")
		w.Header().Set("Access-Control-Expose-Headers", "X-Provider, X-Gateway-Upstream, X-Gateway-Model, X-Request-ID, Retry-After, Mcp-Session-Id")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}

		// Block DNS rebinding on admin/dashboard routes and local MCP endpoints (per MCP Streamable HTTP spec).
		if isAdminOrDashboard || isMCPEndpoint {
			if !isAllowedHostHeader(r.Host, isMCPEndpoint && listenAllowLAN) {
				writeJSONError(w, http.StatusForbidden, "forbidden host header (DNS rebinding protection)")
				return
			}
		}

		// Guard proxied inference endpoints against runaway client retry loops.
		if isProxyEndpoint && !s.checkInboundProxyRateLimit(w, r) {
			return
		}

		if isProxyEndpoint {
			ctx = adapter.WithForwardHeaders(ctx, adapter.ForwardHeaders{
				UserAgent:       r.Header.Get("User-Agent"),
				AnthropicBeta:   strings.Join(r.Header.Values("anthropic-beta"), ","),
				OpenCodeSession: r.Header.Get("x-opencode-session"),
			})
		}

		start := time.Now()
		trace.Event(ctx, "request.start", map[string]interface{}{"method": r.Method, "path": r.URL.Path})
		defer func() {
			trace.Event(ctx, "request.end", map[string]interface{}{"duration_ms": time.Since(start).Milliseconds()})
		}()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func isLoopback(remoteAddr string) bool {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	host = strings.TrimRight(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "127.0.0.1" || host == "::1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readBoundedBody(w http.ResponseWriter, r *http.Request, maxRawBytes int64) ([]byte, error) {
	if maxRawBytes <= 0 {
		maxRawBytes = MaxRequestBodyBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRawBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	return decompressBody(raw, r.Header.Get("Content-Encoding"))
}

func readLimitedStream(r io.Reader, maxBytes int64) ([]byte, error) {
	lr := io.LimitReader(r, maxBytes+1)
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("decompressed payload exceeds limit (%d bytes)", maxBytes)
	}
	return b, nil
}

func decompressBody(data []byte, contentEncoding string) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}

	encoding := strings.ToLower(strings.TrimSpace(contentEncoding))
	// Zstandard auto-detection and bounded decompression (used by Codex clients).
	isZstd := strings.Contains(encoding, "zstd") || strings.Contains(encoding, "zst")
	if !isZstd && len(data) >= 4 && data[0] == 0x28 && data[1] == 0xB5 && data[2] == 0x2F && data[3] == 0xFD {
		isZstd = true
	}
	if isZstd {
		decoder, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderMaxMemory(uint64(MaxDecompressedBodyBytes)))
		if err != nil {
			return nil, err
		}
		defer decoder.Close()
		return readLimitedStream(decoder, MaxDecompressedBodyBytes)
	}

	isGzip := strings.Contains(encoding, "gzip")
	if !isGzip && len(data) >= 2 && data[0] == 0x1F && data[1] == 0x8B {
		isGzip = true
	}
	if isGzip {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return readLimitedStream(zr, MaxDecompressedBodyBytes)
	}

	// Deflate / zlib (RFC 1950: CM=8, CINFO<=7, (CMF*256+FLG)%31 == 0)
	isDeflate := strings.Contains(encoding, "deflate")
	if !isDeflate && len(data) >= 2 && (data[0]&0x0F) == 8 && (data[0]>>4) <= 7 && ((int(data[0])<<8)|int(data[1]))%31 == 0 {
		isDeflate = true
	}
	if isDeflate {
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return readLimitedStream(zr, MaxDecompressedBodyBytes)
	}

	return data, nil
}

func (s *Server) authenticate(r *http.Request) bool {
	s.mu.RLock()
	masterKey := ""
	if s.cfg != nil {
		masterKey = s.cfg.APIKey
	}
	s.mu.RUnlock()

	if masterKey == "" {
		// Require a master key for LAN callers; only loopback (and httptest's default address when LAN is disabled) may omit it.
		if isLoopback(r.RemoteAddr) {
			return true
		}
		return !s.listenAllowLAN && r.RemoteAddr == "192.0.2.1:1234"
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		if strings.TrimPrefix(auth, "Bearer ") == masterKey {
			return true
		}
	}
	if r.Header.Get("x-api-key") == masterKey {
		return true
	}
	if r.Header.Get("x-goog-api-key") == masterKey {
		return true
	}
	if r.URL != nil && r.URL.Query().Get("key") == masterKey {
		return true
	}
	return false
}

func (s *Server) writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"error": map[string]interface{}{
			"message": "Incorrect API key provided.",
			"type":    "invalid_request_error",
			"code":    "invalid_api_key",
		},
	})
}

var respItemSeq atomic.Uint64

func nextResponseItemID(prefix string) string {
	return fmt.Sprintf("%s_%d_%d", prefix, time.Now().UnixNano(), respItemSeq.Add(1))
}

var (
	http429StatusRegex = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?|err(?:or)?)\s*[:=]?\s*429\b|\b429\s+too\s+many\s+requests\b`)
	http401StatusRegex = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?|err(?:or)?)\s*[:=]?\s*401\b|\b401\s+unauthorized\b`)
	http403StatusRegex = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?|err(?:or)?)\s*[:=]?\s*403\b|\b403\s+forbidden\b`)
	http400StatusRegex = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?|err(?:or)?)\s*[:=]?\s*400\b`)
)

func classifyUpstreamError(err error) (int, string, string) {
	if err == nil {
		return http.StatusBadGateway, "server_error", "upstream_error"
	}
	raw := err.Error()
	msg := strings.ToLower(raw)
	switch {
	case http429StatusRegex.MatchString(raw) || strings.Contains(msg, "resource_exhausted") || strings.Contains(msg, "rate limit") || strings.Contains(msg, "rate_limit") || strings.Contains(msg, "too many requests") || strings.Contains(msg, "quota"):
		return http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded"
	case strings.Contains(msg, "exceeds the maximum") || strings.Contains(msg, "context_length") || strings.Contains(msg, "too many tokens") || strings.Contains(msg, "token count exceeds"):
		return http.StatusBadRequest, "invalid_request_error", "context_length_exceeded"
	case http401StatusRegex.MatchString(raw) || http403StatusRegex.MatchString(raw) || strings.Contains(msg, "api key not valid") || strings.Contains(msg, "permission_denied") || strings.Contains(msg, "unauthorized"):
		return http.StatusUnauthorized, "authentication_error", "invalid_api_key"
	case strings.Contains(msg, "blocked prompt") || strings.Contains(msg, "content_filter"):
		return http.StatusBadRequest, "invalid_request_error", "content_filter"
	case strings.Contains(msg, "has no enabled target models") || strings.Contains(msg, "has no available active targets"):
		return http.StatusBadRequest, "invalid_request_error", "route_unavailable"
	case http400StatusRegex.MatchString(raw) || strings.Contains(msg, "invalid_argument"):
		return http.StatusBadRequest, "invalid_request_error", "invalid_request"
	default:
		return http.StatusBadGateway, "server_error", "upstream_error"
	}
}

func resolveTargetProvider(r *http.Request, bodyTarget, bodyProvider string) string {
	tp := strings.TrimSpace(r.Header.Get("X-Target-Provider"))
	if tp == "" {
		tp = strings.TrimSpace(r.Header.Get("X-Provider"))
	}
	if tp == "" {
		tp = strings.TrimSpace(r.Header.Get("X-Gateway-Provider"))
	}
	if tp == "" {
		tp = strings.TrimSpace(bodyTarget)
	}
	if tp == "" {
		tp = strings.TrimSpace(bodyProvider)
	}
	if strings.EqualFold(tp, "auto") {
		return ""
	}
	return tp
}

func customToolSet(req model.CodexRequest) map[string]bool {
	m := make(map[string]bool)
	for _, t := range req.Tools {
		if t.Type == "custom" && t.Function.Name != "" {
			m[t.Function.Name] = true
		}
	}
	return m
}

func extractCustomToolInput(args string) string {
	var rawMap map[string]interface{}
	if json.Unmarshal([]byte(args), &rawMap) == nil && rawMap != nil {
		if v, exists := rawMap["input"]; exists {
			if s, ok := v.(string); ok {
				return s
			}
		}
		for _, k := range []string{"patch", "content", "command", "cmd"} {
			if s, ok := rawMap[k].(string); ok {
				return s
			}
		}
		if len(rawMap) == 1 {
			for _, v := range rawMap {
				if s, ok := v.(string); ok {
					return s
				}
			}
		}
	}
	var rawStr string
	if json.Unmarshal([]byte(args), &rawStr) == nil {
		return rawStr
	}
	return args
}

func shouldStreamRequest(codexReq model.CodexRequest, rawBody []byte, acceptHeader string) bool {
	if codexReq.Stream {
		return true
	}
	var raw struct {
		Stream *bool `json:"stream"`
	}
	if json.Unmarshal(rawBody, &raw) == nil && raw.Stream != nil && !*raw.Stream {
		return false
	}
	acceptLower := strings.ToLower(acceptHeader)
	return strings.Contains(acceptLower, "text/event-stream") && !strings.Contains(acceptLower, "application/json")
}

func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	isPlayground := r.URL.Path == "/api/playground/responses"
	if !isPlayground && s.isPaused() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Gateway is currently paused. Resume service from dashboard.",
				"type":    "gateway_paused",
				"code":    503,
			},
		})
		return
	}
	if !isPlayground && !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}

	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
		return
	}

	bodyBytes, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "Failed to read or decompress request body: "+err.Error())
		return
	}

	var codexReq model.CodexRequest
	if err := json.Unmarshal(bodyBytes, &codexReq); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON: "+err.Error())
		return
	}
	if codexReq.Model == "" {
		defModel := s.GetConfig().DefaultModel
		if defModel == "" {
			defModel = "auto"
		}
		codexReq.Model = defModel
	}
	if codexReq.Client == "" {
		codexReq.Client = detectClient(r, true)
	}
	codexReq.SessionID, codexReq.SubagentID = extractSessionIdentity(r, extractBodyMetadata(bodyBytes))
	if isPlayground || strings.EqualFold(r.Header.Get("X-No-Fallback"), "true") || strings.EqualFold(r.Header.Get("X-Test"), "true") {
		codexReq.NoFallback = true
		if isPlayground {
			codexReq.Client = "playground"
		}
	}
	codexReq.TargetProvider = resolveTargetProvider(r, codexReq.TargetProvider, codexReq.Provider)

	if shouldStreamRequest(codexReq, bodyBytes, r.Header.Get("Accept")) {
		s.handleResponsesStream(w, r, codexReq)
		return
	}

	res, err := s.executeLLMWithTelemetry(r.Context(), telemetry.ProtocolOpenAIResponses, codexReq)
	if err != nil {
		log.Printf("[Responses] request error: %v", err)
		s.prepareFrozenErrorResponse(w, r, err)
		statusCode, errType, errCode := classifyUpstreamError(err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": err.Error(),
				"type":    errType,
				"code":    errCode,
			},
		})
		return
	}

	now := time.Now().Unix()
	respID := nextResponseItemID("resp")
	customTools := customToolSet(codexReq)

	output := make([]model.ResponseOutput, 0)

	if res.ReasoningText != "" {
		output = append(output, model.ResponseOutput{
			ID:     nextResponseItemID("rs"),
			Type:   "reasoning",
			Status: "completed",
			Summary: []model.OutputContent{
				{
					Type: "summary_text",
					Text: res.ReasoningText,
				},
			},
		})
	}

	// Responses API spec orders message items before function_call items.
	if res.Text != "" || len(res.ToolCalls) == 0 {
		emptyAnn := []interface{}{}
		output = append(output, model.ResponseOutput{
			ID:     nextResponseItemID("msg"),
			Type:   "message",
			Role:   "assistant",
			Status: "completed",
			Content: []model.OutputContent{
				{
					Type:        "output_text",
					Text:        res.Text,
					Annotations: &emptyAnn,
				},
			},
		})
	}

	for _, tc := range res.ToolCalls {
		callID := tc.ID
		if callID == "" {
			callID = nextResponseItemID("call")
		}
		if customTools[tc.Function.Name] {
			output = append(output, model.ResponseOutput{
				ID:     fmt.Sprintf("ctc_%s", callID),
				CallID: callID,
				Type:   "custom_tool_call",
				Status: "completed",
				Name:   tc.Function.Name,
				Input:  extractCustomToolInput(tc.Function.Arguments),
			})
			continue
		}
		args := tc.Function.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		output = append(output, model.ResponseOutput{
			ID:        fmt.Sprintf("fc_%s", callID),
			CallID:    callID,
			Type:      "function_call",
			Status:    "completed",
			Name:      tc.Function.Name,
			Arguments: args,
		})
	}

	respStatus := "completed"
	var incompleteDetails *model.IncompleteDetails
	if res.FinishReason == "length" || res.FinishReason == "max_tokens" {
		respStatus = "incomplete"
		incompleteDetails = &model.IncompleteDetails{Reason: "max_output_tokens"}
	} else if res.FinishReason == "content_filter" {
		respStatus = "incomplete"
		incompleteDetails = &model.IncompleteDetails{Reason: "content_filter"}
	}

	responseObj := model.ResponsesResponse{
		ID:                respID,
		Object:            "response",
		CreatedAt:         now,
		Model:             codexReq.Model,
		Status:            respStatus,
		IncompleteDetails: incompleteDetails,
		Output:            output,
		Usage: model.ResponseUsage{
			InputTokens:  res.InputTokens,
			OutputTokens: res.OutputTokens,
			TotalTokens:  res.InputTokens + res.OutputTokens,
			InputTokenDetails: &model.InputTokenDetails{
				CachedTokens: res.CachedTokens,
			},
			OutputTokenDetails: &model.OutputTokenDetails{
				ReasoningTokens: res.ReasoningTokens,
			},
		},
	}

	if res.ProviderUsed != "" {
		w.Header().Set("X-Provider", res.ProviderUsed)
		w.Header().Set("X-Gateway-Upstream", res.ProviderUsed)
	}
	if res.ExecutedModel != "" {
		w.Header().Set("X-Gateway-Model", res.ExecutedModel)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(responseObj)
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	isPlayground := r.URL.Path == "/api/playground/chat"
	if !isPlayground && s.isPaused() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Gateway is currently paused. Resume service from dashboard.",
				"type":    "gateway_paused",
				"code":    503,
			},
		})
		return
	}
	if !isPlayground && !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}

	if r.Method != http.MethodPost {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
		return
	}

	bodyBytes, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "Failed to read or decompress request body: "+err.Error())
		return
	}
	var codexReq model.CodexRequest
	if err := json.Unmarshal(bodyBytes, &codexReq); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid JSON: "+err.Error())
		return
	}
	if codexReq.Model == "" {
		defModel := s.GetConfig().DefaultModel
		if defModel == "" {
			defModel = "auto"
		}
		codexReq.Model = defModel
	}
	if codexReq.Client == "" {
		codexReq.Client = detectClient(r, false)
	}
	codexReq.SessionID, codexReq.SubagentID = extractSessionIdentity(r, extractBodyMetadata(bodyBytes))
	if isPlayground || strings.EqualFold(r.Header.Get("X-No-Fallback"), "true") || strings.EqualFold(r.Header.Get("X-Test"), "true") {
		codexReq.NoFallback = true
		if isPlayground {
			codexReq.Client = "playground"
		}
	}
	codexReq.TargetProvider = resolveTargetProvider(r, codexReq.TargetProvider, codexReq.Provider)

	if shouldStreamRequest(codexReq, bodyBytes, r.Header.Get("Accept")) {
		s.handleChatStream(w, r, codexReq)
		return
	}

	res, err := s.executeLLMWithTelemetry(r.Context(), telemetry.ProtocolOpenAIChat, codexReq)
	if err != nil {
		s.prepareFrozenErrorResponse(w, r, err)
		statusCode, errType, errCode := classifyUpstreamError(err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": err.Error(),
				"type":    errType,
				"code":    errCode,
			},
		})
		return
	}

	msg := map[string]interface{}{
		"role": "assistant",
	}
	if res.Text != "" || len(res.ToolCalls) == 0 {
		msg["content"] = res.Text
	} else {
		msg["content"] = nil
	}
	if res.ReasoningText != "" {
		msg["reasoning_content"] = res.ReasoningText
	}
	if len(res.ToolCalls) > 0 {
		msg["tool_calls"] = res.ToolCalls
	}

	finishReason := "stop"
	if len(res.ToolCalls) > 0 {
		finishReason = "tool_calls"
	} else if res.FinishReason == "length" || res.FinishReason == "max_tokens" {
		finishReason = "length"
	} else if res.FinishReason == "content_filter" {
		finishReason = "content_filter"
	}

	chatId := fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano())
	now := time.Now().Unix()

	responseObj := map[string]interface{}{
		"id":       chatId,
		"object":   "chat.completion",
		"created":  now,
		"model":    codexReq.Model,
		"provider": res.ProviderUsed,
		"choices": []map[string]interface{}{
			{
				"index":         0,
				"message":       msg,
				"finish_reason": finishReason,
			},
		},
		"usage": map[string]interface{}{
			"prompt_tokens":     res.InputTokens,
			"completion_tokens": res.OutputTokens,
			"total_tokens":      res.InputTokens + res.OutputTokens,
			"prompt_tokens_details": map[string]interface{}{
				"cached_tokens": res.CachedTokens,
			},
			"completion_tokens_details": map[string]interface{}{
				"reasoning_tokens": res.ReasoningTokens,
			},
		},
	}

	if res.ProviderUsed != "" {
		w.Header().Set("X-Provider", res.ProviderUsed)
		w.Header().Set("X-Gateway-Upstream", res.ProviderUsed)
	}
	if res.ExecutedModel != "" {
		w.Header().Set("X-Gateway-Model", res.ExecutedModel)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(responseObj)
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := parseGeminiModelAndAction(r.URL.Path); ok {
		s.handleGeminiGenerate(w, r)
		return
	}
	// Exempt local dashboard /api/models from API key auth so the UI loads models out of the box.
	isDashboardAPI := strings.HasPrefix(r.URL.Path, "/api/models")
	if !isDashboardAPI && !s.authenticate(r) {
		s.writeUnauthorized(w)
		return
	}

	cfg := s.GetConfig()
	showAll := r.URL.Query().Get("all") == "true"

	type modelAgg struct {
		id            string
		firstProvName string
		firstProvType string
		availProvs    []string
		unavailProvs  []string
		allProvs      []string
		availLatency  int64
		anyLatency    int64
	}
	appendUnique := func(dst []string, val string) []string {
		for _, existing := range dst {
			if existing == val {
				return dst
			}
		}
		return append(dst, val)
	}

	aggList := make([]*modelAgg, 0)
	modelIndex := make(map[string]int)
	nowTime := time.Now().UTC()
	now := nowTime.Unix()
	nowRFC3339 := nowTime.Format(time.RFC3339)

	for _, prov := range cfg.Providers {
		provActive := cfg.IsProviderNameActive(prov.Name) && prov.HasRequiredCredentials()
		if !showAll && !provActive {
			continue
		}
		for _, m := range prov.Models {
			if !isDashboardAPI && !showAll && config.DetectModelModality(m) == config.ModalityOther {
				continue
			}
			health, hasHealth := prov.ModelStatus[m]
			var effAvail bool
			if config.IsSupportedMultimodalModelName(m) {
				// Multimodal models (image/TTS/STT/music/video) are skipped by chat health
				// probes; treat them as available whenever the provider is active and the
				// model is not explicitly disabled.
				effAvail = provActive && !(hasHealth && health.IsServingDisabledForModel(m))
			} else {
				effAvail = provActive && isProviderModelVerifiedAvailable(prov, m)
			}
			if !showAll && !effAvail {
				continue
			}
			idx, exists := modelIndex[m]
			var agg *modelAgg
			if exists {
				agg = aggList[idx]
			} else {
				agg = &modelAgg{
					id:            m,
					firstProvName: prov.Name,
					firstProvType: prov.Type,
				}
				aggList = append(aggList, agg)
				modelIndex[m] = len(aggList) - 1
			}
			agg.allProvs = appendUnique(agg.allProvs, prov.Name)
			if effAvail {
				agg.availProvs = appendUnique(agg.availProvs, prov.Name)
				if hasHealth && health.IsVerifiedHealthyAndEnabled() && health.LatencyMs > 0 {
					if agg.availLatency == 0 || health.LatencyMs < agg.availLatency {
						agg.availLatency = health.LatencyMs
					}
				}
			} else {
				agg.unavailProvs = appendUnique(agg.unavailProvs, prov.Name)
			}
			if hasHealth && health.LatencyMs > 0 {
				if agg.anyLatency == 0 || health.LatencyMs < agg.anyLatency {
					agg.anyLatency = health.LatencyMs
				}
			}
		}
	}

	list := make([]map[string]interface{}, 0, len(aggList))
	for _, agg := range aggList {
		isAvail := len(agg.availProvs) > 0
		displayProvs := agg.allProvs
		if isAvail {
			displayProvs = agg.availProvs
		}
		owner := agg.firstProvName
		if len(displayProvs) > 0 {
			owner = displayProvs[0]
		}
		desc := fmt.Sprintf("Providers: %s", strings.Join(displayProvs, ", "))
		if len(displayProvs) == 1 && displayProvs[0] == agg.firstProvName {
			desc = fmt.Sprintf("[%s] Provider: %s", agg.firstProvType, agg.firstProvName)
		}
		modality := string(config.DetectModelModality(agg.id))
		entry := map[string]interface{}{
			"id":                    agg.id,
			"object":                "model",
			"type":                  "model",
			"display_name":          agg.id,
			"created":               now,
			"created_at":            nowRFC3339,
			"owned_by":              owner,
			"providers":             displayProvs,
			"available_providers":   agg.availProvs,
			"unavailable_providers": agg.unavailProvs,
			"all_providers":         agg.allProvs,
			"root":                  agg.id,
			"description":           desc,
			"available":             isAvail,
			"modality":              modality,
			"modalities":            []string{modality},
		}
		lat := agg.anyLatency
		if isAvail {
			lat = agg.availLatency
		}
		if lat > 0 {
			entry["latency_ms"] = lat
		}
		list = append(list, entry)
	}

	path := strings.TrimPrefix(r.URL.Path, "/api")
	path = strings.TrimPrefix(path, "/v1beta")
	path = strings.TrimPrefix(path, "/v1")
	path = strings.TrimPrefix(path, "/models")
	singleID := strings.Trim(path, "/")

	routeItems := s.currentRoutesStatus(cfg)
	routeEntries := make([]map[string]interface{}, 0, len(routeItems))
	routeIDSet := make(map[string]bool, len(routeItems))
	hasConfiguredRoutes := len(cfg.Routes) > 0
	for _, ri := range routeItems {
		if !ri.Enabled {
			continue
		}
		if ri.Builtin && !ri.Available && len(list) == 0 && !hasConfiguredRoutes {
			continue
		}
		routeEntries = append(routeEntries, buildRouteModelEntry(ri, now, cfg.ActiveProviders))
		routeIDSet[strings.ToLower(ri.ID)] = true
	}

	// Merge enabled routes at the top and deduplicate overridden real model IDs.
	merged := make([]map[string]interface{}, 0, len(routeEntries)+len(list))
	merged = append(merged, routeEntries...)
	for _, m := range list {
		mID, _ := m["id"].(string)
		if routeIDSet[strings.ToLower(mID)] {
			continue
		}
		merged = append(merged, m)
	}
	list = merged

	if singleID != "" {
		if strings.EqualFold(singleID, "auto") && !routeIDSet["auto"] && len(routeItems) > 0 {
			cp := buildRouteModelEntry(routeItems[0], now, cfg.ActiveProviders)
			cp["name"] = "models/auto"
			cp["displayName"] = "auto"
			cp["supportedGenerationMethods"] = []string{"generateContent", "streamGenerateContent", "countTokens"}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cp)
			return
		}
		cleanSingle := strings.TrimPrefix(singleID, "models/")
		cleanSingle = strings.TrimPrefix(cleanSingle, "google/")
		for _, m := range list {
			mID, _ := m["id"].(string)
			if strings.EqualFold(mID, singleID) || strings.EqualFold(mID, cleanSingle) || strings.EqualFold(strings.TrimPrefix(mID, "google/"), cleanSingle) {
				cp := make(map[string]interface{}, len(m)+4)
				for k, v := range m {
					cp[k] = v
				}
				cp["name"] = "models/" + mID
				cp["displayName"] = mID
				cp["supportedGenerationMethods"] = []string{"generateContent", "streamGenerateContent", "countTokens"}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(cp)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":           singleID,
			"object":       "model",
			"type":         "model",
			"display_name": singleID,
			"created":      now,
			"created_at":   nowRFC3339,
			"owned_by":     "unknown",
			"providers":    []string{},
		})
		return
	}

	geminiModels := make([]map[string]interface{}, 0, len(list))
	for _, m := range list {
		id, _ := m["id"].(string)
		geminiModels = append(geminiModels, map[string]interface{}{
			"name":                       "models/" + id,
			"baseModelId":                id,
			"displayName":                id,
			"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent", "countTokens"},
		})
	}

	var firstID, lastID interface{}
	if len(list) > 0 {
		if id, _ := list[0]["id"].(string); id != "" {
			firstID = id
		}
		if id, _ := list[len(list)-1]["id"].(string); id != "" {
			lastID = id
		}
	}

	res := map[string]interface{}{
		"object":   "list",
		"data":     list,
		"models":   geminiModels,
		"has_more": false,
		"first_id": firstID,
		"last_id":  lastID,
	}
	b, _ := json.Marshal(res)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

func (s *Server) isPaused() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.paused
}

func (s *Server) applyHotTransport(proxyURL string) {
	if s.client == nil {
		return
	}
	// Swap atomically via DynamicTransport to avoid data races on s.client.Transport.
	if dt, ok := s.client.Transport.(*config.DynamicTransport); ok {
		dt.Swap(proxyURL)
		return
	}
	if s.client.Transport == nil {
		s.client.Transport = config.NewDynamicTransport(proxyURL)
		return
	}
	if oldTr, ok := s.client.Transport.(*http.Transport); ok {
		oldTr.CloseIdleConnections()
		s.client.Transport = config.NewDynamicTransport(proxyURL)
	}
}

type SyncedRunningAgent struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	RunningSessions int    `json:"running_sessions"`
}

func isStaticModelCatalogAgent(agentID string) bool {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "opencode", "pi", "openclaw":
		return true
	default:
		return false
	}
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isProviderModelVerifiedAvailable(p config.ProviderConfig, modelName string) bool {
	if len(p.ModelStatus) == 0 {
		return false
	}
	if st, ok := config.LookupModelStatus(p.ModelStatus, modelName); ok {
		return st.IsVerifiedHealthyAndEnabled()
	}
	return false
}

func collectAvailableModelNames(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	seen := make(map[string]bool)
	var models []string
	// Include enabled chat-capable custom virtual routes first so connected coding
	// agents can address them directly without polluting chat catalogs with
	// purely multimodal (image/audio/video) routes.
	for _, ri := range evaluateRoutesStatus(cfg) {
		if ri.Builtin || !ri.Enabled || !ri.Available || !routeSupportsChatModality(ri) {
			continue
		}
		id := strings.TrimSpace(ri.ID)
		if id != "" && !seen[id] {
			seen[id] = true
			models = append(models, id)
		}
	}
	for _, p := range cfg.Providers {
		if !cfg.IsProviderNameActive(p.Name) || !p.HasRequiredCredentials() {
			continue
		}
		for _, m := range p.Models {
			m = strings.TrimSpace(m)
			if m == "" || seen[m] || !config.IsChatCapableModelName(m) {
				continue
			}
			if !isProviderModelVerifiedAvailable(p, m) {
				continue
			}
			seen[m] = true
			models = append(models, m)
		}
	}
	return models
}

func collectProviderAvailableModels(src *config.ProviderConfig) []string {
	if src == nil || adapter.IsMediaOnlyProviderType(src.Type) {
		return nil
	}
	var availModels []string
	for _, m := range src.Models {
		if !config.IsChatCapableModelName(m) || isProviderModelDisabled(*src, m) {
			continue
		}
		availModels = append(availModels, m)
	}
	return availModels
}

func (s *Server) syncConfiguredAgents(cfg *config.Config) []SyncedRunningAgent {
	return s.syncConfiguredAgentsWithPrev(nil, cfg)
}

func (s *Server) syncConfiguredAgentsWithPrev(prevCfg, cfg *config.Config) []SyncedRunningAgent {
	if cfg == nil {
		return nil
	}
	// Always target the currently bound gateway address rather than an unapplied port change.
	gwURL := s.getGatewayURL()
	agents, err := agent.ListAgents(gwURL)
	if err != nil {
		return nil
	}
	gatewayConfigured := make(map[string]model.AgentInfo)
	var directConfigured []model.AgentInfo
	for _, ag := range agents {
		if ag.ActiveMode == "direct_provider" && strings.TrimSpace(ag.ActiveProvider) != "" {
			directConfigured = append(directConfigured, ag)
			continue
		}
		if !ag.SupportsProxy || agent.IsConfigOnlyAgent(ag.ID) {
			continue
		}
		if ag.Status == "configured" && ag.ActiveMode == "gateway" {
			gatewayConfigured[ag.ID] = ag
		}
	}

	var runningNotice []SyncedRunningAgent
	seenNotice := make(map[string]bool)
	recordRunningNotice := func(ag model.AgentInfo) {
		if ag.RunningSessions <= 0 || !isStaticModelCatalogAgent(ag.ID) || seenNotice[ag.ID] {
			return
		}
		seenNotice[ag.ID] = true
		name := strings.TrimSpace(ag.Name)
		if name == "" {
			name = ag.ID
		}
		runningNotice = append(runningNotice, SyncedRunningAgent{
			ID:              ag.ID,
			Name:            name,
			RunningSessions: ag.RunningSessions,
		})
	}

	if len(gatewayConfigured) > 0 {
		activeModels := collectAvailableModelNames(cfg)
		catalogChanged := prevCfg == nil || !stringSlicesEqual(collectAvailableModelNames(prevCfg), activeModels)
		for agID, ag := range gatewayConfigured {
			targetModel := ag.ActiveModel
			if targetModel == "" {
				targetModel = cfg.DefaultModel
			}
			if err := agent.ApplyAgentWithOptions(agID, agent.ApplyOptions{
				GatewayURL:   gwURL,
				DefaultModel: targetModel,
				APIKey:       cfg.APIKey,
				Models:       activeModels,
			}); err == nil && catalogChanged {
				recordRunningNotice(ag)
			}
		}
	}

	// Sync direct-provider agents when provider credentials, base URL, or models change.
	for _, ag := range directConfigured {
		var src *config.ProviderConfig
		for i := range cfg.Providers {
			if strings.EqualFold(cfg.Providers[i].Name, strings.TrimSpace(ag.ActiveProvider)) {
				src = &cfg.Providers[i]
				break
			}
		}
		if src == nil || !cfg.IsProviderNameActive(src.Name) || !src.HasRequiredCredentials() || !agent.IsDirectCompatible(ag.ID, src.Type) {
			continue
		}
		availModels := collectProviderAvailableModels(src)
		directCatalogChanged := prevCfg == nil
		if prevCfg != nil {
			var prevSrc *config.ProviderConfig
			for i := range prevCfg.Providers {
				if strings.EqualFold(prevCfg.Providers[i].Name, strings.TrimSpace(ag.ActiveProvider)) {
					prevSrc = &prevCfg.Providers[i]
					break
				}
			}
			directCatalogChanged = prevSrc == nil || !stringSlicesEqual(collectProviderAvailableModels(prevSrc), availModels)
		}
		targetModel := strings.TrimSpace(ag.ActiveModel)
		if strings.EqualFold(targetModel, "auto") {
			targetModel = ""
		}
		if targetModel == "" && len(availModels) > 0 {
			targetModel = availModels[0]
		}
		effectiveBaseURL, preserveCustom, providerBase := agent.ResolveSyncedDirectBaseURL(ag.ID, src.BaseURL)
		if err := agent.ApplyDirectProvider(ag.ID, agent.DirectProviderOptions{
			ProviderName:    src.Name,
			ProviderType:    src.Type,
			AuthType:        src.EffectiveAuthType(),
			APIKey:          src.APIKey,
			CredentialsJSON: src.CredentialsJSON,
			BaseURL:         effectiveBaseURL,
			CustomBaseURL:   preserveCustom,
			ProviderBaseURL: providerBase,
			GatewayURL:      gwURL,
			ProjectID:       src.ProjectID,
			Location:        src.Location,
			Model:           targetModel,
			Models:          availModels,
		}); err != nil {
			log.Printf("[Agents] failed to auto-sync direct agent config (agent=%s, provider=%s): %v", ag.ID, src.Name, err)
		} else if directCatalogChanged {
			recordRunningNotice(ag)
		}
	}
	return runningNotice
}

func (s *Server) listeningStateSnapshot() (listenPort string, listenAllowLAN bool, cfgPort string, cfgAllowLAN bool, pendingRestart bool, paused bool) {
	cfg := s.GetConfig()
	if cfg != nil {
		cfgPort = cfg.Port
		cfgAllowLAN = cfg.AllowLAN || cfg.Host == "0.0.0.0"
	}
	s.mu.RLock()
	listenPort = s.listenPort
	listenAllowLAN = s.listenAllowLAN
	paused = s.paused
	s.mu.RUnlock()
	pendingRestart = (listenPort != "" && cfgPort != "" && cfgPort != listenPort) || (cfgAllowLAN != listenAllowLAN)
	return
}

func (s *Server) SetUpgradedFrom(fromVersion string) {
	s.mu.Lock()
	s.upgradedFrom = strings.TrimSpace(fromVersion)
	s.mu.Unlock()
}

func (s *Server) getUpgradedFrom() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.upgradedFrom
}

func (s *Server) handleAPIHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	listenPort, listenAllowLAN, cfgPort, _, pendingRestart, paused := s.listeningStateSnapshot()
	effectivePort := listenPort
	if effectivePort == "" {
		effectivePort = cfgPort
	}
	payload := map[string]interface{}{
		"status":           "ok",
		"port":             effectivePort,
		"listen_port":      listenPort,
		"listen_allow_lan": listenAllowLAN,
		"pending_restart":  pendingRestart,
		"host_os":          runtime.GOOS,
		"host_arch":        runtime.GOARCH,
		"version":          Version,
		"channel":          VersionChannel(Version),
		"commit":           Commit,
		"build_time":       BuildTime,
		"go_version":       runtime.Version(),
		"paused":           paused,
	}
	if from := s.getUpgradedFrom(); from != "" {
		payload["upgraded_from"] = from
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) handleAPIProxyTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ProxyURL string `json:"proxy_url"`
	}
	if bodyBytes, err := readBoundedBody(w, r, 1<<20); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
		return
	} else if len(bytes.TrimSpace(bodyBytes)) > 0 {
		if err := json.Unmarshal(bodyBytes, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
			return
		}
	}
	proxyStr := strings.TrimSpace(req.ProxyURL)

	mode := "direct"
	if proxyStr != "" {
		mode = "proxy"
		parsed, err := url.Parse(proxyStr)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"mode":    mode,
				"message": "Invalid proxy URL format. Use http://127.0.0.1:7890 or socks5://127.0.0.1:7890",
			})
			return
		}
		// Verify the proxy port is reachable over TCP first to prevent false positives.
		host := parsed.Hostname()
		port := parsed.Port()
		if port == "" {
			if strings.EqualFold(parsed.Scheme, "https") {
				port = "443"
			} else {
				port = "80"
			}
		}
		dialHost := net.JoinHostPort(host, port)
		conn, dialErr := net.DialTimeout("tcp", dialHost, 3*time.Second)
		if dialErr != nil {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"mode":    mode,
				"message": fmt.Sprintf("Local proxy port unreachable (%s): %v", dialHost, dialErr),
			})
			return
		}
		_ = conn.Close()
	}

	transport := config.BuildHTTPTransport(proxyStr)
	defer transport.CloseIdleConnections()
	probeClient := &http.Client{
		Transport: transport,
		Timeout:   6 * time.Second,
	}
	probeTargets := []string{
		"https://generativelanguage.googleapis.com",
		"https://www.gstatic.com/generate_204",
		"https://api.openai.com/v1/models",
	}
	var lastErr error
	for _, target := range probeTargets {
		start := time.Now()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		httpReq, _ := http.NewRequestWithContext(ctx, "HEAD", target, nil)
		resp, err := probeClient.Do(httpReq)
		cancel()
		if err == nil {
			_ = resp.Body.Close()
			ms := time.Since(start).Milliseconds()
			msg := fmt.Sprintf("Proxy outbound connection OK (%dms)", ms)
			if mode == "direct" {
				msg = fmt.Sprintf("Direct outbound connection OK (%dms)", ms)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"success":    true,
				"mode":       mode,
				"latency_ms": ms,
				"message":    msg,
			})
			return
		}
		lastErr = err
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": false,
		"mode":    mode,
		"message": fmt.Sprintf("Outbound network connection failed: %v", lastErr),
	})
}

func (s *Server) handleAPILogsClear(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.metrics == nil {
		writeJSONError(w, http.StatusInternalServerError, "metrics not initialized")
		return
	}
	if err := s.metrics.ClearLogs(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "message": "Request logs cleared"})
}

func (s *Server) revokeDirectAgentsForProviders(revokedNames []string) {
	if s == nil || len(revokedNames) == 0 {
		return
	}
	revokedSet := make(map[string]bool, len(revokedNames))
	for _, name := range revokedNames {
		if low := strings.ToLower(strings.TrimSpace(name)); low != "" {
			revokedSet[low] = true
		}
	}
	if len(revokedSet) == 0 {
		return
	}
	s.mu.RLock()
	port := s.listenPort
	s.mu.RUnlock()
	if port == "" {
		port = config.DefaultPort
	}
	gwURL := fmt.Sprintf("http://127.0.0.1:%s", port)
	agents, err := agent.ListAgents(gwURL)
	if err != nil {
		log.Printf("[Cloud] failed to enumerate coding agents for credential revocation: %v", err)
		return
	}
	for _, ag := range agents {
		if ag.ActiveMode != "direct_provider" {
			continue
		}
		if !revokedSet[strings.ToLower(strings.TrimSpace(ag.ActiveProvider))] {
			continue
		}
		if err := agent.RestoreAgent(ag.ID); err != nil {
			log.Printf("[Cloud] failed to revoke direct-mode credentials for agent %s: %v", ag.ID, err)
			continue
		}
		log.Printf("[Cloud] revoked direct-mode credentials for agent %s after account scope change", ag.ID)
	}
}

func (s *Server) handleAPIGatewayReload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.configWriteMu.Lock()
	newCfg, err := config.LoadConfig(s.getConfigPath())
	if err != nil {
		s.configWriteMu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "message": "Failed to reload config: " + err.Error()})
		return
	}
	scopeUID := s.getActiveScopeUID()
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.LoadSecretsAndProvidersForScope(s.metrics.DB(), newCfg, scopeUID); err != nil {
			s.configWriteMu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "message": "Failed to load provider credentials from SQLite: " + err.Error()})
			return
		}
		if newCfg.SanitizeActiveProviders() {
			_ = config.SaveSecretsAndProvidersForScope(s.metrics.DB(), newCfg.DBPath, newCfg, scopeUID, false)
		}
	} else {
		newCfg.SanitizeActiveProviders()
	}
	s.mu.Lock()
	oldProxy := ""
	if s.cfg != nil {
		oldProxy = s.cfg.ProxyURL
	}
	s.cfg = newCfg
	if oldProxy != newCfg.ProxyURL {
		s.applyHotTransport(newCfg.ProxyURL)
	}
	cfgSnapshot := s.cfg.Clone()
	listenPort := s.listenPort
	listenAllowLAN := s.listenAllowLAN
	s.mu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}
	s.configWriteMu.Unlock()
	s.syncConfiguredAgents(cfgSnapshot)
	newListenLAN := newCfg.AllowLAN || newCfg.Host == "0.0.0.0"
	restartRequired := (listenPort != "" && newCfg.Port != listenPort) || (newListenLAN != listenAllowLAN)
	msg := "Configuration reloaded; provider routing and proxy refreshed"
	if restartRequired {
		msg = "Configuration reloaded (port or LAN bind changes take effect after gateway restart)"
	}
	log.Printf("[Gateway] config reloaded: active_providers=%v default_model=%s", newCfg.ActiveProviders, newCfg.DefaultModel)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          true,
		"restart_required": restartRequired,
		"message":          msg,
	})
}

func (s *Server) handleAPIGatewayToggle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mu.Lock()
	s.paused = !s.paused
	curPaused := s.paused
	s.mu.Unlock()
	stateStr := "resumed"
	if curPaused {
		stateStr = "paused"
	}
	log.Printf("[Gateway] proxy state changed: %s", stateStr)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "paused": curPaused})
}

func (s *Server) handleAPIUISettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		settings := config.LoadUISettings()
		_ = json.NewEncoder(w).Encode(settings)
		return
	}
	if r.Method == http.MethodPost {
		var body config.UISettings
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid json")
			return
		}
		body.Language = config.NormalizeUILanguage(body.Language)
		if err := config.SaveUISettings(body); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to save settings: "+err.Error())
			return
		}
		s.SetUILanguage(body.Language)

		s.mu.RLock()
		cb := s.onLanguageChange
		s.mu.RUnlock()
		if cb != nil {
			cb(body.Language)
		}

		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "settings": body})
		return
	}
	writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func (s *Server) handleAPIOpenExternal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	bodyBytes, err := readBoundedBody(w, r, 64*1024)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
		return
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	safeURL, err := validateExternalHTTPURL(req.URL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := openExternalStarter(safeURL); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to open external URL: "+err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func (s *Server) RewireAgentsOnBoot() {
	cfg := s.GetConfig()
	if cfg == nil {
		return
	}
	gwURL := fmt.Sprintf("http://127.0.0.1:%s", cfg.Port)
	if cfg.Port == "" {
		gwURL = "http://127.0.0.1:" + config.DefaultPort
	}
	rewired, err := agent.RewireOnStart(agent.ApplyOptions{
		GatewayURL:   gwURL,
		DefaultModel: cfg.DefaultModel,
		APIKey:       cfg.APIKey,
		Models:       collectAvailableModelNames(cfg),
	})
	if err == nil && len(rewired) > 0 {
		log.Printf("[Gateway] reconnected managed agents on startup: %v", rewired)
	}
	agent.RefreshBuiltinMultimodalSkillIfPresent(gwURL, strings.TrimSpace(cfg.APIKey) != "")
}

func (s *Server) GracefulRestoreAgentsOnQuit() {
	s.quitRestoreOnce.Do(func() {
		cfg := s.GetConfig()
		var urls []string
		if s.listenPort != "" {
			urls = append(urls, "http://127.0.0.1:"+s.listenPort)
		}
		if cfg != nil && cfg.Port != "" && cfg.Port != s.listenPort {
			urls = append(urls, "http://127.0.0.1:"+cfg.Port)
		}
		if len(urls) == 0 {
			urls = append(urls, "http://127.0.0.1:"+config.DefaultPort)
		}
		if restored, err := agent.RestoreAllOnQuitURLs(urls...); err == nil && len(restored) > 0 {
			log.Printf("[Gateway] temporarily restored managed agents before shutdown: %v", restored)
		}
	})
}

func (s *Server) handleAPIGatewayStop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "message": "Shutting down gateway..."})
	s.mu.RLock()
	stopCb := s.onStopRequest
	s.mu.RUnlock()
	go func() {
		time.Sleep(250 * time.Millisecond)
		log.Println("[Gateway] stop requested via web API, shutting down gracefully")
		if stopCb != nil {
			stopCb()
			return
		}
		s.GracefulRestoreAgentsOnQuit()
		if s.metrics != nil {
			s.metrics.Close()
		}
		os.Exit(0)
	}()
}

func (s *Server) handleAPIStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.metrics == nil {
		writeJSONError(w, http.StatusInternalServerError, "Metrics not initialized")
		return
	}
	s.mu.RLock()
	var curCfg *config.Config
	if s.cfg != nil {
		curCfg = s.cfg.Clone()
	} else {
		curCfg = &config.Config{}
	}
	paused := s.paused
	s.mu.RUnlock()
	data := s.metrics.GetDashboardData(curCfg)
	frozenList := s.frozenProviders()
	if len(frozenList) > 0 && len(data.Providers) > 0 {
		frozenMap := make(map[string]router.FrozenProviderStatus, len(frozenList))
		for _, fp := range frozenList {
			frozenMap[strings.ToLower(strings.TrimSpace(fp.Provider))] = fp
		}
		for i := range data.Providers {
			if fp, ok := frozenMap[strings.ToLower(strings.TrimSpace(data.Providers[i].Name))]; ok {
				data.Providers[i].Frozen = true
				data.Providers[i].FrozenRemainingMs = fp.RemainingMs
				data.Providers[i].FrozenUntilUnixMs = fp.UntilUnixMs
				data.Providers[i].FrozenReason = fp.Reason
				data.Providers[i].FrozenLevel = fp.Level
			}
		}
	}
	respMap := make(map[string]interface{})
	b, _ := json.Marshal(data)
	_ = json.Unmarshal(b, &respMap)
	respMap["paused"] = paused
	respMap["frozen_providers"] = frozenList
	respMap["avg_duration_ms"] = data.AvgLatencyMs
	respMap["avg_latency_ms"] = data.AvgLatencyMs
	respMap["success_rate"] = data.SuccessRate
	respMap["upstream_count"] = len(curCfg.Providers)

	availModelsCount := 0
	uniqueModels := make(map[string]bool)
	for _, p := range curCfg.Providers {
		if !curCfg.IsProviderNameActive(p.Name) || !p.HasRequiredCredentials() {
			continue
		}
		for _, m := range p.Models {
			if (config.IsChatCapableModelName(m) && isProviderModelVerifiedAvailable(p, m)) ||
				(config.IsSupportedMultimodalModelName(m) && !isProviderModelDisabled(p, m)) {
				availModelsCount++
				uniqueModels[m] = true
			}
		}
	}
	respMap["available_models"] = len(uniqueModels)
	respMap["available_provider_model_pairs"] = availModelsCount
	respMap["unique_available_models"] = len(uniqueModels)

	_ = json.NewEncoder(w).Encode(respMap)
}

func (s *Server) handleAPICheckHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.metrics == nil {
		writeJSONError(w, http.StatusInternalServerError, "Metrics not initialized")
		return
	}
	results := s.metrics.TriggerHealthCheck(r.Context(), s.GetConfig(), s.client, s.adapters)
	_ = json.NewEncoder(w).Encode(results)
}

func (s *Server) handleAPIChart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.metrics == nil {
		writeJSONError(w, http.StatusInternalServerError, "Metrics not initialized")
		return
	}
	rangeType := r.URL.Query().Get("range")
	provFilter := r.URL.Query().Get("provider")
	modelFilter := r.URL.Query().Get("model")

	chart := s.metrics.GetChartData(rangeType, provFilter, modelFilter, s.GetConfig(), r.URL.Query().Get("source") == "gateway")
	_ = json.NewEncoder(w).Encode(chart)
}

func (s *Server) getGatewayURL() string {
	port := s.listenPort
	if port == "" {
		cfg := s.GetConfig()
		if cfg != nil && cfg.Port != "" {
			port = cfg.Port
		} else {
			port = config.DefaultPort
		}
	}
	return fmt.Sprintf("http://127.0.0.1:%s", port)
}

func (s *Server) handleAPILogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.metrics == nil {
		writeJSONError(w, http.StatusInternalServerError, "Metrics not initialized")
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	clientFilter := q.Get("client")
	provFilter := q.Get("provider")
	modelFilter := q.Get("model")
	statusFilter := q.Get("status")
	statusCodeFilter := q.Get("status_code")
	modalityFilter := q.Get("modality")
	timeRange := q.Get("range")
	if timeRange == "" {
		timeRange = q.Get("time_range")
	}
	keyword := q.Get("keyword")
	if keyword == "" {
		keyword = q.Get("q")
	}

	result := s.metrics.QueryLogsWithFilters(page, pageSize, clientFilter, provFilter, modelFilter, statusFilter, statusCodeFilter, modalityFilter, timeRange, keyword)
	_ = json.NewEncoder(w).Encode(result)
}

func (s *Server) handleAPILogsAnalytics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.metrics == nil {
		writeJSONError(w, http.StatusInternalServerError, "Metrics not initialized")
		return
	}
	q := r.URL.Query()
	clientFilter := q.Get("client")
	provFilter := q.Get("provider")
	modelFilter := q.Get("model")
	statusFilter := q.Get("status")
	statusCodeFilter := q.Get("status_code")
	modalityFilter := q.Get("modality")
	timeRange := q.Get("range")
	if timeRange == "" {
		timeRange = q.Get("time_range")
	}
	keyword := q.Get("keyword")
	if keyword == "" {
		keyword = q.Get("q")
	}

	result := s.metrics.QueryLogsAnalytics(clientFilter, provFilter, modelFilter, statusFilter, statusCodeFilter, timeRange, keyword, modalityFilter)
	_ = json.NewEncoder(w).Encode(result)
}

func (s *Server) handleAPILogsSync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !isLocalRequest(r) {
		writeJSONError(w, http.StatusForbidden, "dashboard and admin API are restricted to localhost")
		return
	}
	if s.metrics == nil {
		writeJSONError(w, http.StatusInternalServerError, "Metrics not initialized")
		return
	}

	result, err := s.metrics.SyncLocalSessionLogs()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(result)
}

func getLocalIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
			if ipnet.IP.To4() != nil {
				ipStr := ipnet.IP.String()
				if strings.HasPrefix(ipStr, "192.168.") || strings.HasPrefix(ipStr, "10.") || strings.HasPrefix(ipStr, "172.") {
					return ipStr
				}
			}
		}
	}
	return ""
}

func isLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	ip := net.ParseIP(host)
	if ip == nil {
		return strings.EqualFold(host, "localhost")
	}
	return ip.IsLoopback()
}

func maskSecretKey(k string) string {
	if len(k) > 8 {
		return k[:4] + "••••" + k[len(k)-4:]
	}
	if len(k) > 0 {
		return "••••••••"
	}
	return ""
}

// isMaskedSecret treats strings containing '•' or consisting solely of '*' as masked placeholders so real secrets containing '*' are preserved.
func isMaskedSecret(s string) bool {
	if strings.Contains(s, "•") {
		return true
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	for _, r := range trimmed {
		if r != '*' {
			return false
		}
	}
	return true
}

func normalizeProviderBaseURL(provType, baseURL string) string {
	u := strings.TrimSpace(baseURL)
	if u == "" {
		pt := strings.ToLower(strings.TrimSpace(provType))
		switch pt {
		case "openrouter":
			u = "https://openrouter.ai/api/v1"
		case "nvidia":
			u = "https://integrate.api.nvidia.com/v1"
		case "google_ai_studio", "ai_studio":
			u = "https://generativelanguage.googleapis.com"
		case "gcp_vertex_ai", "vertex_ai", "gcp":
			u = "https://aiplatform.googleapis.com"
		case "anthropic", "anthropic_messages", "anthropic_compatible":
			u = "https://api.anthropic.com"
		case "fal", "fal_ai":
			u = "https://queue.fal.run"
		case "kie", "kie_ai":
			u = "https://api.kie.ai"
		case "replicate":
			u = "https://api.replicate.com/v1"
		case "seeapi", "see_api":
			u = "https://api.seeapi.com/v1"
		default:
			u = "https://api.openai.com/v1"
		}
	}
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, "/chat/completions")
	u = strings.TrimSuffix(u, "/responses")
	u = strings.TrimSuffix(u, "/v1/messages")
	u = strings.TrimSuffix(u, "/messages")
	return strings.ToLower(strings.TrimRight(u, "/"))
}

func sameProviderEndpoint(reqType, reqBaseURL string, saved config.ProviderConfig) bool {
	if reqType != "" && saved.Type != "" && !strings.EqualFold(strings.TrimSpace(reqType), strings.TrimSpace(saved.Type)) {
		return false
	}
	if strings.TrimSpace(reqBaseURL) == "" {
		return true
	}
	effType := saved.Type
	if effType == "" {
		effType = reqType
	}
	return normalizeProviderBaseURL(effType, reqBaseURL) == normalizeProviderBaseURL(effType, saved.BaseURL)
}

func (s *Server) handleAPIConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		curCfg := s.GetConfig()
		safeCfg := *curCfg
		safeCfg.APIKey = maskSecretKey(curCfg.APIKey)
		safeProviders := make([]config.ProviderConfig, len(curCfg.Providers))
		for i, p := range curCfg.Providers {
			pCopy := p
			pCopy.APIKey = maskSecretKey(p.APIKey)
			if strings.TrimSpace(p.CredentialsJSON) != "" {
				pCopy.CredentialsJSON = "••••••••"
			} else {
				pCopy.CredentialsJSON = ""
			}
			safeProviders[i] = pCopy
		}
		safeCfg.Providers = safeProviders
		safeCfg.LaunchAtLogin = config.BoolPtr(curCfg.IsLaunchAtLoginEnabled())
		safeCfg.TelemetryEnabled = config.BoolPtr(curCfg.IsTelemetryEnabled())
		if s.metrics != nil && s.metrics.DBPath() != "" {
			safeCfg.DBPath = s.metrics.DBPath()
		}

		listenPort, listenAllowLAN, cfgPort, cfgAllowLAN, pendingRestart, _ := s.listeningStateSnapshot()
		effectivePort := listenPort
		if effectivePort == "" {
			effectivePort = cfgPort
		}
		localIP := getLocalIP()
		lanURL := ""
		if localIP != "" && effectivePort != "" {
			lanURL = fmt.Sprintf("http://%s:%s", localIP, effectivePort)
		}
		resMap := map[string]interface{}{
			"config":           safeCfg,
			"listen_port":      listenPort,
			"listen_allow_lan": listenAllowLAN,
			"pending_restart":  pendingRestart,
			"host_os":          runtime.GOOS,
			"host_arch":        runtime.GOARCH,
			"version":          Version,
			"lan": map[string]interface{}{
				"allow_lan":        cfgAllowLAN,
				"listen_allow_lan": listenAllowLAN,
				"listen_port":      listenPort,
				"pending_restart":  pendingRestart,
				"local_ip":         localIP,
				"port":             cfgPort,
				"lan_url":          lanURL,
			},
		}
		if from := s.getUpgradedFrom(); from != "" {
			resMap["upgraded_from"] = from
		}
		_ = json.NewEncoder(w).Encode(resMap)
		return
	}

	if r.Method == http.MethodPost {
		if !isLocalRequest(r) {
			writeJSONError(w, http.StatusForbidden, "dashboard and admin API are restricted to localhost")
			return
		}

		bodyBytes, err := readBoundedBody(w, r, 8<<20)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
			return
		}

		// Inspect raw JSON keys to distinguish omitted fields (keep existing) from explicit empty values (clear).
		var rawRoot map[string]json.RawMessage
		if err := json.Unmarshal(bodyBytes, &rawRoot); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
			return
		}
		rawFields := rawRoot
		var newCfg config.Config
		if cfgRaw, ok := rawRoot["config"]; ok && len(cfgRaw) > 0 && string(cfgRaw) != "null" {
			_ = json.Unmarshal(cfgRaw, &rawFields)
			if err := json.Unmarshal(cfgRaw, &newCfg); err != nil {
				writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
				return
			}
		} else {
			if err := json.Unmarshal(bodyBytes, &newCfg); err != nil {
				writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
				return
			}
		}

		s.configWriteMu.Lock()
		curCfg := s.GetConfig()

		if newCfg.Host == "" {
			newCfg.Host = curCfg.Host
		}
		if newCfg.Port == "" {
			newCfg.Port = curCfg.Port
		}
		if newCfg.DefaultModel == "" {
			newCfg.DefaultModel = curCfg.DefaultModel
		}
		if _, hasProxy := rawFields["proxy_url"]; !hasProxy {
			newCfg.ProxyURL = curCfg.ProxyURL
		}
		if _, hasKey := rawFields["api_key"]; !hasKey {
			newCfg.APIKey = curCfg.APIKey
		} else if isMaskedSecret(newCfg.APIKey) {
			newCfg.APIKey = curCfg.APIKey
		}
		if _, hasAllowLAN := rawFields["allow_lan"]; !hasAllowLAN {
			newCfg.AllowLAN = curCfg.AllowLAN
		} else if !newCfg.AllowLAN && newCfg.Host == "0.0.0.0" {
			newCfg.Host = "127.0.0.1"
		}
		if _, hasVerbose := rawFields["verbose_logging"]; !hasVerbose {
			newCfg.VerboseLogging = curCfg.VerboseLogging
		}
		if newCfg.LaunchAtLogin == nil {
			newCfg.LaunchAtLogin = config.BoolPtr(curCfg.IsLaunchAtLoginEnabled())
		}
		if _, hasSetupCompleted := rawFields["setup_completed"]; !hasSetupCompleted {
			newCfg.SetupCompleted = curCfg.SetupCompleted
		}
		if newCfg.AutoFallback == nil {
			newCfg.AutoFallback = config.BoolPtr(curCfg.IsAutoFallbackEnabled())
		}
		if newCfg.LogRetentionDays == nil {
			newCfg.LogRetentionDays = config.IntPtr(curCfg.EffectiveLogRetentionDays())
		}
		if newCfg.MinimizeToTray == nil {
			newCfg.MinimizeToTray = config.BoolPtr(curCfg.IsMinimizeToTrayEnabled())
		}
		if newCfg.TelemetryEnabled == nil {
			newCfg.TelemetryEnabled = config.BoolPtr(curCfg.IsTelemetryEnabled())
		}
		if _, hasFB := rawFields["fallback_model"]; !hasFB {
			newCfg.FallbackModel = curCfg.FallbackModel
		}
		if newCfg.DBPath == "" {
			newCfg.DBPath = curCfg.DBPath
		}
		if newCfg.AffinityPolicy == "" {
			newCfg.AffinityPolicy = curCfg.AffinityPolicy
		}
		if _, hasProviders := rawFields["providers"]; !hasProviders && len(curCfg.Providers) > 0 {
			newCfg.Providers = curCfg.Providers
		}
		if _, hasActive := rawFields["active_providers"]; !hasActive && curCfg.ActiveProviders != nil {
			newCfg.ActiveProviders = curCfg.ActiveProviders
		}
		if _, hasRoutes := rawFields["routes"]; !hasRoutes {
			newCfg.Routes = curCfg.Routes
		} else {
			newCfg.Routes = config.NormalizeRoutes(newCfg.Routes)
			if err := config.ValidateRoutes(newCfg.Routes); err != nil {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusBadRequest, "Invalid routes: "+err.Error())
				return
			}
		}

		scopeUID := s.getActiveScopeUID()
		var healthResetProviders []string
		for i := range newCfg.Providers {
			matchedExisting := false
			for _, oldP := range curCfg.Providers {
				if strings.EqualFold(strings.TrimSpace(oldP.Name), strings.TrimSpace(newCfg.Providers[i].Name)) {
					matchedExisting = true
					if isMaskedSecret(newCfg.Providers[i].APIKey) || newCfg.Providers[i].APIKey == "" {
						newCfg.Providers[i].APIKey = oldP.APIKey
					}
					cred := newCfg.Providers[i].CredentialsJSON
					if isMaskedSecret(cred) || (strings.TrimSpace(cred) == "" && newCfg.Providers[i].EffectiveAuthType() == "credentials_json" && oldP.CredentialsJSON != "") {
						newCfg.Providers[i].CredentialsJSON = oldP.CredentialsJSON
					}
					if newCfg.Providers[i].ModelStatus == nil && oldP.ModelStatus != nil {
						newCfg.Providers[i].ModelStatus = oldP.ModelStatus
					}
					// Ownership metadata is immutable via POST /api/config.
					newCfg.Providers[i].Source = oldP.Source
					newCfg.Providers[i].CloudID = oldP.CloudID
					newCfg.Providers[i].CloudOwnerUID = oldP.CloudOwnerUID
					if newCfg.Providers[i].QuotaSpec == nil && oldP.QuotaSpec != nil {
						newCfg.Providers[i].QuotaSpec = oldP.QuotaSpec
					}
					if newCfg.Providers[i].ModelQuotas == nil && oldP.ModelQuotas != nil {
						newCfg.Providers[i].ModelQuotas = oldP.ModelQuotas
					}
					endpointChanged := strings.TrimSpace(newCfg.Providers[i].BaseURL) != strings.TrimSpace(oldP.BaseURL) ||
						!strings.EqualFold(strings.TrimSpace(newCfg.Providers[i].Type), strings.TrimSpace(oldP.Type))
					if endpointChanged && newCfg.Providers[i].ModelsFetchedAt == oldP.ModelsFetchedAt {
						newCfg.Providers[i].ModelsFetchedAt = 0
					} else if newCfg.Providers[i].ModelsFetchedAt == 0 && oldP.ModelsFetchedAt > 0 && !endpointChanged {
						newCfg.Providers[i].ModelsFetchedAt = oldP.ModelsFetchedAt
					}
					if newCfg.Providers[i].APIKey != oldP.APIKey ||
						newCfg.Providers[i].CredentialsJSON != oldP.CredentialsJSON ||
						strings.TrimSpace(newCfg.Providers[i].BaseURL) != strings.TrimSpace(oldP.BaseURL) {
						healthResetProviders = append(healthResetProviders, newCfg.Providers[i].Name)
					}
					break
				}
			}
			if !matchedExisting {
				// Prevent clients from forging cloud-managed sources or cross-account ownership.
				newCfg.Providers[i].Source = config.SourceManual
				newCfg.Providers[i].CloudID = ""
				newCfg.Providers[i].CloudOwnerUID = ""
			}
			// Enforce a single credential mechanism per provider (either APIKey or CredentialsJSON).
			if newCfg.Providers[i].EffectiveAuthType() == "credentials_json" {
				newCfg.Providers[i].APIKey = ""
			} else {
				newCfg.Providers[i].CredentialsJSON = ""
			}
		}
		// Never allow providers without required credentials (API key or
		// service-account JSON, unless explicitly a local loopback endpoint)
		// to remain in ActiveProviders.
		newCfg.SanitizeActiveProviders()

		launchChanged := curCfg.IsLaunchAtLoginEnabled() != newCfg.IsLaunchAtLoginEnabled()
		if launchChanged {
			if err := syncLaunchAtLoginFn(newCfg.IsLaunchAtLoginEnabled()); err != nil {
				s.configWriteMu.Unlock()
				log.Printf("[Gateway] failed to sync launch-at-login setting: %v", err)
				writeJSONError(w, http.StatusInternalServerError, "Failed to sync launch-at-login setting: "+err.Error())
				return
			}
		}

		dbUpdated := false
		if s.metrics != nil && s.metrics.DB() != nil {
			if err := config.SaveSecretsAndProvidersForScope(s.metrics.DB(), newCfg.DBPath, &newCfg, scopeUID, true); err != nil {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "Failed to save credentials to SQLite: "+err.Error())
				return
			}
			dbUpdated = true
		}
		if err := config.SaveConfig(s.getConfigPath(), &newCfg); err != nil {
			if dbUpdated && s.metrics != nil && s.metrics.DB() != nil {
				_ = config.SaveSecretsAndProvidersForScope(s.metrics.DB(), curCfg.DBPath, curCfg, scopeUID, false)
			}
			s.configWriteMu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "Failed to save device config: "+err.Error())
			return
		}

		proxyChanged := curCfg.ProxyURL != newCfg.ProxyURL

		s.mu.Lock()
		s.cfg = newCfg.Clone()
		if proxyChanged {
			s.applyHotTransport(newCfg.ProxyURL)
		}
		if s.metrics != nil {
			for _, pn := range healthResetProviders {
				s.metrics.ClearProviderHealth(pn)
			}
		}
		listenPort := s.listenPort
		listenAllowLAN := s.listenAllowLAN
		cfgSnapshot := s.cfg.Clone()
		s.mu.Unlock()
		if s.router != nil {
			s.router.UpdateConfig(cfgSnapshot)
		}
		s.configWriteMu.Unlock()

		if s.metrics != nil {
			days := cfgSnapshot.EffectiveLogRetentionDays()
			s.metrics.SetRetentionDays(days)
			if days > 0 {
				go func(d int) {
					_, _ = s.metrics.PruneOldLogs(d)
					if st := s.ensureMediaStore(); st != nil {
						_ = st.PruneOlderThan(time.Duration(d) * 24 * time.Hour)
					}
				}(days)
			}
		}

		syncedRunning := s.syncConfiguredAgentsWithPrev(curCfg, cfgSnapshot)

		newListenLAN := newCfg.AllowLAN || newCfg.Host == "0.0.0.0"
		restartRequired := (listenPort != "" && newCfg.Port != listenPort) || (newListenLAN != listenAllowLAN)
		msg := "Configuration saved and applied"
		if restartRequired {
			msg = "Configuration saved (port or LAN bind changes take effect after gateway restart)"
		}

		resp := map[string]interface{}{
			"success":          true,
			"restart_required": restartRequired,
			"message":          msg,
		}
		if len(syncedRunning) > 0 {
			resp["synced_running_agents"] = syncedRunning
		}
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
}

func (s *Server) handleAPIAgents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	agents, err := agent.ListAgents(s.getGatewayURL())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"agents": agents})
}

func (s *Server) handleAPIAgentApply(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		Agent string `json:"agent"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	cfg := s.GetConfig()
	if req.Model == "" {
		req.Model = cfg.DefaultModel
	}
	err := agent.ApplyAgentWithOptions(req.Agent, agent.ApplyOptions{
		GatewayURL:   s.getGatewayURL(),
		DefaultModel: req.Model,
		APIKey:       cfg.APIKey,
		Models:       collectAvailableModelNames(cfg),
	})
	if err != nil {
		log.Printf("[Agents] failed to apply gateway takeover (agent=%s, model=%s): %v", req.Agent, req.Model, err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.trackAgentAction(req.Agent, "connect")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": fmt.Sprintf("Configured %s to use local gateway (model: %s)", req.Agent, req.Model),
	})
}

func (s *Server) handleAPIAgentConfigOnly(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method == http.MethodGet {
		agID := r.URL.Query().Get("agent")
		if agID == "" {
			agID = "agy"
		}
		info, err := agent.InspectAgentConfig(agID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(info)
		return
	}

	if r.Method == http.MethodPost {
		var req struct {
			Agent         string `json:"agent"`
			AuthMode      string `json:"auth_mode"`
			APIKey        string `json:"api_key"`
			ClearAPIKey   bool   `json:"clear_api_key"`
			Model         string `json:"model"`
			GoogleProject string `json:"google_project"`
			GoogleRegion  string `json:"google_region"`
			VertexProject string `json:"vertex_project"`
			VertexRegion  string `json:"vertex_region"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
			return
		}
		if req.Agent == "" {
			req.Agent = "agy"
		}
		proj := req.GoogleProject
		if proj == "" {
			proj = req.VertexProject
		}
		reg := req.GoogleRegion
		if reg == "" {
			reg = req.VertexRegion
		}
		apiKey := req.APIKey
		if req.ClearAPIKey {
			apiKey = ""
		}
		if err := agent.SaveAgentConfigOnly(req.Agent, agent.ConfigOnlyOptions{
			AuthMode:      req.AuthMode,
			APIKey:        apiKey,
			Model:         req.Model,
			GoogleProject: proj,
			GoogleRegion:  reg,
		}); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.trackAgentAction(req.Agent, "direct_mode")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"message": "Official direct credentials and config saved (no local proxy configured)",
		})
		return
	}

	writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
}

func (s *Server) handleAPIAgentApplyProvider(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		Agent        string `json:"agent"`
		Provider     string `json:"provider"`
		Model        string `json:"model"`
		BaseURL      string `json:"base_url"`
		ClearBaseURL bool   `json:"clear_base_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	cfg := s.GetConfig()
	var src *config.ProviderConfig
	for i := range cfg.Providers {
		if strings.EqualFold(cfg.Providers[i].Name, strings.TrimSpace(req.Provider)) {
			src = &cfg.Providers[i]
			break
		}
	}
	if src == nil {
		writeJSONError(w, http.StatusNotFound, "Provider not found: "+req.Provider)
		return
	}
	if !cfg.IsProviderNameActive(src.Name) {
		writeJSONError(w, http.StatusBadRequest, "Provider is disabled: "+src.Name)
		return
	}
	if !src.HasRequiredCredentials() {
		writeJSONError(w, http.StatusBadRequest, "Provider is missing required credentials: "+src.Name)
		return
	}

	availModels := collectProviderAvailableModels(src)

	modelName := strings.TrimSpace(req.Model)
	if modelName == "" && len(availModels) > 0 {
		modelName = availModels[0]
	}

	customBaseURL := false
	effectiveBaseURL := src.BaseURL
	if req.ClearBaseURL {
		effectiveBaseURL = ""
		customBaseURL = strings.TrimSpace(src.BaseURL) != ""
	} else if strings.TrimSpace(req.BaseURL) != "" {
		effectiveBaseURL = strings.TrimSpace(req.BaseURL)
		customBaseURL = !strings.EqualFold(strings.TrimRight(effectiveBaseURL, "/"), strings.TrimRight(strings.TrimSpace(src.BaseURL), "/"))
	}

	if err := agent.ApplyDirectProvider(req.Agent, agent.DirectProviderOptions{
		ProviderName:    src.Name,
		ProviderType:    src.Type,
		AuthType:        src.EffectiveAuthType(),
		APIKey:          src.APIKey,
		CredentialsJSON: src.CredentialsJSON,
		BaseURL:         effectiveBaseURL,
		CustomBaseURL:   customBaseURL,
		ProviderBaseURL: src.BaseURL,
		GatewayURL:      s.getGatewayURL(),
		ProjectID:       src.ProjectID,
		Location:        src.Location,
		Model:           modelName,
		Models:          availModels,
	}); err != nil {
		log.Printf("[Agents] failed to apply direct provider config (agent=%s, provider=%s, model=%s): %v", req.Agent, src.Name, modelName, err)
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.trackAgentAction(req.Agent, "direct_mode")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":         true,
		"active_provider": src.Name,
		"active_model":    modelName,
		"active_base_url": effectiveBaseURL,
		"message":         fmt.Sprintf("Configured %s to connect directly to provider %q (bypassing local gateway)", req.Agent, src.Name),
	})
}

func (s *Server) handleAPIAgentRestore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	if err := agent.RestoreAgent(req.Agent); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.trackAgentAction(req.Agent, "restore")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": fmt.Sprintf("Restored original local configuration for %s", req.Agent),
	})
}

func (s *Server) handleAPIAgentTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	cfg := s.GetConfig()
	ok, msg, err := agent.TestAgentWithAuth(req.Agent, s.getGatewayURL(), cfg.APIKey)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": ok, "message": msg})
}

func (s *Server) handleAPIAgentLaunchTerminal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	if err := agent.LaunchTerminal(req.Agent); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func redactProviderSecrets(err error, prov *config.ProviderConfig) error {
	if err == nil || prov == nil {
		return err
	}
	var secrets []string
	if prov.APIKey != "" {
		secrets = append(secrets, prov.APIKey)
		if esc := url.QueryEscape(prov.APIKey); esc != prov.APIKey {
			secrets = append(secrets, esc)
		}
	}
	if strings.TrimSpace(prov.CredentialsJSON) != "" {
		var creds struct {
			PrivateKey   string `json:"private_key"`
			RefreshToken string `json:"refresh_token"`
			ClientSecret string `json:"client_secret"`
		}
		if json.Unmarshal([]byte(prov.CredentialsJSON), &creds) == nil {
			for _, s := range []string{creds.PrivateKey, creds.RefreshToken, creds.ClientSecret} {
				if s != "" {
					secrets = append(secrets, s)
				}
			}
		}
	}
	return trace.Redact(err, secrets...)
}

func pickProviderTestCandidates(prov *config.ProviderConfig, limit int) []string {
	if limit <= 0 {
		limit = 1
	}
	if prov == nil || len(prov.Models) == 0 {
		return []string{"gemini-3.8-flash"}
	}

	var healthyChat []string
	var untestedChat []string
	var failedChat []string

	for _, m := range prov.Models {
		var st config.ModelHealth
		hasStatus := false
		if prov.ModelStatus != nil {
			st, hasStatus = prov.ModelStatus[m]
		}
		if hasStatus && (st.Disabled || (!st.Available && (strings.TrimSpace(st.Error) == "" || strings.HasPrefix(strings.TrimSpace(st.Error), "cloud_deprecated:")))) {
			continue
		}
		isChat, _, _ := classifyModel(m)
		if !isChat {
			continue
		}
		if hasStatus && st.Available && (st.UpdatedAt > 0 || st.LatencyMs > 0) {
			healthyChat = append(healthyChat, m)
		} else if hasStatus && !st.Available && (st.UpdatedAt > 0 || st.Error != "") {
			failedChat = append(failedChat, m)
		} else {
			untestedChat = append(untestedChat, m)
		}
	}

	// Prefer the fastest proven-healthy chat models first so provider connection tests
	// succeed quickly instead of re-probing slow or previously-failed models.
	sort.SliceStable(healthyChat, func(i, j int) bool {
		li := prov.ModelStatus[healthyChat[i]].LatencyMs
		lj := prov.ModelStatus[healthyChat[j]].LatencyMs
		if li <= 0 && lj <= 0 {
			return false
		}
		if li <= 0 {
			return false
		}
		if lj <= 0 {
			return true
		}
		return li < lj
	})

	ordered := make([]string, 0, len(healthyChat)+len(untestedChat)+len(failedChat))
	ordered = append(ordered, healthyChat...)
	ordered = append(ordered, untestedChat...)
	ordered = append(ordered, failedChat...)
	if len(ordered) > limit {
		return ordered[:limit]
	}
	return ordered
}

func pickProviderTestModel(prov *config.ProviderConfig) string {
	candidates := pickProviderTestCandidates(prov, 1)
	if len(candidates) == 0 {
		return "gemini-3.8-flash"
	}
	return candidates[0]
}

const (
	providerTestProbeTimeout   = 15 * time.Second
	modelTestProbeTimeout      = 45 * time.Second
	providerTestNotFoundLimit  = 5
	providerTestTimeoutLimit   = 2
	providerTestRefreshedLimit = 2
)

func isModelNotFoundProbeError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "http 404") ||
		strings.Contains(msg, "http 410") ||
		strings.Contains(msg, "not_found") ||
		strings.Contains(msg, "model_not_found")
}

func isTransientEOFProbeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return !strings.Contains(lower, "http ") && (strings.HasSuffix(lower, ": eof") || strings.Contains(lower, "unexpected eof") || strings.Contains(lower, "connection reset by peer"))
}

func isTimeoutProbeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "client.timeout exceeded")
}

func formatProbeError(err error, timeout time.Duration) string {
	if err == nil {
		return ""
	}
	if isTimeoutProbeError(err) {
		return fmt.Sprintf("Request timed out after %s (model may be slow or cold-starting)", timeout.Round(time.Second))
	}
	return err.Error()
}

// providerHasNoAvailableModels reports whether every enabled testable model on
// p has been probed/marked and zero enabled models remain available (or the
// user explicitly deselected every model on p).
// Returns false if p has no models, no model status yet, any enabled model is
// verified available, any enabled chat model has not yet been tested, or only
// untested non-chat models remain enabled.
func providerHasNoAvailableModels(p config.ProviderConfig) bool {
	if len(p.Models) == 0 || len(p.ModelStatus) == 0 {
		return false
	}
	enabledTotal := 0
	enabledChat := 0
	testedEnabledChat := 0
	testedEnabledAll := 0
	enabledMultimodal := 0
	for _, m := range p.Models {
		st, hasStatus := p.ModelStatus[m]
		if hasStatus && st.IsVerifiedHealthyAndEnabled() {
			return false
		}
		if hasStatus && st.Disabled {
			continue
		}
		// Supported multimodal models (image, TTS, STT, music, video) are served
		// directly without chat probes. When a provider has no enabled chat models
		// (e.g. fal/kie/replicate or a media-only selection), active multimodal
		// models keep the provider alive.
		if config.IsSupportedMultimodalModelName(m) {
			if hasStatus && st.IsServingDisabledForModel(m) {
				continue
			}
			enabledTotal++
			enabledMultimodal++
			continue
		}
		enabledTotal++
		if hasStatus {
			testedEnabledAll++
		}
		isChat, _, _ := classifyModel(m)
		if isChat {
			enabledChat++
			if !hasStatus {
				return false
			}
			testedEnabledChat++
		}
	}
	if enabledTotal == 0 {
		return true
	}
	if enabledChat > 0 {
		return testedEnabledChat == enabledChat
	}
	if enabledMultimodal > 0 {
		return false
	}
	return testedEnabledAll == enabledTotal
}

func providerHasAnyVerifiedHealthyModel(p config.ProviderConfig) bool {
	if len(p.ModelStatus) == 0 {
		return false
	}
	allowed := make(map[string]bool, len(p.Models))
	for _, m := range p.Models {
		allowed[m] = true
	}
	for m, st := range p.ModelStatus {
		if len(allowed) > 0 && !allowed[m] {
			continue
		}
		if st.IsVerifiedHealthyAndEnabled() {
			return true
		}
	}
	return false
}

var rateLimit429Re = regexp.MustCompile(`(?:^|[^0-9a-zA-Z_])429(?:[^0-9a-zA-Z_]|$)`)

func isRateLimit429ProbeError(msg string) bool {
	s := strings.ToLower(msg)
	return rateLimit429Re.MatchString(s) ||
		strings.Contains(s, "rate_limit") ||
		strings.Contains(s, "rate limit") ||
		strings.Contains(s, "resource_exhausted") ||
		strings.Contains(s, "too many requests")
}

func (s *Server) recordProviderModelProbe(providerName, modelName string, available bool, latencyMs int64, errMsg string, allowAutoDisable bool) (int64, bool) {
	if s == nil || strings.TrimSpace(providerName) == "" || strings.TrimSpace(modelName) == "" {
		return 0, false
	}
	nowUnix := time.Now().Unix()

	s.configWriteMu.Lock()
	nextCfg := s.GetConfig()
	targetIdx := -1
	availabilityChanged := false
	wasDisabled := false
	for i := range nextCfg.Providers {
		if strings.EqualFold(nextCfg.Providers[i].Name, providerName) {
			targetIdx = i
			if nextCfg.Providers[i].ModelStatus == nil {
				nextCfg.Providers[i].ModelStatus = make(map[string]config.ModelHealth)
			}
			prev, hadPrev := nextCfg.Providers[i].ModelStatus[modelName]
			wasDisabled = prev.Disabled
			// Preserve an already-healthy model on transient 429 rate limits so
			// rate-limiting during manual/batch probes never drops working models from auto.
			if hadPrev && prev.Available && !prev.Disabled && !available && isRateLimit429ProbeError(errMsg) {
				s.configWriteMu.Unlock()
				return prev.UpdatedAt, false
			}
			prevEffectiveAvail := hadPrev && prev.IsVerifiedHealthyAndEnabled()
			// Re-enable models previously disabled by a failed probe when a fresh probe succeeds,
			// while keeping manually disabled healthy or untested models disabled.
			nextDisabled := prev.Disabled
			if available && prev.Disabled && !prev.Available && strings.TrimSpace(prev.Error) != "" {
				nextDisabled = false
			}
			nextEffectiveAvail := available && !nextDisabled
			availabilityChanged = prevEffectiveAvail != nextEffectiveAvail
			nextCfg.Providers[i].ModelStatus[modelName] = config.ModelHealth{
				Available:      available,
				Disabled:       nextDisabled,
				LatencyMs:      latencyMs,
				Error:          errMsg,
				UpdatedAt:      nowUnix,
				SupportsVision: prev.SupportsVision,
			}
			wasDisabled = nextDisabled
			break
		}
	}
	if targetIdx < 0 {
		s.configWriteMu.Unlock()
		return 0, false
	}

	targetProv := nextCfg.Providers[targetIdx]
	providerDisabled := false
	if allowAutoDisable && !available && !wasDisabled && providerHasNoAvailableModels(targetProv) {
		providerDisabled = nextCfg.DeactivateProvider(targetProv.Name)
	}

	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersForScope(s.metrics.DB(), nextCfg.DBPath, nextCfg, s.getActiveScopeUID(), false); err != nil {
			log.Printf("[Server] failed to persist probe status for %s/%s: %v", providerName, modelName, err)
		}
	}

	s.mu.Lock()
	s.cfg = nextCfg.Clone()
	shouldSyncAgents := providerDisabled || (availabilityChanged && allowAutoDisable)
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}
	s.configWriteMu.Unlock()

	// Keep Overview/metrics provider health synchronized with manual probes
	// on models that remain selected for serving (probing a user-disabled
	// model, or failing a single model while other chat models remain untested
	// or mid-batch, should not prematurely flip provider-level health).
	if s.metrics != nil && !wasDisabled {
		if available {
			s.metrics.RecordProbeStatus(targetProv.Name, time.Duration(latencyMs)*time.Millisecond, nil)
		} else if !providerHasAnyVerifiedHealthyModel(targetProv) && allowAutoDisable && providerHasNoAvailableModels(targetProv) {
			probeErr := fmt.Errorf("%s", errMsg)
			if strings.TrimSpace(errMsg) == "" {
				probeErr = fmt.Errorf("model %s probe failed", modelName)
			}
			s.metrics.RecordProbeStatus(targetProv.Name, time.Duration(latencyMs)*time.Millisecond, probeErr)
		}
	}

	if shouldSyncAgents && cfgSnapshot != nil {
		s.syncConfiguredAgents(cfgSnapshot)
	}

	return nowUnix, providerDisabled
}

func (s *Server) disableProviderIfNoAvailableModels(providerName string) bool {
	if s == nil || strings.TrimSpace(providerName) == "" {
		return false
	}
	s.configWriteMu.Lock()
	nextCfg := s.GetConfig()
	targetIdx := -1
	for i := range nextCfg.Providers {
		if strings.EqualFold(nextCfg.Providers[i].Name, providerName) {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 || !providerHasNoAvailableModels(nextCfg.Providers[targetIdx]) {
		s.configWriteMu.Unlock()
		return false
	}
	if !nextCfg.DeactivateProvider(nextCfg.Providers[targetIdx].Name) {
		s.configWriteMu.Unlock()
		return false
	}
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersForScope(s.metrics.DB(), nextCfg.DBPath, nextCfg, s.getActiveScopeUID(), false); err != nil {
			log.Printf("[Server] failed to persist auto-disabled provider %s: %v", providerName, err)
		}
	}
	s.mu.Lock()
	s.cfg = nextCfg.Clone()
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}
	s.configWriteMu.Unlock()

	s.syncConfiguredAgents(cfgSnapshot)
	return true
}

func isVertexStaticModelProvider(provType string) bool {
	pt := strings.ToLower(strings.TrimSpace(provType))
	return pt == "gcp_vertex_ai" || pt == "vertex_ai" || pt == "gcp"
}

// replaceProviderModels replaces providerName's model list with the deduplicated
// non-empty upstream list, keeps ModelStatus entries only for surviving models,
// and records fetchedAt. Empty input is a no-op so failed/empty fetches never wipe state.
func (s *Server) replaceProviderModels(providerName string, fetched []string, fetchedAt int64) (int, *config.ProviderConfig) {
	if s == nil || strings.TrimSpace(providerName) == "" || len(fetched) == 0 {
		return 0, nil
	}
	nextModels := make([]string, 0, len(fetched))
	nextSet := make(map[string]bool, len(fetched))
	for _, raw := range fetched {
		m := strings.TrimSpace(raw)
		if m == "" || nextSet[m] {
			continue
		}
		nextSet[m] = true
		nextModels = append(nextModels, m)
	}
	if len(nextModels) == 0 {
		return 0, nil
	}

	s.configWriteMu.Lock()
	nextCfg := s.GetConfig()
	targetIdx := -1
	addedCount := 0
	for i := range nextCfg.Providers {
		if !strings.EqualFold(nextCfg.Providers[i].Name, providerName) {
			continue
		}
		targetIdx = i
		oldSet := make(map[string]bool, len(nextCfg.Providers[i].Models))
		for _, m := range nextCfg.Providers[i].Models {
			trimmed := strings.TrimSpace(m)
			if trimmed != "" {
				oldSet[trimmed] = true
			}
		}
		// Preserve existing enabled supported multimodal models that the upstream
		// chat models endpoint may not return (e.g. Imagen/Veo/Lyria/custom media IDs).
		mergedModels := append([]string(nil), nextModels...)
		mergedSet := make(map[string]bool, len(nextSet)+len(nextCfg.Providers[i].Models))
		for k, v := range nextSet {
			mergedSet[k] = v
		}
		for _, oldM := range nextCfg.Providers[i].Models {
			trimmed := strings.TrimSpace(oldM)
			if trimmed == "" || mergedSet[trimmed] {
				continue
			}
			if config.IsSupportedMultimodalModelName(trimmed) && !isProviderModelDisabled(nextCfg.Providers[i], trimmed) {
				mergedSet[trimmed] = true
				mergedModels = append(mergedModels, trimmed)
			}
		}
		for _, m := range mergedModels {
			if !oldSet[m] {
				addedCount++
			}
		}
		nextCfg.Providers[i].Models = mergedModels
		if nextCfg.Providers[i].ModelStatus != nil {
			kept := make(map[string]config.ModelHealth, len(nextCfg.Providers[i].ModelStatus))
			for m, st := range nextCfg.Providers[i].ModelStatus {
				if mergedSet[m] {
					kept[m] = st
				}
			}
			nextCfg.Providers[i].ModelStatus = kept
		}
		if fetchedAt > 0 {
			nextCfg.Providers[i].ModelsFetchedAt = fetchedAt
		}
		break
	}
	if targetIdx < 0 {
		s.configWriteMu.Unlock()
		return 0, nil
	}
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersForScope(s.metrics.DB(), nextCfg.DBPath, nextCfg, s.getActiveScopeUID(), false); err != nil {
			log.Printf("[Server] failed to persist refreshed models for %s: %v", providerName, err)
			s.configWriteMu.Unlock()
			return 0, nil
		}
	}
	s.mu.Lock()
	s.cfg = nextCfg.Clone()
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}
	updated := nextCfg.Providers[targetIdx]
	s.configWriteMu.Unlock()

	if s.metrics != nil {
		s.metrics.SyncProviderHealthFromModelStatus(updated)
	}
	return addedCount, &updated
}

func pickRefreshedChatCandidates(prov *config.ProviderConfig, fetched []string, tried map[string]bool, limit int) []string {
	if limit <= 0 || len(fetched) == 0 {
		return nil
	}
	ordered := sortModelsSmart(append([]string(nil), fetched...))
	var out []string
	for _, m := range ordered {
		m = strings.TrimSpace(m)
		if m == "" || tried[m] {
			continue
		}
		if prov != nil && prov.ModelStatus != nil {
			if st, ok := prov.ModelStatus[m]; ok && st.Disabled {
				continue
			}
		}
		if isChat, _, _ := classifyModel(m); !isChat {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Server) handleAPIProviderTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	provName := req.Provider
	cfg := s.GetConfig()
	var targetProv *config.ProviderConfig
	for i := range cfg.Providers {
		if cfg.Providers[i].Name == provName {
			targetProv = &cfg.Providers[i]
			break
		}
	}
	if targetProv == nil {
		writeJSONError(w, http.StatusNotFound, "Provider not found")
		return
	}
	// Dedicated multimodal providers (fal/kie/replicate/seeapi) or providers whose
	// only enabled models are supported multimodal models cannot be verified with a
	// chat completion ping — return a non-error skipped status without marking them
	// degraded in metrics.
	hasEnabledChat := false
	hasEnabledMultimodal := false
	for _, m := range targetProv.Models {
		if config.IsSupportedMultimodalModelName(m) {
			if !isProviderModelDisabled(*targetProv, m) {
				hasEnabledMultimodal = true
			}
		} else if isChat, _, _ := classifyModel(m); isChat {
			// Match pickProviderTestCandidates: a previously failed chat probe
			// (Available: false, Error != "") is still enabled for re-testing, whereas
			// explicitly Disabled / cloud_deprecated / legacy empty-error entries are not.
			if st, ok := config.LookupModelStatus(targetProv.ModelStatus, m); ok {
				if st.Disabled {
					continue
				}
				if !st.Available && (strings.HasPrefix(strings.TrimSpace(st.Error), "cloud_deprecated:") || strings.TrimSpace(st.Error) == "") {
					continue
				}
			}
			hasEnabledChat = true
		}
	}
	if adapter.IsMediaOnlyProviderType(targetProv.Type) || (!hasEnabledChat && hasEnabledMultimodal) {
		if !targetProv.HasRequiredCredentials() {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"provider":          provName,
				"model":             "",
				"status":            "error",
				"latency_ms":        0,
				"error":             "Missing required API key or credentials",
				"updated_at":        time.Now().Unix(),
				"provider_disabled": false,
			})
			return
		}
		latencyMs, authErr := s.probeReadOnlyProviderAuth(r.Context(), *targetProv)
		if authErr != "" {
			if s.metrics != nil {
				s.metrics.RecordProbeStatus(provName, time.Duration(latencyMs)*time.Millisecond, errors.New(authErr))
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"provider":             provName,
				"model":                "",
				"status":               "error",
				"latency_ms":           latencyMs,
				"error":                authErr,
				"updated_at":           time.Now().Unix(),
				"provider_disabled":    false,
				"supported_multimodal": true,
			})
			return
		}
		if s.metrics != nil {
			s.metrics.RecordProbeStatus(provName, time.Duration(latencyMs)*time.Millisecond, nil)
		}
		if s.router != nil {
			s.router.UnfreezeProvider(provName)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"provider":             provName,
			"model":                "",
			"status":               "healthy",
			"latency_ms":           latencyMs,
			"error":                "",
			"updated_at":           time.Now().Unix(),
			"provider_disabled":    false,
			"supported_multimodal": true,
		})
		return
	}
	adp, exists := s.adapters[targetProv.Type]
	if !exists {
		adp = &adapter.OpenAICompatibleAdapter{}
	}

	var testModel string
	var dur time.Duration
	status := "error"
	errMsg := ""
	var updatedAt int64
	providerDisabled := false
	modelsRefreshed := false
	addedModelsCount := 0
	prevCfg := cfg.Clone()
	tried := make(map[string]bool)

	probeCandidate := func(cand string) (ok bool, isNotFound bool, isTimeout bool) {
		testModel = cand
		tried[cand] = true
		ctx, cancel := context.WithTimeout(r.Context(), providerTestProbeTimeout)
		start := time.Now()
		_, err := adp.Execute(ctx, s.client, *targetProv, testModel, model.CodexRequest{
			Model:      testModel,
			Input:      json.RawMessage(`"ping"`),
			MaxTokens:  4,
			Client:     "provider_test",
			NoFallback: true,
		})
		cancel()
		dur = time.Since(start)
		if err == nil {
			status = "healthy"
			errMsg = ""
			updatedAt, _ = s.recordProviderModelProbe(provName, testModel, true, dur.Milliseconds(), "", false)
			if s.router != nil {
				s.router.UnfreezeProvider(provName)
			}
			return true, false, false
		}
		redacted := redactProviderSecrets(err, targetProv)
		status = "error"
		errMsg = formatProbeError(redacted, providerTestProbeTimeout)
		updatedAt, _ = s.recordProviderModelProbe(provName, testModel, false, dur.Milliseconds(), errMsg, false)
		return false, isModelNotFoundProbeError(redacted), isTimeoutProbeError(redacted) || isTransientEOFProbeError(redacted)
	}

	canAutoFetch := !isVertexStaticModelProvider(targetProv.Type) &&
		(strings.TrimSpace(targetProv.APIKey) != "" || config.IsLocalNoAuthEndpoint(targetProv.BaseURL))
	var candidates []string
	if len(targetProv.Models) == 0 && canAutoFetch {
		fetched, _, fetchErr := s.fetchUpstreamModels(r.Context(), targetProv.Type, targetProv.BaseURL, targetProv.APIKey)
		if fetchErr != "" {
			errMsg = fetchErr
		} else if len(fetched) > 0 {
			modelsRefreshed = true
			added, updated := s.replaceProviderModels(provName, fetched, time.Now().Unix())
			addedModelsCount = added
			if updated != nil {
				targetProv = updated
			}
			candidates = pickProviderTestCandidates(targetProv, providerTestNotFoundLimit)
			if len(candidates) == 0 {
				errMsg = "Upstream returned no chat-capable models to test"
			}
		} else {
			errMsg = "Upstream succeeded but returned no usable model IDs"
		}
	} else {
		candidates = pickProviderTestCandidates(targetProv, providerTestNotFoundLimit)
		if len(candidates) == 0 && errMsg == "" {
			errMsg = "No chat-capable models available to test"
		}
	}

	allNotFound := len(candidates) > 0
	timeoutCount := 0
	for idx, cand := range candidates {
		ok, isNF, isTO := probeCandidate(cand)
		if ok {
			allNotFound = false
			break
		}
		if !isNF {
			allNotFound = false
		}
		if isTO {
			timeoutCount++
		}
		// Continue to the next candidate on model-level 404/410 (up to limit) or
		// single-model timeout (up to providerTestTimeoutLimit); stop immediately on
		// client cancellation, auth, rate-limit, or hard network errors.
		if r.Context().Err() != nil || !(isNF || (isTO && timeoutCount < providerTestTimeoutLimit)) || idx == len(candidates)-1 {
			break
		}
	}

	// If every locally cached candidate returned 404/410, refresh the upstream
	// model list once and probe up to 2 newly discovered chat models before failing.
	if status != "healthy" && allNotFound && !modelsRefreshed && canAutoFetch && r.Context().Err() == nil {
		fetched, _, fetchErr := s.fetchUpstreamModels(r.Context(), targetProv.Type, targetProv.BaseURL, targetProv.APIKey)
		if fetchErr == "" && len(fetched) > 0 {
			modelsRefreshed = true
			added, updated := s.replaceProviderModels(provName, fetched, time.Now().Unix())
			addedModelsCount = added
			if updated != nil {
				targetProv = updated
			}
			refreshedCands := pickRefreshedChatCandidates(targetProv, fetched, tried, providerTestRefreshedLimit)
			refreshedTimeouts := 0
			for idx, cand := range refreshedCands {
				ok, isNF, isTO := probeCandidate(cand)
				if ok {
					break
				}
				if isTO {
					refreshedTimeouts++
				}
				if r.Context().Err() != nil || !(isNF || (isTO && refreshedTimeouts < providerTestTimeoutLimit)) || idx == len(refreshedCands)-1 {
					break
				}
			}
		}
	}

	var syncedRunning []SyncedRunningAgent
	if status == "healthy" {
		syncedRunning = s.syncConfiguredAgentsWithPrev(prevCfg, s.GetConfig())
	} else {
		latestProv := *targetProv
		for _, p := range s.GetConfig().Providers {
			if strings.EqualFold(p.Name, provName) {
				latestProv = p
				break
			}
		}
		preserveHealthyProviderOn429 := isRateLimit429ProbeError(errMsg) && providerHasAnyVerifiedHealthyModel(latestProv)
		if s.metrics != nil && !preserveHealthyProviderOn429 {
			probeErr := fmt.Errorf("%s", errMsg)
			if strings.TrimSpace(errMsg) == "" {
				probeErr = fmt.Errorf("provider %s probe failed", provName)
			}
			s.metrics.RecordProbeStatus(targetProv.Name, dur, probeErr)
		}
		providerDisabled = s.disableProviderIfNoAvailableModels(provName)
	}
	resp := map[string]interface{}{
		"provider":          provName,
		"model":             testModel,
		"status":            status,
		"latency_ms":        dur.Milliseconds(),
		"error":             errMsg,
		"updated_at":        updatedAt,
		"provider_disabled": providerDisabled,
	}
	if modelsRefreshed {
		resp["models_refreshed"] = true
		resp["added_models_count"] = addedModelsCount
	}
	if len(syncedRunning) > 0 {
		resp["synced_running_agents"] = syncedRunning
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// classifyModel identifies non-chat models so text health probes skip audio, image, and embedding endpoints.
func classifyModel(name string) (isChat bool, category string, note string) {
	return config.ModelCategoryInfo(name)
}

func (s *Server) handleAPIProviderSecret(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	var req struct {
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}
	target := strings.TrimSpace(req.Provider)
	cfg := s.GetConfig()
	if target == "__gateway__" {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"api_key": cfg.APIKey,
		})
		return
	}
	for _, p := range cfg.Providers {
		if p.Name == target {
			_ = json.NewEncoder(w).Encode(map[string]string{
				"api_key":          p.APIKey,
				"credentials_json": p.CredentialsJSON,
			})
			return
		}
	}
	writeJSONError(w, http.StatusNotFound, "provider not found")
}

func (s *Server) handleAPIGCPLocalADC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		info := adapter.DiscoverLocalGCPCredentials()
		_ = json.NewEncoder(w).Encode(info)
	case http.MethodPost:
		info := adapter.DiscoverLocalGCPCredentials()
		if !info.Found {
			writeJSONError(w, http.StatusNotFound, "local gcloud ADC credentials not found")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"credentials_json": info.CredentialsJSON,
			"project_id":       info.ProjectID,
			"type":             info.Type,
			"display_path":     info.DisplayPath,
		})
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}

func (s *Server) handleAPIModelTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	var req struct {
		ProjectID        *string `json:"project_id"`
		Location         *string `json:"location"`
		Provider         string  `json:"provider"`
		Type             string  `json:"type"`
		AuthType         string  `json:"auth_type"`
		BaseURL          string  `json:"base_url"`
		APIKey           string  `json:"api_key"`
		CredentialsJSON  string  `json:"credentials_json"`
		Model            string  `json:"model"`
		Persist          bool    `json:"persist"`
		DeferAutoDisable bool    `json:"defer_auto_disable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	testModel := strings.TrimSpace(req.Model)
	if testModel == "" {
		writeJSONError(w, http.StatusBadRequest, "model parameter is required")
		return
	}

	isChat, cat, note := classifyModel(testModel)
	if !isChat {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"model":                testModel,
			"status":               "skipped",
			"latency_ms":           0,
			"error":                note,
			"category":             cat,
			"supported_multimodal": config.IsSupportedMultimodalModelName(testModel),
		})
		return
	}

	provCfg := config.ProviderConfig{
		Name:            req.Provider,
		Type:            req.Type,
		AuthType:        strings.TrimSpace(req.AuthType),
		BaseURL:         req.BaseURL,
		APIKey:          strings.TrimSpace(req.APIKey),
		CredentialsJSON: strings.TrimSpace(req.CredentialsJSON),
		Models:          []string{testModel},
	}

	if req.ProjectID != nil {
		provCfg.ProjectID = strings.TrimSpace(*req.ProjectID)
	}
	if req.Location != nil {
		provCfg.Location = strings.TrimSpace(*req.Location)
	}

	cfg := s.GetConfig()
	if req.Provider != "" {
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.Name, req.Provider) {
				if provCfg.AuthType == "" {
					provCfg.AuthType = p.AuthType
				}
				if isMaskedSecret(provCfg.APIKey) || (provCfg.APIKey == "" && provCfg.EffectiveAuthType() != "credentials_json") {
					// Block SSRF secret exfiltration when reusing stored credentials against a modified endpoint.
					if !sameProviderEndpoint(req.Type, req.BaseURL, p) {
						writeJSONError(w, http.StatusBadRequest, "Re-enter API key after changing base URL or provider type")
						return
					}
					provCfg.APIKey = p.APIKey
				}
				if isMaskedSecret(provCfg.CredentialsJSON) || (provCfg.CredentialsJSON == "" && p.CredentialsJSON != "" && !strings.EqualFold(provCfg.AuthType, "api_key")) {
					if !sameProviderEndpoint(req.Type, req.BaseURL, p) {
						writeJSONError(w, http.StatusBadRequest, "Re-enter credentials after changing base URL or provider type")
						return
					}
					provCfg.CredentialsJSON = p.CredentialsJSON
				}
				if provCfg.Type == "" {
					provCfg.Type = p.Type
				}
				if provCfg.BaseURL == "" {
					provCfg.BaseURL = p.BaseURL
				}
				if req.ProjectID == nil {
					provCfg.ProjectID = p.ProjectID
				}
				if req.Location == nil {
					provCfg.Location = p.Location
				}
				break
			}
		}
	}

	if provCfg.Type == "" {
		provCfg.Type = "openai_chat"
	}
	if adapter.IsMediaOnlyProviderType(provCfg.Type) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"model":                testModel,
			"status":               "skipped",
			"category":             string(config.DetectModelModality(testModel)),
			"supported_multimodal": true,
			"note":                 "Dedicated multimodal provider — test directly in Playground instead of chat probe",
			"latency_ms":           0,
			"updated_at":           time.Now().Unix(),
		})
		return
	}

	// Use the same router execution as playground, with an isolated provider
	// snapshot so testing unsaved edits never changes the live configuration.
	if provCfg.Name == "" {
		provCfg.Name = "model-test"
	}
	probeConfig := *cfg
	probeConfig.Providers = []config.ProviderConfig{provCfg}
	probeConfig.ActiveProviders = []string{provCfg.Name}
	probeRouter := router.NewRouter(&probeConfig, s.client, nil, s.adapters)

	ctx, cancel := context.WithTimeout(r.Context(), modelTestProbeTimeout)
	defer cancel()

	start := time.Now()
	temperature := 0.7
	probe := model.CodexRequest{
		Model:          testModel,
		Messages:       []model.ChatMessage{{Role: "user", Content: "ping"}},
		Temperature:    &temperature,
		MaxTokens:      4,
		TargetProvider: provCfg.Name,
		Client:         "model_test",
		NoFallback:     true,
	}
	res, err := probeRouter.ExecuteWithRouting(ctx, testModel, probe)
	dur := time.Since(start)

	status := "healthy"
	errMsg := ""
	var retryAfterMs int64
	if err != nil {
		var ra interface{ RetryAfterDuration() time.Duration }
		if errors.As(err, &ra) && ra != nil {
			if d := ra.RetryAfterDuration(); d > 0 {
				retryAfterMs = d.Milliseconds()
			}
		}
		err = redactProviderSecrets(err, &provCfg)
		status = "error"
		errMsg = formatProbeError(err, modelTestProbeTimeout)
	} else if res == nil || (strings.TrimSpace(res.Text) == "" && strings.TrimSpace(res.ReasoningText) == "" && len(res.ToolCalls) == 0 && res.ReasoningTokens == 0) {
		status = "error"
		errMsg = "Upstream returned empty response (HTTP 200 with no content)"
	}

	var updatedAt int64
	providerDisabled := false
	if status == "healthy" && strings.TrimSpace(req.Provider) != "" && s.router != nil {
		s.router.UnfreezeProvider(strings.TrimSpace(req.Provider))
	}
	if req.Persist && strings.TrimSpace(req.Provider) != "" {
		updatedAt, providerDisabled = s.recordProviderModelProbe(req.Provider, testModel, status == "healthy", dur.Milliseconds(), errMsg, !req.DeferAutoDisable)
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"model":             testModel,
		"status":            status,
		"latency_ms":        dur.Milliseconds(),
		"error":             errMsg,
		"retry_after_ms":    retryAfterMs,
		"updated_at":        updatedAt,
		"provider_disabled": providerDisabled,
	})
}

func (s *Server) handleAPIProviderModelsStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	var req struct {
		Provider        string                        `json:"provider"`
		Models          []string                      `json:"models"`
		ModelStatus     map[string]config.ModelHealth `json:"model_status"`
		ModelsFetchedAt int64                         `json:"models_fetched_at,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	s.configWriteMu.Lock()
	prevCfg := s.GetConfig()
	nextCfg := prevCfg.Clone()
	targetIdx := -1
	for i := range nextCfg.Providers {
		if strings.EqualFold(nextCfg.Providers[i].Name, req.Provider) {
			targetIdx = i
			if len(req.Models) > 0 {
				nextCfg.Providers[i].Models = req.Models
				if req.ModelStatus != nil {
					allowed := make(map[string]bool, len(req.Models))
					for _, m := range req.Models {
						allowed[m] = true
					}
					replaced := make(map[string]config.ModelHealth, len(req.ModelStatus))
					for m, st := range req.ModelStatus {
						if allowed[m] {
							replaced[m] = st
						}
					}
					nextCfg.Providers[i].ModelStatus = replaced
				}
			} else if req.ModelStatus != nil {
				if nextCfg.Providers[i].ModelStatus == nil {
					nextCfg.Providers[i].ModelStatus = make(map[string]config.ModelHealth)
				}
				for m, st := range req.ModelStatus {
					nextCfg.Providers[i].ModelStatus[m] = st
				}
			}
			if req.ModelsFetchedAt > 0 {
				nextCfg.Providers[i].ModelsFetchedAt = req.ModelsFetchedAt
			}
			break
		}
	}

	if targetIdx < 0 {
		s.configWriteMu.Unlock()
		writeJSONError(w, http.StatusNotFound, "Provider not found")
		return
	}

	providerDisabled := false
	if providerHasNoAvailableModels(nextCfg.Providers[targetIdx]) {
		providerDisabled = nextCfg.DeactivateProvider(nextCfg.Providers[targetIdx].Name)
	}

	// Persist to SQLite outside s.mu so disk writes do not block proxy traffic.
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersForScope(s.metrics.DB(), nextCfg.DBPath, nextCfg, s.getActiveScopeUID(), false); err != nil {
			s.configWriteMu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "Failed to save model status to SQLite: "+err.Error())
			return
		}
	}

	targetProvSnapshot := nextCfg.Providers[targetIdx]

	s.mu.Lock()
	s.cfg = nextCfg.Clone()
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}
	s.configWriteMu.Unlock()

	if s.metrics != nil {
		s.metrics.SyncProviderHealthFromModelStatus(targetProvSnapshot)
	}

	syncedRunning := s.syncConfiguredAgentsWithPrev(prevCfg, cfgSnapshot)

	resp := map[string]interface{}{
		"success":           true,
		"message":           "Model availability saved and applied",
		"provider_disabled": providerDisabled,
	}
	if len(syncedRunning) > 0 {
		resp["synced_running_agents"] = syncedRunning
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func supportsStandardGatewayEndpoints(endpoints []string) bool {
	if len(endpoints) == 0 {
		return true
	}
	for _, ep := range endpoints {
		lower := strings.ToLower(strings.TrimSpace(ep))
		if strings.Contains(lower, "chat/completions") || strings.Contains(lower, "generatecontent") {
			return true
		}
		for _, seg := range strings.Split(strings.Trim(lower, "/"), "/") {
			switch seg {
			case "completions", "responses", "messages", "images", "audio", "videos", "embeddings", "decisions", "rerank":
				return true
			}
		}
	}
	return false
}

// resolveVolcengineArkModelsURL maps Volcengine Ark / BytePlus endpoints to their corresponding
// Bearer-authenticated GET .../models endpoint per Volcengine Ark ListModels & Coding Plan docs
// (https://www.volcengine.com/docs/82379): pay-as-you-go (/api/v3, /api/compatible) queries
// GET /api/v3/models, while Coding Plan (/api/coding, /api/coding/v3) and Agent Plan (/api/plan,
// /api/plan/v3) bind isolated subscription API keys to /api/coding/v3/models (or /api/plan/v3/models),
// falling back to /api/v3/models only if the plan-scoped models route returns HTTP 404.
func resolveVolcengineArkModelsURL(rawBaseURL string) (primaryURL string, fallbackURL string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !strings.HasSuffix(host, ".volces.com") && !strings.HasSuffix(host, ".bytepluses.com") {
		return "", "", false
	}
	canonicalV3 := fmt.Sprintf("%s://%s/api/v3/models", u.Scheme, u.Host)
	cleanPath := strings.ToLower(strings.TrimRight(u.Path, "/"))
	switch {
	case cleanPath == "/api/coding" || strings.HasPrefix(cleanPath, "/api/coding/"):
		return fmt.Sprintf("%s://%s/api/coding/v3/models", u.Scheme, u.Host), canonicalV3, true
	case cleanPath == "/api/plan" || strings.HasPrefix(cleanPath, "/api/plan/"):
		return fmt.Sprintf("%s://%s/api/plan/v3/models", u.Scheme, u.Host), canonicalV3, true
	default:
		return canonicalV3, "", true
	}
}

func (s *Server) fetchUpstreamModels(parentCtx context.Context, provType, baseURL, apiKey string) ([]string, int, string) {
	provType = strings.ToLower(strings.TrimSpace(provType))
	baseURL = strings.TrimSpace(baseURL)
	apiKey = strings.TrimSpace(apiKey)
	arkModelsURL, arkFallbackModelsURL, isArkEndpoint := resolveVolcengineArkModelsURL(baseURL)

	if provType == "google_ai_studio" || provType == "ai_studio" {
		if apiKey == "" {
			return nil, http.StatusBadRequest, "API key is required to fetch AI Studio models"
		}
		studioBase := strings.TrimRight(baseURL, "/")
		if studioBase == "" {
			studioBase = "https://generativelanguage.googleapis.com"
		}
		escapedKey := url.QueryEscape(apiKey)
		var targetURL string
		if strings.Contains(studioBase, "/models") {
			targetURL = fmt.Sprintf("%s?key=%s", studioBase, escapedKey)
		} else if strings.HasSuffix(studioBase, "/v1beta") || strings.HasSuffix(studioBase, "/v1") {
			targetURL = fmt.Sprintf("%s/models?key=%s", studioBase, escapedKey)
		} else {
			targetURL = fmt.Sprintf("%s/v1beta/models?key=%s", studioBase, escapedKey)
		}
		ctx, cancel := context.WithTimeout(parentCtx, 12*time.Second)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(ctx, "GET", targetURL, nil)
		if err != nil {
			redacted := trace.Redact(err, apiKey, escapedKey)
			return nil, http.StatusInternalServerError, redacted.Error()
		}
		httpClient := s.client
		if httpClient == nil {
			httpClient = &http.Client{Timeout: 12 * time.Second}
		}
		resp, err := httpClient.Do(httpReq)
		if err != nil {
			redacted := trace.Redact(err, apiKey, escapedKey)
			return nil, http.StatusBadGateway, "Failed to request Google AI Studio: " + redacted.Error()
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if resp.StatusCode != http.StatusOK {
			errMsg := trace.Redact(fmt.Errorf("Google AI Studio returned HTTP %d: %s", resp.StatusCode, string(body)), apiKey, escapedKey).Error()
			return nil, http.StatusBadGateway, errMsg
		}

		var studioResp struct {
			Models []struct {
				Name                       string   `json:"name"`
				SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &studioResp); err != nil {
			return nil, http.StatusInternalServerError, "Failed to parse model list response: " + err.Error()
		}

		var models []string
		for _, m := range studioResp.Models {
			name := strings.TrimPrefix(m.Name, "models/")
			supportsGenerate := false
			if len(m.SupportedGenerationMethods) == 0 {
				supportsGenerate = true
			} else {
				for _, method := range m.SupportedGenerationMethods {
					if method == "generateContent" || method == "predict" || method == "predictLongRunning" {
						supportsGenerate = true
						break
					}
				}
			}
			if supportsGenerate {
				models = append(models, name)
			}
		}
		return sortModelsSmart(models), http.StatusOK, ""
	}

	if (provType == "anthropic" || provType == "anthropic_messages" || provType == "anthropic_compatible") && !isArkEndpoint {
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		if apiKey == "" && !config.IsLocalNoAuthEndpoint(baseURL) {
			return nil, http.StatusBadRequest, "API key is required to fetch models"
		}
		baseURL = strings.TrimRight(baseURL, "/")
		baseURL = strings.TrimSuffix(baseURL, "/v1/messages")
		baseURL = strings.TrimSuffix(baseURL, "/messages")
		baseURL = strings.TrimRight(baseURL, "/")
		targetURL := baseURL + "/v1/models"
		if strings.HasSuffix(baseURL, "/v1") {
			targetURL = baseURL + "/models"
		}

		ctx, cancel := context.WithTimeout(parentCtx, 12*time.Second)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(ctx, "GET", targetURL, nil)
		if err != nil {
			return nil, http.StatusInternalServerError, trace.Redact(err, apiKey).Error()
		}
		if apiKey != "" {
			httpReq.Header.Set("x-api-key", apiKey)
		}
		httpReq.Header.Set("anthropic-version", "2023-06-01")
		adapter.ApplyOpenCodeGoHeaders(ctx, httpReq)
		httpClient := s.client
		if httpClient == nil {
			httpClient = &http.Client{Timeout: 12 * time.Second}
		}
		resp, doErr := httpClient.Do(httpReq)
		if doErr != nil {
			return nil, http.StatusBadGateway, "Failed to connect to Anthropic endpoint: " + trace.Redact(doErr, apiKey).Error()
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, http.StatusBadRequest, fmt.Sprintf("API key authentication failed (HTTP %d): %s", resp.StatusCode, string(body))
		}
		if resp.StatusCode == http.StatusBadRequest {
			return nil, http.StatusBadRequest, fmt.Sprintf("Anthropic endpoint rejected request (HTTP %d): %s", resp.StatusCode, string(body))
		}
		if resp.StatusCode != http.StatusOK {
			return nil, http.StatusBadGateway, fmt.Sprintf("Anthropic endpoint returned HTTP %d: %s", resp.StatusCode, string(body))
		}
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, http.StatusBadGateway, "Failed to parse Anthropic model list: " + err.Error()
		}
		seen := make(map[string]bool)
		var models []string
		for _, item := range parsed.Data {
			if item.ID != "" && !seen[item.ID] {
				seen[item.ID] = true
				models = append(models, item.ID)
			}
		}
		if len(models) == 0 {
			return nil, http.StatusBadGateway, "Upstream succeeded but returned no usable model IDs"
		}
		return models, http.StatusOK, ""
	}

	if provType == "fal" || provType == "fal_ai" {
		return s.fetchFalUpstreamModels(parentCtx, baseURL, apiKey, 100, 2, false)
	}
	if provType == "kie" || provType == "kie_ai" {
		return s.fetchKieUpstreamModels(parentCtx, baseURL, apiKey, false)
	}
	if provType == "replicate" {
		return s.fetchReplicateUpstreamModels(parentCtx, baseURL, apiKey, 3, false)
	}

	if baseURL == "" {
		if provType == "openrouter" {
			baseURL = "https://openrouter.ai/api/v1"
		} else if provType == "nvidia" {
			baseURL = "https://integrate.api.nvidia.com/v1"
		} else if provType == "seeapi" || provType == "see_api" {
			baseURL = defaultSeeAPIEndpoint
		} else {
			baseURL = "https://api.openai.com/v1"
		}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	baseURL = strings.TrimSuffix(baseURL, "/chat/completions")
	baseURL = strings.TrimSuffix(baseURL, "/responses")
	baseURL = strings.TrimRight(baseURL, "/")

	if cfSearchURL, isCF, cfErr := resolveCloudflareWorkersAIModelsURL(baseURL); isCF {
		if cfErr != "" {
			return nil, http.StatusBadRequest, cfErr
		}
		if apiKey == "" {
			return nil, http.StatusBadRequest, "API key is required to fetch models"
		}
		return s.fetchCloudflareWorkersAIModels(parentCtx, cfSearchURL, apiKey)
	}

	targetURL := baseURL + "/models"
	if isArkEndpoint {
		targetURL = arkModelsURL
	} else if provType == "seeapi" || provType == "see_api" {
		targetURL = resolveSeeAPIModelsURL(baseURL)
	}

	if apiKey == "" && !config.IsLocalNoAuthEndpoint(baseURL) {
		return nil, http.StatusBadRequest, "API key is required to fetch models"
	}

	ctx, cancel := context.WithTimeout(parentCtx, 12*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, "GET", targetURL, nil)
	if err != nil {
		return nil, http.StatusInternalServerError, trace.Redact(err, apiKey).Error()
	}
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	adapter.ApplyOpenCodeGoHeaders(ctx, httpReq)
	httpClient := s.client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 12 * time.Second}
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return nil, http.StatusBadGateway, "Upstream request failed: " + trace.Redact(err, apiKey).Error()
	}
	if resp.StatusCode == http.StatusNotFound && isArkEndpoint && arkFallbackModelsURL != "" && arkFallbackModelsURL != targetURL {
		_ = resp.Body.Close()
		fbReq, fbErr := http.NewRequestWithContext(ctx, "GET", arkFallbackModelsURL, nil)
		if fbErr == nil {
			if apiKey != "" {
				fbReq.Header.Set("Authorization", "Bearer "+apiKey)
			}
			adapter.ApplyOpenCodeGoHeaders(ctx, fbReq)
			if fbResp, doErr := httpClient.Do(fbReq); doErr == nil {
				resp = fbResp
			} else {
				return nil, http.StatusBadGateway, "Upstream request failed: " + trace.Redact(doErr, apiKey).Error()
			}
		}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, http.StatusBadRequest, fmt.Sprintf("API key authentication failed (HTTP %d): %s", resp.StatusCode, string(body))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, http.StatusBadGateway, fmt.Sprintf("Upstream returned HTTP %d: %s", resp.StatusCode, string(body))
	}

	var parsed struct {
		Data []struct {
			ID                 string   `json:"id"`
			Status             string   `json:"status"`
			SupportedEndpoints []string `json:"supported_endpoints"`
		} `json:"data"`
		Models []struct {
			ID                 string   `json:"id"`
			Name               string   `json:"name"`
			SupportedEndpoints []string `json:"supported_endpoints"`
		} `json:"models"`
	}
	var stringList []string

	var modelIDs []string
	if err := json.Unmarshal(body, &parsed); err == nil && (len(parsed.Data) > 0 || len(parsed.Models) > 0) {
		for _, item := range parsed.Data {
			if strings.EqualFold(strings.TrimSpace(item.Status), "Shutdown") {
				continue
			}
			if item.ID != "" && supportsStandardGatewayEndpoints(item.SupportedEndpoints) {
				modelIDs = append(modelIDs, item.ID)
			}
		}
		for _, item := range parsed.Models {
			id := item.ID
			if id == "" {
				id = item.Name
			}
			if id != "" && supportsStandardGatewayEndpoints(item.SupportedEndpoints) {
				modelIDs = append(modelIDs, id)
			}
		}
	} else if err := json.Unmarshal(body, &stringList); err == nil && len(stringList) > 0 {
		modelIDs = stringList
	}

	seen := make(map[string]bool)
	var finalModels []string
	for _, id := range modelIDs {
		if !seen[id] {
			seen[id] = true
			finalModels = append(finalModels, id)
		}
	}

	if len(finalModels) == 0 {
		return nil, http.StatusBadGateway, "Upstream succeeded but returned no usable model IDs"
	}

	return finalModels, http.StatusOK, ""
}

func (s *Server) handleAPIFetchModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	var req struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	provType := strings.ToLower(strings.TrimSpace(req.Type))
	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)

	cfg := s.GetConfig()
	// Reuse the stored API key only when the provider endpoint has not changed.
	if (apiKey == "" || isMaskedSecret(apiKey)) && req.Name != "" {
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.Name, req.Name) {
				if !sameProviderEndpoint(req.Type, req.BaseURL, p) {
					writeJSONError(w, http.StatusBadRequest, "Re-enter API key after changing base URL or provider type before fetching models")
					return
				}
				apiKey = p.APIKey
				if baseURL == "" {
					baseURL = p.BaseURL
				}
				if provType == "" {
					provType = strings.ToLower(strings.TrimSpace(p.Type))
				}
				break
			}
		}
	}

	if isVertexStaticModelProvider(provType) {
		var models []string
		seen := make(map[string]bool)

		if req.Name != "" {
			for _, p := range cfg.Providers {
				if strings.EqualFold(p.Name, req.Name) {
					for _, m := range p.Models {
						m = strings.TrimSpace(m)
						if m != "" && !seen[m] {
							seen[m] = true
							models = append(models, m)
						}
					}
					break
				}
			}
		}

		candidates := []string{
			"gemini-4-carbon",
			"gemini-4-hydrogen",
			"gemini-4-argon",
			"gemini-3.8-flash",
			"gemini-3.5-flash-lite",
			"gemini-omni-1.2-flash",
			"nano-banana-2.1",
			"imagen-3.0-generate-002",
			"gemini-2.5-flash",
			"gemini-2.5-pro",
			"gemini-2.0-flash",
			"gemini-2.0-flash-thinking-exp",
			"gemini-1.5-pro",
			"gemini-1.5-flash",
		}
		for _, c := range candidates {
			if !seen[c] {
				seen[c] = true
				models = append(models, c)
			}
		}

		models = sortModelsSmart(models)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"models": models,
			"count":  len(models),
		})
		return
	}

	models, statusCode, errMsg := s.fetchUpstreamModels(r.Context(), provType, baseURL, apiKey)
	if errMsg != "" {
		writeJSONError(w, statusCode, errMsg)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"models":     models,
		"count":      len(models),
		"fetched_at": time.Now().Unix(),
	})
}

func (s *Server) handleResponsesStream(w http.ResponseWriter, r *http.Request, codexReq model.CodexRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	now := time.Now().Unix()
	respID := nextResponseItemID("resp")
	customTools := customToolSet(codexReq)
	seq := 0

	var streamMu sync.Mutex
	sseStarted := false
	activeProvider := codexReq.TargetProvider
	activeModel := ""

	baseRespSnapshot := map[string]interface{}{
		"id":         respID,
		"object":     "response",
		"created_at": now,
		"status":     "in_progress",
		"model":      codexReq.Model,
		"output":     []interface{}{},
	}

	sendEventLocked := func(eventType string, data map[string]interface{}) {
		data["type"] = eventType
		data["sequence_number"] = seq
		seq++
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, string(b))
		flusher.Flush()
	}

	ensureSSEStartedLocked := func() {
		if sseStarted {
			return
		}
		sseStarted = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		if activeProvider != "" {
			w.Header().Set("X-Provider", activeProvider)
			w.Header().Set("X-Gateway-Upstream", activeProvider)
		}
		if activeModel != "" {
			w.Header().Set("X-Gateway-Model", activeModel)
		}
		sendEventLocked("response.created", map[string]interface{}{
			"response": baseRespSnapshot,
		})
		sendEventLocked("response.in_progress", map[string]interface{}{
			"response": baseRespSnapshot,
		})
	}

	sendRaw := func(msg string) {
		streamMu.Lock()
		defer streamMu.Unlock()
		if !sseStarted {
			return
		}
		fmt.Fprint(w, msg)
		flusher.Flush()
	}

	sendEvent := func(eventType string, data map[string]interface{}) {
		streamMu.Lock()
		defer streamMu.Unlock()
		ensureSSEStartedLocked()
		sendEventLocked(eventType, data)
	}

	// Only send keep-alive comments after SSE headers are flushed so pre-stream upstream error status codes are preserved.
	stopKeepAlive := make(chan struct{})
	keepAliveDone := make(chan struct{})
	defer func() { close(stopKeepAlive); <-keepAliveDone }()
	go func() {
		defer close(keepAliveDone)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopKeepAlive:
				return
			case <-r.Context().Done():
				return
			case <-ticker.C:
				sendRaw(": keep-alive\n\n")
			}
		}
	}()

	var curText strings.Builder
	var curReasoning strings.Builder
	finalOutputs := make([]model.ResponseOutput, 0)
	messageStarted := false
	emittedAnyMessage := false
	currentMsgID := ""
	messageIndex := 0
	reasoningStarted := false
	currentReasoningID := ""
	reasoningIndex := 0
	outputIndex := 0

	closeReasoning := func() {
		if !reasoningStarted {
			return
		}
		reasoningStarted = false
		rText := curReasoning.String()
		curReasoning.Reset()
		rItem := model.ResponseOutput{
			ID:     currentReasoningID,
			Type:   "reasoning",
			Status: "completed",
			Summary: []model.OutputContent{
				{
					Type: "summary_text",
					Text: rText,
				},
			},
		}
		finalOutputs[reasoningIndex] = rItem
		sendEvent("response.reasoning_summary_text.done", map[string]interface{}{
			"response_id":   respID,
			"item_id":       currentReasoningID,
			"output_index":  reasoningIndex,
			"summary_index": 0,
			"text":          rText,
		})
		sendEvent("response.reasoning_summary_part.done", map[string]interface{}{
			"response_id":   respID,
			"item_id":       currentReasoningID,
			"output_index":  reasoningIndex,
			"summary_index": 0,
			"part": map[string]interface{}{
				"type": "summary_text",
				"text": rText,
			},
		})
		sendEvent("response.output_item.done", map[string]interface{}{
			"response_id":  respID,
			"output_index": reasoningIndex,
			"item":         rItem,
		})
	}

	closeMessage := func() {
		if !messageStarted {
			return
		}
		messageStarted = false
		mText := curText.String()
		curText.Reset()
		sendEvent("response.output_text.done", map[string]interface{}{
			"response_id":   respID,
			"output_index":  messageIndex,
			"content_index": 0,
			"item_id":       currentMsgID,
			"text":          mText,
		})
		emptyAnn := []interface{}{}
		partObj := model.OutputContent{Type: "output_text", Text: mText, Annotations: &emptyAnn}
		msgItem := model.ResponseOutput{
			ID:      currentMsgID,
			Type:    "message",
			Role:    "assistant",
			Status:  "completed",
			Content: []model.OutputContent{partObj},
		}
		finalOutputs[messageIndex] = msgItem
		sendEvent("response.content_part.done", map[string]interface{}{
			"response_id":   respID,
			"item_id":       currentMsgID,
			"output_index":  messageIndex,
			"content_index": 0,
			"part":          partObj,
		})
		sendEvent("response.output_item.done", map[string]interface{}{
			"response_id":  respID,
			"output_index": messageIndex,
			"item":         msgItem,
		})
	}

	openMessage := func() {
		if messageStarted {
			return
		}
		messageStarted = true
		emittedAnyMessage = true
		currentMsgID = nextResponseItemID("msg")
		curText.Reset()
		messageIndex = outputIndex
		outputIndex++
		finalOutputs = append(finalOutputs, model.ResponseOutput{})
		sendEvent("response.output_item.added", map[string]interface{}{
			"response_id":  respID,
			"output_index": messageIndex,
			"item": map[string]interface{}{
				"id":      currentMsgID,
				"type":    "message",
				"status":  "in_progress",
				"role":    "assistant",
				"content": []interface{}{},
			},
		})
		sendEvent("response.content_part.added", map[string]interface{}{
			"response_id":   respID,
			"output_index":  messageIndex,
			"content_index": 0,
			"item_id":       currentMsgID,
			"part": map[string]interface{}{
				"type":        "output_text",
				"text":        "",
				"annotations": []interface{}{},
			},
		})
	}

	emitToolCall := func(tc model.OpenAIToolCall) {
		callID := tc.ID
		if callID == "" {
			callID = nextResponseItemID("call")
		}
		if customTools[tc.Function.Name] {
			rawInput := extractCustomToolInput(tc.Function.Arguments)
			tcItem := model.ResponseOutput{
				ID:     fmt.Sprintf("ctc_%s", callID),
				CallID: callID,
				Type:   "custom_tool_call",
				Name:   tc.Function.Name,
				Input:  rawInput,
				Status: "completed",
			}
			finalOutputs = append(finalOutputs, tcItem)
			sendEvent("response.output_item.added", map[string]interface{}{
				"response_id":  respID,
				"output_index": outputIndex,
				"item": map[string]interface{}{
					"id":      tcItem.ID,
					"call_id": callID,
					"type":    "custom_tool_call",
					"status":  "in_progress",
					"name":    tc.Function.Name,
					"input":   "",
				},
			})
			sendEvent("response.custom_tool_call_input.delta", map[string]interface{}{
				"response_id":  respID,
				"output_index": outputIndex,
				"item_id":      tcItem.ID,
				"delta":        rawInput,
			})
			sendEvent("response.custom_tool_call_input.done", map[string]interface{}{
				"response_id":  respID,
				"output_index": outputIndex,
				"item_id":      tcItem.ID,
				"input":        rawInput,
			})
			sendEvent("response.output_item.done", map[string]interface{}{
				"response_id":  respID,
				"output_index": outputIndex,
				"item":         tcItem,
			})
			outputIndex++
			return
		}

		args := tc.Function.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		tcItem := model.ResponseOutput{
			ID:        fmt.Sprintf("fc_%s", callID),
			CallID:    callID,
			Type:      "function_call",
			Name:      tc.Function.Name,
			Arguments: args,
			Status:    "completed",
		}
		finalOutputs = append(finalOutputs, tcItem)

		sendEvent("response.output_item.added", map[string]interface{}{
			"response_id":  respID,
			"output_index": outputIndex,
			"item": map[string]interface{}{
				"id":        tcItem.ID,
				"call_id":   callID,
				"type":      "function_call",
				"status":    "in_progress",
				"name":      tc.Function.Name,
				"arguments": "",
			},
		})
		sendEvent("response.function_call_arguments.delta", map[string]interface{}{
			"response_id":  respID,
			"output_index": outputIndex,
			"item_id":      tcItem.ID,
			"delta":        args,
		})
		sendEvent("response.function_call_arguments.done", map[string]interface{}{
			"response_id":  respID,
			"output_index": outputIndex,
			"item_id":      tcItem.ID,
			"name":         tc.Function.Name,
			"arguments":    args,
		})
		sendEvent("response.output_item.done", map[string]interface{}{
			"response_id":  respID,
			"output_index": outputIndex,
			"item":         tcItem,
		})
		outputIndex++
	}

	streamedToolCount := 0
	res, err := s.executeLLMStreamWithTelemetry(r.Context(), telemetry.ProtocolOpenAIResponses, codexReq, func(chunk model.StreamChunk) error {
		if chunk.ProviderUsed != "" || chunk.ExecutedModel != "" {
			streamMu.Lock()
			if chunk.ProviderUsed != "" {
				activeProvider = chunk.ProviderUsed
			}
			if chunk.ExecutedModel != "" {
				activeModel = chunk.ExecutedModel
			}
			streamMu.Unlock()
		}
		// Close any open message item before starting a new reasoning item so each segment has its own ID.
		if chunk.ReasoningText != "" {
			closeMessage()
			if !reasoningStarted {
				reasoningStarted = true
				currentReasoningID = nextResponseItemID("rs")
				curReasoning.Reset()
				reasoningIndex = outputIndex
				outputIndex++
				finalOutputs = append(finalOutputs, model.ResponseOutput{})
				sendEvent("response.output_item.added", map[string]interface{}{
					"response_id":  respID,
					"output_index": reasoningIndex,
					"item": map[string]interface{}{
						"id":      currentReasoningID,
						"type":    "reasoning",
						"status":  "in_progress",
						"summary": []interface{}{},
					},
				})
				sendEvent("response.reasoning_summary_part.added", map[string]interface{}{
					"response_id":   respID,
					"item_id":       currentReasoningID,
					"output_index":  reasoningIndex,
					"summary_index": 0,
					"part": map[string]interface{}{
						"type": "summary_text",
						"text": "",
					},
				})
			}
			curReasoning.WriteString(chunk.ReasoningText)
			sendEvent("response.reasoning_summary_text.delta", map[string]interface{}{
				"response_id":   respID,
				"item_id":       currentReasoningID,
				"output_index":  reasoningIndex,
				"summary_index": 0,
				"delta":         chunk.ReasoningText,
			})
		}

		if chunk.Text != "" {
			closeReasoning()
			openMessage()
			curText.WriteString(chunk.Text)
			sendEvent("response.output_text.delta", map[string]interface{}{
				"response_id":   respID,
				"output_index":  messageIndex,
				"content_index": 0,
				"item_id":       currentMsgID,
				"delta":         chunk.Text,
			})
		}

		// Close open reasoning and message items first so output_index order stays strictly sequential.
		if len(chunk.ToolCalls) > 0 {
			closeReasoning()
			closeMessage()
			for _, tc := range chunk.ToolCalls {
				streamedToolCount++
				emitToolCall(tc)
			}
		}
		return nil
	})

	if err != nil {
		log.Printf("[Responses] stream error: %v", err)
		statusCode, errType, errCode := classifyUpstreamError(err)
		streamMu.Lock()
		alreadyStarted := sseStarted
		streamMu.Unlock()
		errLower := strings.ToLower(err.Error())
		isMidStreamErr := strings.Contains(errLower, "stream ended before") ||
			strings.Contains(errLower, "incomplete tool call") ||
			strings.Contains(errLower, "upstream stopped:")
		if !alreadyStarted && !isMidStreamErr {
			s.prepareFrozenErrorResponse(w, r, err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statusCode)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error": map[string]interface{}{
					"message": err.Error(),
					"type":    errType,
					"code":    errCode,
				},
			})
			return
		}
		sendEvent("response.failed", map[string]interface{}{
			"response": map[string]interface{}{
				"id":     respID,
				"object": "response",
				"status": "failed",
				"error": map[string]interface{}{
					"code":    errCode,
					"message": err.Error(),
				},
			},
		})
		return
	}

	if res != nil && res.ProviderUsed != "" {
		streamMu.Lock()
		activeProvider = res.ProviderUsed
		streamMu.Unlock()
	}

	closeReasoning()

	// Emit any tool calls present on the final result that were not streamed as chunks.
	emittedIDs := make(map[string]bool)
	for _, o := range finalOutputs {
		if o.CallID != "" {
			emittedIDs[o.CallID] = true
		}
	}
	if res != nil {
		for i, tc := range res.ToolCalls {
			if (tc.ID != "" && emittedIDs[tc.ID]) || (tc.ID == "" && i < streamedToolCount) {
				continue
			}
			closeMessage()
			emitToolCall(tc)
		}
	}

	if messageStarted {
		closeMessage()
	} else if !emittedAnyMessage && res != nil && res.Text != "" {
		openMessage()
		curText.WriteString(res.Text)
		sendEvent("response.output_text.delta", map[string]interface{}{
			"response_id":   respID,
			"output_index":  messageIndex,
			"content_index": 0,
			"item_id":       currentMsgID,
			"delta":         res.Text,
		})
		closeMessage()
	}

	respStatus := "completed"
	var incompleteDetails *model.IncompleteDetails
	inTok, outTok, cachedTok, reasoningTok := 0, 0, 0, 0
	if res != nil {
		inTok = res.InputTokens
		outTok = res.OutputTokens
		cachedTok = res.CachedTokens
		reasoningTok = res.ReasoningTokens
		if res.FinishReason == "length" || res.FinishReason == "max_tokens" {
			respStatus = "incomplete"
			incompleteDetails = &model.IncompleteDetails{Reason: "max_output_tokens"}
		} else if res.FinishReason == "content_filter" {
			respStatus = "incomplete"
			incompleteDetails = &model.IncompleteDetails{Reason: "content_filter"}
		}
	}
	finalResponse := model.ResponsesResponse{
		ID:                respID,
		Object:            "response",
		CreatedAt:         now,
		Model:             codexReq.Model,
		Status:            respStatus,
		IncompleteDetails: incompleteDetails,
		Output:            finalOutputs,
		Usage: model.ResponseUsage{
			InputTokens:  inTok,
			OutputTokens: outTok,
			TotalTokens:  inTok + outTok,
			InputTokenDetails: &model.InputTokenDetails{
				CachedTokens: cachedTok,
			},
			OutputTokenDetails: &model.OutputTokenDetails{
				ReasoningTokens: reasoningTok,
			},
		},
	}

	if respStatus == "incomplete" {
		sendEvent("response.incomplete", map[string]interface{}{
			"response": finalResponse,
		})
	} else {
		sendEvent("response.completed", map[string]interface{}{
			"response": finalResponse,
		})
	}
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request, codexReq model.CodexRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	chatId := nextResponseItemID("chatcmpl")
	now := time.Now().Unix()

	var streamMu sync.Mutex
	sseStarted := false

	sendRawLocked := func(msg string) {
		fmt.Fprint(w, msg)
		flusher.Flush()
	}

	sendChunkLocked := func(delta map[string]interface{}, finishReason interface{}) {
		chunk := map[string]interface{}{
			"id":      chatId,
			"object":  "chat.completion.chunk",
			"created": now,
			"model":   codexReq.Model,
			"choices": []map[string]interface{}{
				{
					"index":         0,
					"delta":         delta,
					"finish_reason": finishReason,
				},
			},
		}
		b, _ := json.Marshal(chunk)
		sendRawLocked(fmt.Sprintf("data: %s\n\n", string(b)))
	}

	ensureSSEStartedLocked := func(provider, executedModel string) {
		if sseStarted {
			return
		}
		sseStarted = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		if provider == "" {
			provider = codexReq.TargetProvider
		}
		if provider != "" {
			w.Header().Set("X-Provider", provider)
			w.Header().Set("X-Gateway-Upstream", provider)
		}
		if executedModel != "" {
			w.Header().Set("X-Gateway-Model", executedModel)
		}
		sendChunkLocked(map[string]interface{}{"role": "assistant", "content": ""}, nil)
	}

	sendRaw := func(msg string) {
		streamMu.Lock()
		defer streamMu.Unlock()
		if !sseStarted {
			return
		}
		sendRawLocked(msg)
	}

	sendChunk := func(provider, executedModel string, delta map[string]interface{}, finishReason interface{}) {
		streamMu.Lock()
		defer streamMu.Unlock()
		ensureSSEStartedLocked(provider, executedModel)
		sendChunkLocked(delta, finishReason)
	}

	// Only send keep-alive comments after SSE starts so pre-stream upstream error status codes are preserved.
	stopKeepAlive := make(chan struct{})
	keepAliveDone := make(chan struct{})
	defer func() { close(stopKeepAlive); <-keepAliveDone }()
	go func() {
		defer close(keepAliveDone)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopKeepAlive:
				return
			case <-r.Context().Done():
				return
			case <-ticker.C:
				sendRaw(": keep-alive\n\n")
			}
		}
	}()

	var hasToolCalls bool
	emittedText := false
	emittedReasoning := false
	emittedToolIDs := make(map[string]bool)
	streamedToolCount := 0
	buildToolDelta := func(idx int, tc model.OpenAIToolCall) map[string]interface{} {
		callID := tc.ID
		if callID == "" {
			callID = nextResponseItemID("call")
		}
		callType := tc.Type
		if callType == "" {
			callType = "function"
		}
		c := map[string]interface{}{
			"index":    idx,
			"id":       callID,
			"type":     callType,
			"function": tc.Function,
		}
		if len(tc.ExtraContent) > 0 {
			c["extra_content"] = tc.ExtraContent
		}
		return c
	}

	res, err := s.executeLLMStreamWithTelemetry(r.Context(), telemetry.ProtocolOpenAIChat, codexReq, func(chunk model.StreamChunk) error {
		if chunk.ReasoningText != "" {
			emittedReasoning = true
			sendChunk(chunk.ProviderUsed, chunk.ExecutedModel, map[string]interface{}{"reasoning_content": chunk.ReasoningText}, nil)
		}
		if chunk.Text != "" {
			emittedText = true
			sendChunk(chunk.ProviderUsed, chunk.ExecutedModel, map[string]interface{}{"content": chunk.Text}, nil)
		}
		if len(chunk.ToolCalls) > 0 {
			hasToolCalls = true
			calls := make([]map[string]interface{}, 0, len(chunk.ToolCalls))
			for _, tc := range chunk.ToolCalls {
				streamedToolCount++
				if tc.ID != "" {
					emittedToolIDs[tc.ID] = true
				}
				c := map[string]interface{}{"index": tc.Index, "function": tc.Function}
				if tc.ID != "" {
					c["id"] = tc.ID
				}
				if tc.Type != "" {
					c["type"] = tc.Type
				}
				if len(tc.ExtraContent) > 0 {
					c["extra_content"] = tc.ExtraContent
				}
				calls = append(calls, c)
			}
			sendChunk(chunk.ProviderUsed, chunk.ExecutedModel, map[string]interface{}{"tool_calls": calls}, nil)
		}
		return nil
	})

	if err != nil {
		log.Printf("[Chat] stream error: %v", err)
		statusCode, errType, errCode := classifyUpstreamError(err)
		streamMu.Lock()
		alreadyStarted := sseStarted
		streamMu.Unlock()
		if !alreadyStarted {
			s.prepareFrozenErrorResponse(w, r, err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statusCode)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error": map[string]interface{}{
					"message": err.Error(),
					"type":    errType,
					"code":    errCode,
				},
			})
			return
		}
		errPayload, _ := json.Marshal(map[string]interface{}{
			"error": map[string]interface{}{
				"message": err.Error(),
				"type":    errType,
				"code":    errCode,
			},
		})
		sendRaw(fmt.Sprintf("data: %s\n\n", string(errPayload)))
		sendRaw("data: [DONE]\n\n")
		return
	}

	finalProvider := ""
	finalModel := ""
	if res != nil {
		finalProvider = res.ProviderUsed
		finalModel = res.ExecutedModel
		if !emittedReasoning && res.ReasoningText != "" {
			sendChunk(finalProvider, finalModel, map[string]interface{}{"reasoning_content": res.ReasoningText}, nil)
		}
		if !emittedText && res.Text != "" {
			sendChunk(finalProvider, finalModel, map[string]interface{}{"content": res.Text}, nil)
		}
		if len(res.ToolCalls) > 0 {
			var missing []map[string]interface{}
			for i, tc := range res.ToolCalls {
				if (tc.ID != "" && emittedToolIDs[tc.ID]) || (tc.ID == "" && i < streamedToolCount) {
					continue
				}
				idx := tc.Index
				if idx == 0 && i > 0 {
					idx = i
				}
				missing = append(missing, buildToolDelta(idx, tc))
			}
			if len(missing) > 0 {
				hasToolCalls = true
				sendChunk(finalProvider, finalModel, map[string]interface{}{"tool_calls": missing}, nil)
			}
		}
	}
	if hasToolCalls || (res != nil && len(res.ToolCalls) > 0) {
		sendChunk(finalProvider, finalModel, map[string]interface{}{}, "tool_calls")
	} else if res != nil && (res.FinishReason == "length" || res.FinishReason == "max_tokens") {
		sendChunk(finalProvider, finalModel, map[string]interface{}{}, "length")
	} else if res != nil && res.FinishReason == "content_filter" {
		sendChunk(finalProvider, finalModel, map[string]interface{}{}, "content_filter")
	} else {
		sendChunk(finalProvider, finalModel, map[string]interface{}{}, "stop")
	}

	explicitUsage, includeUsage := codexReq.StreamIncludeUsagePreference()
	if res != nil && (!explicitUsage || includeUsage) {
		usageChunk := map[string]interface{}{
			"id":      chatId,
			"object":  "chat.completion.chunk",
			"created": now,
			"model":   codexReq.Model,
			"choices": []map[string]interface{}{},
			"usage": map[string]interface{}{
				"prompt_tokens":     res.InputTokens,
				"completion_tokens": res.OutputTokens,
				"total_tokens":      res.InputTokens + res.OutputTokens,
				"prompt_tokens_details": map[string]interface{}{
					"cached_tokens": res.CachedTokens,
				},
				"completion_tokens_details": map[string]interface{}{
					"reasoning_tokens": res.ReasoningTokens,
				},
			},
		}
		b, _ := json.Marshal(usageChunk)
		sendRaw(fmt.Sprintf("data: %s\n\n", string(b)))
	}

	sendRaw("data: [DONE]\n\n")
}

func sortModelsSmart(models []string) []string {
	if len(models) <= 1 {
		return models
	}
	res := make([]string, len(models))
	copy(res, models)

	getModelScore := func(name string) int {
		nl := strings.ToLower(name)
		// Demote specialized/non-chat models below general-purpose models.
		if strings.Contains(nl, "-tts") || strings.Contains(nl, "robotics") ||
			strings.Contains(nl, "transcribe") || strings.Contains(nl, "clip") ||
			strings.Contains(nl, "banana") || strings.Contains(nl, "deep-research") {
			return -100
		}
		if strings.HasPrefix(nl, "gemma-") {
			return -50
		}

		switch {
		case strings.Contains(nl, "gemini-helium") || strings.Contains(nl, "gemini-4-helium"):
			return 1010
		case strings.Contains(nl, "gemini-4-neon"):
			return 1005
		case strings.Contains(nl, "gemini-4-hydrogen"):
			return 1000
		case strings.Contains(nl, "gemini-4-carbon"):
			return 990
		case strings.Contains(nl, "gemini-4-argon"):
			return 980
		case strings.Contains(nl, "gemini-3.8-flash"):
			return 950
		case strings.Contains(nl, "gemini-3.7-flash"):
			return 940
		case strings.Contains(nl, "gemini-3.6-flash"):
			return 930
		case strings.Contains(nl, "gemini-3.5-flash"):
			return 920
		case strings.Contains(nl, "gemini-3.1-pro"):
			return 910
		case strings.Contains(nl, "gemini-3.1-flash"):
			return 905
		case strings.Contains(nl, "gemini-3-flash"):
			return 900
		case strings.Contains(nl, "gemini-2.5-flash"):
			return 850
		case strings.Contains(nl, "gemini-2.5-pro"):
			return 840
		case strings.Contains(nl, "gemini-flash-latest"):
			return 800
		case strings.Contains(nl, "gemini-pro-latest"):
			return 790
		case strings.Contains(nl, "gemini-1.5-pro"):
			return 700
		case strings.Contains(nl, "gemini-1.5-flash"):
			return 690
		case strings.Contains(nl, "deepseek-v4-pro") || strings.Contains(nl, "deepseek-v4"):
			return 1010
		case strings.Contains(nl, "deepseek-flash"):
			return 1005
		case strings.Contains(nl, "deepseek-reasoner") || strings.Contains(nl, "deepseek-r1"):
			return 1000
		case strings.Contains(nl, "deepseek-chat") || strings.Contains(nl, "deepseek-v3"):
			return 990
		case strings.Contains(nl, "nemotron-3.5"):
			return 800
		default:
			return 0
		}
	}

	sort.SliceStable(res, func(i, j int) bool {
		return getModelScore(res[i]) > getModelScore(res[j])
	})
	return res
}

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

const maxBackupRequestBytes int64 = 8 << 20

type backupExportRequest struct {
	Passphrase     string `json:"passphrase"`
	IncludeSecrets bool   `json:"include_secrets"`
}

type backupPreviewRequest struct {
	Content    string `json:"content"`
	Passphrase string `json:"passphrase"`
}

type backupImportRequest struct {
	Content             string `json:"content"`
	Passphrase          string `json:"passphrase"`
	Mode                string `json:"mode"`
	ApplyDeviceSettings bool   `json:"apply_device_settings"`
}

type backupPreviewProvider struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Type        string `json:"type"`
	ModelsCount int    `json:"models_count"`
	HasSecret   bool   `json:"has_secret"`
}

func prepareBackupRequest(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return nil, false
	}
	if !isLocalRequest(r) {
		writeJSONError(w, http.StatusForbidden, "dashboard and admin API are restricted to localhost")
		return nil, false
	}
	bodyBytes, err := readBoundedBody(w, r, maxBackupRequestBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
		return nil, false
	}
	return bodyBytes, true
}

func writeBackupCodeError(w http.ResponseWriter, status int, err error) {
	code := "invalid_backup"
	switch {
	case errors.Is(err, config.ErrPassphraseRequired):
		code = "passphrase_required"
	case errors.Is(err, config.ErrWrongPassphrase):
		code = "invalid_passphrase"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": err.Error(),
		"code":  code,
	})
}

func (s *Server) handleAPIBackupExport(w http.ResponseWriter, r *http.Request) {
	bodyBytes, ok := prepareBackupRequest(w, r)
	if !ok {
		return
	}

	var req backupExportRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	curCfg := s.GetConfig()
	if curCfg != nil && s.metrics != nil && !curCfg.SetupCompleted {
		// Stamp the backup with the live setup state so a restored install
		// is recognised as an existing user, not a new one.
		if data := s.metrics.GetDashboardData(curCfg); data.SetupActivity != nil && (data.SetupActivity.ClientSucceeded || data.SetupActivity.PlaygroundSucceeded) {
			stamped := curCfg.Clone()
			stamped.SetupCompleted = true
			curCfg = stamped
		}
	}
	var mcpServers []model.MCPServer
	if s.metrics != nil {
		if list, listErr := s.metrics.ListMCPServers(); listErr == nil {
			mcpServers = list
		}
	}
	rawBytes, env, err := config.ExportEncryptedBackupWithExtras(curCfg, mcpServers, req.Passphrase, req.IncludeSecrets)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	providerCount := 0
	if curCfg != nil {
		for _, p := range curCfg.Providers {
			if !p.IsCloudManaged() {
				providerCount++
			}
		}
	}
	filename := fmt.Sprintf("lapwing-backup-%s.lapwing-backup", time.Now().Format("20060102-150405"))
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"filename":         filename,
		"content":          string(rawBytes),
		"encrypted":        env.Encrypted,
		"include_secrets":  env.IncludeSecrets,
		"provider_count":   providerCount,
		"mcp_server_count": len(mcpServers),
	})
}

func (s *Server) handleAPIBackupPreview(w http.ResponseWriter, r *http.Request) {
	bodyBytes, ok := prepareBackupRequest(w, r)
	if !ok {
		return
	}

	var req backupPreviewRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: invalid JSON: %v", config.ErrInvalidBackup, err))
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: backup content is required", config.ErrInvalidBackup))
		return
	}

	env, payload, err := config.ParseAndDecryptBackup([]byte(req.Content), req.Passphrase)
	if err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, err)
		return
	}

	ignoredCloudLower := make(map[string]bool)
	providers := make([]backupPreviewProvider, 0, len(payload.Providers))
	for _, p := range payload.Providers {
		if p.IsCloudManaged() {
			ignoredCloudLower[strings.ToLower(strings.TrimSpace(p.Name))] = true
			continue
		}
		hasSecret := strings.TrimSpace(p.APIKey) != "" || strings.TrimSpace(p.CredentialsJSON) != ""
		providers = append(providers, backupPreviewProvider{
			Name:        p.Name,
			Label:       p.Label,
			Type:        p.Type,
			ModelsCount: len(p.Models),
			HasSecret:   hasSecret,
		})
	}

	activeProviders := make([]string, 0, len(payload.ActiveProviders))
	for _, name := range payload.ActiveProviders {
		if !ignoredCloudLower[strings.ToLower(strings.TrimSpace(name))] {
			activeProviders = append(activeProviders, name)
		}
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"valid":            true,
		"encrypted":        env.Encrypted,
		"include_secrets":  env.IncludeSecrets,
		"created_at":       env.CreatedAt,
		"provider_count":   len(providers),
		"mcp_server_count": len(payload.MCPServers),
		"default_model":    payload.DefaultModel,
		"active_providers": activeProviders,
		"providers":        providers,
	})
}

func (s *Server) handleAPIBackupImport(w http.ResponseWriter, r *http.Request) {
	bodyBytes, ok := prepareBackupRequest(w, r)
	if !ok {
		return
	}

	var req backupImportRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: invalid JSON: %v", config.ErrInvalidBackup, err))
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: backup content is required", config.ErrInvalidBackup))
		return
	}

	env, payload, err := config.ParseAndDecryptBackup([]byte(req.Content), req.Passphrase)
	if err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, err)
		return
	}

	s.configWriteMu.Lock()
	curCfg := s.GetConfig()
	newCfg, err := config.MergeImportedConfig(curCfg, payload, req.Mode, req.ApplyDeviceSettings)
	if err != nil {
		s.configWriteMu.Unlock()
		writeBackupCodeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Mode), "replace") && env.IncludeSecrets {
		newCfg.APIKey = payload.APIKey
	}
	// Never keep providers without required credentials enabled after restore
	// (e.g. backups exported without secrets or legacy unconfigured presets).
	newCfg.SanitizeActiveProviders()

	if curCfg != nil {
		_ = config.CreateConfigSnapshotBackup(curCfg.DBPath, curCfg)
	}
	dbUpdated := false
	scopeUID := s.getActiveScopeUID()
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersForScope(s.metrics.DB(), newCfg.DBPath, newCfg, scopeUID, true); err != nil {
			s.configWriteMu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "Failed to save credentials to SQLite: "+err.Error())
			return
		}
		dbUpdated = true
	}
	if err := config.SaveConfig(s.getConfigPath(), newCfg); err != nil {
		if dbUpdated && curCfg != nil && s.metrics != nil && s.metrics.DB() != nil {
			_ = config.SaveSecretsAndProvidersForScope(s.metrics.DB(), curCfg.DBPath, curCfg, scopeUID, false)
		}
		s.configWriteMu.Unlock()
		writeJSONError(w, http.StatusInternalServerError, "Failed to save device config: "+err.Error())
		return
	}

	proxyChanged := curCfg == nil || curCfg.ProxyURL != newCfg.ProxyURL

	s.mu.Lock()
	s.cfg = newCfg.Clone()
	if proxyChanged {
		s.applyHotTransport(newCfg.ProxyURL)
	}
	listenPort := s.listenPort
	listenAllowLAN := s.listenAllowLAN
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(cfgSnapshot)
	}

	// Restore MCP Library entries while holding configWriteMu so concurrent writes cannot interleave.
	isReplaceMode := strings.EqualFold(strings.TrimSpace(req.Mode), "replace")
	if s.metrics != nil && (payload.MCPServers != nil || isReplaceMode) {
		existingList, listErr := s.metrics.ListMCPServers()
		if listErr != nil {
			s.configWriteMu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "Failed to read existing MCP servers: "+listErr.Error())
			return
		}
		existingByLower := make(map[string]model.MCPServer, len(existingList))
		for _, ex := range existingList {
			existingByLower[strings.ToLower(ex.Name)] = ex
		}
		incomingNames := make(map[string]bool, len(payload.MCPServers))
		for _, srv := range payload.MCPServers {
			if strings.EqualFold(strings.TrimSpace(srv.Name), builtinMCPName) {
				continue
			}
			cp := srv
			// Restore redacted stdio Args BEFORE Normalize() drops empty string entries.
			if !env.IncludeSecrets {
				if ex, ok := existingByLower[strings.ToLower(strings.TrimSpace(cp.Name))]; ok {
					if cp.Transport == model.MCPTransportStdio && ex.Transport == model.MCPTransportStdio && strings.TrimSpace(cp.Command) == ex.Command && len(cp.Args) == len(ex.Args) {
						restoredArgs := make([]string, len(cp.Args))
						copy(restoredArgs, cp.Args)
						for i := range restoredArgs {
							a := restoredArgs[i]
							ea := ex.Args[i]
							if a == "" && ea != "" {
								restoredArgs[i] = ea
							} else if strings.HasSuffix(a, "=") && strings.HasPrefix(ea, a) {
								restoredArgs[i] = ea
							} else if strings.HasSuffix(a, ":") && strings.HasPrefix(ea, a) {
								restoredArgs[i] = ea
							} else if strings.Contains(a, "://") && strings.Contains(ea, "://") {
								if inU, e1 := url.Parse(a); e1 == nil {
									if exU, e2 := url.Parse(ea); e2 == nil && strings.EqualFold(inU.Scheme, exU.Scheme) && strings.EqualFold(inU.Host, exU.Host) && inU.Path == exU.Path {
										restoredArgs[i] = ea
									}
								}
							}
						}
						cp.Args = restoredArgs
					}
				}
			}
			cp.Normalize()
			if err := cp.Validate(); err != nil {
				continue
			}
			incomingNames[strings.ToLower(cp.Name)] = true
			if !env.IncludeSecrets {
				if ex, ok := existingByLower[strings.ToLower(cp.Name)]; ok {
					if cp.Transport == model.MCPTransportStdio && ex.Transport == model.MCPTransportStdio && cp.Command == ex.Command {
						for k, v := range cp.Env {
							if v == "" && ex.Env[k] != "" {
								cp.Env[k] = ex.Env[k]
							}
						}
					}
					if cp.Transport == model.MCPTransportHTTP && ex.Transport == model.MCPTransportHTTP {
						inU, err1 := url.Parse(cp.URL)
						exU, err2 := url.Parse(ex.URL)
						if err1 == nil && err2 == nil && strings.EqualFold(inU.Scheme, exU.Scheme) && strings.EqualFold(inU.Host, exU.Host) && inU.Path == exU.Path {
							for k, v := range cp.Headers {
								if v == "" && ex.Headers[k] != "" {
									cp.Headers[k] = ex.Headers[k]
								}
							}
							// Preserve existing sensitive query/userinfo only when URL path matches identically.
							urlChanged := false
							if exU.User != nil {
								if inU.User == nil {
									inU.User = exU.User
									urlChanged = true
								} else if _, hasInPass := inU.User.Password(); !hasInPass {
									if exPass, hasExPass := exU.User.Password(); hasExPass && inU.User.Username() == exU.User.Username() {
										inU.User = url.UserPassword(exU.User.Username(), exPass)
										urlChanged = true
									}
								}
							}
							inQ := inU.Query()
							exQ := exU.Query()
							qChanged := false
							for k, vals := range inQ {
								for i, v := range vals {
									if v == "" && i < len(exQ[k]) && exQ[k][i] != "" {
										vals[i] = exQ[k][i]
										qChanged = true
									}
								}
								inQ[k] = vals
							}
							if qChanged {
								inU.RawQuery = inQ.Encode()
								urlChanged = true
							}
							if urlChanged {
								cp.URL = inU.String()
							}
						}
					}
				}
			}
			if err := s.metrics.UpsertMCPServer(&cp); err != nil {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusInternalServerError, "Failed to restore MCP server "+cp.Name+": "+err.Error())
				return
			}
		}
		if isReplaceMode {
			for lowerName, ex := range existingByLower {
				if !incomingNames[lowerName] {
					_, _ = s.metrics.DeleteMCPServer(ex.Name)
				}
			}
		}
	}
	if s.metrics != nil {
		s.metrics.SetRetentionDays(newCfg.EffectiveLogRetentionDays())
	}
	s.configWriteMu.Unlock()
	if s.mcpHub != nil {
		s.mcpHub.InvalidateCache()
	}

	s.syncConfiguredAgents(cfgSnapshot)

	newListenLAN := newCfg.AllowLAN || newCfg.Host == "0.0.0.0"
	restartRequired := (listenPort != "" && newCfg.Port != listenPort) || (newListenLAN != listenAllowLAN)
	msg := "Configuration imported and applied"
	if restartRequired {
		msg = "Configuration imported (port or LAN bind changes take effect after gateway restart)"
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          true,
		"provider_count":   len(newCfg.Providers),
		"restart_required": restartRequired,
		"message":          msg,
	})
}

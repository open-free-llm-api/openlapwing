package metrics

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type syncFileState struct {
	modTime    int64
	fileSize   int64
	lastOffset int64
}

type syncedSessionEntry struct {
	ExternalID       string
	Timestamp        time.Time
	Client           string
	Model            string
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
	ReasoningTokens  int
	DurationMs       int64
}

type antigravityTranscriptLine struct {
	StepIndex       int    `json:"step_index"`
	Type            string `json:"type"`
	CreatedAt       string `json:"created_at"`
	Model           string `json:"model"`
	InputTokens     int    `json:"input_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
	OutputTokens    int    `json:"output_tokens"`
}

type claudeTranscriptLine struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	RequestID string `json:"requestId"`
	Timestamp string `json:"timestamp"`
	Message   *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int `json:"input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			OutputTokens             int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type codexTokenUsage struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens"`
	OutputTokens          int `json:"output_tokens"`
	ReasoningOutputTokens int `json:"reasoning_output_tokens"`
	TotalTokens           int `json:"total_tokens"`
}

type codexTranscriptLine struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexMetaOrTurnPayload struct {
	Model string `json:"model"`
}

type codexEventPayload struct {
	Type string `json:"type"`
	Info *struct {
		TotalTokenUsage *codexTokenUsage `json:"total_token_usage"`
		LastTokenUsage  *codexTokenUsage `json:"last_token_usage"`
	} `json:"info"`
}

type opencodeMessageFile struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	ModelID    string `json:"modelID"`
	ProviderID string `json:"providerID"`
	Model      struct {
		ID         string `json:"id"`
		ModelID    string `json:"modelID"`
		ProviderID string `json:"providerID"`
	} `json:"model"`
	Time struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	Tokens *struct {
		Total     int `json:"total"`
		Input     int `json:"input"`
		Output    int `json:"output"`
		Reasoning int `json:"reasoning"`
		Cache     struct {
			Read  int `json:"read"`
			Write int `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
}

type geminiSessionFile struct {
	SessionID string `json:"sessionId"`
	Messages  []struct {
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Model     string `json:"model"`
		Tokens    *struct {
			Input    int `json:"input"`
			Output   int `json:"output"`
			Cached   int `json:"cached"`
			Thoughts int `json:"thoughts"`
		} `json:"tokens"`
	} `json:"messages"`
}

type piTranscriptLine struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Message   *struct {
		Role  string `json:"role"`
		Model string `json:"model"`
		Usage *struct {
			Input      int `json:"input"`
			Output     int `json:"output"`
			CacheRead  int `json:"cacheRead"`
			CacheWrite int `json:"cacheWrite"`
		} `json:"usage"`
	} `json:"message"`
}

func expandHomePath(raw, home string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" {
		return filepath.Clean(home)
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Clean(filepath.Join(home, p[2:]))
	}
	return filepath.Clean(p)
}

func resolveRealPath(path string) string {
	cleaned := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return cleaned
}

func normalizedPathKey(path string) string {
	cleaned := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

func resolveOrcaUserDataDirs(home string) []string {
	return resolveOrcaUserDataDirsForOS(runtime.GOOS, home)
}

func resolveOrcaUserDataDirsForOS(goos, home string) []string {
	var candidates []string
	if custom := strings.TrimSpace(os.Getenv("ORCA_USER_DATA_PATH")); custom != "" {
		candidates = append(candidates, expandHomePath(custom, home))
	}

	switch goos {
	case "darwin":
		candidates = append(candidates, filepath.Join(home, "Library", "Application Support", "orca"))
		devDir := filepath.Join(home, "Library", "Application Support", "orca-dev")
		if info, err := os.Stat(devDir); err == nil && info.IsDir() {
			candidates = append(candidates, devDir)
		}
	case "windows":
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			candidates = append(candidates, filepath.Join(expandHomePath(appData, home), "orca"))
		} else {
			candidates = append(candidates, filepath.Join(home, "AppData", "Roaming", "orca"))
		}
	default:
		xdgConfigHome := expandHomePath(os.Getenv("XDG_CONFIG_HOME"), home)
		if xdgConfigHome == "" {
			xdgConfigHome = filepath.Join(home, ".config")
		}
		candidates = append(candidates, filepath.Join(xdgConfigHome, "orca"))
	}

	var result []string
	seen := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		if c == "" {
			continue
		}
		cleaned := filepath.Clean(c)
		key := normalizedPathKey(resolveRealPath(cleaned))
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, cleaned)
	}
	return result
}

type fileIdentityKey struct {
	size    int64
	modNano int64
}

type fileIdentityTracker struct {
	seenPaths map[string]bool
	seenIDs   map[unixFileID]bool
	byStat    map[fileIdentityKey][]os.FileInfo
}

func newFileIdentityTracker() *fileIdentityTracker {
	return &fileIdentityTracker{
		seenPaths: make(map[string]bool),
		seenIDs:   make(map[unixFileID]bool),
		byStat:    make(map[fileIdentityKey][]os.FileInfo),
	}
}

// markOrSeen returns true if the file has already been seen via the same resolved realpath
// or via hardlink identity (Unix (dev, ino) immune to active-write size/mtime changes,
// with cross-platform os.SameFile fallback on Windows).
func (t *fileIdentityTracker) markOrSeen(path string, info os.FileInfo) bool {
	if t == nil || info == nil {
		return false
	}
	realKey := normalizedPathKey(resolveRealPath(path))
	if t.seenPaths[realKey] {
		return true
	}
	if fid, ok := extractUnixFileID(info); ok {
		if t.seenIDs[fid] {
			t.seenPaths[realKey] = true
			return true
		}
		t.seenIDs[fid] = true
		t.seenPaths[realKey] = true
		return false
	}
	statKey := fileIdentityKey{size: info.Size(), modNano: info.ModTime().UnixNano()}
	for _, prev := range t.byStat[statKey] {
		if os.SameFile(prev, info) {
			t.seenPaths[realKey] = true
			return true
		}
	}
	t.seenPaths[realKey] = true
	t.byStat[statKey] = append(t.byStat[statKey], info)
	return false
}

// listChildDirs returns immediate child directories (including symlinks to directories) in
// deterministic sorted order without using filepath.Glob, avoiding ErrBadPattern when parent
// paths contain glob metacharacters such as [, ], *, or ?.
func listChildDirs(parent string) []string {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, entry := range entries {
		p := filepath.Join(parent, entry.Name())
		if entry.IsDir() {
			dirs = append(dirs, p)
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(p); statErr == nil && info.IsDir() {
				dirs = append(dirs, p)
			}
		}
	}
	return dirs
}

// walkFilesDedup walks one or more root directories deterministically while deduplicating
// directories by resolved realpath so symlinks are never double-walked or looped.
func walkFilesDedup(roots []string, match func(name string) bool, visit func(root, path, relPath string)) {
	seenDirs := make(map[string]bool)

	var walkDir func(root, dir string)
	walkDir = func(root, dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			childPath := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				realKey := normalizedPathKey(resolveRealPath(childPath))
				if seenDirs[realKey] {
					continue
				}
				seenDirs[realKey] = true
				walkDir(root, childPath)
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 {
				info, statErr := os.Stat(childPath)
				if statErr != nil {
					continue
				}
				if info.IsDir() {
					realKey := normalizedPathKey(resolveRealPath(childPath))
					if seenDirs[realKey] {
						continue
					}
					seenDirs[realKey] = true
					walkDir(root, childPath)
					continue
				}
			}
			if match(entry.Name()) {
				rel, relErr := filepath.Rel(root, childPath)
				if relErr != nil {
					rel = entry.Name()
				}
				visit(root, childPath, rel)
			}
		}
	}

	for _, root := range roots {
		if root == "" {
			continue
		}
		info, statErr := os.Stat(root)
		if statErr != nil || !info.IsDir() {
			continue
		}
		realRootKey := normalizedPathKey(resolveRealPath(root))
		if seenDirs[realRootKey] {
			continue
		}
		seenDirs[realRootKey] = true
		walkDir(root, root)
	}
}

func resolvePiSessionsDir(home string) string {
	if custom := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_SESSION_DIR")); custom != "" {
		return expandHomePath(custom, home)
	}
	agentDir := filepath.Join(home, ".pi", "agent")
	if customAgentDir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); customAgentDir != "" {
		agentDir = expandHomePath(customAgentDir, home)
	}
	return filepath.Join(agentDir, "sessions")
}

// SyncLocalSessionLogs performs a read-only incremental scan of local CLI session logs
// for Antigravity, Claude Code, Codex, OpenCode, Gemini CLI, and Pi, importing new token
// usage records idempotently while deduplicating overlapping gateway records.
func (m *Manager) SyncLocalSessionLogs() (model.SessionSyncResult, error) {
	res := model.SessionSyncResult{
		ByClient: make(map[string]int),
	}
	if m == nil || m.db == nil {
		return res, nil
	}

	m.syncMu.Lock()
	defer m.syncMu.Unlock()

	home := strings.TrimSpace(os.Getenv("HOME"))
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return res, nil
	}
	codexHome := expandHomePath(os.Getenv("CODEX_HOME"), home)
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	xdgDataHome := expandHomePath(os.Getenv("XDG_DATA_HOME"), home)
	if xdgDataHome == "" {
		xdgDataHome = filepath.Join(home, ".local", "share")
	}
	orcaUserDataDirs := resolveOrcaUserDataDirs(home)

	prevStates, err := m.loadSyncStates()
	if err != nil {
		return res, fmt.Errorf("load session sync state: %w", err)
	}

	type syncTarget struct {
		client     string
		path       string
		surface    string
		relPath    string
		chunkPaths []string
		isJSONL    bool
		isSQLite   bool
		modNano    int64
		fileSize   int64
		modTime    time.Time
		prevState  syncFileState
		hasPrev    bool
	}

	var targets []syncTarget
	addTarget := func(client, path, surface, relPath string, isJSONL bool, dedup *fileIdentityTracker) {
		info, statErr := os.Stat(path)
		if statErr != nil || info.IsDir() || info.Size() == 0 {
			return
		}
		if dedup != nil && dedup.markOrSeen(path, info) {
			return
		}
		res.ScannedFiles++
		modNano := info.ModTime().UnixNano()
		prev, hasPrev := prevStates[path]
		if hasPrev && prev.modTime == modNano && prev.fileSize == info.Size() {
			res.Skipped++
			return
		}
		targets = append(targets, syncTarget{
			client:    client,
			path:      path,
			surface:   surface,
			relPath:   relPath,
			isJSONL:   isJSONL,
			modNano:   modNano,
			fileSize:  info.Size(),
			modTime:   info.ModTime(),
			prevState: prev,
			hasPrev:   hasPrev,
		})
	}

	// 1. Antigravity: standalone surfaces, Orca agy-sessions, ~/.gemini/sessions fallback,
	// and explicit ANTIGRAVITY_APP_DATA_DIR override. Deduplicates conversation logs dirs
	// by realpath and only falls back to concatenated chunks/transcript/*.jsonl when
	// transcript.jsonl is missing or empty.
	seenAntigravityLogsDirs := make(map[string]bool)
	antigravitySeenFiles := newFileIdentityTracker()
	scanAntigravityBrain := func(brainDir, surface string) {
		entries, readErr := os.ReadDir(brainDir)
		if readErr != nil {
			return
		}
		for _, entry := range entries {
			logsDir := filepath.Join(brainDir, entry.Name(), ".system_generated", "logs")
			logsInfo, statErr := os.Stat(logsDir)
			if statErr != nil || !logsInfo.IsDir() {
				continue
			}
			realLogsDir := normalizedPathKey(resolveRealPath(logsDir))
			if seenAntigravityLogsDirs[realLogsDir] {
				continue
			}
			seenAntigravityLogsDirs[realLogsDir] = true

			transcriptPath := filepath.Join(logsDir, "transcript.jsonl")
			if info, statErr := os.Stat(transcriptPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
				addTarget("Antigravity", transcriptPath, surface, transcriptPath, true, antigravitySeenFiles)
				continue
			} else if statErr != nil && !os.IsNotExist(statErr) {
				continue
			}

			// Fallback ONLY when transcript.jsonl is missing or 0-byte.
			// Antigravity splits transcript.jsonl into fixed 100 KiB raw byte slices under
			// chunks/transcript/*.jsonl, so stream all sorted chunks as one logical byte stream.
			chunksDir := filepath.Join(logsDir, "chunks", "transcript")
			chunkEntries, chunkReadErr := os.ReadDir(chunksDir)
			if chunkReadErr != nil {
				continue
			}
			var chunkPaths []string
			var totalSize int64
			var maxModNano int64
			var maxModTime time.Time
			for _, ce := range chunkEntries {
				if !strings.HasSuffix(strings.ToLower(ce.Name()), ".jsonl") {
					continue
				}
				cp := filepath.Join(chunksDir, ce.Name())
				cInfo, cStatErr := os.Stat(cp)
				if cStatErr != nil || cInfo.IsDir() || cInfo.Size() == 0 {
					continue
				}
				chunkPaths = append(chunkPaths, cp)
				totalSize += cInfo.Size()
				if modNano := cInfo.ModTime().UnixNano(); modNano > maxModNano {
					maxModNano = modNano
					maxModTime = cInfo.ModTime()
				}
			}
			if len(chunkPaths) == 0 || totalSize == 0 {
				continue
			}
			res.ScannedFiles++
			prev, hasPrev := prevStates[chunksDir]
			if hasPrev && prev.modTime == maxModNano && prev.fileSize == totalSize {
				res.Skipped++
				continue
			}
			targets = append(targets, syncTarget{
				client:     "Antigravity",
				path:       chunksDir,
				surface:    surface,
				relPath:    chunksDir,
				chunkPaths: chunkPaths,
				isJSONL:    true,
				modNano:    maxModNano,
				fileSize:   totalSize,
				modTime:    maxModTime,
				prevState:  prev,
				hasPrev:    hasPrev,
			})
		}
	}

	for _, surface := range []string{"antigravity-cli", "antigravity", "antigravity-ide"} {
		scanAntigravityBrain(filepath.Join(home, ".gemini", surface, "brain"), surface)
	}
	for _, orcaDir := range orcaUserDataDirs {
		for _, slotDir := range listChildDirs(filepath.Join(orcaDir, "agy-sessions")) {
			scanAntigravityBrain(filepath.Join(slotDir, "brain"), "orca-agy-sessions")
		}
	}
	for _, slotDir := range listChildDirs(filepath.Join(home, ".gemini", "sessions")) {
		scanAntigravityBrain(filepath.Join(slotDir, "brain"), "gemini-sessions")
	}
	if customAgyDir := expandHomePath(os.Getenv("ANTIGRAVITY_APP_DATA_DIR"), home); customAgyDir != "" {
		scanAntigravityBrain(filepath.Join(customAgyDir, "brain"), "antigravity-custom")
	}

	// 2. Claude Code (~/.claude/projects, CLAUDE_CONFIG_DIR/projects, and Orca claude-profiles/*/home/projects)
	var claudeRoots []string
	claudeRoots = append(claudeRoots, filepath.Join(home, ".claude", "projects"))
	if customClaude := expandHomePath(os.Getenv("CLAUDE_CONFIG_DIR"), home); customClaude != "" {
		claudeRoots = append(claudeRoots, filepath.Join(customClaude, "projects"))
	}
	for _, orcaDir := range orcaUserDataDirs {
		for _, profileDir := range listChildDirs(filepath.Join(orcaDir, "claude-profiles")) {
			claudeRoots = append(claudeRoots, filepath.Join(profileDir, "home", "projects"))
		}
	}
	claudeSeenFiles := newFileIdentityTracker()
	walkFilesDedup(claudeRoots, func(name string) bool {
		return strings.HasSuffix(strings.ToLower(name), ".jsonl")
	}, func(_, p, rel string) {
		addTarget("Claude Code", p, "", rel, true, claudeSeenFiles)
	})

	// 3. Codex (<CODEX_HOME or ~/.codex>, Orca codex-runtime-home, Linux/WSL XDG_DATA_HOME/orca/codex-runtime-home,
	// and Orca codex-accounts/*/home; scanning both sessions/ and archived_sessions/ for .jsonl and .jsonl.zst).
	// Deduplicates hardlinks/symlinks across roots via fileIdentityTracker (Unix (dev, ino) / Windows os.SameFile).
	var codexHomes []string
	codexHomes = append(codexHomes, codexHome)
	for _, orcaDir := range orcaUserDataDirs {
		codexHomes = append(codexHomes, filepath.Join(orcaDir, "codex-runtime-home", "home"))
		for _, acctDir := range listChildDirs(filepath.Join(orcaDir, "codex-accounts")) {
			codexHomes = append(codexHomes, filepath.Join(acctDir, "home"))
		}
	}
	codexHomes = append(codexHomes, filepath.Join(xdgDataHome, "orca", "codex-runtime-home", "home"))

	var codexRoots []string
	for _, ch := range codexHomes {
		codexRoots = append(codexRoots, filepath.Join(ch, "sessions"))
		codexRoots = append(codexRoots, filepath.Join(ch, "archived_sessions"))
	}
	codexSeenFiles := newFileIdentityTracker()
	walkFilesDedup(codexRoots, func(name string) bool {
		lower := strings.ToLower(name)
		return strings.HasSuffix(lower, ".jsonl") || strings.HasSuffix(lower, ".jsonl.zst")
	}, func(_, p, rel string) {
		isZst := strings.HasSuffix(strings.ToLower(p), ".jsonl.zst")
		addTarget("Codex", p, "", rel, !isZst, codexSeenFiles)
	})

	// 4. OpenCode: legacy JSON files (<XDG_DATA_HOME or ~/.local/share>/opencode/storage/message/**/*.json)
	// AND modern SQLite database (<XDG_DATA_HOME or ~/.local/share>/opencode/opencode.db).
	opencodeRoot := filepath.Join(xdgDataHome, "opencode", "storage", "message")
	opencodeSeenFiles := newFileIdentityTracker()
	walkFilesDedup([]string{opencodeRoot}, func(name string) bool {
		return strings.HasSuffix(strings.ToLower(name), ".json")
	}, func(_, p, rel string) {
		addTarget("OpenCode", p, "", rel, false, opencodeSeenFiles)
	})

	opencodeDBPath := filepath.Join(xdgDataHome, "opencode", "opencode.db")
	if dbInfo, statErr := os.Stat(opencodeDBPath); statErr == nil && !dbInfo.IsDir() && dbInfo.Size() > 0 {
		combinedMod := dbInfo.ModTime().UnixNano()
		combinedSize := dbInfo.Size()
		if walInfo, walErr := os.Stat(opencodeDBPath + "-wal"); walErr == nil && !walInfo.IsDir() {
			if walMod := walInfo.ModTime().UnixNano(); walMod > combinedMod {
				combinedMod = walMod
			}
			combinedSize += walInfo.Size()
		}
		res.ScannedFiles++
		prev, hasPrev := prevStates[opencodeDBPath]
		if hasPrev && prev.modTime == combinedMod && prev.fileSize == combinedSize {
			res.Skipped++
		} else {
			targets = append(targets, syncTarget{
				client:    "OpenCode",
				path:      opencodeDBPath,
				isSQLite:  true,
				modNano:   combinedMod,
				fileSize:  combinedSize,
				modTime:   dbInfo.ModTime(),
				prevState: prev,
				hasPrev:   hasPrev,
			})
		}
	}

	// 5. Gemini CLI (~/.gemini/tmp/*/chats/session-*.json)
	geminiTmpRoot := filepath.Join(home, ".gemini", "tmp")
	geminiSeenFiles := newFileIdentityTracker()
	for _, projDir := range listChildDirs(geminiTmpRoot) {
		chatsDir := filepath.Join(projDir, "chats")
		chatEntries, readErr := os.ReadDir(chatsDir)
		if readErr != nil {
			continue
		}
		for _, ce := range chatEntries {
			name := ce.Name()
			if !strings.HasPrefix(name, "session-") || !strings.HasSuffix(strings.ToLower(name), ".json") {
				continue
			}
			p := filepath.Join(chatsDir, name)
			rel, _ := filepath.Rel(geminiTmpRoot, p)
			addTarget("Gemini CLI", p, "", rel, false, geminiSeenFiles)
		}
	}

	// 6. Pi Coding Agent (<PI_CODING_AGENT_SESSION_DIR> or <PI_CODING_AGENT_DIR or ~/.pi/agent>/sessions/**/*.jsonl)
	piRoot := resolvePiSessionsDir(home)
	piSeenFiles := newFileIdentityTracker()
	walkFilesDedup([]string{piRoot}, func(name string) bool {
		return strings.HasSuffix(strings.ToLower(name), ".jsonl")
	}, func(_, p, rel string) {
		addTarget("Pi", p, "", rel, true, piSeenFiles)
	})

	if len(targets) == 0 {
		nowUnix := time.Now().Unix()
		m.lastSyncAt.Store(nowUnix)
		res.LastSyncAt = nowUnix
		return res, nil
	}

	tx, err := m.db.Begin()
	if err != nil {
		return res, fmt.Errorf("begin session sync tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	gwCheckStmt, err := tx.Prepare(`
		SELECT completion_tokens, COALESCE(client, '')
		FROM requests
		WHERE source = 'gateway'
		  AND (model = ? OR requested_model = ? OR model = ? OR requested_model = ?)
		  AND timestamp BETWEEN ? AND ?
	`)
	if err != nil {
		return res, fmt.Errorf("prepare gateway dedup query: %w", err)
	}
	defer gwCheckStmt.Close()

	insertStmt, err := tx.Prepare(`
		INSERT OR IGNORE INTO requests (
			timestamp, date, hour, client, requested_model, provider, model,
			prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens,
			total_tokens, duration_ms, ttft_ms, status_code, source, external_id, success, error_msg
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 'session_log', ?, 1, '')
	`)
	if err != nil {
		return res, fmt.Errorf("prepare session insert stmt: %w", err)
	}
	defer insertStmt.Close()

	stateStmt, err := tx.Prepare(`
		INSERT INTO session_sync_state (file_path, mod_time, file_size, last_offset, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(file_path) DO UPDATE SET
			mod_time = excluded.mod_time,
			file_size = excluded.file_size,
			last_offset = excluded.last_offset,
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return res, fmt.Errorf("prepare sync state stmt: %w", err)
	}
	defer stateStmt.Close()

	nowUnix := time.Now().Unix()

	for _, t := range targets {
		startOffset := int64(0)
		if t.isSQLite {
			if t.hasPrev && t.prevState.lastOffset > 0 {
				startOffset = t.prevState.lastOffset
			}
		} else if t.isJSONL && t.hasPrev && t.prevState.lastOffset > 0 && t.fileSize >= t.prevState.lastOffset {
			startOffset = t.prevState.lastOffset
		}

		var entries []syncedSessionEntry
		newOffset := t.fileSize
		var parseErr error

		switch t.client {
		case "Antigravity":
			if len(t.chunkPaths) > 0 {
				entries, newOffset, parseErr = parseAntigravityChunks(t.path, t.chunkPaths, t.surface, startOffset, t.modTime)
			} else {
				entries, newOffset, parseErr = parseAntigravityTranscript(t.path, t.surface, startOffset, t.modTime)
			}
		case "Claude Code":
			entries, newOffset, parseErr = parseClaudeTranscript(t.path, startOffset, t.modTime)
		case "Codex":
			entries, newOffset, parseErr = parseCodexTranscript(t.path, t.relPath, startOffset, t.modTime)
		case "OpenCode":
			if t.isSQLite {
				entries, newOffset, parseErr = readOpenCodeSQLiteEntries(t.path, startOffset, t.modTime)
			} else {
				entries, parseErr = parseOpenCodeMessage(t.path, t.modTime)
			}
		case "Gemini CLI":
			entries, parseErr = parseGeminiSession(t.path, t.relPath, t.modTime)
		case "Pi":
			entries, newOffset, parseErr = parsePiTranscript(t.path, t.relPath, startOffset, t.modTime)
		}
		if parseErr != nil {
			continue
		}

		for _, e := range entries {
			if e.Model == "" {
				e.Model = "unknown"
			}
			tsLocal := e.Timestamp.Local()
			tsUTC := e.Timestamp.UTC()

			if hasOverlappingGatewayRecord(gwCheckStmt, e.Client, e.Model, tsUTC, e.CompletionTokens) {
				res.Skipped++
				continue
			}

			cacheHitInt := 0
			if e.CachedTokens > 0 {
				cacheHitInt = 1
			}
			totalTokens := e.PromptTokens + e.CompletionTokens
			execRes, execErr := insertStmt.Exec(
				tsUTC.Format("2006-01-02 15:04:05"),
				tsLocal.Format("2006-01-02"),
				tsLocal.Format("15:00"),
				e.Client,
				e.Model,
				"",
				e.Model,
				e.PromptTokens,
				e.CompletionTokens,
				e.CachedTokens,
				cacheHitInt,
				e.ReasoningTokens,
				totalTokens,
				e.DurationMs,
				e.ExternalID,
			)
			if execErr != nil {
				continue
			}
			if affected, _ := execRes.RowsAffected(); affected > 0 {
				res.Imported++
				res.ByClient[e.Client]++
			} else {
				res.Skipped++
			}
		}

		_, _ = stateStmt.Exec(t.path, t.modNano, t.fileSize, newOffset, nowUnix)
	}

	if err := tx.Commit(); err != nil {
		return res, fmt.Errorf("commit session sync tx: %w", err)
	}

	doneUnix := time.Now().Unix()
	m.lastSyncAt.Store(doneUnix)
	res.LastSyncAt = doneUnix
	return res, nil
}

func (m *Manager) loadSyncStates() (map[string]syncFileState, error) {
	states := make(map[string]syncFileState)
	rows, err := m.db.Query(`SELECT file_path, mod_time, file_size, last_offset FROM session_sync_state`)
	if err != nil {
		return states, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var st syncFileState
		if err := rows.Scan(&p, &st.modTime, &st.fileSize, &st.lastOffset); err == nil {
			states[p] = st
		}
	}
	return states, nil
}

func isCompatibleDedupClient(sessionClient, gatewayClient string, completionTokens int) bool {
	sc := strings.ToLower(strings.TrimSpace(sessionClient))
	gc := strings.ToLower(strings.TrimSpace(gatewayClient))
	if sc == gc {
		return true
	}
	if sc == "antigravity" && gc == "antigravity cli" {
		return true
	}
	if completionTokens > 0 {
		switch gc {
		case "", "unknown", "other", "openai", "openai client", "node", "undici", "axios", "go-http-client", "curl":
			return true
		}
	}
	return false
}

func hasOverlappingGatewayRecord(stmt *sql.Stmt, client, modelName string, tsUTC time.Time, completionTokens int) bool {
	winStart := tsUTC.Add(-15 * time.Second).Format("2006-01-02 15:04:05")
	winEnd := tsUTC.Add(15 * time.Second).Format("2006-01-02 15:04:05")
	baseModel := modelName
	if idx := strings.IndexByte(modelName, '/'); idx > 0 && idx < len(modelName)-1 {
		baseModel = modelName[idx+1:]
	}
	rows, err := stmt.Query(modelName, modelName, baseModel, baseModel, winStart, winEnd)
	if err != nil {
		return false
	}
	defer rows.Close()

	tolerance := completionTokens * 5 / 100
	if completionTokens > 0 && tolerance < 1 {
		tolerance = 1
	}

	for rows.Next() {
		var gwOut int
		var gwClient string
		if err := rows.Scan(&gwOut, &gwClient); err == nil {
			if !isCompatibleDedupClient(client, gwClient, completionTokens) {
				continue
			}
			diff := gwOut - completionTokens
			if diff < 0 {
				diff = -diff
			}
			if diff <= tolerance {
				return true
			}
		}
	}
	return false
}

func parseSessionTimestamp(raw string, fallback time.Time) time.Time {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, raw); err == nil {
				return t
			}
		}
	}
	if !fallback.IsZero() {
		return fallback
	}
	return time.Now()
}

const maxZstdDecompressedBytes = 256 << 20 // 256 MiB safety cap per compressed rollout

func readJSONLLinesFromReader(r io.Reader, startOffset int64, startLineNum int, fn func(lineOffset int64, lineNum int, line []byte)) (int64, error) {
	reader := bufio.NewReaderSize(r, 64*1024)
	curOffset := startOffset
	newOffset := startOffset
	lineNum := startLineNum

	for {
		raw, readErr := reader.ReadBytes('\n')
		if len(raw) > 0 {
			lineNum++
			endsWithNL := raw[len(raw)-1] == '\n'
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) == 0 {
				if endsWithNL {
					newOffset += int64(len(raw))
				}
			} else {
				if !endsWithNL && readErr == io.EOF && !json.Valid(trimmed) {
					// Partial trailing line still being flushed; stop before it so next sync retries.
					break
				}
				newOffset += int64(len(raw))
				fn(curOffset, lineNum, trimmed)
			}
			curOffset += int64(len(raw))
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return newOffset, readErr
		}
	}
	return newOffset, nil
}

func readJSONLLinesFromOffsetWithLineNum(path string, startOffset int64, startLineNum int, fn func(lineOffset int64, lineNum int, line []byte)) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return startOffset, err
	}
	defer f.Close()

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return startOffset, err
		}
	}

	return readJSONLLinesFromReader(f, startOffset, startLineNum, fn)
}

func readJSONLLinesFromOffset(path string, startOffset int64, fn func(lineOffset int64, lineNum int, line []byte)) (int64, error) {
	return readJSONLLinesFromOffsetWithLineNum(path, startOffset, 0, fn)
}

// chunkStreamReader streams ordered byte-slice chunk files sequentially as a single contiguous
// reader, keeping at most one file descriptor open at a time.
type chunkStreamReader struct {
	paths     []string
	idx       int
	cur       *os.File
	curOffset int64
}

func openChunkStreamFromOffset(chunkPaths []string, startOffset int64) (*chunkStreamReader, error) {
	remaining := startOffset
	startIdx := len(chunkPaths)
	firstSeek := int64(0)
	for i, p := range chunkPaths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		sz := info.Size()
		if remaining >= sz && remaining > 0 {
			remaining -= sz
			continue
		}
		startIdx = i
		firstSeek = remaining
		break
	}
	return &chunkStreamReader{
		paths:     chunkPaths[startIdx:],
		curOffset: firstSeek,
	}, nil
}

func (r *chunkStreamReader) Read(p []byte) (int, error) {
	for {
		if r.cur == nil {
			if r.idx >= len(r.paths) {
				return 0, io.EOF
			}
			f, err := os.Open(r.paths[r.idx])
			if err != nil {
				return 0, err
			}
			if r.idx == 0 && r.curOffset > 0 {
				if _, err := f.Seek(r.curOffset, io.SeekStart); err != nil {
					_ = f.Close()
					return 0, err
				}
			}
			r.cur = f
		}
		n, err := r.cur.Read(p)
		if err == io.EOF {
			_ = r.cur.Close()
			r.cur = nil
			r.idx++
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (r *chunkStreamReader) Close() error {
	if r.cur != nil {
		err := r.cur.Close()
		r.cur = nil
		return err
	}
	return nil
}

func readZstdJSONLLines(path string, fn func(lineOffset int64, lineNum int, line []byte)) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	dec, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
	if err != nil {
		return 0, err
	}
	defer dec.Close()

	return readJSONLLinesFromReader(io.LimitReader(dec, maxZstdDecompressedBytes), 0, 0, fn)
}

func extractAntigravityConvID(path string) string {
	dir := filepath.Dir(filepath.Clean(path))
	for {
		if filepath.Base(dir) == ".system_generated" {
			parent := filepath.Dir(dir)
			base := filepath.Base(parent)
			if base != "" && base != "." && base != string(filepath.Separator) {
				return base
			}
			break
		}
		next := filepath.Dir(dir)
		if next == dir {
			break
		}
		dir = next
	}
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

func makeAntigravityLineHandler(surface, convID string, modTime time.Time, entries *[]syncedSessionEntry) func(lineOffset int64, lineNum int, line []byte) {
	return func(lineOffset int64, lineNum int, line []byte) {
		var rec antigravityTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if rec.Type != "PLANNER_RESPONSE" {
			return
		}
		if rec.InputTokens == 0 && rec.OutputTokens == 0 && rec.CacheReadTokens == 0 {
			return
		}
		// In Antigravity transcript.jsonl, input_tokens is uncached/new input and cache_read_tokens is cached input.
		promptTokens := rec.InputTokens + rec.CacheReadTokens
		*entries = append(*entries, syncedSessionEntry{
			ExternalID:       fmt.Sprintf("antigravity:%s:%s:%d", surface, convID, rec.StepIndex),
			Timestamp:        parseSessionTimestamp(rec.CreatedAt, modTime),
			Client:           "Antigravity",
			Model:            rec.Model,
			PromptTokens:     promptTokens,
			CompletionTokens: rec.OutputTokens,
			CachedTokens:     rec.CacheReadTokens,
		})
	}
}

func parseAntigravityTranscript(path, surface string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	// Path format: <root>/brain/<convID>/.system_generated/logs/transcript.jsonl
	convID := extractAntigravityConvID(path)
	var entries []syncedSessionEntry

	newOffset, err := readJSONLLinesFromOffset(path, startOffset, makeAntigravityLineHandler(surface, convID, modTime, &entries))
	return entries, newOffset, err
}

func parseAntigravityChunks(chunksDir string, chunkPaths []string, surface string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	// Path format: <root>/brain/<convID>/.system_generated/logs/chunks/transcript
	convID := extractAntigravityConvID(chunksDir)
	stream, err := openChunkStreamFromOffset(chunkPaths, startOffset)
	if err != nil {
		return nil, startOffset, err
	}
	defer stream.Close()

	var entries []syncedSessionEntry
	newOffset, err := readJSONLLinesFromReader(stream, startOffset, 0, makeAntigravityLineHandler(surface, convID, modTime, &entries))
	return entries, newOffset, err
}

func parseClaudeTranscript(path string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	fallbackSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	var entries []syncedSessionEntry
	byExtID := make(map[string]int)

	newOffset, err := readJSONLLinesFromOffset(path, startOffset, func(lineOffset int64, lineNum int, line []byte) {
		var rec claudeTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if rec.Type != "assistant" || rec.Message == nil || rec.Message.Usage == nil {
			return
		}
		u := rec.Message.Usage
		if u.InputTokens == 0 && u.CacheCreationInputTokens == 0 && u.CacheReadInputTokens == 0 && u.OutputTokens == 0 {
			return
		}

		sessionID := strings.TrimSpace(rec.SessionID)
		if sessionID == "" {
			sessionID = fallbackSession
		}
		msgID := strings.TrimSpace(rec.Message.ID)
		if msgID == "" {
			msgID = strings.TrimSpace(rec.RequestID)
		}
		if msgID == "" {
			msgID = fmt.Sprintf("off%d", lineOffset)
		}
		extID := "claude:" + sessionID + ":" + msgID

		entry := syncedSessionEntry{
			ExternalID:       extID,
			Timestamp:        parseSessionTimestamp(rec.Timestamp, modTime),
			Client:           "Claude Code",
			Model:            rec.Message.Model,
			PromptTokens:     u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens,
			CompletionTokens: u.OutputTokens,
			CachedTokens:     u.CacheReadInputTokens,
		}

		if idx, exists := byExtID[extID]; exists {
			if entry.CompletionTokens >= entries[idx].CompletionTokens {
				entries[idx] = entry
			}
			return
		}
		byExtID[extID] = len(entries)
		entries = append(entries, entry)
	})
	return entries, newOffset, err
}

// scanCodexPrefixBeforeOffset scans [0, limitOffset) in a single pass to recover both the
// last declared model and the exact line count preceding limitOffset so incremental .jsonl
// syncs assign the exact same line numbers (and ExternalIDs) as full .jsonl.zst/copy reads.
func scanCodexPrefixBeforeOffset(path string, limitOffset int64) (lastModel string, lineCount int) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0
	}
	defer f.Close()

	reader := bufio.NewReaderSize(io.LimitReader(f, limitOffset), 64*1024)
	for {
		raw, readErr := reader.ReadBytes('\n')
		if len(raw) > 0 {
			lineCount++
			var rec codexTranscriptLine
			if json.Unmarshal(bytes.TrimSpace(raw), &rec) == nil {
				if rec.Type == "turn_context" || rec.Type == "session_meta" {
					var p codexMetaOrTurnPayload
					if json.Unmarshal(rec.Payload, &p) == nil && p.Model != "" {
						lastModel = p.Model
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return lastModel, lineCount
}

func parseCodexTranscript(path, relPath string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	var entries []syncedSessionEntry
	var currentModel string
	var prevTotal *codexTokenUsage
	isZst := strings.HasSuffix(strings.ToLower(path), ".jsonl.zst")
	startLineNum := 0
	if isZst {
		startOffset = 0
	} else if startOffset > 0 {
		currentModel, startLineNum = scanCodexPrefixBeforeOffset(path, startOffset)
	}
	slashRel := filepath.ToSlash(relPath)
	if strings.HasSuffix(strings.ToLower(slashRel), ".jsonl.zst") {
		slashRel = slashRel[:len(slashRel)-len(".zst")]
	}

	handleLine := func(lineOffset int64, lineNum int, line []byte) {
		var rec codexTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		switch rec.Type {
		case "session_meta", "turn_context":
			var p codexMetaOrTurnPayload
			if json.Unmarshal(rec.Payload, &p) == nil && p.Model != "" {
				currentModel = p.Model
			}
		case "event_msg":
			var p codexEventPayload
			if json.Unmarshal(rec.Payload, &p) != nil || p.Type != "token_count" || p.Info == nil {
				return
			}

			var usage *codexTokenUsage
			if p.Info.LastTokenUsage != nil {
				if prevTotal != nil && p.Info.TotalTokenUsage != nil && *prevTotal == *p.Info.TotalTokenUsage {
					return
				}
				u := *p.Info.LastTokenUsage
				usage = &u
			} else if p.Info.TotalTokenUsage != nil {
				tot := *p.Info.TotalTokenUsage
				if prevTotal != nil {
					if tot == *prevTotal {
						return
					}
					if tot.InputTokens >= prevTotal.InputTokens && tot.OutputTokens >= prevTotal.OutputTokens {
						usage = &codexTokenUsage{
							InputTokens:           tot.InputTokens - prevTotal.InputTokens,
							CachedInputTokens:     max(0, tot.CachedInputTokens-prevTotal.CachedInputTokens),
							OutputTokens:          tot.OutputTokens - prevTotal.OutputTokens,
							ReasoningOutputTokens: max(0, tot.ReasoningOutputTokens-prevTotal.ReasoningOutputTokens),
						}
					}
				} else {
					usage = &tot
				}
			}
			if p.Info.TotalTokenUsage != nil {
				cp := *p.Info.TotalTokenUsage
				prevTotal = &cp
			}
			if usage == nil {
				return
			}
			if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CachedInputTokens == 0 {
				return
			}

			mdl := currentModel
			if mdl == "" {
				mdl = "codex"
			}

			entries = append(entries, syncedSessionEntry{
				ExternalID:       fmt.Sprintf("codex:%s:%d:%d", slashRel, lineOffset, lineNum),
				Timestamp:        parseSessionTimestamp(rec.Timestamp, modTime),
				Client:           "Codex",
				Model:            mdl,
				PromptTokens:     usage.InputTokens,
				CompletionTokens: usage.OutputTokens,
				CachedTokens:     usage.CachedInputTokens,
				ReasoningTokens:  usage.ReasoningOutputTokens,
			})
		}
	}

	var newOffset int64
	var err error
	if isZst {
		newOffset, err = readZstdJSONLLines(path, handleLine)
	} else {
		newOffset, err = readJSONLLinesFromOffsetWithLineNum(path, startOffset, startLineNum, handleLine)
	}
	return entries, newOffset, err
}

func openCodeUnixMillis(v int64) int64 {
	if v <= 0 {
		return 0
	}
	switch {
	case v >= 1_000_000_000_000_000_000:
		return v / 1_000_000
	case v >= 1_000_000_000_000_000:
		return v / 1_000
	case v >= 1_000_000_000_000:
		return v
	default:
		return v * 1_000
	}
}

func parseOpenCodeMessageData(fallbackID, rowType string, rowTimeCreated int64, data []byte, fallbackModTime time.Time) (syncedSessionEntry, bool) {
	var msg opencodeMessageFile
	if err := json.Unmarshal(data, &msg); err != nil {
		return syncedSessionEntry{}, false
	}
	role := strings.ToLower(strings.TrimSpace(msg.Role))
	rt := strings.ToLower(strings.TrimSpace(rowType))
	isCountedTurn := role == "assistant" || rt == "assistant" || rt == "compaction"
	if !isCountedTurn || msg.Tokens == nil {
		return syncedSessionEntry{}, false
	}
	promptTokens := msg.Tokens.Input + msg.Tokens.Cache.Read + msg.Tokens.Cache.Write
	// OpenCode stores tokens.output and tokens.reasoning disjointly, while OpenLapwing tracks
	// CompletionTokens as total completion (output + reasoning, matching parseGeminiSession and
	// gateway adapters). Guard against any build where output already includes reasoning.
	completionTokens := msg.Tokens.Output + msg.Tokens.Reasoning
	if msg.Tokens.Total > 0 && promptTokens+msg.Tokens.Output == msg.Tokens.Total && msg.Tokens.Reasoning > 0 && msg.Tokens.Output >= msg.Tokens.Reasoning {
		completionTokens = msg.Tokens.Output
	}
	if promptTokens == 0 && completionTokens == 0 {
		return syncedSessionEntry{}, false
	}

	mdl := strings.TrimSpace(msg.ModelID)
	if mdl == "" {
		mdl = strings.TrimSpace(msg.Model.ModelID)
	}
	if mdl == "" {
		mdl = strings.TrimSpace(msg.Model.ID)
	}

	id := strings.TrimSpace(msg.ID)
	if id == "" {
		id = strings.TrimSpace(fallbackID)
	}
	if id == "" {
		return syncedSessionEntry{}, false
	}

	createdMs := openCodeUnixMillis(msg.Time.Created)
	if createdMs <= 0 {
		createdMs = openCodeUnixMillis(rowTimeCreated)
	}
	completedMs := openCodeUnixMillis(msg.Time.Completed)

	ts := fallbackModTime
	if createdMs > 0 {
		ts = time.UnixMilli(createdMs)
	}
	var durMs int64
	if createdMs > 0 && completedMs > createdMs {
		durMs = completedMs - createdMs
	}

	return syncedSessionEntry{
		ExternalID:       "opencode:" + id,
		Timestamp:        ts,
		Client:           "OpenCode",
		Model:            mdl,
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		CachedTokens:     msg.Tokens.Cache.Read,
		ReasoningTokens:  msg.Tokens.Reasoning,
		DurationMs:       durMs,
	}, true
}

func parseOpenCodeMessage(path string, modTime time.Time) ([]syncedSessionEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fallbackID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	entry, ok := parseOpenCodeMessageData(fallbackID, "", 0, data, modTime)
	if !ok {
		return nil, nil
	}
	return []syncedSessionEntry{entry}, nil
}

func buildReadOnlySQLiteDSN(dbPath string, immutable bool) string {
	absPath := filepath.Clean(dbPath)
	if p, err := filepath.Abs(absPath); err == nil {
		absPath = p
	}
	slashPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	q := "mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(ON)"
	if immutable {
		q += "&immutable=1"
	}
	u := url.URL{
		Scheme:   "file",
		Path:     slashPath,
		RawQuery: q,
	}
	return u.String()
}

func openReadOnlySQLite(dbPath string) (*sql.DB, error) {
	tryOpen := func(immutable bool) (*sql.DB, error) {
		db, err := sql.Open("sqlite", buildReadOnlySQLiteDSN(dbPath, immutable))
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		var dummy int
		if err := db.QueryRow(`SELECT 1 FROM sqlite_master LIMIT 1`).Scan(&dummy); err != nil && err != sql.ErrNoRows {
			_ = db.Close()
			return nil, err
		}
		return db, nil
	}

	walInfo, walErr := os.Stat(dbPath + "-wal")
	_, shmErr := os.Stat(dbPath + "-shm")
	if os.IsNotExist(walErr) && os.IsNotExist(shmErr) {
		// Cleanly closed DB (no active WAL/SHM sidecars): open with immutable=1 first so
		// SQLite does not create and leave behind empty -wal/-shm files on close.
		if immDB, immErr := tryOpen(true); immErr == nil {
			return immDB, nil
		}
		return tryOpen(false)
	}

	db, err := tryOpen(false)
	if err == nil {
		return db, nil
	}
	// If mode=ro failed and there is no non-empty -wal file, fall back to immutable=1.
	if walErr != nil || walInfo.Size() == 0 {
		if immDB, immErr := tryOpen(true); immErr == nil {
			return immDB, nil
		}
	}
	return nil, err
}

func inspectSQLiteTableColumns(db *sql.DB, tableName string) map[string]bool {
	var found string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, tableName).Scan(&found); err != nil || found == "" {
		return nil
	}
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info("%s")`, tableName))
	if err != nil {
		return nil
	}
	defer rows.Close()

	cols := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	return cols
}

func sqlNormalizeUnixMillisExpr(rawExpr string) string {
	return fmt.Sprintf(`(CASE WHEN (%s) >= 1000000000000000000 THEN (%s) / 1000000 WHEN (%s) >= 1000000000000000 THEN (%s) / 1000 WHEN (%s) >= 1000000000000 THEN (%s) WHEN (%s) > 0 THEN (%s) * 1000 ELSE 0 END)`,
		rawExpr, rawExpr, rawExpr, rawExpr, rawExpr, rawExpr, rawExpr, rawExpr)
}

func openCodeTableTSExprs(cols map[string]bool) (tsMsExpr, createdExpr string) {
	hasUpdated := cols["time_updated"]
	hasCreated := cols["time_created"]
	var rawTS string
	switch {
	case hasUpdated && hasCreated:
		rawTS = "COALESCE(time_updated, time_created, 0)"
	case hasUpdated:
		rawTS = "COALESCE(time_updated, 0)"
	case hasCreated:
		rawTS = "COALESCE(time_created, 0)"
	default:
		rawTS = ""
	}
	if rawTS == "" {
		tsMsExpr = "0"
	} else {
		tsMsExpr = sqlNormalizeUnixMillisExpr(rawTS)
	}
	if hasCreated {
		createdExpr = "COALESCE(time_created, 0)"
	} else if rawTS != "" {
		createdExpr = rawTS
	} else {
		createdExpr = "0"
	}
	return tsMsExpr, createdExpr
}

// readOpenCodeSQLiteEntries opens opencode.db strictly read-only and incrementally reads
// assistant/compaction turns from session_message (v2) and message (v1) tables using
// normalized millisecond time_updated high-water tracking.
func readOpenCodeSQLiteEntries(dbPath string, highWater int64, fallbackModTime time.Time) ([]syncedSessionEntry, int64, error) {
	db, err := openReadOnlySQLite(dbPath)
	if err != nil {
		return nil, highWater, err
	}
	defer db.Close()

	smCols := inspectSQLiteTableColumns(db, "session_message")
	msgCols := inspectSQLiteTableColumns(db, "message")
	hasSessionMsg := smCols != nil && smCols["id"] && smCols["data"]
	hasLegacyMsg := msgCols != nil && msgCols["id"] && msgCols["data"]
	if !hasSessionMsg && !hasLegacyMsg {
		return nil, highWater, nil
	}

	effectiveHighWater := openCodeUnixMillis(highWater)
	if effectiveHighWater > 0 {
		var maxDBTs int64
		if hasSessionMsg {
			tsMsExpr, _ := openCodeTableTSExprs(smCols)
			if tsMsExpr != "0" {
				q := fmt.Sprintf(`SELECT COALESCE(MAX(%s), 0) FROM session_message`, tsMsExpr)
				if smCols["type"] {
					q += ` WHERE type IN ('assistant', 'compaction')`
				}
				var v int64
				if db.QueryRow(q).Scan(&v) == nil && v > maxDBTs {
					maxDBTs = v
				}
			}
		}
		if hasLegacyMsg {
			tsMsExpr, _ := openCodeTableTSExprs(msgCols)
			if tsMsExpr != "0" {
				var v int64
				if db.QueryRow(fmt.Sprintf(`SELECT COALESCE(MAX(%s), 0) FROM message`, tsMsExpr)).Scan(&v) == nil && v > maxDBTs {
					maxDBTs = v
				}
			}
		}
		if maxDBTs < effectiveHighWater {
			effectiveHighWater = 0
		}
	}

	var entries []syncedSessionEntry
	seenIDs := make(map[string]bool)
	maxSeenTS := effectiveHighWater

	queryTable := func(table string, cols map[string]bool, filterType bool) error {
		tsMsExpr, createdExpr := openCodeTableTSExprs(cols)
		typeExpr := "''"
		var conds []string
		var args []any

		if filterType && cols["type"] {
			typeExpr = "COALESCE(type, '')"
			conds = append(conds, "type IN ('assistant', 'compaction')")
		}
		if tsMsExpr != "0" && effectiveHighWater > 0 {
			conds = append(conds, tsMsExpr+" >= ?")
			args = append(args, effectiveHighWater)
		}

		q := fmt.Sprintf(`SELECT id, %s, %s, %s, data FROM "%s"`, typeExpr, createdExpr, tsMsExpr, table)
		if len(conds) > 0 {
			q += " WHERE " + strings.Join(conds, " AND ")
		}
		if tsMsExpr != "0" {
			q += fmt.Sprintf(" ORDER BY %s ASC, id ASC", tsMsExpr)
		} else {
			q += " ORDER BY id ASC"
		}

		rows, qErr := db.Query(q, args...)
		if qErr != nil {
			return qErr
		}
		defer rows.Close()

		for rows.Next() {
			var id, rowType, dataStr string
			var rowCreated, rowUpdatedMs int64
			if scanErr := rows.Scan(&id, &rowType, &rowCreated, &rowUpdatedMs, &dataStr); scanErr != nil {
				continue
			}
			if rowUpdatedMs > maxSeenTS {
				maxSeenTS = rowUpdatedMs
			}
			id = strings.TrimSpace(id)
			if id != "" && seenIDs[id] {
				continue
			}
			entry, ok := parseOpenCodeMessageData(id, rowType, rowCreated, []byte(dataStr), fallbackModTime)
			if !ok {
				continue
			}
			if id != "" {
				seenIDs[id] = true
			}
			entries = append(entries, entry)
		}
		return rows.Err()
	}

	if hasSessionMsg {
		if err := queryTable("session_message", smCols, true); err != nil {
			return nil, highWater, err
		}
	}
	if hasLegacyMsg {
		if err := queryTable("message", msgCols, false); err != nil {
			return nil, highWater, err
		}
	}

	return entries, maxSeenTS, nil
}

func parseGeminiSession(path, relPath string, modTime time.Time) ([]syncedSessionEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sess geminiSessionFile
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, err
	}
	slashRel := filepath.ToSlash(relPath)
	var entries []syncedSessionEntry
	for idx, msg := range sess.Messages {
		if msg.Type != "gemini" || msg.Tokens == nil {
			continue
		}
		t := msg.Tokens
		if t.Input == 0 && t.Output == 0 && t.Cached == 0 && t.Thoughts == 0 {
			continue
		}
		msgID := strings.TrimSpace(msg.ID)
		if msgID == "" {
			msgID = strconv.Itoa(idx)
		}
		entries = append(entries, syncedSessionEntry{
			ExternalID:       fmt.Sprintf("gemini:%s:%s", slashRel, msgID),
			Timestamp:        parseSessionTimestamp(msg.Timestamp, modTime),
			Client:           "Gemini CLI",
			Model:            msg.Model,
			PromptTokens:     t.Input,
			CompletionTokens: t.Output + t.Thoughts,
			CachedTokens:     t.Cached,
			ReasoningTokens:  t.Thoughts,
		})
	}
	return entries, nil
}

func parsePiTranscript(path, relPath string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	sessionSlug := strings.TrimSuffix(filepath.ToSlash(relPath), filepath.Ext(relPath))
	if sessionSlug == "" || sessionSlug == "." {
		sessionSlug = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	var entries []syncedSessionEntry

	newOffset, err := readJSONLLinesFromOffset(path, startOffset, func(lineOffset int64, lineNum int, line []byte) {
		var rec piTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if rec.Type != "message" || rec.Message == nil || rec.Message.Role != "assistant" || rec.Message.Usage == nil {
			return
		}
		u := rec.Message.Usage
		if u.Input == 0 && u.CacheWrite == 0 && u.CacheRead == 0 && u.Output == 0 {
			return
		}
		entryID := strings.TrimSpace(rec.ID)
		if entryID == "" {
			entryID = fmt.Sprintf("off%d", lineOffset)
		}
		entries = append(entries, syncedSessionEntry{
			ExternalID:       "pi:" + sessionSlug + ":" + entryID,
			Timestamp:        parseSessionTimestamp(rec.Timestamp, modTime),
			Client:           "Pi",
			Model:            strings.TrimSpace(rec.Message.Model),
			PromptTokens:     u.Input + u.CacheWrite + u.CacheRead,
			CompletionTokens: u.Output,
			CachedTokens:     u.CacheRead,
		})
	})
	return entries, newOffset, err
}

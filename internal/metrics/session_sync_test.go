package metrics

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func isolateSessionSyncEnv(t *testing.T) (tmpHome, orcaDir, codexHome, xdgData string) {
	t.Helper()
	tmpHome = t.TempDir()
	orcaDir = filepath.Join(tmpHome, "orca-data")
	codexHome = filepath.Join(tmpHome, "codex-home")
	xdgData = filepath.Join(tmpHome, "xdg-data")

	t.Setenv("HOME", tmpHome)
	t.Setenv("ORCA_USER_DATA_PATH", orcaDir)
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("APPDATA", filepath.Join(tmpHome, "AppData", "Roaming"))
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	return tmpHome, orcaDir, codexHome, xdgData
}

func TestResolveOrcaUserDataDirsCrossPlatform(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", "")

	// Darwin without orca-dev
	darwinDirs := resolveOrcaUserDataDirsForOS("darwin", tmpHome)
	expectedDarwin := filepath.Join(tmpHome, "Library", "Application Support", "orca")
	if len(darwinDirs) != 1 || darwinDirs[0] != expectedDarwin {
		t.Fatalf("expected [%s], got %v", expectedDarwin, darwinDirs)
	}

	// Darwin with orca-dev present
	devDir := filepath.Join(tmpHome, "Library", "Application Support", "orca-dev")
	if err := os.MkdirAll(devDir, 0755); err != nil {
		t.Fatal(err)
	}
	darwinWithDev := resolveOrcaUserDataDirsForOS("darwin", tmpHome)
	if len(darwinWithDev) != 2 || darwinWithDev[0] != expectedDarwin || darwinWithDev[1] != devDir {
		t.Fatalf("expected [%s %s], got %v", expectedDarwin, devDir, darwinWithDev)
	}

	// Windows without APPDATA (fallback)
	winFallback := resolveOrcaUserDataDirsForOS("windows", tmpHome)
	expectedWinFallback := filepath.Join(tmpHome, "AppData", "Roaming", "orca")
	if len(winFallback) != 1 || winFallback[0] != expectedWinFallback {
		t.Fatalf("expected [%s], got %v", expectedWinFallback, winFallback)
	}

	// Windows with APPDATA
	customAppData := filepath.Join(tmpHome, "CustomRoaming")
	t.Setenv("APPDATA", customAppData)
	winAppData := resolveOrcaUserDataDirsForOS("windows", tmpHome)
	expectedWinAppData := filepath.Join(customAppData, "orca")
	if len(winAppData) != 1 || winAppData[0] != expectedWinAppData {
		t.Fatalf("expected [%s], got %v", expectedWinAppData, winAppData)
	}

	// Linux default (~/.config/orca) and XDG_CONFIG_HOME override
	linuxDefault := resolveOrcaUserDataDirsForOS("linux", tmpHome)
	expectedLinuxDefault := filepath.Join(tmpHome, ".config", "orca")
	if len(linuxDefault) != 1 || linuxDefault[0] != expectedLinuxDefault {
		t.Fatalf("expected [%s], got %v", expectedLinuxDefault, linuxDefault)
	}
	t.Setenv("XDG_CONFIG_HOME", "~/my-xdg-cfg")
	linuxXDG := resolveOrcaUserDataDirsForOS("linux", tmpHome)
	expectedLinuxXDG := filepath.Join(tmpHome, "my-xdg-cfg", "orca")
	if len(linuxXDG) != 1 || linuxXDG[0] != expectedLinuxXDG {
		t.Fatalf("expected [%s], got %v", expectedLinuxXDG, linuxXDG)
	}

	// ORCA_USER_DATA_PATH with ~ expansion and dedup against default
	t.Setenv("ORCA_USER_DATA_PATH", "~/my-xdg-cfg/orca")
	linuxDedup := resolveOrcaUserDataDirsForOS("linux", tmpHome)
	if len(linuxDedup) != 1 || linuxDedup[0] != expectedLinuxXDG {
		t.Fatalf("expected deduplicated [%s], got %v", expectedLinuxXDG, linuxDedup)
	}

	t.Setenv("ORCA_USER_DATA_PATH", "~/override-orca")
	linuxOverride := resolveOrcaUserDataDirsForOS("linux", tmpHome)
	expectedOverride := filepath.Join(tmpHome, "override-orca")
	if len(linuxOverride) != 2 || linuxOverride[0] != expectedOverride || linuxOverride[1] != expectedLinuxXDG {
		t.Fatalf("expected [%s %s], got %v", expectedOverride, expectedLinuxXDG, linuxOverride)
	}
}

func TestSyncOrcaAntigravityDiscoveryAndChunksFallback(t *testing.T) {
	tmpHome, orcaDir, _, _ := isolateSessionSyncEnv(t)
	t.Setenv("ORCA_USER_DATA_PATH", "~/orca-data")

	dbPath := filepath.Join(t.TempDir(), "ag_orca_test.db")
	mgr, err := initMetricsWithSyncSchedule(dbPath, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	nowUTC := time.Now().UTC()
	ts1 := nowUTC.Add(-3 * time.Minute).Format(time.RFC3339)
	ts2 := nowUTC.Add(-2 * time.Minute).Format(time.RFC3339)
	tsGateway := nowUTC.Add(-1 * time.Minute)

	// Pre-insert an overlapping Antigravity CLI gateway record to verify dedup works for Orca agy-sessions.
	_, err = mgr.DB().Exec(`
		INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, total_tokens, duration_ms, ttft_ms, status_code, source, success, error_msg)
		VALUES (?, ?, ?, 'Antigravity CLI', 'gemini-4-neon-xhigh', 'google', 'gemini-4-neon-xhigh', 5000, 222, 4000, 1, 0, 5222, 900, 100, 200, 'gateway', 1, '')
	`, tsGateway.Format("2006-01-02 15:04:05"), tsGateway.Local().Format("2006-01-02"), tsGateway.Local().Format("15:00"))
	if err != nil {
		t.Fatal(err)
	}

	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Orca agy-sessions slot1/conv-both: HAS transcript.jsonl AND chunks/transcript/*.jsonl
	//    Chunks MUST NOT be double-counted when transcript.jsonl exists.
	orcaSlot1 := filepath.Join(orcaDir, "agy-sessions", "aaaa1111")
	orcaTranscript := filepath.Join(orcaSlot1, "brain", "conv-both", ".system_generated", "logs", "transcript.jsonl")
	orcaTranscriptContent := strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts1 + `","model":"gemini-4-neon-xhigh","input_tokens":1000,"cache_read_tokens":4000,"output_tokens":150}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"` + tsGateway.Add(2*time.Second).Format(time.RFC3339) + `","model":"gemini-4-neon-xhigh","input_tokens":1000,"cache_read_tokens":4000,"output_tokens":222}`,
	}, "\n") + "\n"
	writeFile(orcaTranscript, orcaTranscriptContent)
	// Write a chunk with an extra step_index=99 to prove chunks are NOT read when transcript.jsonl exists.
	writeFile(
		filepath.Join(orcaSlot1, "brain", "conv-both", ".system_generated", "logs", "chunks", "transcript", "chunk_0001.jsonl"),
		`{"step_index":99,"type":"PLANNER_RESPONSE","created_at":"`+ts1+`","model":"gemini-4-neon-xhigh","input_tokens":999,"cache_read_tokens":0,"output_tokens":99}`+"\n",
	)

	// 2. Orca agy-sessions slot2/conv-chunks-only: NO transcript.jsonl, ONLY raw byte-sliced chunks
	//    Split a PLANNER_RESPONSE JSON line right across 00000000.jsonl and 00000001.jsonl (H3),
	//    plus leave a partial trailing line at the end of 00000001.jsonl to test incremental append across chunks!
	orcaSlot2 := filepath.Join(orcaDir, "agy-sessions", "bbbb2222")
	chunksDir := filepath.Join(orcaSlot2, "brain", "conv-chunks-only", ".system_generated", "logs", "chunks", "transcript")
	line1 := `{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts1 + `","model":"gemini-4-neon-xhigh","input_tokens":400,"cache_read_tokens":600,"output_tokens":75}` + "\n"
	line2 := `{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"` + ts2 + `","model":"gemini-4-neon-xhigh","input_tokens":300,"cache_read_tokens":700,"output_tokens":85}` + "\n"
	line3 := `{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"` + ts2 + `","model":"gemini-4-neon-xhigh","input_tokens":250,"cache_read_tokens":500,"output_tokens":65}` + "\n"
	splitMidLine2 := len(line1) + len(line2)/2
	combined12 := line1 + line2
	partialLine3 := line3[:len(line3)/2]
	restLine3 := line3[len(line3)/2:]
	writeFile(filepath.Join(chunksDir, "00000000.jsonl"), combined12[:splitMidLine2])
	writeFile(filepath.Join(chunksDir, "00000001.jsonl"), combined12[splitMidLine2:]+partialLine3)

	// 2b. Orca agy-sessions slot3/conv-zero-byte: 0-byte transcript.jsonl + populated chunks (M2)
	orcaSlot3 := filepath.Join(orcaDir, "agy-sessions", "dddd4444")
	writeFile(filepath.Join(orcaSlot3, "brain", "conv-zero-byte", ".system_generated", "logs", "transcript.jsonl"), "")
	writeFile(
		filepath.Join(orcaSlot3, "brain", "conv-zero-byte", ".system_generated", "logs", "chunks", "transcript", "00000000.jsonl"),
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"`+ts1+`","model":"gemini-4-neon-xhigh","input_tokens":110,"cache_read_tokens":220,"output_tokens":33}`+"\n",
	)

	// 3. Fallback ~/.gemini/sessions/<hash>/brain/<convID>
	writeFile(
		filepath.Join(tmpHome, ".gemini", "sessions", "cccc3333", "brain", "conv-gem-sess", ".system_generated", "logs", "transcript.jsonl"),
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"`+ts1+`","model":"gemini-4-helium-high","input_tokens":200,"cache_read_tokens":800,"output_tokens":60}`+"\n",
	)

	// 4. Explicit ANTIGRAVITY_APP_DATA_DIR pointing to an independent custom root
	customAgy := filepath.Join(tmpHome, "custom-agy-root")
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "~/custom-agy-root")
	writeFile(
		filepath.Join(customAgy, "brain", "conv-custom", ".system_generated", "logs", "transcript.jsonl"),
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"`+ts1+`","model":"gemini-4-carbon-high","input_tokens":150,"cache_read_tokens":350,"output_tokens":45}`+"\n",
	)

	// 1st sync:
	// - conv-both: 1 imported (step 1), 1 skipped via gateway dedup (step 2); chunk step 99 ignored
	// - conv-chunks-only: 2 imported (step 1 + boundary-split step 2; partial step 3 held back)
	// - conv-zero-byte: 1 imported (chunks fallback triggered despite 0-byte transcript.jsonl)
	// - conv-gem-sess: 1 imported
	// - conv-custom: 1 imported
	// Total scanned sources = 5 (conv-both transcript + conv-chunks-only logical stream + conv-zero-byte logical stream + gem-sess + custom)
	// Total imported = 6
	sync1, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("1st sync failed: %v", err)
	}
	if sync1.ScannedFiles != 5 || sync1.Imported != 6 || sync1.ByClient["Antigravity"] != 6 {
		t.Fatalf("unexpected 1st Antigravity sync result: %+v", sync1)
	}

	// Complete the split trailing line3 by writing the remaining bytes into 00000002.jsonl and sync incrementally!
	writeFile(filepath.Join(chunksDir, "00000002.jsonl"), restLine3)
	syncInc, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("incremental chunk sync failed: %v", err)
	}
	if syncInc.Imported != 1 || syncInc.ByClient["Antigravity"] != 1 {
		t.Fatalf("expected 1 newly completed step from 00000002.jsonl continuation, got %+v", syncInc)
	}

	// Verify exact ExternalIDs (including proper convID extraction from chunks dir, NOT "logs")
	rows, err := mgr.DB().Query(`SELECT external_id FROM requests WHERE source = 'session_log' ORDER BY external_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var gotExtIDs []string
	for rows.Next() {
		var extID string
		if err := rows.Scan(&extID); err == nil {
			gotExtIDs = append(gotExtIDs, extID)
		}
	}
	expectedExtIDs := []string{
		"antigravity:antigravity-custom:conv-custom:1",
		"antigravity:gemini-sessions:conv-gem-sess:1",
		"antigravity:orca-agy-sessions:conv-both:1",
		"antigravity:orca-agy-sessions:conv-chunks-only:1",
		"antigravity:orca-agy-sessions:conv-chunks-only:2",
		"antigravity:orca-agy-sessions:conv-chunks-only:3",
		"antigravity:orca-agy-sessions:conv-zero-byte:1",
	}
	if strings.Join(gotExtIDs, ",") != strings.Join(expectedExtIDs, ",") {
		t.Fatalf("unexpected external_ids:\n got: %v\nwant: %v", gotExtIDs, expectedExtIDs)
	}

	// Point ANTIGRAVITY_APP_DATA_DIR directly at orcaSlot1 (exact same behavior as Orca child processes!):
	// Must NOT double-count under antigravity-custom surface!
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", orcaSlot1)
	sync2, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("2nd sync failed: %v", err)
	}
	if sync2.Imported != 0 {
		t.Fatalf("expected 0 imports when ANTIGRAVITY_APP_DATA_DIR points to already-scanned Orca slot, got %+v", sync2)
	}
}

func TestSyncClaudeCodeMultiRootAndSymlinkDedup(t *testing.T) {
	tmpHome, orcaDir, _, _ := isolateSessionSyncEnv(t)

	dbPath := filepath.Join(t.TempDir(), "claude_multi_test.db")
	mgr, err := initMetricsWithSyncSchedule(dbPath, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	ts := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	writeJSONL := func(path, sessionID, msgID string, outTokens int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		line := `{"type":"assistant","sessionId":"` + sessionID + `","timestamp":"` + ts + `","message":{"id":"` + msgID + `","model":"claude-sonnet-4","usage":{"input_tokens":100,"cache_creation_input_tokens":50,"cache_read_input_tokens":200,"output_tokens":` + strconv.Itoa(outTokens) + `}}}` + "\n"
		if err := os.WriteFile(path, []byte(line), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Default ~/.claude/projects
	defaultProjDir := filepath.Join(tmpHome, ".claude", "projects", "proj-default")
	defaultFile := filepath.Join(defaultProjDir, "s-default.jsonl")
	writeJSONL(defaultFile, "s-default", "m-default", 40)

	// 2. CLAUDE_CONFIG_DIR alongside ~/.claude/projects
	customClaudeDir := filepath.Join(tmpHome, "custom-claude-cfg")
	t.Setenv("CLAUDE_CONFIG_DIR", "~/custom-claude-cfg")
	writeJSONL(filepath.Join(customClaudeDir, "projects", "proj-custom", "s-custom.jsonl"), "s-custom", "m-custom", 50)

	// 3. Orca claude-profiles/*/home/projects
	profile1Projects := filepath.Join(orcaDir, "claude-profiles", "work", "home", "projects")
	writeJSONL(filepath.Join(profile1Projects, "proj-orca", "s-orca.jsonl"), "s-orca", "m-orca", 60)

	// 4. Symlinks that MUST be deduplicated cleanly (no double scan, no infinite loop):
	//    - Symlinked directory pointing to defaultProjDir
	profile2Projects := filepath.Join(orcaDir, "claude-profiles", "dup-link", "home", "projects")
	if err := os.MkdirAll(profile2Projects, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(defaultProjDir, filepath.Join(profile2Projects, "linked-default-dir")); err != nil {
		t.Skipf("symlinks unsupported on this platform: %v", err)
	}
	//    - Symlinked file pointing to defaultFile
	if err := os.Symlink(defaultFile, filepath.Join(customClaudeDir, "projects", "proj-custom", "linked-default.jsonl")); err != nil {
		t.Fatal(err)
	}
	//    - Circular symlink inside defaultProjDir
	if err := os.Symlink(defaultProjDir, filepath.Join(defaultProjDir, "self-loop")); err != nil {
		t.Fatal(err)
	}

	sync1, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("1st Claude sync failed: %v", err)
	}
	if sync1.ScannedFiles != 3 || sync1.Imported != 3 || sync1.ByClient["Claude Code"] != 3 {
		t.Fatalf("expected 3 unique Claude files scanned and imported (symlinks deduped), got %+v", sync1)
	}

	// Verify session_sync_state only recorded 3 unique paths
	var stateCount int
	if err := mgr.DB().QueryRow(`SELECT COUNT(*) FROM session_sync_state`).Scan(&stateCount); err != nil {
		t.Fatal(err)
	}
	if stateCount != 3 {
		t.Fatalf("expected 3 session_sync_state rows, got %d", stateCount)
	}

	// 2nd sync: all 3 skipped, 0 imported
	sync2, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("2nd Claude sync failed: %v", err)
	}
	if sync2.ScannedFiles != 3 || sync2.Imported != 0 || sync2.Skipped != 3 {
		t.Fatalf("expected 3 skipped on 2nd Claude sync, got %+v", sync2)
	}
}

func TestSyncCodexMultiRootArchivedZstAndHardlinkDedup(t *testing.T) {
	_, orcaDir, codexHome, xdgData := isolateSessionSyncEnv(t)

	dbPath := filepath.Join(t.TempDir(), "codex_multi_test.db")
	mgr, err := initMetricsWithSyncSchedule(dbPath, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	nowUTC := time.Now().UTC()
	ts1 := nowUTC.Add(-4 * time.Minute).Format(time.RFC3339)
	ts2 := nowUTC.Add(-3 * time.Minute).Format(time.RFC3339)

	makeCodexRollout := func(modelName string, inTok, outTok int) string {
		return strings.Join([]string{
			`{"type":"turn_context","timestamp":"` + ts1 + `","payload":{"model":"` + modelName + `"}}`,
			`{"type":"event_msg","timestamp":"` + ts1 + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":` + strconv.Itoa(inTok) + `,"cached_input_tokens":50,"output_tokens":` + strconv.Itoa(outTok) + `,"reasoning_output_tokens":10},"total_token_usage":{"input_tokens":` + strconv.Itoa(inTok) + `,"cached_input_tokens":50,"output_tokens":` + strconv.Itoa(outTok) + `,"reasoning_output_tokens":10}}}}`,
		}, "\n") + "\n"
	}

	writeFile := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}

	compressZst := func(raw string) []byte {
		t.Helper()
		var buf bytes.Buffer
		enc, err := zstd.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := enc.Write([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		if err := enc.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	// 1. Primary <CODEX_HOME>/sessions/2026/12/01/rollout-shared.jsonl
	sharedRel := filepath.Join("2026", "12", "01", "rollout-shared.jsonl")
	primaryShared := filepath.Join(codexHome, "sessions", sharedRel)
	sharedContent := makeCodexRollout("gpt-5.3-codex", 300, 70)
	writeFile(primaryShared, []byte(sharedContent))

	// 2. Hardlink backfill in <OrcaUserData>/codex-runtime-home/home/sessions/<same rel>
	runtimeShared := filepath.Join(orcaDir, "codex-runtime-home", "home", "sessions", sharedRel)
	if err := os.MkdirAll(filepath.Dir(runtimeShared), 0755); err != nil {
		t.Fatal(err)
	}
	hardlinkCreated := false
	if err := os.Link(primaryShared, runtimeShared); err == nil {
		hardlinkCreated = true
	} else {
		// Fallback copy if filesystem does not support hardlinks
		writeFile(runtimeShared, []byte(sharedContent))
	}

	// 3. Unique rollout in <OrcaUserData>/codex-runtime-home/home/sessions
	writeFile(
		filepath.Join(orcaDir, "codex-runtime-home", "home", "sessions", "2026", "12", "01", "rollout-runtime-only.jsonl"),
		[]byte(makeCodexRollout("gpt-5.3-codex", 400, 80)),
	)

	// 4. Linux/WSL <XDG_DATA_HOME>/orca/codex-runtime-home/home/sessions
	writeFile(
		filepath.Join(xdgData, "orca", "codex-runtime-home", "home", "sessions", "2026", "12", "01", "rollout-wsl.jsonl"),
		[]byte(makeCodexRollout("gpt-5.3-codex", 450, 85)),
	)

	// 5. Multi-account <OrcaUserData>/codex-accounts/acct-a/home/sessions
	writeFile(
		filepath.Join(orcaDir, "codex-accounts", "acct-a", "home", "sessions", "2026", "12", "01", "rollout-acct.jsonl"),
		[]byte(makeCodexRollout("gpt-5.3-codex", 500, 90)),
	)

	// 6. Archived .jsonl AND .jsonl.zst under archived_sessions/
	writeFile(
		filepath.Join(codexHome, "archived_sessions", "2026", "11", "30", "rollout-archived.jsonl"),
		[]byte(makeCodexRollout("gpt-5.3-codex", 600, 95)),
	)
	writeFile(
		filepath.Join(orcaDir, "codex-accounts", "acct-a", "home", "archived_sessions", "2026", "11", "29", "rollout-compressed.jsonl.zst"),
		compressZst(makeCodexRollout("gpt-5.3-codex", 700, 105)),
	)

	// 7. Also place a zstd-compressed copy of rollout-shared.jsonl in archived_sessions with matching relPath:
	//    Must NOT double-count because .zst suffix is stripped from ExternalID!
	writeFile(
		filepath.Join(codexHome, "archived_sessions", sharedRel+".zst"),
		compressZst(sharedContent),
	)

	// 8. Also place a non-hardlink plain copy of rollout-shared.jsonl (different inode, same relPath)
	//    in a second Codex account to prove ExternalID deduplicates plain copy backfills too!
	writeFile(
		filepath.Join(orcaDir, "codex-accounts", "acct-copy", "home", "sessions", sharedRel),
		[]byte(sharedContent),
	)

	sync1, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("1st Codex sync failed: %v", err)
	}
	// Unique imported turns: shared(1) + runtime-only(1) + wsl(1) + acct(1) + archived(1) + compressed(1) = 6
	if sync1.Imported != 6 || sync1.ByClient["Codex"] != 6 {
		t.Fatalf("expected 6 unique Codex imports, got %+v", sync1)
	}
	if hardlinkCreated {
		// 6 unique files + 1 distinct .zst copy + 1 distinct plain copy = 8 scanned (hardlink duplicate was NOT scanned or tracked)
		if sync1.ScannedFiles != 8 {
			t.Fatalf("expected 8 scanned files (hardlink deduped), got %+v", sync1)
		}
		var trackedRuntimeHardlink int
		if err := mgr.DB().QueryRow(`SELECT COUNT(*) FROM session_sync_state WHERE file_path = ?`, runtimeShared).Scan(&trackedRuntimeHardlink); err != nil {
			t.Fatal(err)
		}
		if trackedRuntimeHardlink != 0 {
			t.Fatalf("hardlinked duplicate %s should not be tracked separately in session_sync_state", runtimeShared)
		}
	}

	// 2nd sync (unchanged): 0 imported
	sync2, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("2nd Codex sync failed: %v", err)
	}
	if sync2.Imported != 0 {
		t.Fatalf("expected 0 imports on idempotent 2nd Codex sync, got %+v", sync2)
	}

	// Append 1 new turn to primaryShared (also visible via hardlink runtimeShared):
	// Should import ONLY 1 new turn, not 2!
	f, err := os.OpenFile(primaryShared, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"event_msg","timestamp":"` + ts2 + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":120,"cached_input_tokens":20,"output_tokens":35,"reasoning_output_tokens":5},"total_token_usage":{"input_tokens":420,"cached_input_tokens":70,"output_tokens":105,"reasoning_output_tokens":15}}}}` + "\n")
	_ = f.Close()

	sync3, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("3rd Codex sync failed: %v", err)
	}
	if sync3.Imported != 1 || sync3.ByClient["Codex"] != 1 {
		t.Fatalf("expected exactly 1 newly appended Codex turn across hardlinked roots, got %+v", sync3)
	}

	// H4 verification: now archive the updated primaryShared (containing BOTH the Sync 1 turn and
	// the incrementally synced Sync 3 turn!) as a .jsonl.zst AND as a full plain copy under another root.
	// Full-file reads from offset 0 MUST produce identical ExternalIDs (same lineNum) -> 0 duplicate imports!
	updatedBytes, err := os.ReadFile(primaryShared)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(filepath.Join(codexHome, "archived_sessions", sharedRel+".zst"), compressZst(string(updatedBytes)))
	writeFile(filepath.Join(orcaDir, "codex-accounts", "acct-post-inc", "home", "sessions", sharedRel), updatedBytes)

	sync4, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("4th Codex sync (post-incremental archive + copy dedup) failed: %v", err)
	}
	if sync4.Imported != 0 {
		t.Fatalf("expected 0 duplicate imports when incrementally-synced rollout is archived to .jsonl.zst and copied, got %+v", sync4)
	}
}

func TestSyncOpenCodeSQLiteIncrementalAndLegacyCoexistence(t *testing.T) {
	tmpHome, _, _, _ := isolateSessionSyncEnv(t)
	// Use a path with spaces to exercise URI encoding in buildReadOnlySQLiteDSN.
	xdgWithSpaces := filepath.Join(tmpHome, "xdg data dir")
	t.Setenv("XDG_DATA_HOME", xdgWithSpaces)

	dbPath := filepath.Join(t.TempDir(), "opencode_sync_test.db")
	mgr, err := initMetricsWithSyncSchedule(dbPath, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	nowUTC := time.Now().UTC()
	tsGateway := nowUTC.Add(-45 * time.Second)
	tBaseMs := nowUTC.Add(-5 * time.Minute).UnixMilli()
	tSecVal := nowUTC.Add(-6 * time.Minute).Unix() // Unix seconds to test sec-vs-ms normalization

	// Pre-insert gateway records for OpenCode to verify ±15s + completion_tokens dedup,
	// including a turn with reasoning > 0 (H1: gateway records completion_tokens = output + reasoning = 8 + 23 = 31).
	_, err = mgr.DB().Exec(`
		INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, total_tokens, duration_ms, ttft_ms, status_code, source, success, error_msg)
		VALUES
		(?, ?, ?, 'OpenCode', 'auto', 'openai', 'gpt-5', 2000, 77, 500, 1, 0, 2077, 1000, 100, 200, 'gateway', 1, ''),
		(?, ?, ?, 'OpenCode', 'auto', 'openai', 'gpt-5', 13644, 31, 0, 0, 23, 13675, 1000, 100, 200, 'gateway', 1, '')
	`,
		tsGateway.Format("2006-01-02 15:04:05"), tsGateway.Local().Format("2006-01-02"), tsGateway.Local().Format("15:00"),
		tsGateway.Add(-25*time.Second).Format("2006-01-02 15:04:05"), tsGateway.Add(-25*time.Second).Local().Format("2006-01-02"), tsGateway.Add(-25*time.Second).Local().Format("15:00"),
	)
	if err != nil {
		t.Fatal(err)
	}

	ocDir := filepath.Join(xdgWithSpaces, "opencode")
	if err := os.MkdirAll(ocDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Missing opencode.db -> sync succeeds cleanly with 0 imports.
	emptySync, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("sync with missing opencode.db failed: %v", err)
	}
	if emptySync.Imported != 0 {
		t.Fatalf("expected 0 imports when opencode.db missing, got %+v", emptySync)
	}

	// 2. Uninitialized opencode.db (valid SQLite without message/session_message tables) -> 0 errors.
	ocDBPath := filepath.Join(ocDir, "opencode.db")
	ocDB, err := sql.Open("sqlite", ocDBPath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer ocDB.Close()

	if _, err := ocDB.Exec(`CREATE TABLE dummy_meta (k TEXT PRIMARY KEY, v TEXT); INSERT INTO dummy_meta VALUES ('ver', '1');`); err != nil {
		t.Fatal(err)
	}
	uninitSync, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("sync with uninitialized opencode.db failed: %v", err)
	}
	if uninitSync.Imported != 0 {
		t.Fatalf("expected 0 imports for uninitialized opencode.db, got %+v", uninitSync)
	}

	// 3. Populate exact real OpenCode SQLite schema (session_message v2 + message v1).
	_, err = ocDB.Exec(`
		CREATE TABLE session_message (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			type TEXT NOT NULL,
			seq INTEGER NOT NULL,
			time_created INTEGER NOT NULL,
			time_updated INTEGER NOT NULL,
			data TEXT NOT NULL
		);
		CREATE TABLE message (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			time_created INTEGER NOT NULL,
			time_updated INTEGER NOT NULL,
			data TEXT NOT NULL
		);
	`)
	if err != nil {
		t.Fatal(err)
	}

	// Insert rows into session_message (matching real opencode.db structure):
	// - user, idle, system, model-switched (must be ignored)
	// - msg_v2_asst1: assistant with tokens + model.id + time.completed
	// - msg_v2_comp1: compaction with tokens + model.id
	// - msg_v2_err: assistant error with no tokens (must be ignored)
	// - msg_v2_gw_dup: assistant overlapping gateway record (must be deduped)
	// - msg_v2_inflight: assistant currently streaming (tokens=null initially; will update later!)
	// - msg_shared_v1_v2: exists in BOTH session_message AND message (must import ONCE)
	// - msg_shared_json: exists in BOTH session_message AND legacy storage/message/*.json (must import ONCE)
	smInserts := []struct {
		id, typ string
		seq     int
		tc, tu  int64
		data    string
	}{
		{"msg_user1", "user", 0, tBaseMs, tBaseMs + 10, `{"text":"hi","time":{"created":` + strconv.FormatInt(tBaseMs, 10) + `}}`},
		{"msg_idle1", "idle", 1, tBaseMs + 20, tBaseMs + 20, `{"time":{"created":` + strconv.FormatInt(tBaseMs+20, 10) + `}}`},
		{"msg_sys1", "system", 2, tBaseMs + 30, tBaseMs + 30, `{"text":"sys"}`},
		{"msg_sw1", "model-switched", 3, tBaseMs + 40, tBaseMs + 40, `{"model":{"id":"big-pickle","providerID":"opencode"}}`},
		{"msg_v2_asst1", "assistant", 4, tBaseMs + 100, tBaseMs + 2600, `{"model":{"providerID":"opencode","id":"big-pickle","variant":"default"},"tokens":{"input":1200,"output":45,"reasoning":20,"cache":{"read":300,"write":50}},"time":{"created":` + strconv.FormatInt(tBaseMs+100, 10) + `,"completed":` + strconv.FormatInt(tBaseMs+2600, 10) + `},"finish":"stop"}`},
		{"msg_v2_comp1", "compaction", 5, tBaseMs + 3000, tBaseMs + 3002, `{"model":{"providerID":"opencode","id":"big-pickle","variant":"default"},"tokens":{"input":645,"output":1265,"reasoning":3538,"cache":{"read":80896,"write":0}},"time":{"created":` + strconv.FormatInt(tBaseMs+3000, 10) + `}}`},
		{"msg_v2_err", "assistant", 6, tBaseMs + 3100, tBaseMs + 3105, `{"model":{"providerID":"opencode","id":"big-pickle"},"finish":"error","error":{"name":"APIError"}}`},
		{"msg_v2_gw_dup", "assistant", 7, tsGateway.Add(2 * time.Second).UnixMilli(), tsGateway.Add(3 * time.Second).UnixMilli(), `{"model":{"providerID":"lapwing","id":"auto","variant":"default"},"tokens":{"input":1500,"output":77,"reasoning":0,"cache":{"read":500,"write":0}},"time":{"created":` + strconv.FormatInt(tsGateway.Add(2*time.Second).UnixMilli(), 10) + `,"completed":` + strconv.FormatInt(tsGateway.Add(3*time.Second).UnixMilli(), 10) + `}}`},
		{"msg_v2_gw_reason_dup", "assistant", 12, tsGateway.Add(-23 * time.Second).UnixMilli(), tsGateway.Add(-22 * time.Second).UnixMilli(), `{"model":{"providerID":"lapwing","id":"auto","variant":"default"},"tokens":{"input":13644,"output":8,"reasoning":23,"cache":{"read":0,"write":0}},"time":{"created":` + strconv.FormatInt(tsGateway.Add(-23*time.Second).UnixMilli(), 10) + `,"completed":` + strconv.FormatInt(tsGateway.Add(-22*time.Second).UnixMilli(), 10) + `}}`},
		{"msg_v2_reason_only", "assistant", 13, tBaseMs + 3200, tBaseMs + 3300, `{"model":{"providerID":"opencode","id":"big-pickle"},"tokens":{"input":0,"output":0,"reasoning":40,"cache":{"read":0,"write":0}},"time":{"created":` + strconv.FormatInt(tBaseMs+3200, 10) + `,"completed":` + strconv.FormatInt(tBaseMs+3300, 10) + `}}`},
		{"msg_v2_inclusive_guard", "assistant", 14, tBaseMs + 3350, tBaseMs + 3400, `{"model":{"providerID":"opencode","id":"big-pickle"},"tokens":{"total":1100,"input":1000,"output":100,"reasoning":40,"cache":{"read":0,"write":0}},"time":{"created":` + strconv.FormatInt(tBaseMs+3350, 10) + `,"completed":` + strconv.FormatInt(tBaseMs+3400, 10) + `}}`},
		{"msg_v2_inflight", "assistant", 8, tBaseMs + 3500, tBaseMs + 3500, `{"model":{"providerID":"opencode","id":"deepseek-chat"},"time":{"created":` + strconv.FormatInt(tBaseMs+3500, 10) + `}}`},
		{"msg_shared_v1_v2", "assistant", 9, tBaseMs + 4000, tBaseMs + 4500, `{"model":{"providerID":"direct_provider","id":"open-mistral-7b"},"tokens":{"input":500,"output":30,"reasoning":0,"cache":{"read":100,"write":0}},"time":{"created":` + strconv.FormatInt(tBaseMs+4000, 10) + `,"completed":` + strconv.FormatInt(tBaseMs+4500, 10) + `}}`},
		{"msg_shared_json", "assistant", 10, tBaseMs + 5000, tBaseMs + 5400, `{"model":{"providerID":"opencode","id":"gemini-helium"},"tokens":{"input":250,"output":25,"reasoning":5,"cache":{"read":50,"write":0}},"time":{"created":` + strconv.FormatInt(tBaseMs+5000, 10) + `,"completed":` + strconv.FormatInt(tBaseMs+5400, 10) + `}}`},
	}
	for _, r := range smInserts {
		if _, err := ocDB.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES (?, 'ses_1', ?, ?, ?, ?, ?)`, r.id, r.typ, r.seq, r.tc, r.tu, r.data); err != nil {
			t.Fatal(err)
		}
	}

	// Insert rows into v1 message table:
	// - msg_shared_v1_v2 (overlaps with session_message -> must NOT double-count)
	// - msg_v1_only (unique to message table, using Unix SECONDS timestamp to test sec->ms handling)
	if _, err := ocDB.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data) VALUES
		('msg_shared_v1_v2', 'ses_1', ?, ?, ?),
		('msg_v1_only', 'ses_1', ?, ?, ?)`,
		tBaseMs+4000, tBaseMs+4500,
		`{"role":"assistant","modelID":"open-mistral-7b","providerID":"direct_provider","tokens":{"total":630,"input":500,"output":30,"reasoning":0,"cache":{"read":100,"write":0}},"time":{"created":`+strconv.FormatInt(tBaseMs+4000, 10)+`,"completed":`+strconv.FormatInt(tBaseMs+4500, 10)+`}}`,
		tSecVal, tSecVal+2,
		`{"role":"assistant","modelID":"claude-sonnet-4","providerID":"anthropic","tokens":{"input":400,"output":60,"reasoning":10,"cache":{"read":100,"write":20}},"time":{"created":`+strconv.FormatInt(tSecVal, 10)+`,"completed":`+strconv.FormatInt(tSecVal+2, 10)+`}}`,
	); err != nil {
		t.Fatal(err)
	}

	// Create legacy JSON files: one overlapping msg_shared_json and one legacy-only msg_legacy_only
	legacyDir := filepath.Join(ocDir, "storage", "message", "ses_legacy")
	if err := os.MkdirAll(legacyDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "msg_shared_json.json"), []byte(`{"id":"msg_shared_json","role":"assistant","modelID":"gemini-helium","time":{"created":`+strconv.FormatInt(tBaseMs+5000, 10)+`,"completed":`+strconv.FormatInt(tBaseMs+5400, 10)+`},"tokens":{"input":250,"output":25,"reasoning":5,"cache":{"read":50,"write":0}}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "msg_legacy_only.json"), []byte(`{"id":"msg_legacy_only","role":"assistant","modelID":"gpt-4o","time":{"created":`+strconv.FormatInt(tBaseMs+6000, 10)+`,"completed":`+strconv.FormatInt(tBaseMs+6300, 10)+`},"tokens":{"input":100,"output":20,"reasoning":0,"cache":{"read":0,"write":0}}}`), 0644); err != nil {
		t.Fatal(err)
	}

	// 1st sync:
	// Expected imported OpenCode rows:
	//   1. msg_v2_asst1 (session_message)
	//   2. msg_v2_comp1 (session_message compaction)
	//   3. msg_v2_reason_only (reasoning-only turn, not dropped)
	//   4. msg_v2_inclusive_guard (tokens.total == prompt + output guard -> no double count)
	//   5. msg_shared_v1_v2 (deduped across session_message + message)
	//   6. msg_shared_json (deduped across legacy JSON + session_message)
	//   7. msg_v1_only (message table with unix seconds)
	//   8. msg_legacy_only (legacy JSON)
	// Excluded: user/idle/system/model-switched, msg_v2_err (no tokens), msg_v2_gw_dup & msg_v2_gw_reason_dup (gateway overlap), msg_v2_inflight (no tokens yet)
	sync1, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("1st OpenCode sync failed: %v", err)
	}
	if sync1.Imported != 8 || sync1.ByClient["OpenCode"] != 8 {
		t.Fatalf("expected 8 OpenCode imports, got %+v", sync1)
	}

	// Verify duration and token math on msg_v2_asst1 (H1: completion_tokens = output(45) + reasoning(20) = 65)
	var promptTok, compTok, cachedTok, reasonTok, totalTok int
	var durMs int64
	var modelName string
	if err := mgr.DB().QueryRow(`SELECT model, prompt_tokens, completion_tokens, cached_tokens, reasoning_tokens, total_tokens, duration_ms FROM requests WHERE external_id = 'opencode:msg_v2_asst1'`).
		Scan(&modelName, &promptTok, &compTok, &cachedTok, &reasonTok, &totalTok, &durMs); err != nil {
		t.Fatalf("query msg_v2_asst1 failed: %v", err)
	}
	// prompt = input(1200) + cache.read(300) + cache.write(50) = 1550; completion = output(45) + reasoning(20) = 65
	if modelName != "big-pickle" || promptTok != 1550 || compTok != 65 || cachedTok != 300 || reasonTok != 20 || totalTok != 1615 || durMs != 2500 {
		t.Fatalf("unexpected msg_v2_asst1 row: model=%s prompt=%d comp=%d cached=%d reason=%d total=%d dur=%d", modelName, promptTok, compTok, cachedTok, reasonTok, totalTok, durMs)
	}

	// Verify compaction row (H1: completion = 1265 + 3538 = 4803, total = 81541 + 4803 = 86344)
	if err := mgr.DB().QueryRow(`SELECT prompt_tokens, completion_tokens, cached_tokens, reasoning_tokens, total_tokens FROM requests WHERE external_id = 'opencode:msg_v2_comp1'`).
		Scan(&promptTok, &compTok, &cachedTok, &reasonTok, &totalTok); err != nil {
		t.Fatalf("query msg_v2_comp1 failed: %v", err)
	}
	if promptTok != 81541 || compTok != 4803 || cachedTok != 80896 || reasonTok != 3538 || totalTok != 86344 {
		t.Fatalf("unexpected msg_v2_comp1 row: prompt=%d comp=%d cached=%d reason=%d total=%d", promptTok, compTok, cachedTok, reasonTok, totalTok)
	}

	// Verify reasoning-only turn and tokens.total inclusive-output guard (H1)
	if err := mgr.DB().QueryRow(`SELECT completion_tokens, reasoning_tokens FROM requests WHERE external_id = 'opencode:msg_v2_reason_only'`).Scan(&compTok, &reasonTok); err != nil {
		t.Fatalf("query msg_v2_reason_only failed: %v", err)
	}
	if compTok != 40 || reasonTok != 40 {
		t.Fatalf("expected reasoning-only completion=40 reasoning=40, got comp=%d reason=%d", compTok, reasonTok)
	}
	if err := mgr.DB().QueryRow(`SELECT completion_tokens, reasoning_tokens, total_tokens FROM requests WHERE external_id = 'opencode:msg_v2_inclusive_guard'`).Scan(&compTok, &reasonTok, &totalTok); err != nil {
		t.Fatalf("query msg_v2_inclusive_guard failed: %v", err)
	}
	if compTok != 100 || reasonTok != 40 || totalTok != 1100 {
		t.Fatalf("expected inclusive-output guard completion=100 reasoning=40 total=1100, got comp=%d reason=%d total=%d", compTok, reasonTok, totalTok)
	}

	// Verify reasoning-turn gateway dedup excluded msg_v2_gw_reason_dup (H1)
	var dupReasonCnt int
	if err := mgr.DB().QueryRow(`SELECT COUNT(*) FROM requests WHERE external_id = 'opencode:msg_v2_gw_reason_dup'`).Scan(&dupReasonCnt); err != nil {
		t.Fatal(err)
	}
	if dupReasonCnt != 0 {
		t.Fatalf("expected msg_v2_gw_reason_dup to be deduplicated against gateway reasoning record, got count=%d", dupReasonCnt)
	}

	var v1DurMs int64
	var v1TS string
	if err := mgr.DB().QueryRow(`SELECT timestamp, duration_ms FROM requests WHERE external_id = 'opencode:msg_v1_only'`).Scan(&v1TS, &v1DurMs); err != nil {
		t.Fatalf("query msg_v1_only failed: %v", err)
	}
	gotV1Time := parseSQLiteTimestamp(v1TS).UTC()
	wantV1Time := time.Unix(tSecVal, 0).UTC()
	if v1DurMs != 2000 || !gotV1Time.Equal(wantV1Time) {
		t.Fatalf("expected unix-seconds normalization ts=%v dur=2000, got ts=%v (raw=%q) dur=%d", wantV1Time, gotV1Time, v1TS, v1DurMs)
	}

	// 2nd sync (unchanged DB + WAL): must skip completely with 0 imports
	sync2, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("2nd OpenCode sync failed: %v", err)
	}
	if sync2.Imported != 0 {
		t.Fatalf("expected 0 imports on unchanged 2nd OpenCode sync, got %+v", sync2)
	}

	// 3rd sync (incremental WAL updates without closing writer):
	// - Complete msg_v2_inflight with tokens and a newer time_updated
	// - Insert a brand new assistant row msg_v2_new
	// - Insert a brand new Unix-SECOND row into v1 message table (L2: mixed timestamp scale incremental check)
	tNewMs := nowUTC.Add(-10 * time.Second).UnixMilli()
	tNewSec := nowUTC.Add(-5 * time.Second).Unix()
	if _, err := ocDB.Exec(`UPDATE session_message SET time_updated = ?, data = ? WHERE id = 'msg_v2_inflight'`,
		tNewMs,
		`{"model":{"providerID":"opencode","id":"deepseek-chat"},"tokens":{"input":800,"output":110,"reasoning":0,"cache":{"read":100,"write":0}},"time":{"created":`+strconv.FormatInt(tBaseMs+3500, 10)+`,"completed":`+strconv.FormatInt(tNewMs, 10)+`},"finish":"stop"}`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := ocDB.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES ('msg_v2_new', 'ses_1', 'assistant', 11, ?, ?, ?)`,
		tNewMs+100, tNewMs+500,
		`{"model":{"providerID":"opencode","id":"deepseek-flash"},"tokens":{"input":900,"output":65,"reasoning":12,"cache":{"read":200,"write":0}},"time":{"created":`+strconv.FormatInt(tNewMs+100, 10)+`,"completed":`+strconv.FormatInt(tNewMs+500, 10)+`},"finish":"stop"}`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := ocDB.Exec(`INSERT INTO message (id, session_id, time_created, time_updated, data) VALUES ('msg_v1_new_sec', 'ses_1', ?, ?, ?)`,
		tNewSec, tNewSec,
		`{"role":"assistant","modelID":"claude-sonnet-4","tokens":{"input":200,"output":30,"reasoning":5,"cache":{"read":0,"write":0}},"time":{"created":`+strconv.FormatInt(tNewSec, 10)+`,"completed":`+strconv.FormatInt(tNewSec+1, 10)+`}}`,
	); err != nil {
		t.Fatal(err)
	}

	sync3, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("3rd incremental OpenCode sync failed: %v", err)
	}
	if sync3.Imported != 3 || sync3.ByClient["OpenCode"] != 3 {
		t.Fatalf("expected 3 incrementally added OpenCode rows (inflight + new + mixed-scale sec), got %+v", sync3)
	}

	// Cleanly close opencode.db (removes -wal/-shm) and verify H2: immutable read-only path
	// reads all rows WITHOUT creating or leaving behind -wal or -shm files on disk!
	if err := ocDB.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ocDBPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("precondition failed: expected -wal absent after ocDB.Close(), got err=%v", err)
	}
	if _, err := os.Stat(ocDBPath + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("precondition failed: expected -shm absent after ocDB.Close(), got err=%v", err)
	}
	beforeInfo, err := os.Stat(ocDBPath)
	if err != nil {
		t.Fatal(err)
	}
	entries, _, err := readOpenCodeSQLiteEntries(ocDBPath, 0, beforeInfo.ModTime())
	if err != nil {
		t.Fatalf("readOpenCodeSQLiteEntries on cleanly-closed WAL DB failed: %v", err)
	}
	if len(entries) < 8 {
		t.Fatalf("expected >= 8 entries from cleanly-closed WAL DB, got %d", len(entries))
	}
	afterInfo, err := os.Stat(ocDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
		t.Fatalf("read-only sync unexpectedly mutated opencode.db stat: before=(%v,%d) after=(%v,%d)",
			beforeInfo.ModTime(), beforeInfo.Size(), afterInfo.ModTime(), afterInfo.Size())
	}
	if _, err := os.Stat(ocDBPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("H2 regression: readOpenCodeSQLiteEntries created/left behind -wal file (err=%v)", err)
	}
	if _, err := os.Stat(ocDBPath + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("H2 regression: readOpenCodeSQLiteEntries created/left behind -shm file (err=%v)", err)
	}

	// L2 verification: emptying opencode.db resets high-water to 0 so an older-timestamped row inserted later is synced!
	ocDB2, err := sql.Open("sqlite", ocDBPath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ocDB2.Exec(`DELETE FROM session_message; DELETE FROM message;`); err != nil {
		ocDB2.Close()
		t.Fatal(err)
	}
	if _, err := mgr.SyncLocalSessionLogs(); err != nil {
		ocDB2.Close()
		t.Fatalf("sync after emptying opencode.db failed: %v", err)
	}
	var resetHighWater int64
	if err := mgr.DB().QueryRow(`SELECT last_offset FROM session_sync_state WHERE file_path = ?`, ocDBPath).Scan(&resetHighWater); err != nil {
		ocDB2.Close()
		t.Fatal(err)
	}
	if resetHighWater != 0 {
		ocDB2.Close()
		t.Fatalf("expected high-water reset to 0 after emptying opencode.db, got %d", resetHighWater)
	}
	olderMs := tBaseMs - 60_000
	if _, err := ocDB2.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES ('msg_after_reset', 'ses_2', 'assistant', 1, ?, ?, ?)`,
		olderMs, olderMs+100,
		`{"model":{"providerID":"opencode","id":"big-pickle"},"tokens":{"input":100,"output":20,"reasoning":0,"cache":{"read":0,"write":0}},"time":{"created":`+strconv.FormatInt(olderMs, 10)+`,"completed":`+strconv.FormatInt(olderMs+100, 10)+`}}`,
	); err != nil {
		ocDB2.Close()
		t.Fatal(err)
	}
	syncAfterReset, err := mgr.SyncLocalSessionLogs()
	ocDB2.Close()
	if err != nil {
		t.Fatalf("sync after reset+older insert failed: %v", err)
	}
	if syncAfterReset.Imported != 1 {
		t.Fatalf("expected 1 imported row after DB reset with older timestamp, got %+v", syncAfterReset)
	}

	// Verify corrupted opencode.db is tolerated cleanly without breaking SyncLocalSessionLogs
	corruptXDG := filepath.Join(t.TempDir(), "corrupt-xdg")
	t.Setenv("XDG_DATA_HOME", corruptXDG)
	corruptDB := filepath.Join(corruptXDG, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(corruptDB), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(corruptDB, []byte("not-a-valid-sqlite-database"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SyncLocalSessionLogs(); err != nil {
		t.Fatalf("corrupted opencode.db should not fail SyncLocalSessionLogs: %v", err)
	}
}

func TestStartupInitialSyncAndCleanShutdown(t *testing.T) {
	_, orcaDir, _, _ := isolateSessionSyncEnv(t)

	ts := time.Now().UTC().Add(-1 * time.Minute).Format(time.RFC3339)
	agPath := filepath.Join(orcaDir, "agy-sessions", "startup-slot", "brain", "conv-startup", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(agPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agPath, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"`+ts+`","model":"gemini-4-neon-xhigh","input_tokens":500,"cache_read_tokens":1000,"output_tokens":42}`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. Verify initial startup sync runs automatically shortly after init (before the 60s ticker)
	dbPath := filepath.Join(t.TempDir(), "startup_sync.db")
	mgr, err := initMetricsWithSyncSchedule(dbPath, 30*time.Millisecond, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.LastSyncAt() > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if mgr.LastSyncAt() == 0 {
		t.Fatal("expected initial startup sync to execute automatically before regular ticker")
	}
	logs := mgr.QueryLogs(1, 10, "Antigravity", "", "", "", "all", "")
	if logs.Total != 1 {
		t.Fatalf("expected 1 Antigravity log synced by startup timer, got %d", logs.Total)
	}

	// 2. Verify early shutdown cancels the pending initial timer immediately without blocking or racing
	dbPath2 := filepath.Join(t.TempDir(), "startup_cancel.db")
	mgr2, err := initMetricsWithSyncSchedule(dbPath2, 30*time.Second, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	startClose := time.Now()
	mgr2.Close()
	if elapsed := time.Since(startClose); elapsed > 1*time.Second {
		t.Fatalf("Close() blocked waiting on pending startup sync timer: took %v", elapsed)
	}
	if mgr2.LastSyncAt() != 0 {
		t.Fatalf("expected startup sync not to have run before early Close(), got LastSyncAt=%d", mgr2.LastSyncAt())
	}

	// 3. Verify M1: InitMetrics under testing.Testing() does not start an automatic background sync worker
	dbPath3 := filepath.Join(t.TempDir(), "test_guard.db")
	mgr3, err := InitMetrics(dbPath3)
	if err != nil {
		t.Fatal(err)
	}
	if mgr3.syncDoneChan != nil {
		mgr3.Close()
		t.Fatal("expected InitMetrics under go test not to auto-start background session sync worker")
	}
	mgr3.Close()
}

func TestFileIdentityTrackerUnixHardlinkActiveWriteAndGlobMetacharacters(t *testing.T) {
	// L1: On Unix, hardlink dedup uses (dev, ino) so concurrent appends changing size/mtime
	// between statting root 1 and root 2 still deduplicate accurately.
	if runtime.GOOS != "windows" {
		tmpDir := t.TempDir()
		p1 := filepath.Join(tmpDir, "a.jsonl")
		p2 := filepath.Join(tmpDir, "b.jsonl")
		if err := os.WriteFile(p1, []byte("line1\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(p1, p2); err == nil {
			info1, err := os.Stat(p1)
			if err != nil {
				t.Fatal(err)
			}
			tracker := newFileIdentityTracker()
			if tracker.markOrSeen(p1, info1) {
				t.Fatal("first seen should return false")
			}
			// Mutate file size/mtime before statting p2
			f, err := os.OpenFile(p1, os.O_APPEND|os.O_WRONLY, 0644)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("line2-appended-during-scan\n")
			_ = f.Close()

			info2, err := os.Stat(p2)
			if err != nil {
				t.Fatal(err)
			}
			if !tracker.markOrSeen(p2, info2) {
				t.Fatal("expected Unix (dev, ino) tracker to deduplicate hardlink even after size/mtime changed")
			}
		}
	}

	// L3: Paths containing glob metacharacters like [brackets] must not fail discovery with ErrBadPattern.
	baseDir := t.TempDir()
	bracketHome := filepath.Join(baseDir, "home[test]")
	bracketOrca := filepath.Join(bracketHome, "orca[data]")
	t.Setenv("HOME", bracketHome)
	t.Setenv("ORCA_USER_DATA_PATH", bracketOrca)
	t.Setenv("CODEX_HOME", filepath.Join(bracketHome, "codex[home]"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(bracketHome, "xdg[data]"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(bracketHome, "xdg[cfg]"))
	t.Setenv("APPDATA", filepath.Join(bracketHome, "appdata[win]"))
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	ts := time.Now().UTC().Add(-1 * time.Minute).Format(time.RFC3339)
	agPath := filepath.Join(bracketOrca, "agy-sessions", "slot-1", "brain", "conv-meta", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(agPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agPath, []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"`+ts+`","model":"gemini-4-neon-xhigh","input_tokens":100,"cache_read_tokens":200,"output_tokens":30}`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	mgr, err := InitMetrics(filepath.Join(t.TempDir(), "glob_meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	res, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("SyncLocalSessionLogs with bracketed paths failed: %v", err)
	}
	if res.Imported != 1 || res.ByClient["Antigravity"] != 1 {
		t.Fatalf("expected 1 Antigravity import under bracketed path, got %+v", res)
	}
}

package updater

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	preUpdateBackupPrefix = "pre-update-"
	maxPreUpdateBackups   = 3
)

// BackupDatabaseBeforeUpdate writes a consistent, 0600-permission SQLite snapshot
// of db via VACUUM INTO into <dbDir>/backups/ before applying an in-app update,
// and prunes older pre-update backups to keep at most maxPreUpdateBackups files.
func BackupDatabaseBeforeUpdate(ctx context.Context, db *sql.DB, dbPath, currentVersion string) (string, error) {
	if db == nil || strings.TrimSpace(dbPath) == "" {
		return "", nil
	}
	backupDir := filepath.Join(filepath.Dir(dbPath), "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", fmt.Errorf("create backup directory: %w", err)
	}

	verTag := sanitizeVersionTag(currentVersion)
	filename := fmt.Sprintf("%sv%s-%s.db", preUpdateBackupPrefix, verTag, time.Now().UTC().Format("20060102-150405"))
	destPath := filepath.Join(backupDir, filename)
	_ = os.Remove(destPath)

	// SQLite VACUUM INTO takes a single-quoted string literal path and creates a
	// clean, standalone snapshot safely even while WAL mode is active.
	escaped := strings.ReplaceAll(destPath, "'", "''")
	bCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := db.ExecContext(bCtx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		_ = os.Remove(destPath)
		return "", fmt.Errorf("sqlite pre-update backup: %w", err)
	}
	// Strictly protect secrets inside gateway.db with 0600 permissions.
	if err := os.Chmod(destPath, 0o600); err != nil {
		_ = os.Remove(destPath)
		return "", fmt.Errorf("chmod pre-update backup: %w", err)
	}

	prunePreUpdateBackups(backupDir, maxPreUpdateBackups)
	return destPath, nil
}

func sanitizeVersionTag(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range v {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func prunePreUpdateBackups(backupDir string, keep int) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return
	}
	type item struct {
		path    string
		modTime time.Time
	}
	var backups []item
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, preUpdateBackupPrefix) || !strings.HasSuffix(name, ".db") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		backups = append(backups, item{
			path:    filepath.Join(backupDir, name),
			modTime: info.ModTime(),
		})
	}
	if len(backups) <= keep {
		return
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].modTime.Equal(backups[j].modTime) {
			return backups[i].path > backups[j].path
		}
		return backups[i].modTime.After(backups[j].modTime)
	})
	for _, stale := range backups[keep:] {
		_ = os.Remove(stale.path)
	}
}

package metrics

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func initMediaTasksSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	schema := `
	CREATE TABLE IF NOT EXISTS media_tasks (
		id TEXT PRIMARY KEY,
		modality TEXT NOT NULL,
		provider TEXT NOT NULL,
		model TEXT NOT NULL,
		upstream_task_id TEXT DEFAULT '',
		status_url TEXT DEFAULT '',
		response_url TEXT DEFAULT '',
		status TEXT NOT NULL,
		progress INTEGER DEFAULT 0,
		prompt_summary TEXT DEFAULT '',
		output_url TEXT DEFAULT '',
		local_media_id TEXT DEFAULT '',
		mime_type TEXT DEFAULT '',
		error_msg TEXT DEFAULT '',
		client TEXT DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		completed_at INTEGER DEFAULT 0,
		expires_at INTEGER DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_media_tasks_created_at ON media_tasks(created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_media_tasks_modality ON media_tasks(modality);
	CREATE INDEX IF NOT EXISTS idx_media_tasks_status ON media_tasks(status);
	`
	_, err := db.Exec(schema)
	return err
}

func truncatePromptSummary(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func (m *Manager) SaveMediaTask(task *model.MediaTask) error {
	if m == nil || m.db == nil || task == nil {
		return errors.New("metrics db unavailable")
	}
	now := time.Now().Unix()
	if task.CreatedAt == 0 {
		task.CreatedAt = now
	}
	task.UpdatedAt = now
	if task.IsTerminal() && task.CompletedAt == 0 {
		task.CompletedAt = now
	}
	summary := truncatePromptSummary(task.PromptSummary, 240)
	_, err := m.db.Exec(`
		INSERT INTO media_tasks (
			id, modality, provider, model, upstream_task_id, status_url, response_url,
			status, progress, prompt_summary, output_url, local_media_id, mime_type,
			error_msg, client, created_at, updated_at, completed_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			status = CASE
				WHEN media_tasks.status IN ('completed', 'failed') THEN media_tasks.status
				ELSE excluded.status
			END,
			progress = CASE
				WHEN media_tasks.status IN ('completed', 'failed') THEN media_tasks.progress
				ELSE excluded.progress
			END,
			upstream_task_id = CASE WHEN excluded.upstream_task_id != '' THEN excluded.upstream_task_id ELSE media_tasks.upstream_task_id END,
			status_url = CASE WHEN excluded.status_url != '' THEN excluded.status_url ELSE media_tasks.status_url END,
			response_url = CASE WHEN excluded.response_url != '' THEN excluded.response_url ELSE media_tasks.response_url END,
			output_url = CASE WHEN excluded.output_url != '' THEN excluded.output_url ELSE media_tasks.output_url END,
			local_media_id = CASE WHEN excluded.local_media_id != '' THEN excluded.local_media_id ELSE media_tasks.local_media_id END,
			mime_type = CASE WHEN excluded.mime_type != '' THEN excluded.mime_type ELSE media_tasks.mime_type END,
			error_msg = CASE
				WHEN media_tasks.status IN ('completed', 'failed') THEN media_tasks.error_msg
				ELSE excluded.error_msg
			END,
			updated_at = excluded.updated_at,
			completed_at = CASE WHEN excluded.completed_at > 0 THEN excluded.completed_at ELSE media_tasks.completed_at END,
			expires_at = CASE WHEN excluded.expires_at > 0 THEN excluded.expires_at ELSE media_tasks.expires_at END
	`,
		task.ID, task.Modality, task.Provider, task.Model,
		task.UpstreamTaskID, task.StatusURL, task.ResponseURL,
		task.Status, task.Progress, summary, task.OutputURL, task.LocalMediaID, task.MimeType,
		task.ErrorMsg, task.Client, task.CreatedAt, task.UpdatedAt, task.CompletedAt, task.ExpiresAt,
	)
	if err == nil {
		task.PromptSummary = summary
		task.FillURLAliases()
	}
	return err
}

func (m *Manager) GetMediaTask(id string) (*model.MediaTask, error) {
	if m == nil || m.db == nil {
		return nil, sql.ErrNoRows
	}
	var task model.MediaTask
	err := m.db.QueryRow(`
		SELECT id, modality, provider, model, upstream_task_id, status_url, response_url,
		       status, progress, prompt_summary, output_url, local_media_id, mime_type,
		       error_msg, client, created_at, updated_at, completed_at, expires_at
		FROM media_tasks
		WHERE id = ?
	`, strings.TrimSpace(id)).Scan(
		&task.ID, &task.Modality, &task.Provider, &task.Model,
		&task.UpstreamTaskID, &task.StatusURL, &task.ResponseURL,
		&task.Status, &task.Progress, &task.PromptSummary, &task.OutputURL, &task.LocalMediaID, &task.MimeType,
		&task.ErrorMsg, &task.Client, &task.CreatedAt, &task.UpdatedAt, &task.CompletedAt, &task.ExpiresAt,
	)
	if err != nil {
		return nil, err
	}
	task.FillURLAliases()
	return &task, nil
}

func (m *Manager) ListMediaTasks(modality string, limit int) ([]model.MediaTask, error) {
	if m == nil || m.db == nil {
		return []model.MediaTask{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var rows *sql.Rows
	var err error
	mod := strings.TrimSpace(strings.ToLower(modality))
	if mod != "" && mod != "all" {
		rows, err = m.db.Query(`
			SELECT id, modality, provider, model, upstream_task_id, status_url, response_url,
			       status, progress, prompt_summary, output_url, local_media_id, mime_type,
			       error_msg, client, created_at, updated_at, completed_at, expires_at
			FROM media_tasks
			WHERE modality = ?
			ORDER BY created_at DESC
			LIMIT ?
		`, mod, limit)
	} else {
		rows, err = m.db.Query(`
			SELECT id, modality, provider, model, upstream_task_id, status_url, response_url,
			       status, progress, prompt_summary, output_url, local_media_id, mime_type,
			       error_msg, client, created_at, updated_at, completed_at, expires_at
			FROM media_tasks
			ORDER BY created_at DESC
			LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.MediaTask, 0)
	for rows.Next() {
		var task model.MediaTask
		if scanErr := rows.Scan(
			&task.ID, &task.Modality, &task.Provider, &task.Model,
			&task.UpstreamTaskID, &task.StatusURL, &task.ResponseURL,
			&task.Status, &task.Progress, &task.PromptSummary, &task.OutputURL, &task.LocalMediaID, &task.MimeType,
			&task.ErrorMsg, &task.Client, &task.CreatedAt, &task.UpdatedAt, &task.CompletedAt, &task.ExpiresAt,
		); scanErr != nil {
			continue
		}
		task.FillURLAliases()
		out = append(out, task)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

func (m *Manager) PruneOldMediaTasks(retentionDays int) (int64, error) {
	if m == nil || m.db == nil || retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Unix()
	res, err := m.db.Exec(`DELETE FROM media_tasks WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

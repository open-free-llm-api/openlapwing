package metrics

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestMediaTasksPersistenceUpsertAndPrune(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	mm, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer mm.Close()

	// Insert video task with multi-byte UTF-8 prompt > 240 runes.
	longPrompt := strings.Repeat("山海日出画卷", 60)
	task := &model.MediaTask{
		ID:             "task_utf8_1",
		Modality:       "video",
		Provider:       "kie",
		Model:          "kling-v2",
		UpstreamTaskID: "up_123",
		StatusURL:      "/api/v1/jobs/recordInfo",
		Status:         model.MediaTaskStatusQueued,
		Progress:       10,
		PromptSummary:  longPrompt,
		ExpiresAt:      time.Now().Add(14 * 24 * time.Hour).Unix(),
	}
	if err := mm.SaveMediaTask(task); err != nil {
		t.Fatalf("SaveMediaTask: %v", err)
	}
	if !utf8.ValidString(task.PromptSummary) || len([]rune(task.PromptSummary)) > 241 {
		t.Fatalf("unexpected truncated summary: valid=%v runes=%d", utf8.ValidString(task.PromptSummary), len([]rune(task.PromptSummary)))
	}

	// Partial completion update must preserve upstream_task_id, status_url, and expires_at.
	partial := &model.MediaTask{
		ID:           "task_utf8_1",
		Modality:     "video",
		Provider:     "kie",
		Model:        "kling-v2",
		Status:       model.MediaTaskStatusCompleted,
		Progress:     100,
		OutputURL:    "https://cdn.kie.ai/v.mp4",
		LocalMediaID: "0123456789abcdef0123456789abcdef",
		MimeType:     "video/mp4",
	}
	if err := mm.SaveMediaTask(partial); err != nil {
		t.Fatalf("SaveMediaTask update: %v", err)
	}
	loaded, err := mm.GetMediaTask("task_utf8_1")
	if err != nil {
		t.Fatalf("GetMediaTask: %v", err)
	}
	if loaded.UpstreamTaskID != "up_123" || loaded.StatusURL != "/api/v1/jobs/recordInfo" || loaded.ExpiresAt == 0 || loaded.CompletedAt == 0 || loaded.VideoURL != "https://cdn.kie.ai/v.mp4" {
		t.Fatalf("upsert lost preserved fields: %+v", loaded)
	}

	// Stale in_progress write must NEVER regress a terminal completed task back to non-terminal.
	stale := &model.MediaTask{
		ID:       "task_utf8_1",
		Modality: "video",
		Provider: "kie",
		Model:    "kling-v2",
		Status:   model.MediaTaskStatusInProgress,
		Progress: 40,
	}
	if err := mm.SaveMediaTask(stale); err != nil {
		t.Fatalf("SaveMediaTask stale: %v", err)
	}
	afterStale, err := mm.GetMediaTask("task_utf8_1")
	if err != nil {
		t.Fatalf("GetMediaTask after stale: %v", err)
	}
	if afterStale.Status != model.MediaTaskStatusCompleted || afterStale.Progress != 100 {
		t.Fatalf("terminal status regressed by stale write: %+v", afterStale)
	}

	// Insert music task + old task for prune testing.
	oldTime := time.Now().AddDate(0, 0, -40).Unix()
	_ = mm.SaveMediaTask(&model.MediaTask{
		ID:        "task_music_1",
		Modality:  "music",
		Provider:  "kie",
		Model:     "suno-v5",
		Status:    model.MediaTaskStatusQueued,
		CreatedAt: time.Now().Unix(),
	})
	_ = mm.SaveMediaTask(&model.MediaTask{
		ID:        "task_old_video",
		Modality:  "video",
		Provider:  "fal",
		Model:     "fal-ai/veo3",
		Status:    model.MediaTaskStatusCompleted,
		CreatedAt: oldTime,
	})

	videos, err := mm.ListMediaTasks("video", 10)
	if err != nil || len(videos) != 2 {
		t.Fatalf("ListMediaTasks(video) = %d err=%v", len(videos), err)
	}
	music, err := mm.ListMediaTasks("music", 10)
	if err != nil || len(music) != 1 || music[0].ID != "task_music_1" {
		t.Fatalf("ListMediaTasks(music) = %+v err=%v", music, err)
	}
	all, err := mm.ListMediaTasks("all", 10)
	if err != nil || len(all) != 3 {
		t.Fatalf("ListMediaTasks(all) = %d err=%v", len(all), err)
	}

	pruned, err := mm.PruneOldMediaTasks(30)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneOldMediaTasks(30) = %d err=%v", pruned, err)
	}
	if _, err := mm.GetMediaTask("task_old_video"); err == nil {
		t.Fatalf("expected old media task deleted")
	}

	// Record multimodal request metric and verify QueryLogs returns modality/media_count/task_id.
	mm.RecordWithOptions(RecordOptions{
		Client:         "MCP Client",
		RequestedModel: "auto",
		Provider:       "mock",
		Model:          "gpt-image-1",
		Duration:       250 * time.Millisecond,
		Modality:       "image",
		MediaCount:     2,
		TaskID:         "task_utf8_1",
	})
	mm.Close()

	// Re-open to verify flushed SQLite row.
	mm2, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics reopen: %v", err)
	}
	defer mm2.Close()

	logs := mm2.QueryLogs(1, 20, "", "", "", "", "", "")
	if logs.Total != 1 || len(logs.Items) != 1 {
		t.Fatalf("expected 1 logged metric, got %+v", logs)
	}
	item := logs.Items[0]
	if item.Modality != "image" || item.MediaCount != 2 || item.TaskID != "task_utf8_1" {
		t.Fatalf("unexpected metric fields: %+v", item)
	}
	if imgLogs := mm2.QueryLogsWithFilters(1, 20, "", "", "", "", "", "image", "", ""); imgLogs.Total != 1 {
		t.Fatalf("expected 1 image log, got %d", imgLogs.Total)
	}
	if vidLogs := mm2.QueryLogsWithFilters(1, 20, "", "", "", "", "", "video", "", ""); vidLogs.Total != 0 {
		t.Fatalf("expected 0 video logs, got %d", vidLogs.Total)
	}
}

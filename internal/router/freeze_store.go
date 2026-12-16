package router

import (
	"database/sql"
	"encoding/json"
	"log"
	"strings"
	"time"
)

type persistedFreezeRow struct {
	ProviderKey string
	Until       time.Time
	Reason      string
	Level       int
	HitTimes    []time.Time
}

type freezeStore struct {
	db *sql.DB
}

func newFreezeStore(db *sql.DB) *freezeStore {
	if db == nil {
		return nil
	}
	schema := `
	CREATE TABLE IF NOT EXISTS provider_freezes (
		provider_key TEXT PRIMARY KEY,
		until_unix_ms INTEGER NOT NULL DEFAULT 0,
		reason TEXT NOT NULL DEFAULT 'rate_limit',
		level INTEGER NOT NULL DEFAULT 0,
		hit_times_json TEXT NOT NULL DEFAULT '[]',
		updated_at_unix_ms INTEGER NOT NULL DEFAULT 0
	);
	`
	if _, err := db.Exec(schema); err != nil {
		log.Printf("[Router] init provider_freezes table failed (falling back to memory-only): %v", err)
		return nil
	}
	return &freezeStore{db: db}
}

func (s *freezeStore) loadAll(now time.Time) []persistedFreezeRow {
	if s == nil || s.db == nil {
		return nil
	}
	rows, err := s.db.Query(`SELECT provider_key, until_unix_ms, reason, level, hit_times_json FROM provider_freezes`)
	if err != nil {
		log.Printf("[Router] load provider_freezes failed: %v", err)
		return nil
	}
	defer rows.Close()

	cutoff := now.Add(-rateLimitFreezeWindow)
	var out []persistedFreezeRow
	var staleKeys []string

	for rows.Next() {
		var key, reason, hitsJSON string
		var untilMs int64
		var level int
		if err := rows.Scan(&key, &untilMs, &reason, &level, &hitsJSON); err != nil {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}
		var until time.Time
		if untilMs > 0 {
			t := time.UnixMilli(untilMs)
			if t.After(now) {
				until = t
			}
		}
		var rawMs []int64
		_ = json.Unmarshal([]byte(hitsJSON), &rawMs)
		var hits []time.Time
		for _, ms := range rawMs {
			t := time.UnixMilli(ms)
			if !t.Before(cutoff) {
				hits = append(hits, t)
			}
		}
		if until.IsZero() && len(hits) == 0 {
			staleKeys = append(staleKeys, key)
			continue
		}
		if reason == "" {
			reason = FreezeReasonRateLimit
		}
		out = append(out, persistedFreezeRow{
			ProviderKey: key,
			Until:       until,
			Reason:      reason,
			Level:       level,
			HitTimes:    hits,
		})
	}
	for _, k := range staleKeys {
		s.delete(k)
	}
	return out
}

func (s *freezeStore) save(row persistedFreezeRow, now time.Time) {
	if s == nil || s.db == nil || strings.TrimSpace(row.ProviderKey) == "" {
		return
	}
	key := strings.ToLower(strings.TrimSpace(row.ProviderKey))
	var untilMs int64
	if row.Until.After(now) {
		untilMs = row.Until.UnixMilli()
	}
	msList := make([]int64, 0, len(row.HitTimes))
	for _, t := range row.HitTimes {
		msList = append(msList, t.UnixMilli())
	}
	hitsJSON, _ := json.Marshal(msList)
	reason := row.Reason
	if reason == "" {
		reason = FreezeReasonRateLimit
	}
	_, err := s.db.Exec(
		`INSERT INTO provider_freezes (provider_key, until_unix_ms, reason, level, hit_times_json, updated_at_unix_ms)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(provider_key) DO UPDATE SET
		   until_unix_ms = excluded.until_unix_ms,
		   reason = excluded.reason,
		   level = excluded.level,
		   hit_times_json = excluded.hit_times_json,
		   updated_at_unix_ms = excluded.updated_at_unix_ms`,
		key, untilMs, reason, row.Level, string(hitsJSON), now.UnixMilli(),
	)
	if err != nil {
		log.Printf("[Router] save provider_freeze(%s) failed: %v", key, err)
	}
}

func (s *freezeStore) delete(providerKey string) {
	if s == nil || s.db == nil || strings.TrimSpace(providerKey) == "" {
		return
	}
	key := strings.ToLower(strings.TrimSpace(providerKey))
	if _, err := s.db.Exec(`DELETE FROM provider_freezes WHERE provider_key = ?`, key); err != nil {
		log.Printf("[Router] delete provider_freeze(%s) failed: %v", key, err)
	}
}

func (s *freezeStore) deleteAll() {
	if s == nil || s.db == nil {
		return
	}
	if _, err := s.db.Exec(`DELETE FROM provider_freezes`); err != nil {
		log.Printf("[Router] clear provider_freezes failed: %v", err)
	}
}

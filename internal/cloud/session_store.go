package cloud

import (
	"database/sql"
	"encoding/json"
	"time"
)

type persistedSession struct {
	AutoSync       bool   `json:"auto_sync"`
	CatalogClaimed bool   `json:"catalog_claimed"`
	CatalogVersion string `json:"catalog_version,omitempty"`
	Token          string `json:"token"`
	UserID         string `json:"user_id,omitempty"`
	Email          string `json:"email,omitempty"`
	Name           string `json:"name,omitempty"`
	AvatarURL      string `json:"avatar_url,omitempty"`
	IsPro          bool   `json:"is_pro"`
	Plan           string `json:"plan,omitempty"`
	PlanExpiresAt  string `json:"plan_expires_at,omitempty"`
	LastSyncAt     int64  `json:"last_sync_at,omitempty"`
	ETag           string `json:"etag,omitempty"`
}

func initSessionSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS cloud_session (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		payload TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	)`)
	return err
}

func loadSessionFromDB(db *sql.DB) Session {
	if db == nil {
		return Session{}
	}
	if err := initSessionSchema(db); err != nil {
		return Session{}
	}
	var raw string
	if err := db.QueryRow(`SELECT payload FROM cloud_session WHERE id = 1`).Scan(&raw); err != nil || raw == "" {
		return Session{}
	}
	var ps persistedSession
	if err := json.Unmarshal([]byte(raw), &ps); err != nil || ps.Token == "" {
		return Session{}
	}
	return Session{
		LoggedIn: true,
		AutoSync: ps.AutoSync, CatalogClaimed: ps.CatalogClaimed, CatalogVersion: ps.CatalogVersion,
		Token:         ps.Token,
		UserID:        ps.UserID,
		Email:         ps.Email,
		Name:          ps.Name,
		AvatarURL:     ps.AvatarURL,
		IsPro:         ps.IsPro,
		Plan:          ps.Plan,
		PlanExpiresAt: ps.PlanExpiresAt,
		LastSyncAt:    ps.LastSyncAt,
		ETag:          ps.ETag,
	}
}

func saveSessionToDB(db *sql.DB, sess Session) error {
	if db == nil {
		return nil
	}
	if err := initSessionSchema(db); err != nil {
		return err
	}
	if !sess.LoggedIn || sess.Token == "" {
		_, err := db.Exec(`DELETE FROM cloud_session WHERE id = 1`)
		return err
	}
	ps := persistedSession{
		AutoSync: sess.AutoSync, CatalogClaimed: sess.CatalogClaimed, CatalogVersion: sess.CatalogVersion,
		Token:         sess.Token,
		UserID:        sess.UserID,
		Email:         sess.Email,
		Name:          sess.Name,
		AvatarURL:     sess.AvatarURL,
		IsPro:         sess.IsPro,
		Plan:          sess.Plan,
		PlanExpiresAt: sess.PlanExpiresAt,
		LastSyncAt:    sess.LastSyncAt,
		ETag:          sess.ETag,
	}
	b, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO cloud_session (id, payload, updated_at) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`,
		string(b), time.Now().Unix(),
	)
	return err
}

func clearSessionFromDB(db *sql.DB) error {
	if db == nil {
		return nil
	}
	if err := initSessionSchema(db); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM cloud_session WHERE id = 1`)
	return err
}

// LoadActiveSessionUID performs a lightweight read of the logged-in user_id
// from cloud_session without instantiating a full cloud.Manager.
func LoadActiveSessionUID(db *sql.DB) string {
	if db == nil {
		return ""
	}
	sess := loadSessionFromDB(db)
	if !sess.LoggedIn {
		return ""
	}
	return sess.UserID
}

// Per-account catalog version state keeps each account's last synced catalog date strictly isolated.
func initAccountCatalogState(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS cloud_account_catalog_state (
		user_id TEXT PRIMARY KEY,
		version TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL
	)`)
	return err
}

func loadCatalogVersionForUser(db *sql.DB, uid string) string {
	if db == nil || uid == "" {
		return ""
	}
	if err := initAccountCatalogState(db); err != nil {
		return ""
	}
	var version string
	_ = db.QueryRow(`SELECT version FROM cloud_account_catalog_state WHERE user_id = ?`, uid).Scan(&version)
	return version
}

func saveCatalogVersionForUser(db *sql.DB, uid, version string) error {
	if db == nil || uid == "" {
		return nil
	}
	if err := initAccountCatalogState(db); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO cloud_account_catalog_state(user_id, version, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET version = excluded.version, updated_at = excluded.updated_at`,
		uid, version, time.Now().Unix())
	return err
}

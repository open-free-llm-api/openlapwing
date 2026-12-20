package metrics

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func initMCPServersSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`
	CREATE TABLE IF NOT EXISTS mcp_servers (
		name TEXT PRIMARY KEY,
		transport TEXT NOT NULL,
		command TEXT DEFAULT '',
		args_json TEXT DEFAULT '[]',
		env_json TEXT DEFAULT '{}',
		url TEXT DEFAULT '',
		headers_json TEXT DEFAULT '{}',
		description TEXT DEFAULT '',
		agents_json TEXT DEFAULT '{}',
		hub_enabled INTEGER DEFAULT 1,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);`)
	return err
}

func scanMCPServer(scan func(dest ...interface{}) error) (*model.MCPServer, error) {
	var s model.MCPServer
	var argsJSON, envJSON, headersJSON, agentsJSON string
	var hub int
	if err := scan(&s.Name, &s.Transport, &s.Command, &argsJSON, &envJSON, &s.URL, &headersJSON, &s.Description, &agentsJSON, &hub, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(argsJSON), &s.Args)
	_ = json.Unmarshal([]byte(envJSON), &s.Env)
	_ = json.Unmarshal([]byte(headersJSON), &s.Headers)
	_ = json.Unmarshal([]byte(agentsJSON), &s.Agents)
	if s.Agents == nil {
		s.Agents = map[string]bool{}
	}
	s.HubEnabled = hub != 0
	return &s, nil
}

const mcpServerColumns = `name, transport, command, args_json, env_json, url, headers_json, description, agents_json, hub_enabled, created_at, updated_at`

// ListMCPServers returns all library servers ordered by name.
func (m *Manager) ListMCPServers() ([]model.MCPServer, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("metrics db unavailable")
	}
	rows, err := m.db.Query(`SELECT ` + mcpServerColumns + ` FROM mcp_servers ORDER BY name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.MCPServer, 0)
	for rows.Next() {
		s, err := scanMCPServer(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// GetMCPServer loads one library server by (case-insensitive) name.
func (m *Manager) GetMCPServer(name string) (*model.MCPServer, error) {
	if m == nil || m.db == nil {
		return nil, errors.New("metrics db unavailable")
	}
	row := m.db.QueryRow(`SELECT `+mcpServerColumns+` FROM mcp_servers WHERE name = ? COLLATE NOCASE`, strings.TrimSpace(name))
	return scanMCPServer(row.Scan)
}

// UpsertMCPServer creates or replaces a library server (validated first).
func (m *Manager) UpsertMCPServer(s *model.MCPServer) error {
	if m == nil || m.db == nil {
		return errors.New("metrics db unavailable")
	}
	if s == nil {
		return errors.New("nil MCP server")
	}
	s.Normalize()
	if err := s.Validate(); err != nil {
		return err
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Preserve existing canonical casing atomically inside the transaction so
	// concurrent case-insensitive upserts never collide on the BINARY PK.
	var existingName string
	if err := tx.QueryRow(`SELECT name FROM mcp_servers WHERE name = ? COLLATE NOCASE`, s.Name).Scan(&existingName); err == nil && existingName != "" {
		s.Name = existingName
	}
	argsJSON, _ := json.Marshal(s.Args)
	envJSON, _ := json.Marshal(s.Env)
	headersJSON, _ := json.Marshal(s.Headers)
	agentsJSON, _ := json.Marshal(s.Agents)
	now := time.Now().Unix()
	hub := 0
	if s.HubEnabled {
		hub = 1
	}
	if _, err := tx.Exec(`
	INSERT INTO mcp_servers (`+mcpServerColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(name) DO UPDATE SET
		transport=excluded.transport, command=excluded.command, args_json=excluded.args_json,
		env_json=excluded.env_json, url=excluded.url, headers_json=excluded.headers_json,
		description=excluded.description, agents_json=excluded.agents_json,
		hub_enabled=excluded.hub_enabled, updated_at=excluded.updated_at`,
		s.Name, s.Transport, s.Command, string(argsJSON), string(envJSON), s.URL, string(headersJSON),
		s.Description, string(agentsJSON), hub, now, now); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteMCPServer removes a library server; returns whether a row existed.
func (m *Manager) DeleteMCPServer(name string) (bool, error) {
	if m == nil || m.db == nil {
		return false, errors.New("metrics db unavailable")
	}
	res, err := m.db.Exec(`DELETE FROM mcp_servers WHERE name = ? COLLATE NOCASE`, strings.TrimSpace(name))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

package metrics

import (
	"path/filepath"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestMCPServerStoreCRUDAndValidation(t *testing.T) {
	m, err := InitMetrics(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	defer m.Close()

	srv := &model.MCPServer{
		Name: "fs", Command: "npx", Args: []string{"-y", "pkg", " "},
		Env: map[string]string{"TOKEN": "secret"}, Agents: map[string]bool{"codex": true}, HubEnabled: false,
	}
	if err := m.UpsertMCPServer(srv); err != nil {
		t.Fatalf("Upsert stdio: %v", err)
	}
	if srv.Transport != model.MCPTransportStdio || len(srv.Args) != 2 {
		t.Fatalf("Normalize not applied: %+v", srv)
	}
	web := &model.MCPServer{Name: "Web", Transport: "streamable-http", URL: "https://x.example/mcp", Headers: map[string]string{"Authorization": "Bearer t"}, HubEnabled: true}
	if err := m.UpsertMCPServer(web); err != nil {
		t.Fatalf("Upsert http: %v", err)
	}

	list, err := m.ListMCPServers()
	if err != nil || len(list) != 2 || list[0].Name != "fs" || list[1].Name != "Web" {
		t.Fatalf("ListMCPServers unexpected: %+v %v", list, err)
	}
	got, err := m.GetMCPServer("web") // case-insensitive
	if err != nil || got.Transport != model.MCPTransportHTTP || !got.HubEnabled || got.Headers["Authorization"] != "Bearer t" {
		t.Fatalf("GetMCPServer unexpected: %+v %v", got, err)
	}
	fs, _ := m.GetMCPServer("fs")
	if fs.Env["TOKEN"] != "secret" || !fs.Agents["codex"] || fs.HubEnabled {
		t.Fatalf("stdio server round-trip mismatch: %+v", fs)
	}

	// Update (upsert) changes fields.
	fs.Command = "uvx"
	fs.Agents["claude"] = true
	if err := m.UpsertMCPServer(fs); err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	fs2, _ := m.GetMCPServer("fs")
	if fs2.Command != "uvx" || !fs2.Agents["claude"] {
		t.Fatalf("update not persisted: %+v", fs2)
	}

	// Case-insensitive upsert must update existing row in place rather than inserting a duplicate.
	if err := m.UpsertMCPServer(&model.MCPServer{Name: "web", Transport: "http", URL: "https://updated.example/mcp"}); err != nil {
		t.Fatalf("case-insensitive upsert: %v", err)
	}
	listAfter, _ := m.ListMCPServers()
	if len(listAfter) != 2 {
		t.Fatalf("expected 2 rows without case duplicate, got %d: %+v", len(listAfter), listAfter)
	}
	webUpdated, _ := m.GetMCPServer("WEB")
	if webUpdated.Name != "Web" || webUpdated.URL != "https://updated.example/mcp" {
		t.Fatalf("case-insensitive update wrong: %+v", webUpdated)
	}

	for _, bad := range []*model.MCPServer{
		{Name: "bad name", Command: "x"},
		{Name: "nocmd"},
		{Name: "badurl", Transport: "http", URL: "ftp://x"},
		{Name: "badenv", Command: "x", Env: map[string]string{"A=B": "1"}},
		{Name: "badhdr", Transport: "http", URL: "https://x", Headers: map[string]string{"A:B": "1"}},
		{Name: "weird", Transport: "pigeon", Command: "x"},
	} {
		if err := m.UpsertMCPServer(bad); err == nil {
			t.Errorf("expected validation error for %+v", bad)
		}
	}
	if err := m.UpsertMCPServer(nil); err == nil {
		t.Fatalf("expected nil server error")
	}

	if existed, err := m.DeleteMCPServer("FS"); err != nil || !existed {
		t.Fatalf("Delete existing: %v %v", existed, err)
	}
	if existed, err := m.DeleteMCPServer("fs"); err != nil || existed {
		t.Fatalf("Delete missing: %v %v", existed, err)
	}
	if _, err := m.GetMCPServer("fs"); err == nil {
		t.Fatalf("expected missing server error")
	}

	var nilMgr *Manager
	if _, err := nilMgr.ListMCPServers(); err == nil {
		t.Fatalf("expected nil manager error")
	}
	if _, err := nilMgr.GetMCPServer("x"); err == nil {
		t.Fatalf("expected nil manager get error")
	}
	if _, err := nilMgr.DeleteMCPServer("x"); err == nil {
		t.Fatalf("expected nil manager delete error")
	}
	if err := nilMgr.UpsertMCPServer(srv); err == nil {
		t.Fatalf("expected nil manager upsert error")
	}
}

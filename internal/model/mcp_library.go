package model

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	MCPTransportStdio = "stdio"
	MCPTransportHTTP  = "http"
)

var mcpServerNameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// MCPServer is one entry in the user's local MCP library. Env/Headers may contain secrets and are
// persisted only in the SQLite gateway database (never in config.toml).
type MCPServer struct {
	Name        string            `json:"name"`
	Transport   string            `json:"transport"`
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	URL         string            `json:"url,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Description string            `json:"description,omitempty"`
	// Agents is the desired per-agent enablement matrix (agent id -> enabled).
	Agents map[string]bool `json:"agents,omitempty"`
	// HubEnabled exposes this (HTTP) server through the Lapwing MCP Hub.
	HubEnabled bool  `json:"hub_enabled"`
	CreatedAt  int64 `json:"created_at,omitempty"`
	UpdatedAt  int64 `json:"updated_at,omitempty"`
}

// ValidateMCPServerName reports whether name is safe to use as a config key in every supported agent.
func ValidateMCPServerName(name string) error {
	if !mcpServerNameRegex.MatchString(name) {
		return fmt.Errorf("invalid MCP server name %q (use 1-64 letters, digits, '-' or '_', starting with a letter or digit)", name)
	}
	return nil
}

// Normalize trims fields and infers the transport when omitted.
func (s *MCPServer) Normalize() {
	s.Name = strings.TrimSpace(s.Name)
	s.Transport = strings.ToLower(strings.TrimSpace(s.Transport))
	s.Command = strings.TrimSpace(s.Command)
	s.URL = strings.TrimSpace(s.URL)
	s.Description = strings.TrimSpace(s.Description)
	if s.Transport == "" {
		if s.URL != "" {
			s.Transport = MCPTransportHTTP
		} else {
			s.Transport = MCPTransportStdio
		}
	}
	if s.Transport == "streamable-http" || s.Transport == "sse" || s.Transport == "remote" {
		s.Transport = MCPTransportHTTP
	}
	cleanArgs := make([]string, 0, len(s.Args))
	for _, a := range s.Args {
		if strings.TrimSpace(a) != "" {
			cleanArgs = append(cleanArgs, a)
		}
	}
	s.Args = cleanArgs
	if s.Transport == MCPTransportHTTP {
		s.Command = ""
		s.Args = nil
		s.Env = nil
	} else {
		s.URL = ""
		s.Headers = nil
	}
	if s.Agents == nil {
		s.Agents = map[string]bool{}
	}
}

// Validate checks the server definition is complete and safe to write into agent configs.
func (s *MCPServer) Validate() error {
	if err := ValidateMCPServerName(s.Name); err != nil {
		return err
	}
	switch s.Transport {
	case MCPTransportStdio:
		if s.Command == "" {
			return fmt.Errorf("stdio MCP server %q requires a command", s.Name)
		}
	case MCPTransportHTTP:
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("HTTP MCP server %q requires a valid http(s) URL", s.Name)
		}
	default:
		return fmt.Errorf("unsupported MCP transport %q", s.Transport)
	}
	for k := range s.Env {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\n\r") {
			return fmt.Errorf("invalid environment variable name %q", k)
		}
	}
	for k := range s.Headers {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, ":\n\r") {
			return fmt.Errorf("invalid header name %q", k)
		}
	}
	return nil
}

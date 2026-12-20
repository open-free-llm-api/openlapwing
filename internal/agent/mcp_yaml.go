package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Lossless, comment-preserving editing of Hermes Agent's top-level `mcp_servers:` YAML mapping.
// Only the targeted server entry (and, when needed, the section header) is touched.

const hermesMCPKey = "mcp_servers"

var yamlPlainKeyRegex = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

type hermesMCPSection struct {
	found       bool
	hdr         int    // header line index
	scalar      string // inline value after "mcp_servers:" (e.g. "{}" or "null"); "" for block form
	lastChild   int    // index of the last content line inside the section (== hdr when empty)
	childIndent int    // indent of server entries (0 when no entries yet)
}

type hermesMCPEntry struct {
	name       string
	start, end int // [start, end) line range
}

func yamlQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func yamlKey(k string) string {
	if yamlPlainKeyRegex.MatchString(k) {
		return k
	}
	return yamlQuote(k)
}

func isYAMLBlankOrComment(line string) bool {
	t := strings.TrimSpace(line)
	return t == "" || strings.HasPrefix(t, "#")
}

func locateHermesMCPSection(lines []string) hermesMCPSection {
	for i, line := range lines {
		if isYAMLBlankOrComment(line) || leadingIndentLen(line) != 0 {
			continue
		}
		key, val, ok := splitYAMLKeyValue(strings.TrimSpace(line))
		if !ok || key != hermesMCPKey {
			continue
		}
		sec := hermesMCPSection{found: true, hdr: i, lastChild: i, scalar: val}
		for j := i + 1; j < len(lines); j++ {
			if isYAMLBlankOrComment(lines[j]) {
				continue
			}
			if leadingIndentLen(lines[j]) == 0 {
				break
			}
			sec.lastChild = j
			if sec.childIndent == 0 {
				sec.childIndent = leadingIndentLen(lines[j])
			}
		}
		return sec
	}
	return hermesMCPSection{}
}

func hermesMCPEntries(lines []string, sec hermesMCPSection) []hermesMCPEntry {
	var out []hermesMCPEntry
	for j := sec.hdr + 1; j <= sec.lastChild; j++ {
		line := lines[j]
		if isYAMLBlankOrComment(line) || leadingIndentLen(line) != sec.childIndent {
			continue
		}
		key, _, ok := splitYAMLKeyValue(strings.TrimSpace(line))
		if !ok {
			continue
		}
		if n := len(out); n > 0 {
			end := j
			for end-1 > out[n-1].start && isYAMLBlankOrComment(lines[end-1]) {
				end--
			}
			out[n-1].end = end
		}
		out = append(out, hermesMCPEntry{name: key, start: j, end: sec.lastChild + 1})
	}
	return out
}

func parseYAMLFlowList(raw string) []string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	var items []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			items = append(items, unquoteYAMLScalar(t))
		}
		cur.Reset()
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case inDouble:
			cur.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
		case inSingle:
			cur.WriteByte(ch)
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					cur.WriteByte(s[i+1])
					i++
				} else {
					inSingle = false
				}
			}
		case ch == '"':
			inDouble = true
			cur.WriteByte(ch)
		case ch == '\'':
			inSingle = true
			cur.WriteByte(ch)
		case ch == ',':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return items
}

func parseHermesInlineFlowEntry(raw string, spec *MCPServerSpec) bool {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return false
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return false
	}
	// Split top-level comma-separated key:value pairs respecting nested [] / {} and quotes.
	var parts []string
	var cur strings.Builder
	depth := 0
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			parts = append(parts, t)
		}
		cur.Reset()
	}
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		switch {
		case inDouble:
			cur.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
		case inSingle:
			cur.WriteByte(ch)
			if ch == '\'' {
				if i+1 < len(inner) && inner[i+1] == '\'' {
					cur.WriteByte(inner[i+1])
					i++
				} else {
					inSingle = false
				}
			}
		case ch == '"':
			inDouble = true
			cur.WriteByte(ch)
		case ch == '\'':
			inSingle = true
			cur.WriteByte(ch)
		case ch == '[' || ch == '{':
			depth++
			cur.WriteByte(ch)
		case ch == ']' || ch == '}':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(ch)
		case ch == ',' && depth == 0:
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	for _, part := range parts {
		k, v, ok := splitYAMLKeyValue(part)
		if !ok {
			continue
		}
		switch k {
		case "command":
			spec.Command = unquoteYAMLScalar(v)
		case "url":
			spec.URL = unquoteYAMLScalar(v)
		case "args":
			if strings.HasPrefix(v, "[") {
				spec.Args = parseYAMLFlowList(v)
			}
		case "env":
			if strings.HasPrefix(v, "{") {
				if m := parseYAMLFlowMap(v); len(m) > 0 {
					spec.Env = m
				}
			}
		case "headers", "http_headers":
			if strings.HasPrefix(v, "{") {
				if m := parseYAMLFlowMap(v); len(m) > 0 {
					spec.Headers = m
				}
			}
		}
	}
	return true
}

func parseHermesMCPEntry(lines []string, e hermesMCPEntry) (MCPServerSpec, bool) {
	spec := MCPServerSpec{Name: e.name}
	// Handle single-line YAML flow-mapping entries such as: github: { command: npx, args: ["-y", "pkg"] }
	if e.start >= 0 && e.start < len(lines) {
		if _, inlineVal, ok := splitYAMLKeyValue(strings.TrimSpace(lines[e.start])); ok && strings.HasPrefix(inlineVal, "{") {
			parseHermesInlineFlowEntry(inlineVal, &spec)
		}
	}
	body := lines[e.start+1 : e.end]
	fieldIndent := -1
	for i := 0; i < len(body); {
		line := body[i]
		if isYAMLBlankOrComment(line) {
			i++
			continue
		}
		ind := leadingIndentLen(line)
		if fieldIndent < 0 {
			fieldIndent = ind
		}
		key, raw, ok := splitYAMLKeyValue(strings.TrimSpace(line))
		if ind != fieldIndent || !ok {
			i++
			continue
		}
		j := i + 1
		var child []string
		for j < len(body) {
			cl := body[j]
			if isYAMLBlankOrComment(cl) {
				j++
				continue
			}
			ci := leadingIndentLen(cl)
			if ci > fieldIndent || (ci == fieldIndent && strings.HasPrefix(strings.TrimSpace(cl), "- ")) {
				child = append(child, cl)
				j++
				continue
			}
			break
		}
		switch key {
		case "command":
			spec.Command = unquoteYAMLScalar(raw)
		case "url":
			spec.URL = unquoteYAMLScalar(raw)
		case "args":
			if strings.HasPrefix(raw, "[") {
				spec.Args = parseYAMLFlowList(raw)
			} else {
				for _, cl := range child {
					if t := strings.TrimSpace(cl); strings.HasPrefix(t, "- ") {
						spec.Args = append(spec.Args, unquoteYAMLScalar(stripYAMLInlineComment(strings.TrimSpace(t[2:]))))
					}
				}
			}
		case "env", "headers", "http_headers":
			var m map[string]string
			if strings.HasPrefix(raw, "{") {
				m = parseYAMLFlowMap(raw)
			} else {
				m = map[string]string{}
				for _, cl := range child {
					if k, v, ok := splitYAMLKeyValue(strings.TrimSpace(cl)); ok {
						m[k] = unquoteYAMLScalar(v)
					}
				}
			}
			if len(m) > 0 {
				if key == "env" {
					spec.Env = m
				} else {
					spec.Headers = m
				}
			}
		}
		i = j
	}
	switch {
	case strings.TrimSpace(spec.URL) != "":
		spec.Transport = "http"
	case strings.TrimSpace(spec.Command) != "":
		spec.Transport = "stdio"
	default:
		return spec, false
	}
	return spec, mcpSpecNameRegex.MatchString(spec.Name)
}

func parseHermesMCPSpecs(body []byte) ([]MCPServerSpec, error) {
	if err := validateSimpleYAMLIndentation(body); err != nil {
		return nil, fmt.Errorf("malformed Hermes config.yaml: %w", err)
	}
	lines := splitYAMLLines(body)
	sec := locateHermesMCPSection(lines)
	if !sec.found || sec.childIndent == 0 {
		return nil, nil
	}
	var out []MCPServerSpec
	for _, e := range hermesMCPEntries(lines, sec) {
		if spec, ok := parseHermesMCPEntry(lines, e); ok {
			out = append(out, spec)
		}
	}
	return out, nil
}

func renderHermesMCPEntry(spec MCPServerSpec, ci string) []string {
	ci2 := ci + "  "
	ci3 := ci2 + "  "
	lines := []string{ci + yamlKey(spec.Name) + ":"}
	writeMap := func(key string, m map[string]string) {
		if len(m) == 0 {
			return
		}
		lines = append(lines, ci2+key+":")
		for _, k := range sortedKeys(m) {
			lines = append(lines, ci3+yamlKey(k)+": "+yamlQuote(m[k]))
		}
	}
	if spec.Transport == "http" {
		lines = append(lines, ci2+"url: "+yamlQuote(strings.TrimSpace(spec.URL)))
		writeMap("headers", spec.Headers)
		return lines
	}
	lines = append(lines, ci2+"command: "+yamlQuote(strings.TrimSpace(spec.Command)))
	if len(spec.Args) > 0 {
		parts := make([]string, 0, len(spec.Args))
		for _, a := range spec.Args {
			parts = append(parts, yamlQuote(a))
		}
		lines = append(lines, ci2+"args: ["+strings.Join(parts, ", ")+"]")
	}
	writeMap("env", spec.Env)
	return lines
}

func joinYAMLLines(lines []string, nl string) []byte {
	return []byte(strings.Join(lines, nl) + nl)
}

func removeHermesEntryLines(lines []string, name string) ([]string, bool, error) {
	sec := locateHermesMCPSection(lines)
	if !sec.found {
		return lines, false, nil
	}
	if sec.scalar != "" && sec.scalar != "{}" && sec.scalar != "null" && sec.scalar != "~" {
		return nil, false, fmt.Errorf("refusing to modify Hermes config: unsupported inline %s value %q", hermesMCPKey, sec.scalar)
	}
	entries := hermesMCPEntries(lines, sec)
	for idx, e := range entries {
		if !strings.EqualFold(e.name, name) {
			continue
		}
		out := append(append([]string{}, lines[:e.start]...), lines[e.end:]...)
		if len(entries) == 1 {
			// Section is now empty: drop the header too.
			out = append(append([]string{}, out[:sec.hdr]...), out[sec.hdr+1:]...)
		}
		_ = idx
		return out, true, nil
	}
	return lines, false, nil
}

func removeHermesMCPYAML(raw []byte, name string) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	if err := validateSimpleYAMLIndentation(raw); err != nil {
		return nil, fmt.Errorf("refusing to modify malformed Hermes config.yaml: %w", err)
	}
	nl := detectYAMLNewline(raw)
	lines := splitYAMLLines(raw)
	out, removed, err := removeHermesEntryLines(lines, name)
	if err != nil {
		return nil, err
	}
	if !removed {
		return raw, nil
	}
	res := joinYAMLLines(out, nl)
	if err := validateSimpleYAMLIndentation(res); err != nil {
		return nil, fmt.Errorf("aborted Hermes MCP removal due to invalid resulting YAML: %w", err)
	}
	return res, nil
}

func applyHermesMCPYAML(raw []byte, spec MCPServerSpec) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := validateSimpleYAMLIndentation(raw); err != nil {
			return nil, fmt.Errorf("refusing to modify malformed Hermes config.yaml: %w", err)
		}
	}
	nl := detectYAMLNewline(raw)
	lines := splitYAMLLines(raw)
	lines, _, err := removeHermesEntryLines(lines, spec.Name)
	if err != nil {
		return nil, err
	}

	sec := locateHermesMCPSection(lines)
	var out []string
	switch {
	case !sec.found:
		out = append(out, lines...)
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, hermesMCPKey+":")
		out = append(out, renderHermesMCPEntry(spec, "  ")...)
	default:
		ci := strings.Repeat(" ", sec.childIndent)
		if sec.childIndent == 0 {
			ci = "  "
		}
		entry := renderHermesMCPEntry(spec, ci)
		insertAt := sec.lastChild + 1
		out = append(out, lines[:sec.hdr]...)
		if sec.scalar != "" { // "mcp_servers: {}" / "null" → expand to block form
			out = append(out, hermesMCPKey+":")
		} else {
			out = append(out, lines[sec.hdr])
		}
		out = append(out, lines[sec.hdr+1:insertAt]...)
		out = append(out, entry...)
		out = append(out, lines[insertAt:]...)
	}
	res := joinYAMLLines(out, nl)
	if err := validateSimpleYAMLIndentation(res); err != nil {
		return nil, fmt.Errorf("aborted Hermes MCP patch due to invalid YAML: %w", err)
	}
	// Self-check: the new entry must parse back to the spec we meant to write.
	specs, err := parseHermesMCPSpecs(res)
	if err != nil {
		return nil, err
	}
	for _, s := range specs {
		if strings.EqualFold(s.Name, spec.Name) {
			if !SpecsEquivalent(s, spec) {
				return nil, errors.New("aborted Hermes MCP patch: written entry failed read-back verification")
			}
			return res, nil
		}
	}
	return nil, errors.New("aborted Hermes MCP patch: entry missing after write")
}

func parseYAMLFlowMap(raw string) map[string]string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	out := map[string]string{}
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		t := strings.TrimSpace(cur.String())
		cur.Reset()
		if t == "" {
			return
		}
		if k, v, ok := splitYAMLKeyValue(t); ok {
			out[k] = unquoteYAMLScalar(v)
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case inDouble:
			cur.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
		case inSingle:
			cur.WriteByte(ch)
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					cur.WriteByte(s[i+1])
					i++
				} else {
					inSingle = false
				}
			}
		case ch == '"':
			inDouble = true
			cur.WriteByte(ch)
		case ch == '\'':
			inSingle = true
			cur.WriteByte(ch)
		case ch == ',':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return out
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

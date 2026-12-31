package adapter

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/trace"
	"log"
	"strings"
	"sync"
)

var sigStore signatureStore

// SanitizeAnthropicToolCallID normalizes a tool call ID to Anthropic's ^[a-zA-Z0-9_-]+$ charset.
func SanitizeAnthropicToolCallID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(id))
	changed := false
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
			changed = true
		}
	}
	if !changed {
		return id
	}
	return b.String()
}


type signatureEntry struct {
	Part        model.GeminiPart
	PrefixParts []model.GeminiPart
	Provider    string
	Model       string
}

type reasoningCacheEntry struct {
	Reasoning string
	Provider  string
	Model     string
}

type signatureStore struct {
	mu        sync.RWMutex
	entries   map[string]signatureEntry      // L1 in-memory cache for Gemini thoughtSignature
	reasoning map[string]reasoningCacheEntry // L1 in-memory cache for OpenAI-compat reasoning_content
	db        *sql.DB
	ready     bool
}

// InitSignatureStore creates the thought_signatures table and loads existing
// entries into the L1 cache. Call once at startup after the DB is ready.
func InitSignatureStore(db *sql.DB) {
	sigStore.mu.Lock()
	defer sigStore.mu.Unlock()
	sigStore.db = db
	sigStore.entries = make(map[string]signatureEntry)
	sigStore.reasoning = make(map[string]reasoningCacheEntry)
	sigStore.ready = true

	if db == nil {
		return
	}

	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS thought_signatures (
		call_id    TEXT PRIMARY KEY,
		signature  TEXT NOT NULL DEFAULT '',
		fn_name    TEXT NOT NULL DEFAULT '',
		fn_id      TEXT NOT NULL DEFAULT '',
		provider   TEXT NOT NULL DEFAULT '',
		model      TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		log.Printf("[Signatures] failed to create thought_signatures table: %v", err)
		return
	}
	// Backfill columns for legacy schemas.
	_, _ = db.Exec(`ALTER TABLE thought_signatures ADD COLUMN provider TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE thought_signatures ADD COLUMN model TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE thought_signatures ADD COLUMN prefix_parts TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`DELETE FROM thought_signatures WHERE created_at < datetime('now', '-7 days')`)

	_, _ = db.Exec(`CREATE TABLE IF NOT EXISTS tool_call_reasoning (
		call_id    TEXT PRIMARY KEY,
		reasoning  TEXT NOT NULL DEFAULT '',
		provider   TEXT NOT NULL DEFAULT '',
		model      TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	_, _ = db.Exec(`DELETE FROM tool_call_reasoning WHERE created_at < datetime('now', '-7 days')`)
	if rRows, rErr := db.Query(`SELECT call_id, reasoning, provider, model FROM tool_call_reasoning ORDER BY created_at DESC LIMIT 5000`); rErr == nil {
		for rRows.Next() {
			var cid, rTxt, prov, mdl string
			if err := rRows.Scan(&cid, &rTxt, &prov, &mdl); err == nil && cid != "" && rTxt != "" {
				sigStore.reasoning[cid] = reasoningCacheEntry{Reasoning: rTxt, Provider: prov, Model: mdl}
			}
		}
		rRows.Close()
	}

	rows, err := db.Query(`SELECT call_id, signature, fn_name, fn_id, provider, model, prefix_parts FROM thought_signatures ORDER BY created_at DESC LIMIT 5000`)
	if err != nil {
		return
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, sig, name, fnID, prov, mdl, prefixJSON string
		if err := rows.Scan(&id, &sig, &name, &fnID, &prov, &mdl, &prefixJSON); err == nil {
			var prefix []model.GeminiPart
			if prefixJSON != "" {
				_ = json.Unmarshal([]byte(prefixJSON), &prefix)
			}
			sigStore.entries[id] = signatureEntry{
				Part: model.GeminiPart{
					ThoughtSignature: sig,
					FunctionCall:     &model.GeminiFunctionCall{ID: fnID, Name: name},
				},
				PrefixParts: prefix,
				Provider:    prov,
				Model:       mdl,
			}
			n++
		}
	}
	if n > 0 {
		log.Printf("[Signatures] loaded %d cached thought signatures from SQLite", n)
	}
}

func rememberGeminiCall(id string, part model.GeminiPart) {
	rememberGeminiCallWithOrigin(id, part, "", "")
}

func rememberGeminiCallWithProvider(id string, part model.GeminiPart, provider string) {
	rememberGeminiCallWithOrigin(id, part, provider, "")
}

func rememberGeminiCallWithOrigin(id string, part model.GeminiPart, provider, modelName string) {
	rememberGeminiCallWithPrefixOrigin(id, part, nil, provider, modelName)
}

func rememberGeminiCallWithPrefixOrigin(id string, part model.GeminiPart, prefixParts []model.GeminiPart, provider, modelName string) {
	if part.FunctionCall == nil {
		return
	}
	var copiedPrefix []model.GeminiPart
	if len(prefixParts) > 0 {
		copiedPrefix = make([]model.GeminiPart, len(prefixParts))
		copy(copiedPrefix, prefixParts)
	}
	entry := signatureEntry{
		Part: model.GeminiPart{
			ThoughtSignature: part.ThoughtSignature,
			FunctionCall:     &model.GeminiFunctionCall{ID: part.FunctionCall.ID, Name: part.FunctionCall.Name},
		},
		PrefixParts: copiedPrefix,
		Provider:    provider,
		Model:       NormalizeModel(modelName),
	}

	sigStore.mu.Lock()
	if sigStore.entries == nil {
		sigStore.entries = make(map[string]signatureEntry)
	}
	if len(sigStore.entries) >= 5000 {
		for k := range sigStore.entries {
			delete(sigStore.entries, k)
			break
		}
	}
	sigStore.entries[id] = entry
	if sanID := SanitizeAnthropicToolCallID(id); sanID != "" && sanID != id {
		sigStore.entries[sanID] = entry
	}
	db := sigStore.db
	sigStore.mu.Unlock()

	if db != nil {
		prefixJSON := ""
		if len(copiedPrefix) > 0 {
			if b, err := json.Marshal(copiedPrefix); err == nil {
				prefixJSON = string(b)
			}
		}
		_, _ = db.Exec(
			`INSERT OR REPLACE INTO thought_signatures (call_id, signature, fn_name, fn_id, provider, model, prefix_parts) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, part.ThoughtSignature, part.FunctionCall.Name, part.FunctionCall.ID, provider, entry.Model, prefixJSON,
		)
		if sanID := SanitizeAnthropicToolCallID(id); sanID != "" && sanID != id {
			_, _ = db.Exec(
				`INSERT OR REPLACE INTO thought_signatures (call_id, signature, fn_name, fn_id, provider, model, prefix_parts) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				sanID, part.ThoughtSignature, part.FunctionCall.Name, part.FunctionCall.ID, provider, entry.Model, prefixJSON,
			)
		}
	}
}

func recalledGeminiCall(id string) model.GeminiPart {
	part, _, _ := recalledGeminiCallWithOrigin(id)
	return part
}

// RecalledThoughtSignature returns the cached thoughtSignature for a Gemini tool call ID, if any.
func RecalledThoughtSignature(id string) string {
	if id == "" {
		return ""
	}
	return recalledGeminiCall(id).ThoughtSignature
}

func recalledGeminiCallWithOrigin(id string) (model.GeminiPart, string, string) {
	sigStore.mu.RLock()
	entry, ok := sigStore.entries[id]
	if !ok {
		if sanID := SanitizeAnthropicToolCallID(id); sanID != "" && sanID != id {
			entry, ok = sigStore.entries[sanID]
		}
	}
	db := sigStore.db
	sigStore.mu.RUnlock()
	if ok {
		return entry.Part, entry.Provider, entry.Model
	}

	if db != nil {
		var sig, name, fnID, prov, mdl, prefixJSON string
		if err := db.QueryRow(
			`SELECT signature, fn_name, fn_id, provider, model, prefix_parts FROM thought_signatures WHERE call_id = ?`, id,
		).Scan(&sig, &name, &fnID, &prov, &mdl, &prefixJSON); err == nil {
			var prefix []model.GeminiPart
			if prefixJSON != "" {
				_ = json.Unmarshal([]byte(prefixJSON), &prefix)
			}
			entry = signatureEntry{
				Part: model.GeminiPart{
					ThoughtSignature: sig,
					FunctionCall:     &model.GeminiFunctionCall{ID: fnID, Name: name},
				},
				PrefixParts: prefix,
				Provider:    prov,
				Model:       mdl,
			}
			sigStore.mu.Lock()
			if sigStore.entries == nil {
				sigStore.entries = make(map[string]signatureEntry)
			}
			if len(sigStore.entries) >= 5000 {
				for k := range sigStore.entries {
					delete(sigStore.entries, k)
					break
				}
			}
			sigStore.entries[id] = entry
			sigStore.mu.Unlock()
			return entry.Part, entry.Provider, entry.Model
		}
	}
	return model.GeminiPart{}, "", ""
}

func recalledGeminiPrefixParts(id string) []model.GeminiPart {
	if id == "" {
		return nil
	}
	sigStore.mu.RLock()
	entry, ok := sigStore.entries[id]
	sigStore.mu.RUnlock()
	if !ok {
		_, _, _ = recalledGeminiCallWithOrigin(id)
		sigStore.mu.RLock()
		entry, ok = sigStore.entries[id]
		sigStore.mu.RUnlock()
	}
	if !ok || len(entry.PrefixParts) == 0 {
		return nil
	}
	out := make([]model.GeminiPart, len(entry.PrefixParts))
	copy(out, entry.PrefixParts)
	return out
}

func assistantTextReasoningKey(priorMsgs []model.ChatMessage, text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || len(priorMsgs) == 0 {
		return ""
	}
	h := sha256.New()
	hasContext := false
	for _, m := range priorMsgs {
		if m.Role == "system" || m.Role == "developer" {
			continue
		}
		hasContext = true
		h.Write([]byte(m.Role))
		h.Write([]byte{0})
		h.Write([]byte(strings.TrimSpace(m.Content)))
		h.Write([]byte{0})
		if m.ToolCallID != "" {
			h.Write([]byte(m.ToolCallID))
		}
		for _, tc := range m.ToolCalls {
			h.Write([]byte{0})
			h.Write([]byte(tc.ID))
			h.Write([]byte{0})
			h.Write([]byte(tc.Function.Name))
		}
		h.Write([]byte{'\n'})
	}
	if !hasContext {
		return ""
	}
	h.Write([]byte{0})
	h.Write([]byte(trimmed))
	return "txt_" + hex.EncodeToString(h.Sum(nil)[:12])
}

func rememberAssistantReasoning(priorMsgs []model.ChatMessage, calls []model.OpenAIToolCall, text, reasoningText, provider, modelName string) {
	if reasoningText == "" {
		return
	}
	if len(calls) > 0 {
		rememberToolCallReasoning(calls, reasoningText, provider, modelName)
		return
	}
	if key := assistantTextReasoningKey(priorMsgs, text); key != "" {
		rememberToolCallReasoning([]model.OpenAIToolCall{{ID: key}}, reasoningText, provider, modelName)
	}
}

func rememberToolCallReasoning(calls []model.OpenAIToolCall, reasoningText, provider, modelName string) {
	if len(calls) == 0 || reasoningText == "" {
		return
	}
	cleanModel := NormalizeModel(modelName)
	sigStore.mu.Lock()
	if sigStore.reasoning == nil {
		sigStore.reasoning = make(map[string]reasoningCacheEntry)
	}
	var savedIDs []string
	for _, tc := range calls {
		if tc.ID == "" {
			continue
		}
		if len(sigStore.reasoning) >= 5000 {
			for k := range sigStore.reasoning {
				delete(sigStore.reasoning, k)
				break
			}
		}
		rEntry := reasoningCacheEntry{
			Reasoning: reasoningText,
			Provider:  provider,
			Model:     cleanModel,
		}
		sigStore.reasoning[tc.ID] = rEntry
		savedIDs = append(savedIDs, tc.ID)
		if sanID := SanitizeAnthropicToolCallID(tc.ID); sanID != "" && sanID != tc.ID {
			sigStore.reasoning[sanID] = rEntry
			savedIDs = append(savedIDs, sanID)
		}
	}
	db := sigStore.db
	sigStore.mu.Unlock()

	if db != nil {
		for _, cid := range savedIDs {
			_, _ = db.Exec(
				`INSERT OR REPLACE INTO tool_call_reasoning (call_id, reasoning, provider, model) VALUES (?, ?, ?, ?)`,
				cid, reasoningText, provider, cleanModel,
			)
		}
	}
}

func recalledToolCallReasoning(id, provider, modelName string) string {
	if id == "" {
		return ""
	}
	cleanModel := NormalizeModel(modelName)
	sigStore.mu.RLock()
	entry, ok := sigStore.reasoning[id]
	if !ok {
		if sanID := SanitizeAnthropicToolCallID(id); sanID != "" && sanID != id {
			entry, ok = sigStore.reasoning[sanID]
		}
	}
	db := sigStore.db
	sigStore.mu.RUnlock()
	if !ok && db != nil {
		var rTxt, prov, mdl string
		if err := db.QueryRow(`SELECT reasoning, provider, model FROM tool_call_reasoning WHERE call_id = ?`, id).Scan(&rTxt, &prov, &mdl); err == nil && rTxt != "" {
			entry = reasoningCacheEntry{Reasoning: rTxt, Provider: prov, Model: mdl}
			ok = true
			sigStore.mu.Lock()
			if sigStore.reasoning == nil {
				sigStore.reasoning = make(map[string]reasoningCacheEntry)
			}
			if len(sigStore.reasoning) < 5000 {
				sigStore.reasoning[id] = entry
			}
			sigStore.mu.Unlock()
		}
	}
	if !ok {
		return ""
	}
	if provider != "" && entry.Provider != "" && entry.Provider != provider {
		return ""
	}
	if cleanModel != "" && entry.Model != "" && entry.Model != cleanModel {
		return ""
	}
	return entry.Reasoning
}

func TraceToolHistory(ctx context.Context, req model.CodexRequest) {
	for _, m := range RequestMessages(req) {
		for _, tc := range m.ToolCalls {
			saved := recalledGeminiCall(tc.ID)
			trace.Event(ctx, "tool.history", map[string]interface{}{"call_id": tc.ID, "signature_cache_hit": saved.FunctionCall != nil, "signature_present": saved.ThoughtSignature != ""})
		}
		if m.ToolCallID != "" {
			trace.Event(ctx, "tool.result", map[string]interface{}{"call_id": m.ToolCallID})
		}
	}
}

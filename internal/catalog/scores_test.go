package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestEmbeddedBaselineAndMatching(t *testing.T) {
	store := NewScoreStore(t.TempDir(), nil, "")
	meta := store.Meta()
	if meta.ModelCount < 200 {
		t.Fatalf("expected >= 200 baseline models, got %d", meta.ModelCount)
	}

	// Direct canonical match: gemini-helium
	helium, ok := store.Lookup("gemini-helium")
	if !ok {
		t.Fatalf("expected gemini-helium to match baseline")
	}
	if helium.AAIntelligence == nil || *helium.AAIntelligence != 55 {
		t.Fatalf("expected gemini-helium aa_intelligence=55, got %v", helium.AAIntelligence)
	}
	if helium.AASpeed == nil || *helium.AASpeed != 243 {
		t.Fatalf("expected gemini-helium aa_speed=243, got %v", helium.AASpeed)
	}
	if helium.Tier != "S" || !helium.Free || helium.FreeLLMPath == "" {
		t.Fatalf("unexpected gemini-helium metadata: %+v", helium)
	}
	hasAgentic := false
	for _, c := range helium.Categories {
		if c == "agentic" {
			hasAgentic = true
			break
		}
	}
	if !hasAgentic {
		t.Fatalf("expected gemini-helium categories to include agentic, got %v", helium.Categories)
	}

	// Cross-provider normalized matches
	cases := []struct {
		raw      string
		wantTier string
	}{
		{"openrouter/google/gemini-helium:free", "S"},
		{"gemini-4-helium", "S"},
		{"models/gemini-4-helium", "S"},
		{"models/gemini-2.5-flash", "C"},
		{"gemini-2.5-pro-preview-05-06", "C"},
		{"@cf/meta/llama-3.3-70b-instruct-fp8-fast", "C"},
		{"llama-3.3-70b-versatile", "C"},
		{"@cf/deepseek-ai/deepseek-v4.1-flash-1214", "A"},
		{"z-ai/glm-5.3:free", "B"},
		{"moonshotai/kimi-k3.1-pro", "A"},
		{"@cf/thinkingmachines/inkling-2-small", "B"},
	}
	for _, tc := range cases {
		got, ok := store.Lookup(tc.raw)
		if !ok {
			t.Errorf("expected %q to match, got miss", tc.raw)
			continue
		}
		if got.Tier != tc.wantTier {
			t.Errorf("Lookup(%q): tier = %q, want %q", tc.raw, got.Tier, tc.wantTier)
		}
	}

	// Anti-false-positive safety: distilled / smaller / unrelated variants MUST NOT inherit flagship scores
	misses := []string{
		"deepseek-r1-distill-qwen-32b",
		"deepseek-r1-distill-llama-8b",
		"completely-unknown-model-xyz",
		"gemini-helium-mini-99b",
		"",
	}
	for _, raw := range misses {
		if got, ok := store.Lookup(raw); ok {
			t.Errorf("expected %q to NOT match, but matched %+v", raw, got)
		}
	}
}

func TestResolveMapAndDefensiveCopy(t *testing.T) {
	store := NewScoreStore(t.TempDir(), nil, "")
	resolved := store.ResolveMap([]string{
		"openrouter/google/gemini-helium:free",
		"deepseek-r1-distill-qwen-32b",
		"models/gemini-2.5-flash",
	})
	if len(resolved) != 2 {
		t.Fatalf("expected 2 resolved entries, got %d (%+v)", len(resolved), resolved)
	}
	entry := resolved["openrouter/google/gemini-helium:free"]
	if entry.AAIntelligence == nil || *entry.AAIntelligence != 55 {
		t.Fatalf("unexpected entry: %+v", entry)
	}

	// Mutating returned slice/pointer must not corrupt internal catalog
	*entry.AAIntelligence = 999
	if len(entry.Categories) > 0 {
		entry.Categories[0] = "corrupted"
	}
	again, ok := store.Lookup("gemini-helium")
	if !ok || *again.AAIntelligence != 55 || again.Categories[0] == "corrupted" {
		t.Fatalf("catalog mutated through caller copy: %+v", again)
	}
}

func TestRefreshETagPersistenceAndFallback(t *testing.T) {
	dir := t.TempDir()
	var reqCount atomic.Int32
	var gotIfNoneMatch atomic.Value

	scoreVal := 88
	remotePayload := ModelScoresCatalog{
		Version:    "2099-01-01",
		Source:     "Remote Test Catalog",
		ModelCount: 1,
		Models: map[string]ModelScoreEntry{
			"test-flagship-9": {
				Name:           "Test Flagship 9",
				AAIntelligence: &scoreVal,
				Tier:           "S",
				Categories:     []string{"coding", "reasoning"},
				Free:           true,
				FreeLLMPath:    "/models/test/flagship-9",
			},
		},
		Aliases: map[string]string{
			"vendor/test-flagship-9": "test-flagship-9",
		},
	}
	rawJSON, err := json.Marshal(remotePayload)
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		gotIfNoneMatch.Store(r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"v2099"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if n == 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("ETag", `"v2099"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(rawJSON)
	}))
	defer ts.Close()

	store := NewScoreStore(dir, ts.Client(), ts.URL)
	if err := store.RefreshNow(context.Background()); err != nil {
		t.Fatalf("first refresh failed: %v", err)
	}

	got, ok := store.Lookup("vendor/test-flagship-9:free")
	if !ok || got.AAIntelligence == nil || *got.AAIntelligence != 88 {
		t.Fatalf("expected refreshed entry, got ok=%v entry=%+v", ok, got)
	}

	// Verify 0600 cache file persisted
	cachePath := filepath.Join(dir, cacheFileName)
	info, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("expected cache file on disk: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected cache file mode 0600, got %o", perm)
	}

	// Second refresh sends If-None-Match and handles 304 Not Modified cleanly
	if err := store.RefreshNow(context.Background()); err != nil {
		t.Fatalf("second refresh (304) failed: %v", err)
	}
	if inm, _ := gotIfNoneMatch.Load().(string); inm != `"v2099"` {
		t.Fatalf("expected If-None-Match=\"v2099\", got %q", inm)
	}

	// New ScoreStore instance reading the same dir restores cached remote catalog offline
	restored := NewScoreStore(dir, nil, "")
	if e, ok := restored.Lookup("test-flagship-9"); !ok || *e.AAIntelligence != 88 {
		t.Fatalf("expected restored disk cache to contain test-flagship-9, got ok=%v %+v", ok, e)
	}

	// Failing remote keeps baseline intact
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failServer.Close()
	offlineStore := NewScoreStore(t.TempDir(), failServer.Client(), failServer.URL)
	if err := offlineStore.RefreshNow(context.Background()); err == nil {
		t.Fatalf("expected error on 503 response")
	}
	if _, ok := offlineStore.Lookup("gemini-helium"); !ok {
		t.Fatalf("baseline lookup must still work after remote failure")
	}
}

func TestScoreStoreConcurrency(t *testing.T) {
	store := NewScoreStore(t.TempDir(), nil, "")
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_, _ = store.Lookup("openrouter/google/gemini-helium:free")
				_, _ = store.Lookup("deepseek-r1-distill-qwen-32b")
				_ = store.Meta()
			}
		}()
	}
	wg.Wait()
}

package router

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

// One user request must produce exactly one request log row, however many
// failover attempts it took; attempt detail lives on that final row.
func TestFinalRecordExactlyOneRowPerRequest(t *testing.T) {
	okBody := `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`
	errBody := `{"error":{"message":"rate limited"}}`
	sseOk := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"

	respond := func(status int, body string) *http.Response {
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	}
	prov := func(name string, models ...string) config.ProviderConfig {
		return config.ProviderConfig{Name: name, Type: "openai_compatible", BaseURL: "https://" + name + ".example/v1", APIKey: "k", Models: models}
	}

	cases := []struct {
		name       string
		providers  []config.ProviderConfig
		active     []string
		handler    func(req *http.Request) (*http.Response, error)
		stream     bool
		cancelCtx  bool
		wantErr    bool
		wantSucc   bool
		wantAttemp int
	}{
		{
			name:      "failover success",
			providers: []config.ProviderConfig{prov("p1", "m1"), prov("p2", "m1")},
			active:    []string{"p1", "p2"},
			handler: func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Host, "p1.example") {
					return respond(429, errBody), nil
				}
				return respond(200, okBody), nil
			},
			wantSucc: true, wantAttemp: 2,
		},
		{
			name:      "all fail",
			providers: []config.ProviderConfig{prov("p1", "m1"), prov("p2", "m1")},
			active:    []string{"p1", "p2"},
			handler: func(req *http.Request) (*http.Response, error) {
				return respond(429, errBody), nil
			},
			wantErr: true, wantAttemp: 2,
		},
		{
			name:      "single provider failure",
			providers: []config.ProviderConfig{prov("p1", "m1")},
			active:    []string{"p1"},
			handler: func(req *http.Request) (*http.Response, error) {
				return respond(500, errBody), nil
			},
			wantErr: true, wantAttemp: 1,
		},
		{
			name:      "in-provider model switch",
			providers: []config.ProviderConfig{prov("p1", "m1", "m1-flash")},
			active:    []string{"p1"},
			handler: func(req *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(req.Body)
				if strings.Contains(string(body), "m1-flash") {
					return respond(200, okBody), nil
				}
				return respond(429, errBody), nil
			},
			wantSucc: true, wantAttemp: 2,
		},
		{
			name:      "stream failover success",
			providers: []config.ProviderConfig{prov("p1", "m1"), prov("p2", "m1")},
			active:    []string{"p1", "p2"},
			stream:    true,
			handler: func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Host, "p1.example") {
					return respond(429, errBody), nil
				}
				r := respond(200, sseOk)
				r.Header.Set("Content-Type", "text/event-stream")
				return r, nil
			},
			wantSucc: true, wantAttemp: 2,
		},
		{
			name:      "ctx cancelled",
			providers: []config.ProviderConfig{prov("p1", "m1"), prov("p2", "m1")},
			active:    []string{"p1", "p2"},
			cancelCtx: true,
			handler: func(req *http.Request) (*http.Response, error) {
				return respond(429, errBody), nil
			},
			wantErr: true, wantAttemp: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "final.db")
			mgr, err := metrics.InitMetrics(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			cfg := &config.Config{ActiveProviders: tc.active, Providers: tc.providers}
			r := NewRouter(cfg, &http.Client{Transport: mockRoundTripper(tc.handler)}, mgr, adapter.NewRegistry())
			ctx := context.Background()
			if tc.cancelCtx {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			req := model.CodexRequest{Client: "Codex", Model: "m1", Stream: tc.stream,
				Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}
			var execErr error
			if tc.stream {
				_, execErr = r.ExecuteStreamWithRouting(ctx, "m1", req, nil)
			} else {
				_, execErr = r.ExecuteWithRouting(ctx, "m1", req)
			}
			if tc.wantErr && execErr == nil {
				t.Fatal("expected error, got success")
			}
			if !tc.wantErr && execErr != nil {
				t.Fatalf("expected success, got %v", execErr)
			}
			// Health: p1 attempted and failed in every case; verify exact call
			// counts (no double-counting on recordFinal).
			dash := mgr.GetDashboardData(cfg)
			healthByName := make(map[string]model.ProviderHealth, len(dash.Providers))
			for _, h := range dash.Providers {
				healthByName[h.Name] = h
			}
			if h := healthByName["p1"]; h.TotalCalls < 1 {
				t.Fatalf("p1 health not fed: %+v", h)
			}
			if tc.name == "all fail" {
				if h := healthByName["p1"]; h.TotalCalls != 1 {
					t.Fatalf("p1 TotalCalls = %d, want 1 (%+v)", h.TotalCalls, h)
				}
				if h := healthByName["p2"]; h.TotalCalls != 1 {
					t.Fatalf("p2 TotalCalls = %d, want 1 (%+v)", h.TotalCalls, h)
				}
			}
			mgr.Close()
			mgr2, err := metrics.InitMetrics(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer mgr2.Close()
			logs := mgr2.QueryLogs(1, 10, "", "", "", "", "all", "")
			if logs.Total != 1 || len(logs.Items) != 1 {
				t.Fatalf("expected exactly 1 log row, got total=%d items=%d", logs.Total, len(logs.Items))
			}
			row := logs.Items[0]
			if row.Success != tc.wantSucc {
				t.Fatalf("row success=%v want %v (row=%+v)", row.Success, tc.wantSucc, row)
			}
			if len(row.Attempts) != tc.wantAttemp {
				t.Fatalf("attempts=%d want %d (%+v)", len(row.Attempts), tc.wantAttemp, row.Attempts)
			}
		})
	}
}

// When an upstream returns an unusable HTTP 200 (empty response / dead tool call)
// and failover is cut short (e.g. context cancelled before the next fallback runs),
// recordFinal must write the failure log row without marking the provider degraded.
func TestFinalRecordNoteUnusableSuccessDoesNotFeedHealth(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "unusable.db")
	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		AutoFallback:    config.BoolPtr(true),
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k", Models: []string{"m1"}},
			{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1", APIKey: "k", Models: []string{"m2"}},
		},
	}

	r := NewRouter(cfg, &http.Client{}, mgr, adapter.NewRegistry())
	tracker := &finalRecordTracker{r: r}
	attempts := appendAttempt(nil, "p1", "m1", "empty_response", http.StatusOK, 0, nil)
	tracker.noteUnusableSuccess("Codex", "m1", "p1", "m1", 0, context.Canceled)
	tracker.recordFinal(attempts)

	dash := mgr.GetDashboardData(cfg)
	for _, h := range dash.Providers {
		if h.Name == "p1" && (h.TotalCalls != 0 || h.Status == "degraded") {
			t.Fatalf("noteUnusableSuccess must not feed health as degraded, got %+v", h)
		}
	}
	mgr.Close()

	mgr2, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr2.Close()
	logs := mgr2.QueryLogs(1, 10, "", "", "", "", "all", "")
	if logs.Total != 1 || len(logs.Items) != 1 || logs.Items[0].Success {
		t.Fatalf("expected 1 failed log row for unusable-200 terminal failure, got %+v", logs)
	}
}

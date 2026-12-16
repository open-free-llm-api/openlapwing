package adapter

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/trace"
)

func TestParseRetryAfterHeader(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	if d := ParseRetryAfterHeader("120", now); d != 120*time.Second {
		t.Fatalf("delta seconds = %v, want 120s", d)
	}
	if d := ParseRetryAfterHeader("1.2", now); d != 2*time.Second {
		t.Fatalf("fractional seconds = %v, want 2s (ceil)", d)
	}
	if d := ParseRetryAfterHeader("999999", now); d != 24*time.Hour {
		t.Fatalf("capped seconds = %v, want 24h", d)
	}
	httpDate := now.Add(15 * time.Minute).UTC().Format(http.TimeFormat)
	if d := ParseRetryAfterHeader(httpDate, now); d != 15*time.Minute {
		t.Fatalf("http-date = %v, want 15m", d)
	}
	if d := ParseRetryAfterHeader(now.Add(-5*time.Minute).UTC().Format(http.TimeFormat), now); d != 0 {
		t.Fatalf("past http-date = %v, want 0", d)
	}
	if d := ParseRetryAfterHeader("not-a-date", now); d != 0 {
		t.Fatalf("invalid header = %v, want 0", d)
	}
}

func TestUpstreamHTTPErrorPreservesRetryAfterThroughTraceRedact(t *testing.T) {
	hdr := make(http.Header)
	hdr.Set("Retry-After", "600")
	resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: hdr}

	rawErr := newUpstreamHTTPError(resp, "upstream secret-key-123 returned HTTP %d", resp.StatusCode)
	redacted := trace.Redact(rawErr, "secret-key-123")

	if strings.Contains(redacted.Error(), "secret-key-123") {
		t.Fatalf("secret leaked in redacted error: %q", redacted.Error())
	}
	var ra interface{ RetryAfterDuration() time.Duration }
	if !errors.As(redacted, &ra) || ra.RetryAfterDuration() != 600*time.Second {
		t.Fatalf("RetryAfterDuration lost through trace.Redact: err=%v ra=%v", redacted, ra)
	}
	var sc interface{ HTTPStatusCode() int }
	if !errors.As(redacted, &sc) || sc.HTTPStatusCode() != http.StatusTooManyRequests {
		t.Fatalf("HTTPStatusCode lost through trace.Redact: err=%v", redacted)
	}
}

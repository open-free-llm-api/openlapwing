package adapter

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxParsedRetryAfter = 24 * time.Hour

// UpstreamHTTPError wraps a non-200 HTTP response from an upstream LLM
// provider while preserving the exact formatted error message, HTTP status
// code, and any parsed Retry-After duration.
type UpstreamHTTPError struct {
	StatusCode int
	Message    string
	RetryAfter time.Duration
}

func (e *UpstreamHTTPError) Error() string { return e.Message }

// HTTPStatusCode reports the upstream HTTP status code.
func (e *UpstreamHTTPError) HTTPStatusCode() int { return e.StatusCode }

// RetryAfterDuration reports the parsed Retry-After duration (0 if absent).
func (e *UpstreamHTTPError) RetryAfterDuration() time.Duration { return e.RetryAfter }

// ParseRetryAfterHeader parses a standard Retry-After header (delta-seconds or
// HTTP-date) or millisecond retry header value into a bounded duration.
func ParseRetryAfterHeader(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
		if secs <= 0 {
			return 0
		}
		d := time.Duration(math.Ceil(secs)) * time.Second
		if d > maxParsedRetryAfter {
			return maxParsedRetryAfter
		}
		return d
	}
	if ts, err := http.ParseTime(raw); err == nil {
		d := ts.Sub(now)
		if d <= 0 {
			return 0
		}
		if d > maxParsedRetryAfter {
			return maxParsedRetryAfter
		}
		return d
	}
	return 0
}

func parseResponseRetryAfter(h http.Header, now time.Time) time.Duration {
	if h == nil {
		return 0
	}
	if d := ParseRetryAfterHeader(h.Get("Retry-After"), now); d > 0 {
		return d
	}
	if rawMs := strings.TrimSpace(h.Get("retry-after-ms")); rawMs != "" {
		if ms, err := strconv.ParseFloat(rawMs, 64); err == nil && ms > 0 && !math.IsNaN(ms) && !math.IsInf(ms, 0) {
			d := time.Duration(math.Ceil(ms)) * time.Millisecond
			if d > maxParsedRetryAfter {
				return maxParsedRetryAfter
			}
			return d
		}
	}
	return 0
}

// newUpstreamHTTPError builds an UpstreamHTTPError from a non-OK upstream HTTP
// response, preserving the formatted error text and any Retry-After header.
func newUpstreamHTTPError(resp *http.Response, format string, args ...interface{}) error {
	statusCode := 0
	var retryAfter time.Duration
	if resp != nil {
		statusCode = resp.StatusCode
		retryAfter = parseResponseRetryAfter(resp.Header, time.Now())
	}
	return &UpstreamHTTPError{
		StatusCode: statusCode,
		Message:    fmt.Sprintf(format, args...),
		RetryAfter: retryAfter,
	}
}

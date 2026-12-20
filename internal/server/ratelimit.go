package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultProxyRateLimitRPM    = 120
	proxyRateLimitWindow        = time.Minute
	maxTrackedRateLimitIPs      = 4096
	frozenWallFreeBurst         = 3
	frozenWallWindow            = time.Minute
	defaultFrozenWallDelay      = 2 * time.Second
	maxConcurrentFrozenBackoffs = 16
)

type proxyRateWindow struct {
	count   int
	resetAt time.Time
}

// proxyRateLimiter caps inbound inference requests per client IP per minute so
// a runaway client loop cannot hammer the local gateway endlessly.
type proxyRateLimiter struct {
	mu      sync.Mutex
	rpm     int
	windows map[string]*proxyRateWindow
}

func newProxyRateLimiter(rpm int) *proxyRateLimiter {
	if rpm < 0 {
		rpm = defaultProxyRateLimitRPM
	}
	return &proxyRateLimiter{
		rpm:     rpm,
		windows: make(map[string]*proxyRateWindow),
	}
}

func defaultProxyRateLimitFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("GATEWAY_PROXY_RATE_LIMIT_RPM"))
	if raw == "" {
		return defaultProxyRateLimitRPM
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return defaultProxyRateLimitRPM
	}
	return n
}

func (l *proxyRateLimiter) setRPM(rpm int) {
	if l == nil {
		return
	}
	if rpm < 0 {
		rpm = 0
	}
	l.mu.Lock()
	l.rpm = rpm
	l.windows = make(map[string]*proxyRateWindow)
	l.mu.Unlock()
}

func (l *proxyRateLimiter) allow(ip string, now time.Time) (allowed bool, limit, remaining int, resetAt time.Time) {
	if l == nil {
		return true, 0, 0, time.Time{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rpm <= 0 {
		return true, 0, 0, time.Time{}
	}
	if ip == "" {
		ip = "unknown"
	}
	w, ok := l.windows[ip]
	if !ok || !now.Before(w.resetAt) {
		w = &proxyRateWindow{count: 0, resetAt: now.Add(proxyRateLimitWindow)}
		l.windows[ip] = w
	}
	w.count++
	if len(l.windows) > maxTrackedRateLimitIPs {
		for k, v := range l.windows {
			if !now.Before(v.resetAt) {
				delete(l.windows, k)
			}
		}
	}
	rem := l.rpm - w.count
	if rem < 0 {
		rem = 0
	}
	return w.count <= l.rpm, l.rpm, rem, w.resetAt
}

type frozenWallState struct {
	hits    int
	resetAt time.Time
}

// frozenWallBackoff applies a short, context-cancellable delay when a client
// keeps hammering already-frozen providers without honoring Retry-After,
// preventing 0.1ms local spin loops without exhausting goroutines.
type frozenWallBackoff struct {
	mu    sync.Mutex
	delay time.Duration
	state map[string]*frozenWallState
	sem   chan struct{}
}

func newFrozenWallBackoff(delay time.Duration) *frozenWallBackoff {
	return &frozenWallBackoff{
		delay: delay,
		state: make(map[string]*frozenWallState),
		sem:   make(chan struct{}, maxConcurrentFrozenBackoffs),
	}
}

func (b *frozenWallBackoff) setDelay(d time.Duration) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.delay = d
	b.state = make(map[string]*frozenWallState)
	b.mu.Unlock()
}

func (b *frozenWallBackoff) maybeDelay(ctx context.Context, ip string, remainingFreeze time.Duration) {
	if b == nil {
		return
	}
	now := time.Now()
	b.mu.Lock()
	delay := b.delay
	if delay <= 0 {
		b.mu.Unlock()
		return
	}
	if ip == "" {
		ip = "unknown"
	}
	st, ok := b.state[ip]
	if !ok || !now.Before(st.resetAt) {
		st = &frozenWallState{hits: 0, resetAt: now.Add(frozenWallWindow)}
		b.state[ip] = st
	}
	st.hits++
	hits := st.hits
	if len(b.state) > maxTrackedRateLimitIPs {
		for k, v := range b.state {
			if !now.Before(v.resetAt) {
				delete(b.state, k)
			}
		}
	}
	b.mu.Unlock()

	if hits <= frozenWallFreeBurst {
		return
	}
	if remainingFreeze > 0 && remainingFreeze < delay {
		delay = remainingFreeze
	}
	if delay <= 0 {
		return
	}
	// Non-blocking acquire: never queue unbounded goroutines under parallel floods.
	select {
	case b.sem <- struct{}{}:
		defer func() { <-b.sem }()
	default:
		return
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

func clientIPFromRequest(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	addr := strings.TrimSpace(r.RemoteAddr)
	if addr == "" {
		return "127.0.0.1"
	}
	if host, _, err := net.SplitHostPort(addr); err == nil && host != "" {
		return host
	}
	return addr
}

// isInboundInferencePost reports whether r is a proxied LLM inference request
// subject to the inbound flood limiter (excludes /api/*, /v1/models, and
// interactive Playground routes).
func isInboundInferencePost(r *http.Request) bool {
	if r == nil || r.Method != http.MethodPost {
		return false
	}
	p := r.URL.Path
	switch p {
	case "/v1/chat/completions", "/chat/completions",
		"/v1/responses", "/responses",
		"/v1/messages", "/messages",
		"/v1/images/generations",
		"/v1/audio/speech",
		"/v1/audio/transcriptions",
		"/v1/audio/music",
		"/v1/videos",
		"/v1/video/generations":
		return true
	}
	if strings.HasPrefix(p, "/v1beta/models/") &&
		(strings.Contains(p, ":generateContent") || strings.Contains(p, ":streamGenerateContent")) {
		return true
	}
	return false
}

func writeInboundRateLimitError(w http.ResponseWriter, r *http.Request, limit int, retryAfterSec int) {
	if retryAfterSec < 1 {
		retryAfterSec = 1
	}
	msg := fmt.Sprintf("Gateway inbound rate limit exceeded (%d requests/minute). Retry after %ds.", limit, retryAfterSec)
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
	w.Header().Set("Content-Type", "application/json")
	p := ""
	if r != nil {
		p = r.URL.Path
	}
	switch {
	case p == "/v1/messages" || p == "/messages":
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"type": "error",
			"error": map[string]interface{}{
				"type":    "rate_limit_error",
				"message": msg,
			},
		})
	case strings.HasPrefix(p, "/v1beta/"):
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"code":    http.StatusTooManyRequests,
				"message": msg,
				"status":  "RESOURCE_EXHAUSTED",
			},
		})
	default:
		writeOpenAIError(w, http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded", msg)
	}
}

// SetProxyRateLimitRPM overrides the per-IP inbound inference RPM cap (0 disables).
func (s *Server) SetProxyRateLimitRPM(rpm int) {
	if s != nil && s.proxyLimiter != nil {
		s.proxyLimiter.setRPM(rpm)
	}
}

// SetFrozenBackoffDelay overrides the local frozen-wall backoff delay (0 disables).
func (s *Server) SetFrozenBackoffDelay(d time.Duration) {
	if s != nil && s.frozenBackoff != nil {
		s.frozenBackoff.setDelay(d)
	}
}

func (s *Server) checkInboundProxyRateLimit(w http.ResponseWriter, r *http.Request) bool {
	if s == nil || s.proxyLimiter == nil || !isInboundInferencePost(r) {
		return true
	}
	now := time.Now()
	allowed, limit, remaining, resetAt := s.proxyLimiter.allow(clientIPFromRequest(r), now)
	if limit > 0 {
		w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetAt.Unix(), 10))
	}
	if !allowed {
		retrySecs := int(math.Ceil(resetAt.Sub(now).Seconds()))
		writeInboundRateLimitError(w, r, limit, retrySecs)
		return false
	}
	return true
}

func (s *Server) prepareFrozenErrorResponse(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}
	var lff interface{ IsLocalFrozenFastFail() bool }
	if s != nil && s.frozenBackoff != nil && errors.As(err, &lff) && lff.IsLocalFrozenFastFail() {
		var ra interface{ RetryAfterDuration() time.Duration }
		var rem time.Duration
		if errors.As(err, &ra) {
			rem = ra.RetryAfterDuration()
		}
		s.frozenBackoff.maybeDelay(r.Context(), clientIPFromRequest(r), rem)
	}
	setRetryAfterHeader(w, err)
}

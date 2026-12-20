package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"
)

type key struct{}

func NewContext(ctx context.Context) context.Context {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return context.WithValue(ctx, key{}, hex.EncodeToString(b))
}
func ID(ctx context.Context) string { s, _ := ctx.Value(key{}).(string); return s }
func Event(ctx context.Context, event string, fields map[string]interface{}) {
	out := make(map[string]interface{}, len(fields)+2)
	for k, v := range fields {
		out[k] = v
	}
	out["request_id"] = ID(ctx)
	out["event"] = event
	b, _ := json.Marshal(out)
	log.Print(string(b))
}

type redactedHTTPError struct {
	msg        string
	statusCode int
	retryAfter time.Duration
}

func (e *redactedHTTPError) Error() string                     { return e.msg }
func (e *redactedHTTPError) HTTPStatusCode() int               { return e.statusCode }
func (e *redactedHTTPError) RetryAfterDuration() time.Duration { return e.retryAfter }

func Redact(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	s := err.Error()
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[REDACTED]")
			s = strings.ReplaceAll(s, url.QueryEscape(secret), "[REDACTED]")
		}
	}
	var statusCode int
	var sc interface{ HTTPStatusCode() int }
	if errors.As(err, &sc) {
		statusCode = sc.HTTPStatusCode()
	}
	var retryAfter time.Duration
	var ra interface{ RetryAfterDuration() time.Duration }
	if errors.As(err, &ra) {
		retryAfter = ra.RetryAfterDuration()
	}
	if statusCode > 0 || retryAfter > 0 {
		return &redactedHTTPError{msg: s, statusCode: statusCode, retryAfter: retryAfter}
	}
	return fmt.Errorf("%s", s)
}

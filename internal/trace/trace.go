// Package trace implements the W3C Trace Context traceparent header.
//
// The node extracts an inbound trace, creates a server span, and logs both
// IDs. Only validated hexadecimal IDs leave this package, so arbitrary client
// strings never reach logs or response headers.
package trace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// Context is one traceparent span context.
type Context struct {
	TraceID string
	SpanID  string
	Flags   string
}

// Empty reports whether c carries no context.
func (c Context) Empty() bool { return c.TraceID == "" && c.SpanID == "" }

// String renders c as a version 00 traceparent value.
func (c Context) String() string {
	if c.Empty() {
		return ""
	}
	return "00-" + c.TraceID + "-" + c.SpanID + "-" + c.Flags
}

// New starts a trace with a sampled root span.
func New() Context {
	return Context{TraceID: randomID(16), SpanID: randomID(8), Flags: "01"}
}

// Child creates a new span in the same trace. An empty parent starts a new
// trace, so callers can use Child unconditionally.
func (c Context) Child() Context {
	if c.Empty() {
		return New()
	}
	return Context{TraceID: c.TraceID, SpanID: randomID(8), Flags: c.Flags}
}

// Parse validates a traceparent value. It accepts upper- or lower-case hex and
// normalizes the result to lower case. Unknown future versions are accepted
// only when their fixed fields are valid; version ff is invalid by definition.
func Parse(raw string) (Context, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 55 {
		return Context{}, false
	}
	parts := strings.SplitN(s, "-", 4)
	if len(parts) != 4 {
		return Context{}, false
	}
	version, traceID, spanID, rest := parts[0], parts[1], parts[2], parts[3]
	if !isHex(version, 2) || version == "ff" {
		return Context{}, false
	}
	if !isHex(traceID, 32) || allZero(traceID) {
		return Context{}, false
	}
	if !isHex(spanID, 16) || allZero(spanID) {
		return Context{}, false
	}
	if len(rest) < 2 || !isHex(rest[:2], 2) {
		return Context{}, false
	}
	if version == "00" && len(rest) != 2 {
		return Context{}, false
	}
	if len(rest) > 2 && rest[2] != '-' {
		return Context{}, false
	}
	return Context{
		TraceID: strings.ToLower(traceID),
		SpanID:  strings.ToLower(spanID),
		Flags:   strings.ToLower(rest[:2]),
	}, true
}

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

func allZero(s string) bool {
	for _, r := range s {
		if r != '0' {
			return false
		}
	}
	return true
}

var fallback atomic.Uint64

// randomID returns n cryptographically random bytes as hex. On the practically
// impossible rand failure it falls back to a unique hash so IDs stay distinct.
func randomID(n int) string {
	for {
		b := make([]byte, n)
		if _, err := rand.Read(b); err == nil {
			if !allZero(hex.EncodeToString(b)) {
				return hex.EncodeToString(b)
			}
			continue
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d", time.Now().UnixNano(), fallback.Add(1))))
		out := hex.EncodeToString(sum[:n])
		if !allZero(out) {
			return out
		}
	}
}

// Package logging builds the node's structured logger.
//
// Records are JSON on stderr. A redacting handler replaces values whose key
// names a credential, and the level can change while the process runs.
package logging

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
)

// credentialKeys are attribute names whose values must never reach the log.
// Keys are compared after removing underscores and dashes, so `viewing_key`
// matches `viewingkey`. Shielded note contents and their keys are included:
// a confidential transfer must not leak a note plaintext, viewing key, or
// spending key even at debug level.
var credentialKeys = map[string]bool{
	"authorization": true, "apikey": true, "secret": true, "seed": true,
	"mnemonic": true, "password": true, "passwd": true, "token": true,
	"privatekey": true, "cookie": true, "setcookie": true,
	"viewingkey": true, "spendingkey": true, "nullifierkey": true,
	"incomingkey": true, "auditorkey": true, "fullviewkey": true,
	"plaintext": true, "note": true, "noteplaintext": true,
	"rcm": true, "blind": true, "blinding": true, "nk": true, "ivk": true,
}

// Logger is a slog logger with a runtime-adjustable level.
type Logger struct {
	*slog.Logger
	level *slog.LevelVar
}

// New writes JSON records to w. Level accepts debug, info, warn, or error,
// case-insensitively.
func New(w io.Writer, level string) (*Logger, error) {
	parsed, err := ParseLevel(level)
	if err != nil {
		return nil, err
	}
	v := &slog.LevelVar{}
	v.Set(parsed)
	handler := redactingHandler{next: slog.NewJSONHandler(w, &slog.HandlerOptions{Level: v})}
	return &Logger{Logger: slog.New(handler), level: v}, nil
}

// ParseLevel maps a level name to a slog level.
func ParseLevel(name string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, errors.New("log level must be debug, info, warn, or error")
}

// SetLevel changes the level for new records.
func (l *Logger) SetLevel(name string) error {
	level, err := ParseLevel(name)
	if err != nil {
		return err
	}
	l.level.Set(level)
	return nil
}

// Level reports the current level in lower case.
func (l *Logger) Level() string {
	return strings.ToLower(l.level.Level().String())
}

type redactingHandler struct {
	next slog.Handler
}

func (h redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h redactingHandler) Handle(ctx context.Context, record slog.Record) error {
	clean := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		clean.AddAttrs(redactAttr(attr))
		return true
	})
	return h.next.Handle(ctx, clean)
}

func (h redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(attrs))
	for i, attr := range attrs {
		clean[i] = redactAttr(attr)
	}
	return redactingHandler{next: h.next.WithAttrs(clean)}
}

func (h redactingHandler) WithGroup(name string) slog.Handler {
	return redactingHandler{next: h.next.WithGroup(name)}
}

func redactAttr(attr slog.Attr) slog.Attr {
	if credentialKeys[strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(attr.Key))] {
		return slog.String(attr.Key, "[REDACTED]")
	}
	if attr.Value.Kind() == slog.KindGroup {
		group := attr.Value.Group()
		clean := make([]any, 0, len(group))
		for _, inner := range group {
			clean = append(clean, redactAttr(inner))
		}
		return slog.Group(attr.Key, clean...)
	}
	return attr
}

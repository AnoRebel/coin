// Package idem stores idempotency records in Valkey so that several API
// instances share one view of a key. The in-process caches in the API package
// remain the default; this is for deployments behind a load balancer.
package idem

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"
)

// ErrUnavailable reports that the shared cache could not answer. Admission
// fails closed on it: without the cache a retry could repeat a write.
var ErrUnavailable = errors.New("idempotency cache unavailable")

// Record is one cached outcome. Hash is set for transaction submits; Status,
// Header, and Body for other writes. A zero Status with an empty Hash marks a
// claim that is still running.
type Record struct {
	Fingerprint [32]byte    `json:"fingerprint"`
	Hash        string      `json:"hash,omitempty"`
	Status      int         `json:"status,omitempty"`
	Header      http.Header `json:"header,omitempty"`
	Body        []byte      `json:"body,omitempty"`
}

// Shared is the Valkey-backed idempotency cache.
type Shared struct {
	client valkey.Client
	prefix string
}

// Open connects to a valkey:// or redis:// URL. A bare host:port is accepted
// too. User info supplies AUTH, and the path selects the database.
func Open(raw string) (*Shared, error) {
	opt, err := parseURL(raw)
	if err != nil {
		return nil, err
	}
	client, err := valkey.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("valkey: %w", err)
	}
	return &Shared{client: client, prefix: "arne:idem:"}, nil
}

func parseURL(raw string) (valkey.ClientOption, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return valkey.ClientOption{}, errors.New("empty URL")
	}
	if !strings.Contains(raw, "://") {
		raw = "valkey://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return valkey.ClientOption{}, fmt.Errorf("valkey URL: %w", err)
	}
	switch u.Scheme {
	case "valkey", "redis", "rediss":
	default:
		return valkey.ClientOption{}, fmt.Errorf("valkey URL: scheme %q must be valkey, redis, or rediss", u.Scheme)
	}
	if u.Host == "" {
		return valkey.ClientOption{}, errors.New("valkey URL: missing host")
	}
	opt := valkey.ClientOption{InitAddress: []string{u.Host}}
	if u.User != nil {
		opt.Username = u.User.Username()
		opt.Password, _ = u.User.Password()
	}
	if path := strings.Trim(u.Path, "/"); path != "" {
		db, err := strconv.Atoi(path)
		if err != nil || db < 0 {
			return valkey.ClientOption{}, errors.New("valkey URL: database must be a non-negative number")
		}
		opt.SelectDB = db
	}
	if u.Scheme == "rediss" {
		opt.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: hostname(u.Host)}
	}
	return opt, nil
}

func hostname(hostPort string) string {
	if host, _, err := net.SplitHostPort(hostPort); err == nil {
		return host
	}
	return hostPort
}

// Close releases the connection pool.
func (s *Shared) Close() { s.client.Close() }

func (s *Shared) key(scope [32]byte) string {
	return s.prefix + hex.EncodeToString(scope[:])
}

// Claim reserves a key for pending, or returns the record already stored. The
// second result reports whether the key existed, so the caller can replay or
// reject without running the handler again.
func (s *Shared) Claim(ctx context.Context, scope, fingerprint [32]byte, pending time.Duration) (Record, bool, error) {
	key := s.key(scope)
	claim, err := json.Marshal(Record{Fingerprint: fingerprint})
	if err != nil {
		return Record{}, false, err
	}
	// Two attempts: the key can expire between the failed SET and the GET.
	for attempt := 0; attempt < 2; attempt++ {
		err = s.client.Do(ctx, s.client.B().Set().Key(key).Value(string(claim)).Nx().Px(pending).Build()).Error()
		if err == nil {
			return Record{}, false, nil
		}
		if !valkey.IsValkeyNil(err) {
			return Record{}, false, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		value, err := s.client.Do(ctx, s.client.B().Get().Key(key).Build()).ToString()
		if valkey.IsValkeyNil(err) {
			continue
		}
		if err != nil {
			return Record{}, false, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		var previous Record
		if err := json.Unmarshal([]byte(value), &previous); err != nil {
			return Record{}, false, fmt.Errorf("%w: unreadable record", ErrUnavailable)
		}
		return previous, true, nil
	}
	return Record{}, false, fmt.Errorf("%w: claim raced with expiry", ErrUnavailable)
}

// Commit stores the outcome for ttl.
func (s *Shared) Commit(ctx context.Context, scope [32]byte, record Record, ttl time.Duration) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	err = s.client.Do(ctx, s.client.B().Set().Key(s.key(scope)).Value(string(raw)).Px(ttl).Build()).Error()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}

// Drop releases a claim so a failed request can be retried at once.
func (s *Shared) Drop(ctx context.Context, scope [32]byte) error {
	err := s.client.Do(ctx, s.client.B().Del().Key(s.key(scope)).Build()).Error()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}

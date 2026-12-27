package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/idem"
	"github.com/anorebel/coin/internal/protocol"
)

const (
	idempotencyTTL   = 24 * time.Hour
	idempotencyLimit = 10_000
	// idempotencyQuota is one caller's share, so nobody can fill the cache for
	// everyone else.
	idempotencyQuota = idempotencyLimit / 10
)

// makeRoom drops expired entries and refuses a new one when the cache or the
// owner's share of it is full.
func makeRoom[E any](entries map[[32]byte]E, meta func(E) (string, time.Time), owner string, now time.Time) error {
	owned := 0
	for scope, entry := range entries {
		switch by, expires := meta(entry); {
		case !now.Before(expires):
			delete(entries, scope)
		case by == owner:
			owned++
		}
	}
	if len(entries) >= idempotencyLimit || owned >= idempotencyQuota {
		return apiErr(http.StatusServiceUnavailable, "IDEMPOTENCY_FULL", "idempotency cache full; retry later")
	}
	return nil
}

var idempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

type submission struct {
	fingerprint [32]byte
	hash        string
	owner       string
	expires     time.Time
}

type submissions struct {
	mu      sync.Mutex
	entries map[[32]byte]submission
}

// submitWithKey serializes admission and caches only accepted transactions.
// The cache is process-local unless Config.Shared is set.
func (s *Server) submitWithKey(ctx context.Context, raw []byte, key, principal, owner string) (string, bool, error) {
	if key == "" {
		hash, err := s.node.SubmitTx(raw)
		return hash, false, err
	}
	if !idempotencyKey.MatchString(key) {
		return "", false, apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "Idempotency-Key must be 1-128 letters, digits, _, ., :, or -")
	}
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		return "", false, fmt.Errorf("%w: decode: %v", protocol.ErrValidation, err)
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil {
		return "", false, err
	}
	scope := sha256.Sum256([]byte(strings.Join([]string{principal, tx.Network, tx.Signer, key}, "\x00")))
	fingerprint := sha256.Sum256(raw)
	if s.shared != nil {
		return s.submitShared(ctx, raw, scope, fingerprint)
	}
	s.submissions.mu.Lock()
	defer s.submissions.mu.Unlock()
	now := time.Now()
	if previous, ok := s.submissions.entries[scope]; ok {
		if now.Before(previous.expires) {
			if previous.fingerprint != fingerprint {
				return "", false, apiErr(http.StatusConflict, "IDEMPOTENCY_CONFLICT", "key already used for another signed transaction")
			}
			return previous.hash, true, nil
		}
		delete(s.submissions.entries, scope)
	}
	if err := makeRoom(s.submissions.entries, func(e submission) (string, time.Time) {
		return e.owner, e.expires
	}, owner, now); err != nil {
		return "", false, err
	}
	hash, err := s.node.SubmitTx(raw)
	if err != nil {
		return "", false, err
	}
	if s.submissions.entries == nil {
		s.submissions.entries = make(map[[32]byte]submission)
	}
	s.submissions.entries[scope] = submission{fingerprint: fingerprint, hash: hash, owner: owner, expires: time.Now().Add(idempotencyTTL)}
	return hash, false, nil
}

// submitShared admits a transaction through the shared cache. A key that is
// claimed but not yet committed belongs to a request in flight.
func (s *Server) submitShared(ctx context.Context, raw []byte, scope, fingerprint [32]byte) (string, bool, error) {
	previous, seen, err := s.shared.Claim(ctx, scope, fingerprint, idempotencyPending)
	if err != nil {
		return "", false, err
	}
	if seen {
		if previous.Hash == "" {
			return "", false, apiErr(http.StatusConflict, "IDEMPOTENCY_CONFLICT",
				"a request with this key is in progress")
		}
		if previous.Fingerprint != fingerprint {
			return "", false, apiErr(http.StatusConflict, "IDEMPOTENCY_CONFLICT",
				"key already used for another signed transaction")
		}
		return previous.Hash, true, nil
	}
	hash, err := s.node.SubmitTx(raw)
	if err != nil {
		s.dropClaim(ctx, scope)
		return "", false, err
	}
	record := idem.Record{Fingerprint: fingerprint, Hash: hash}
	if err := s.shared.Commit(ctx, scope, record, idempotencyTTL); err != nil {
		// The transaction is already admitted; a failed cache write only costs
		// one repeated submit on retry.
		s.warnShared("idempotency commit failed after admission", err)
	}
	return hash, false, nil
}

func (s *Server) dropClaim(ctx context.Context, scope [32]byte) {
	if err := s.shared.Drop(ctx, scope); err != nil {
		s.warnShared("idempotency claim release failed", err)
	}
}

func (s *Server) warnShared(msg string, err error) {
	if s.cfg.Log != nil {
		s.cfg.Log.Warn(msg, "error", err)
	}
}

// cachedWrite is the outcome of one successful write. A zero status marks an
// in-flight request so a concurrent retry does not run the handler twice.
type cachedWrite struct {
	fingerprint [32]byte
	status      int
	header      http.Header
	body        []byte
	owner       string
	expires     time.Time
}

const idempotencyPending = time.Minute

// writeCache stores successful non-transaction writes. Transaction submission
// has its own cache because a replay reports the finalized receipt.
//
// shortcut: this cache is process-local; set Config.Shared to share keys
// between API instances behind one address.
type writeCache struct {
	mu      sync.Mutex
	entries map[[32]byte]cachedWrite
}

// reserveWrite, completeWrite, and releaseWrite dispatch to the shared cache
// when one is configured. The shared cache fails closed: without an answer a
// retry could repeat a write.
func (s *Server) reserveWrite(ctx context.Context, scope, fingerprint [32]byte, owner string, now time.Time) (cachedWrite, bool, error) {
	if s.shared == nil {
		return s.writes.reserve(scope, fingerprint, owner, now)
	}
	record, seen, err := s.shared.Claim(ctx, scope, fingerprint, idempotencyPending)
	if err != nil {
		return cachedWrite{}, false, err
	}
	return cachedWrite{
		fingerprint: record.Fingerprint, status: record.Status,
		header: record.Header, body: record.Body,
	}, seen, nil
}

func (s *Server) completeWrite(ctx context.Context, scope [32]byte, entry cachedWrite, now time.Time) {
	if s.shared == nil {
		s.writes.complete(scope, entry, now)
		return
	}
	record := idem.Record{
		Fingerprint: entry.fingerprint, Status: entry.status,
		Header: entry.header, Body: entry.body,
	}
	if err := s.shared.Commit(ctx, scope, record, idempotencyTTL); err != nil {
		// The response is already written, so this only costs a repeated
		// handler run if the caller retries.
		s.warnShared("idempotency commit failed after response", err)
	}
}

func (s *Server) releaseWrite(ctx context.Context, scope [32]byte) {
	if s.shared == nil {
		s.writes.release(scope)
		return
	}
	s.dropClaim(ctx, scope)
}

// reserve claims a key. It returns an existing entry when the key was seen, and
// otherwise inserts an in-flight placeholder before the handler runs.
func (w *writeCache) reserve(scope, fingerprint [32]byte, owner string, now time.Time) (cachedWrite, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.entries == nil {
		w.entries = make(map[[32]byte]cachedWrite)
	}
	if previous, ok := w.entries[scope]; ok {
		if now.Before(previous.expires) {
			return previous, true, nil
		}
		delete(w.entries, scope)
	}
	if err := makeRoom(w.entries, func(e cachedWrite) (string, time.Time) {
		return e.owner, e.expires
	}, owner, now); err != nil {
		return cachedWrite{}, false, err
	}
	w.entries[scope] = cachedWrite{fingerprint: fingerprint, owner: owner, expires: now.Add(idempotencyPending)}
	return cachedWrite{}, false, nil
}

func (w *writeCache) complete(scope [32]byte, entry cachedWrite, now time.Time) {
	entry.expires = now.Add(idempotencyTTL)
	w.mu.Lock()
	w.entries[scope] = entry
	w.mu.Unlock()
}

func (w *writeCache) release(scope [32]byte) {
	w.mu.Lock()
	delete(w.entries, scope)
	w.mu.Unlock()
}

// responseCapture forwards writes to the real response while keeping a copy
// that can be replayed for a retry.
type responseCapture struct {
	http.ResponseWriter
	status int
	body   []byte
}

func (w *responseCapture) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseCapture) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.body = append(w.body, p...)
	return w.ResponseWriter.Write(p)
}

// idempotent makes a non-transaction write safe to retry. The key is scoped to
// the credential, and a reused key with a different request is a conflict.
// Only successful responses are cached, so a caller can retry a failure.
func (s *Server) idempotent(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		values := c.Request().Header.Values("Idempotency-Key")
		if len(values) == 0 {
			return next(c)
		}
		key := values[0]
		if len(values) > 1 || !idempotencyKey.MatchString(key) {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT",
				"Idempotency-Key must be 1-128 letters, digits, _, ., :, or -")
		}

		if c.Request().ContentLength > maxBody {
			return apiErr(http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body above 2 MiB")
		}
		var body []byte
		if c.Request().Body != nil {
			limited, err := io.ReadAll(io.LimitReader(c.Request().Body, maxBody+1))
			if err != nil {
				return err
			}
			if len(limited) > maxBody {
				return apiErr(http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body above 2 MiB")
			}
			body = limited
			c.Request().Body = io.NopCloser(bytes.NewReader(body))
		}

		fingerprint := sha256.Sum256([]byte(c.Request().Method + "\x00" + c.Request().URL.Path + "\x00" + string(canonicalBody(body))))
		scope := sha256.Sum256([]byte(rateKey(c) + "\x00" + key))
		now := time.Now()
		ctx := c.Request().Context()
		previous, seen, err := s.reserveWrite(ctx, scope, fingerprint, rateKey(c), now)
		if err != nil {
			return mapLedgerError(err)
		}
		if seen {
			if previous.status == 0 {
				return apiErr(http.StatusConflict, "IDEMPOTENCY_CONFLICT",
					"a request with this key is in progress")
			}
			if previous.fingerprint != fingerprint {
				return apiErr(http.StatusConflict, "IDEMPOTENCY_CONFLICT",
					"key already used for a different request")
			}
			for name, values := range previous.header {
				c.Response().Header()[name] = append([]string(nil), values...)
			}
			c.Response().Header().Set("Idempotent-Replay", "true")
			c.Response().WriteHeader(previous.status)
			_, err := c.Response().Write(previous.body)
			return err
		}

		original := c.Response()
		capture := &responseCapture{ResponseWriter: original}
		c.SetResponse(capture)
		handlerErr := next(c)
		c.SetResponse(original)
		if handlerErr != nil {
			s.releaseWrite(ctx, scope)
			return handlerErr
		}
		if capture.status < 200 || capture.status >= 300 {
			s.releaseWrite(ctx, scope)
			return nil
		}
		header := make(http.Header, len(capture.Header()))
		for name, values := range capture.Header() {
			header[name] = append([]string(nil), values...)
		}
		s.completeWrite(ctx, scope, cachedWrite{
			fingerprint: fingerprint, status: capture.status, owner: rateKey(c),
			header: header, body: append([]byte(nil), capture.body...),
		}, now)
		return nil
	}
}

// canonicalBody is the form a JSON body is fingerprinted in: key order and
// whitespace do not change the request, so a retry that re-encodes the same
// object (as the gRPC API does) is still the same request. Anything that is
// not a JSON object or array is fingerprinted as sent.
func canonicalBody(body []byte) []byte {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return body
	}
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return out
}

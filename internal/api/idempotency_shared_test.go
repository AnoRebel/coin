package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/idem"
)

func TestUnavailableSharedCacheIsServiceUnavailable(t *testing.T) {
	err := mapLedgerError(fmt.Errorf("claim: %w", idem.ErrUnavailable))
	var ae *apiError
	if !errors.As(err, &ae) || ae.status != http.StatusServiceUnavailable || ae.code != "IDEMPOTENCY_UNAVAILABLE" {
		t.Fatalf("mapped error = %v", err)
	}
}

func randomScope(t *testing.T) [32]byte {
	t.Helper()
	var scope [32]byte
	if _, err := rand.Read(scope[:]); err != nil {
		t.Fatal(err)
	}
	return scope
}

// TestSharedIdempotencyPaths runs against a disposable Valkey instance. It
// covers both caches: transaction submission and non-transaction writes.
func TestSharedIdempotencyPaths(t *testing.T) {
	url := os.Getenv("ARNE_VALKEY_URL")
	if url == "" {
		t.Skip("ARNE_VALKEY_URL not set")
	}
	shared, err := idem.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(shared.Close)
	ctx := context.Background()

	n, signer := newTestNode(t, 0)
	var calls atomic.Int32
	n.SetBroadcast(func([]byte) error { calls.Add(1); return nil })
	s := &Server{node: n, shared: shared}
	raw := keyedTx(t, signer, 0)

	hash, replay, err := s.submitWithKey(ctx, raw, "shared-submit", "Bearer one", "")
	if err != nil || replay {
		t.Fatalf("first submit = replay %v, %v", replay, err)
	}
	again, replay, err := s.submitWithKey(ctx, raw, "shared-submit", "Bearer one", "")
	if err != nil || !replay || again != hash {
		t.Fatalf("replay = %q, replay %v, %v", again, replay, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("replay submitted %d times", calls.Load())
	}
	_, _, err = s.submitWithKey(ctx, keyedTx(t, signer, 1), "shared-submit", "Bearer one", "")
	var ae *apiError
	if !errors.As(err, &ae) || ae.code != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("conflict = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("conflict submitted %d times", calls.Load())
	}

	scope := randomScope(t)
	fingerprint := [32]byte{3}
	if _, seen, err := s.reserveWrite(ctx, scope, fingerprint, "", time.Now()); err != nil || seen {
		t.Fatalf("first reserve = seen %v, %v", seen, err)
	}
	previous, seen, err := s.reserveWrite(ctx, scope, fingerprint, "", time.Now())
	if err != nil || !seen || previous.status != 0 {
		t.Fatalf("in-flight reserve = %+v, seen %v, %v", previous, seen, err)
	}
	s.completeWrite(ctx, scope, cachedWrite{fingerprint: fingerprint, status: http.StatusCreated, body: []byte(`{"ok":true}`)}, time.Now())
	previous, seen, err = s.reserveWrite(ctx, scope, fingerprint, "", time.Now())
	if err != nil || !seen || previous.status != http.StatusCreated || string(previous.body) != `{"ok":true}` {
		t.Fatalf("completed reserve = %+v, seen %v, %v", previous, seen, err)
	}
	s.releaseWrite(ctx, scope)
	if _, seen, err := s.reserveWrite(ctx, scope, fingerprint, "", time.Now()); err != nil || seen {
		t.Fatalf("released reserve = seen %v, %v", seen, err)
	}
}

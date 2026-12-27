package shielded

import (
	"crypto/sha256"
	"encoding/binary"
	"sync"

	"github.com/anorebel/coin/internal/protocol"
)

// A node checks the same range proof several times: on submission, in a
// proposal, and in the block. Verification depends only on its inputs, so the
// result, good or bad, is remembered under a hash of all of them.
//
// shortcut: the cache is emptied when full; evict the oldest entry if a busy
// pool ever needs a better hit rate.
var verified struct {
	sync.Mutex
	results map[[32]byte]error
}

const maxVerified = 4096

func verifyOnce(v Value, version uint64) error {
	h := sha256.New()
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], version)
	h.Write(n[:])
	binary.BigEndian.PutUint64(n[:], uint64(len(v.Commitment)))
	h.Write(n[:])
	h.Write(v.Commitment)
	h.Write(v.Proof)
	key := [32]byte(h.Sum(nil))

	verified.Lock()
	err, ok := verified.results[key]
	verified.Unlock()
	if ok {
		return err
	}
	err = VerifyValueAt(v, version)
	verified.Lock()
	defer verified.Unlock()
	if verified.results == nil || len(verified.results) >= maxVerified {
		verified.results = make(map[[32]byte]error)
	}
	verified.results[key] = err
	return err
}

// WarmRange verifies an output's range proof ahead of Insert, which then uses
// the remembered result.
func WarmRange(out Output) error {
	m, err := protocol.DecodeMap(out.Proof)
	if err != nil {
		return err
	}
	version, _ := m["v"].(uint64)
	return verifyOnce(Value{Commitment: out.CV[:], Proof: out.Proof}, version)
}

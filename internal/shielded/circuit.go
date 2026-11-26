package shielded

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"

	"github.com/anorebel/coin/internal/protocol"
)

// circuitPrefix is where a committed circuit descriptor lives in the pool store.
const circuitPrefix = "shielded/circuit/"

// Circuit is the on-chain commitment to one proof-system version. The proof
// system has a transparent setup, so Digest commits to the circuit definition
// (curve, width, domains, generators) instead of a proving key.
type Circuit struct {
	Version      uint64 `json:"version"`
	Digest       string `json:"digest"`
	ActivatedAt  int64  `json:"activated_at"`
	DeprecatedAt int64  `json:"deprecated_at,omitempty"`
}

// CircuitDigest is the verification-key commitment for a version. It changes
// whenever a domain, generator label, width, or proof kind changes.
func CircuitDigest(version uint64) [32]byte {
	h := sha256.New()
	for _, part := range []string{
		"arne-circuit-v1", "bls12-381-g1", strconv.FormatUint(version, 10),
		strconv.Itoa(RangeBits), dst, hLabel, assetLabel, ownerLabel,
		assetScalarDomain, ownerScalarDomain, cvBlindDomain,
		nullifierDomain, rangeDomain, dleqDomain,
		"note", "range", "nullifier", "balance", "envelope",
	} {
		h.Write([]byte{0})
		h.Write([]byte(part))
	}
	if version >= 3 {
		// Version 3 replaces the per-bit OR proofs with one Borromean ring
		// signature; earlier digests stay byte-identical.
		for _, part := range []string{rangeV3Domain, rangeV3RingDomain, "borromean"} {
			h.Write([]byte{0})
			h.Write([]byte(part))
		}
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// BaseCircuits are the circuits every chain has committed since the pool
// shipped. Restoring a state re-installs them, which is a no-op on any chain
// that already has them, so a restart never changes the state root.
func BaseCircuits() []Circuit {
	return []Circuit{NewCircuit(Version, 0)}
}

// GenesisCircuits returns the circuits a new chain commits to: the base
// circuit, which nullifier proofs and old notes use, and the current range
// proof circuit. An existing chain adds a newer one through governance.
func GenesisCircuits() []Circuit {
	return append(BaseCircuits(), NewCircuit(RangeVersion, 0))
}

// NewCircuit builds the descriptor for a supported version.
func NewCircuit(version uint64, activatedAt int64) Circuit {
	digest := CircuitDigest(version)
	return Circuit{Version: version, Digest: hex.EncodeToString(digest[:]), ActivatedAt: activatedAt}
}

// SupportedCircuit reports whether this build can verify proofs for version.
func SupportedCircuit(version uint64) bool {
	return version == Version || version == RangeVersion
}

func (c Circuit) validate() error {
	if c.Version == 0 {
		return fmt.Errorf("%w: circuit version", ErrProof)
	}
	digest := CircuitDigest(c.Version)
	if c.Digest != hex.EncodeToString(digest[:]) {
		return fmt.Errorf("%w: circuit digest", ErrProof)
	}
	if c.ActivatedAt < 0 {
		return fmt.Errorf("%w: circuit activation", ErrProof)
	}
	if c.DeprecatedAt != 0 && c.DeprecatedAt < c.ActivatedAt {
		return fmt.Errorf("%w: circuit deprecation", ErrProof)
	}
	return nil
}

// CircuitKey is where the descriptor for version lives in the pool store.
func CircuitKey(version uint64) string {
	return circuitPrefix + strconv.FormatUint(version, 10)
}

// InstallCircuit commits a circuit descriptor. It is idempotent for an
// identical descriptor and refuses a conflicting one.
func (p *Pool) InstallCircuit(c Circuit) error {
	if err := c.validate(); err != nil {
		return err
	}
	key := CircuitKey(c.Version)
	if raw, ok := p.store.Get(key); ok {
		if old, ok := decodeCircuit(raw); ok && old == c {
			return nil
		}
		return fmt.Errorf("%w: circuit %d already committed", ErrProof, c.Version)
	}
	raw, err := protocol.Encode(map[string]any{
		"version": c.Version, "digest": c.Digest,
		"activated_at": c.ActivatedAt, "deprecated_at": c.DeprecatedAt,
	})
	if err != nil {
		return err
	}
	p.store.Set(key, raw)
	return nil
}

// Circuit returns a committed circuit by version.
func (p *Pool) Circuit(version uint64) (Circuit, bool) {
	raw, ok := p.store.Get(circuitPrefix + strconv.FormatUint(version, 10))
	if !ok {
		return Circuit{}, false
	}
	return decodeCircuit(raw)
}

// Circuits returns every committed circuit ordered by version.
func (p *Pool) Circuits() []Circuit {
	out := []Circuit{}
	for _, key := range sortedCircuitKeys(p) {
		if raw, ok := p.store.Get(key); ok {
			if c, ok := decodeCircuit(raw); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

// CircuitAt returns the highest circuit active at a height. Deprecated
// circuits still verify their historical proofs; this is only the version a new
// proof should target.
func (p *Pool) CircuitAt(height int64) (Circuit, bool) {
	var best Circuit
	found := false
	for _, c := range p.Circuits() {
		if c.ActivatedAt > height {
			continue
		}
		if c.DeprecatedAt != 0 && height >= c.DeprecatedAt {
			continue
		}
		if !found || c.Version > best.Version {
			best, found = c, true
		}
	}
	return best, found
}

func sortedCircuitKeys(p *Pool) []string {
	keys := []string{}
	for _, k := range p.store.Keys() {
		if len(k) > len(circuitPrefix) && k[:len(circuitPrefix)] == circuitPrefix {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func decodeCircuit(raw []byte) (Circuit, bool) {
	m, err := protocol.DecodeMap(raw)
	if err != nil || len(m) != 4 {
		return Circuit{}, false
	}
	c := Circuit{}
	c.Version, _ = m["version"].(uint64)
	c.Digest, _ = m["digest"].(string)
	activated, _ := m["activated_at"].(uint64)
	deprecated, _ := m["deprecated_at"].(uint64)
	c.ActivatedAt, c.DeprecatedAt = int64(activated), int64(deprecated)
	if c.validate() != nil {
		return Circuit{}, false
	}
	return c, true
}

// Package profile reads a network profile: the identity, genesis pin,
// parameters, seed peers, and release channel a node of that network uses.
//
// A profile is operator-supplied JSON. It is not a second source of truth for
// the network ID or chain: Load validates both against protocol, and Check ties
// the running genesis file to the profile so a node cannot quietly join another
// network with the same binary.
package profile

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/anorebel/coin/internal/p2p"
	"github.com/anorebel/coin/internal/protocol"
)

// Release channels. A profile names the channel its nodes follow.
const (
	ReleaseStable = "stable"
	ReleaseRC     = "rc"
	ReleaseDev    = "dev"
)

var (
	ErrInvalid  = errors.New("profile: invalid")
	ErrMismatch = errors.New("profile: does not match the running network")
)

// Profile is one network's deployment identity.
type Profile struct {
	Name    string            `json:"name"`
	Network string            `json:"network"`
	Class   string            `json:"class"`
	Chain   string            `json:"chain"`
	Genesis string            `json:"genesis_hash,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
	Seeds   []string          `json:"seeds,omitempty"`
	Release string            `json:"release"`
}

// Load reads a profile file, rejecting unknown fields so a typo cannot silently
// drop a pin or a seed.
func Load(path string) (Profile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Profile{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var p Profile
	if err := dec.Decode(&p); err != nil {
		return Profile{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Profile{}, fmt.Errorf("%w: trailing data", ErrInvalid)
	}
	if err := p.Validate(); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Validate checks the profile against the protocol's network identity rules.
func (p Profile) Validate() error {
	class, err := protocol.NetworkClass(p.Network)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if p.Class != class {
		return fmt.Errorf("%w: class %q does not match network class %q", ErrInvalid, p.Class, class)
	}
	chain, err := protocol.ChainID(p.Network)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if p.Chain != chain {
		return fmt.Errorf("%w: chain %q does not match network %q (%s)", ErrInvalid, p.Chain, p.Network, chain)
	}
	if p.Name != protocol.ShortNetwork(p.Network) {
		return fmt.Errorf("%w: name %q does not match network %q", ErrInvalid, p.Name, protocol.ShortNetwork(p.Network))
	}
	switch p.Release {
	case ReleaseStable, ReleaseRC, ReleaseDev:
	default:
		return fmt.Errorf("%w: release must be stable, rc, or dev", ErrInvalid)
	}
	if p.Genesis != "" && !isHash(p.Genesis) {
		return fmt.Errorf("%w: genesis_hash must be 64 lowercase hex characters", ErrInvalid)
	}
	for key := range p.Params {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("%w: parameter name must not be empty", ErrInvalid)
		}
	}
	if err := p2p.ValidateSeeds(p.Seeds); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

// Check compares a running genesis file with the profile. genesisHash is the
// SHA-256 of the genesis file and network/chain come from its app state. An
// empty Genesis pin checks identity only.
func (p Profile) Check(genesisHash, network, chain string) error {
	if network != p.Network || chain != p.Chain {
		return fmt.Errorf("%w: genesis is %s/%s, profile %s is %s/%s",
			ErrMismatch, network, chain, p.Name, p.Network, p.Chain)
	}
	if p.Genesis != "" && !strings.EqualFold(genesisHash, p.Genesis) {
		return fmt.Errorf("%w: genesis hash %s, profile pins %s", ErrMismatch, genesisHash, p.Genesis)
	}
	return nil
}

func isHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && value == strings.ToLower(value)
}

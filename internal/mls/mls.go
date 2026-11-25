// Package mls implements the epoch-rotation core of group messaging: members
// share a per-epoch secret, and every add, remove, or update rotates it.
//
// This is the MLS group-key model, not RFC 9420 on the wire. There is no
// TreeKEM, HPKE, KeyPackage, Welcome framing, or proposal system; commits are
// Ed25519-signed canonical CBOR and the epoch secret is sealed to each member
// with the memo primitive. A removed member keeps the epochs it already had,
// which is the same forward-secrecy limit MLS has: removal protects later
// epochs, not earlier messages.
package mls

import (
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"

	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/protocol"
)

const (
	// Version is the group format version.
	Version = 1
	// MaxMembers bounds a group so commits and welcome messages stay small.
	MaxMembers = 256
	// MaxPlaintext bounds one encrypted message body.
	MaxPlaintext = 32 << 10
)

const (
	commitDomain = "arne-group-commit-v1"
	keyInfo      = "arne-group-key-v1"
)

var (
	ErrGroup     = errors.New("mls: invalid group")
	ErrMember    = errors.New("mls: unknown member")
	ErrDuplicate = errors.New("mls: duplicate member")
	ErrNotMember = errors.New("mls: not a group member")
	ErrCommit    = errors.New("mls: invalid commit")
	ErrStale     = errors.New("mls: commit does not extend this epoch")
	ErrSignature = errors.New("mls: bad commit signature")
	ErrDecrypt   = errors.New("mls: cannot decrypt")
)

// Action is the state change a commit performs.
type Action string

const (
	Add    Action = "add"
	Remove Action = "remove"
	Update Action = "update"
)

// Member is one group participant. Identity signs commits; Key receives the
// epoch secret.
type Member struct {
	ID       string `json:"id"`
	Identity []byte `json:"identity"`
	Key      []byte `json:"key"`
}

func (m Member) validate() error {
	if m.ID == "" || len(m.ID) > 128 {
		return fmt.Errorf("%w: member id", ErrGroup)
	}
	if len(m.Identity) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: member identity", ErrGroup)
	}
	if len(m.Key) != 32 {
		return fmt.Errorf("%w: member key", ErrGroup)
	}
	return nil
}

// Group is one member's view of the group: the member list plus every epoch
// secret it has seen. Old secrets are kept so history stays readable.
type Group struct {
	ID      string
	Epoch   uint64
	Members []Member

	mu      sync.Mutex
	wrapped map[string][]byte
	secrets map[uint64][32]byte
}

// Document is the public group state: member public keys and the current epoch
// secret sealed to each member. A node can store and relay it without learning
// the secret or holding any private key.
type Document struct {
	V       uint64            `json:"v"`
	Group   string            `json:"group"`
	Epoch   uint64            `json:"epoch"`
	Members []Member          `json:"members"`
	Wrapped map[string][]byte `json:"wrapped"`
}

// State is one member's private view: the public document plus the epoch
// secrets that member has recovered. Clients persist it; nodes never see it.
type State struct {
	Doc     Document          `json:"doc"`
	Secrets map[uint64][]byte `json:"secrets"`
}

// Signer holds the commit-signing key of the member making the change.
type Signer struct {
	ID  string
	Key ed25519.PrivateKey
}

// Commit is a signed epoch transition. Wrapped holds the new epoch secret
// sealed to each member of the new epoch.
type Commit struct {
	V         uint64            `json:"v"`
	Group     string            `json:"group"`
	BaseEpoch uint64            `json:"base_epoch"`
	Epoch     uint64            `json:"epoch"`
	Action    Action            `json:"action"`
	Members   []Member          `json:"members"`
	Wrapped   map[string][]byte `json:"wrapped"`
	Signer    string            `json:"signer"`
	Identity  []byte            `json:"identity"`
	Sig       []byte            `json:"sig"`
}

// Welcome is the key material a new member needs to join at the current epoch.
type Welcome struct {
	Group   string   `json:"group"`
	Epoch   uint64   `json:"epoch"`
	Members []Member `json:"members"`
	Sealed  []byte   `json:"sealed"`
}

// New creates a group at epoch 0. rnd supplies the first epoch secret; pass
// crypto/rand.Reader in production.
func New(id string, members []Member, rnd io.Reader) (*Group, error) {
	if err := validateGroupID(id); err != nil {
		return nil, err
	}
	if err := validateMembers(members); err != nil {
		return nil, err
	}
	secret, err := newSecret(rnd)
	if err != nil {
		return nil, err
	}
	wrapped := make(map[string][]byte, len(members))
	for _, m := range members {
		sealed, err := memo.Seal(m.Key, secret[:], rnd)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrGroup, err)
		}
		wrapped[m.ID] = sealed
	}
	return &Group{
		ID: id, Epoch: 0, Members: cloneMembers(members),
		wrapped: wrapped, secrets: map[uint64][32]byte{0: secret},
	}, nil
}

// Member returns a member by ID.
func (g *Group) Member(id string) (Member, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, m := range g.Members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}

// Welcome seals the current epoch secret to one member so they can join.
func (g *Group) Welcome(memberID string, rnd io.Reader) (Welcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	member, ok := findMember(g.Members, memberID)
	if !ok {
		return Welcome{}, ErrMember
	}
	secret := g.secrets[g.Epoch]
	sealed, err := memo.Seal(member.Key, secret[:], rnd)
	if err != nil {
		return Welcome{}, fmt.Errorf("%w: %v", ErrGroup, err)
	}
	return Welcome{
		Group: g.ID, Epoch: g.Epoch,
		Members: cloneMembers(g.Members), Sealed: sealed,
	}, nil
}

// Join builds a member's group view from a welcome. It checks that the sealed
// secret belongs to this member's key.
func Join(w Welcome, memberID string, seed []byte) (*Group, error) {
	if err := validateGroupID(w.Group); err != nil {
		return nil, err
	}
	if err := validateMembers(w.Members); err != nil {
		return nil, err
	}
	member, ok := findMember(w.Members, memberID)
	if !ok {
		return nil, ErrMember
	}
	pub, err := memo.PublicKey(seed)
	if err != nil || !equalBytes(pub, member.Key) {
		return nil, ErrNotMember
	}
	plaintext, err := memo.Open(seed, w.Sealed)
	if err != nil || len(plaintext) != 32 {
		return nil, ErrDecrypt
	}
	var secret [32]byte
	copy(secret[:], plaintext)
	return &Group{
		ID: w.Group, Epoch: w.Epoch, Members: cloneMembers(w.Members),
		wrapped: map[string][]byte{memberID: append([]byte(nil), w.Sealed...)},
		secrets: map[uint64][32]byte{w.Epoch: secret},
	}, nil
}

// Commit performs action and returns the signed transition. It does not apply
// the change to this group; call Apply on each member's view, including this
// one.
func (g *Group) Commit(action Action, change Member, signer Signer, rnd io.Reader) (Commit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	signerMember, ok := findMember(g.Members, signer.ID)
	if !ok {
		return Commit{}, ErrNotMember
	}
	if len(signer.Key) != ed25519.PrivateKeySize {
		return Commit{}, fmt.Errorf("%w: signer key", ErrCommit)
	}
	if !equalBytes(signerMember.Identity, signer.Key.Public().(ed25519.PublicKey)) {
		return Commit{}, ErrSignature
	}
	next, err := transition(action, g.Members, change)
	if err != nil {
		return Commit{}, err
	}
	secret, err := newSecret(rnd)
	if err != nil {
		return Commit{}, err
	}
	wrapped := make(map[string][]byte, len(next))
	for _, m := range next {
		sealed, err := memo.Seal(m.Key, secret[:], rnd)
		if err != nil {
			return Commit{}, fmt.Errorf("%w: %v", ErrCommit, err)
		}
		wrapped[m.ID] = sealed
	}
	c := Commit{
		V: Version, Group: g.ID, BaseEpoch: g.Epoch, Epoch: g.Epoch + 1,
		Action: action, Members: cloneMembers(next), Wrapped: wrapped,
		Signer: signer.ID, Identity: append([]byte(nil), signerMember.Identity...),
	}
	body, err := commitBody(c)
	if err != nil {
		return Commit{}, err
	}
	c.Sig = ed25519.Sign(signer.Key, body)
	return c, nil
}

// Apply verifies a commit against this member's view and advances the epoch.
// memberID and seed identify the applying member; a removed member has no
// wrapped secret and gets ErrNotMember.
func (g *Group) Apply(c Commit, memberID string, seed []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := verifyCommit(g.documentLocked(), c); err != nil {
		return err
	}
	if _, ok := findMember(c.Members, memberID); !ok {
		return ErrNotMember
	}
	plaintext, err := memo.Open(seed, c.Wrapped[memberID])
	if err != nil || len(plaintext) != 32 {
		return ErrDecrypt
	}
	var secret [32]byte
	copy(secret[:], plaintext)
	g.Epoch = c.Epoch
	g.Members = cloneMembers(c.Members)
	g.wrapped = cloneWrapped(c.Wrapped)
	g.secrets[g.Epoch] = secret
	return nil
}

// Document returns the public group state: safe to store on an untrusted node.
func (g *Group) Document() Document {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.documentLocked()
}

func (g *Group) documentLocked() Document {
	return Document{
		V: Version, Group: g.ID, Epoch: g.Epoch,
		Members: cloneMembers(g.Members), Wrapped: cloneWrapped(g.wrapped),
	}
}

// State returns the member's private view, including every epoch secret it has
// recovered. Persist it only on the member's own machine.
func (g *Group) State() State {
	g.mu.Lock()
	defer g.mu.Unlock()
	secrets := make(map[uint64][]byte, len(g.secrets))
	for epoch, secret := range g.secrets {
		secrets[epoch] = append([]byte(nil), secret[:]...)
	}
	return State{Doc: g.documentLocked(), Secrets: secrets}
}

// Restore rebuilds a member's view from a public document and the epoch
// secrets it already holds. If the member is in the document, the current
// epoch secret is recovered from the document with seed, so a fresh joiner
// needs no prior state. A member removed from the group keeps the epochs it
// already had.
func Restore(s State, memberID string, seed []byte) (*Group, error) {
	if err := validateDocumentCore(s.Doc); err != nil {
		return nil, err
	}
	g := &Group{
		ID: s.Doc.Group, Epoch: s.Doc.Epoch,
		Members: cloneMembers(s.Doc.Members), wrapped: cloneWrapped(s.Doc.Wrapped),
		secrets: make(map[uint64][32]byte, len(s.Secrets)+1),
	}
	for epoch, raw := range s.Secrets {
		if len(raw) != 32 {
			return nil, fmt.Errorf("%w: epoch secret", ErrGroup)
		}
		var secret [32]byte
		copy(secret[:], raw)
		g.secrets[epoch] = secret
	}
	member, ok := findMember(g.Members, memberID)
	if !ok {
		if len(g.secrets) == 0 {
			return nil, ErrNotMember
		}
		return g, nil
	}
	public, err := memo.PublicKey(seed)
	if err != nil || !equalBytes(public, member.Key) {
		return nil, ErrNotMember
	}
	if _, ok := g.secrets[g.Epoch]; !ok {
		plaintext, err := memo.Open(seed, s.Doc.Wrapped[memberID])
		if err != nil || len(plaintext) != 32 {
			return nil, ErrDecrypt
		}
		var secret [32]byte
		copy(secret[:], plaintext)
		g.secrets[g.Epoch] = secret
	}
	return g, nil
}

// ValidateDocument checks a public document received from a client.
func ValidateDocument(d Document) error { return validateDocument(d) }

// VerifyCommit checks a commit against the current public document without
// applying it. A node uses it to relay commits; it cannot unwrap the secret.
func VerifyCommit(current Document, c Commit) error { return verifyCommit(current, c) }

func validateDocument(d Document) error {
	if err := validateDocumentCore(d); err != nil {
		return err
	}
	if len(d.Wrapped) != len(d.Members) {
		return fmt.Errorf("%w: wrapped secrets", ErrGroup)
	}
	for _, m := range d.Members {
		if len(d.Wrapped[m.ID]) == 0 {
			return fmt.Errorf("%w: no wrapped secret for %s", ErrGroup, m.ID)
		}
	}
	return nil
}

// validateDocumentCore checks the parts a member's partial view still has.
func validateDocumentCore(d Document) error {
	if d.V != Version {
		return fmt.Errorf("%w: version", ErrGroup)
	}
	if err := validateGroupID(d.Group); err != nil {
		return err
	}
	return validateMembers(d.Members)
}

func verifyCommit(current Document, c Commit) error {
	if err := validateDocumentCore(current); err != nil {
		return err
	}
	if c.V != Version || c.Group != current.Group {
		return fmt.Errorf("%w: version or group", ErrCommit)
	}
	if c.BaseEpoch != current.Epoch || c.Epoch != current.Epoch+1 {
		return ErrStale
	}
	if err := validateMembers(c.Members); err != nil {
		return err
	}
	signer, ok := findMember(current.Members, c.Signer)
	if !ok || !equalBytes(signer.Identity, c.Identity) {
		return ErrSignature
	}
	body, err := commitBody(c)
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(c.Identity), body, c.Sig) {
		return ErrSignature
	}
	if err := validateTransition(c.Action, current.Members, c.Members); err != nil {
		return err
	}
	if len(c.Wrapped) != len(c.Members) {
		return fmt.Errorf("%w: wrapped secrets", ErrCommit)
	}
	for _, m := range c.Members {
		if len(c.Wrapped[m.ID]) == 0 {
			return fmt.Errorf("%w: no wrapped secret for %s", ErrCommit, m.ID)
		}
	}
	return nil
}

// Seal encrypts plaintext under the current epoch key.
func (g *Group) Seal(plaintext []byte, rnd io.Reader) ([]byte, error) {
	if len(plaintext) > MaxPlaintext {
		return nil, fmt.Errorf("%w: plaintext too large", ErrGroup)
	}
	g.mu.Lock()
	secret, ok := g.secrets[g.Epoch]
	epoch := g.Epoch
	id := g.ID
	g.mu.Unlock()
	if !ok {
		return nil, ErrDecrypt
	}
	aead, err := epochAEAD(id, secret)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSize)
	if _, err := io.ReadFull(rnd, nonce); err != nil {
		return nil, err
	}
	ct := aead.Seal(nil, nonce, plaintext, nil)
	return protocol.Encode(map[string]any{
		"v": uint64(Version), "epoch": epoch, "nonce": nonce, "ct": ct,
	})
}

// Open decrypts a message under the epoch key that sealed it, including
// epochs before the current one.
func (g *Group) Open(envelope []byte) ([]byte, error) {
	m, err := protocol.DecodeMap(envelope)
	if err != nil || len(m) != 4 {
		return nil, fmt.Errorf("%w: envelope", ErrDecrypt)
	}
	if v, _ := m["v"].(uint64); v != Version {
		return nil, fmt.Errorf("%w: envelope version", ErrDecrypt)
	}
	epoch, ok := m["epoch"].(uint64)
	if !ok {
		return nil, fmt.Errorf("%w: envelope epoch", ErrDecrypt)
	}
	nonce, ok := m["nonce"].([]byte)
	if !ok || len(nonce) != chacha20poly1305.NonceSize {
		return nil, fmt.Errorf("%w: envelope nonce", ErrDecrypt)
	}
	ct, ok := m["ct"].([]byte)
	if !ok {
		return nil, fmt.Errorf("%w: envelope ciphertext", ErrDecrypt)
	}
	g.mu.Lock()
	secret, ok := g.secrets[epoch]
	id := g.ID
	g.mu.Unlock()
	if !ok {
		return nil, ErrDecrypt
	}
	aead, err := epochAEAD(id, secret)
	if err != nil {
		return nil, err
	}
	plaintext, err := aead.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

func epochAEAD(group string, secret [32]byte) (cipher.AEAD, error) {
	info := make([]byte, 0, len(keyInfo)+1+len(group))
	info = append(info, keyInfo...)
	info = append(info, 0)
	info = append(info, group...)
	out := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(hkdf.New(sha256.New, secret[:], nil, info), out); err != nil {
		return nil, err
	}
	return chacha20poly1305.New(out)
}

func newSecret(rnd io.Reader) ([32]byte, error) {
	var s [32]byte
	if _, err := io.ReadFull(rnd, s[:]); err != nil {
		return s, err
	}
	return s, nil
}

func commitBody(c Commit) ([]byte, error) {
	members := make([]any, len(c.Members))
	for i, m := range c.Members {
		members[i] = map[string]any{"id": m.ID, "identity": m.Identity, "key": m.Key}
	}
	wrapped := make(map[string]any, len(c.Wrapped))
	for id, sealed := range c.Wrapped {
		wrapped[id] = sealed
	}
	return protocol.Encode(map[string]any{
		"dom": commitDomain, "v": c.V, "group": c.Group,
		"base_epoch": c.BaseEpoch, "epoch": c.Epoch, "action": string(c.Action),
		"members": members, "wrapped": wrapped,
		"signer": c.Signer, "identity": c.Identity,
	})
}

// transition computes the next member list and checks the change fits the
// action.
func transition(action Action, current []Member, change Member) ([]Member, error) {
	switch action {
	case Add:
		if _, exists := findMember(current, change.ID); exists {
			return nil, ErrDuplicate
		}
		if err := change.validate(); err != nil {
			return nil, err
		}
		return cloneMembers(append(cloneMembers(current), change)), nil
	case Remove:
		if _, exists := findMember(current, change.ID); !exists {
			return nil, ErrMember
		}
		next := make([]Member, 0, len(current))
		for _, m := range current {
			if m.ID != change.ID {
				next = append(next, m)
			}
		}
		return next, nil
	case Update:
		if err := change.validate(); err != nil {
			return nil, err
		}
		next := cloneMembers(current)
		for i := range next {
			if next[i].ID == change.ID {
				next[i] = change
				return next, nil
			}
		}
		return nil, ErrMember
	default:
		return nil, fmt.Errorf("%w: action", ErrCommit)
	}
}

// validateTransition checks the member-list diff matches the action, so a
// commit cannot smuggle in an extra member or key change.
func validateTransition(action Action, old, next []Member) error {
	if len(next) == 0 {
		return fmt.Errorf("%w: empty group", ErrCommit)
	}
	switch action {
	case Add:
		if len(next) != len(old)+1 {
			return fmt.Errorf("%w: add size", ErrCommit)
		}
	case Remove:
		if len(next) != len(old)-1 {
			return fmt.Errorf("%w: remove size", ErrCommit)
		}
	case Update:
		if len(next) != len(old) {
			return fmt.Errorf("%w: update size", ErrCommit)
		}
	default:
		return fmt.Errorf("%w: action", ErrCommit)
	}
	changed := 0
	for _, m := range next {
		prev, ok := findMember(old, m.ID)
		if !ok {
			if action != Add {
				return fmt.Errorf("%w: unexpected member", ErrCommit)
			}
			changed++
			continue
		}
		if !equalBytes(prev.Identity, m.Identity) || !equalBytes(prev.Key, m.Key) {
			changed++
		}
	}
	if action == Add && changed != 1 {
		return fmt.Errorf("%w: add change count", ErrCommit)
	}
	if action == Remove && changed != 0 {
		return fmt.Errorf("%w: remove changed a member", ErrCommit)
	}
	if action == Update && changed != 1 {
		return fmt.Errorf("%w: update change count", ErrCommit)
	}
	return nil
}

func validateGroupID(id string) error {
	if id == "" || len(id) > 128 {
		return fmt.Errorf("%w: group id", ErrGroup)
	}
	return nil
}

func validateMembers(members []Member) error {
	if len(members) == 0 || len(members) > MaxMembers {
		return fmt.Errorf("%w: member count", ErrGroup)
	}
	seen := make(map[string]bool, len(members))
	for _, m := range members {
		if err := m.validate(); err != nil {
			return err
		}
		if seen[m.ID] {
			return ErrDuplicate
		}
		seen[m.ID] = true
	}
	return nil
}

func findMember(members []Member, id string) (Member, bool) {
	for _, m := range members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}

func cloneMembers(members []Member) []Member {
	out := make([]Member, len(members))
	for i, m := range members {
		out[i] = Member{
			ID:       m.ID,
			Identity: append([]byte(nil), m.Identity...),
			Key:      append([]byte(nil), m.Key...),
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func cloneWrapped(wrapped map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(wrapped))
	for id, sealed := range wrapped {
		out[id] = append([]byte(nil), sealed...)
	}
	return out
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

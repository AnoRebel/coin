package api

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/mls"
)

// channelGroup is the node's view of one channel's MLS group. The node holds
// the member signing keys and memo seeds so the API can commit and seal without
// a second client; that also means the node can read channel plaintext.
type channelGroup struct {
	mu      sync.Mutex
	group   *mls.Group
	signers map[string]ed25519.PrivateKey
	seeds   map[string][]byte
}

// groupRegistry maps a channel label to its group. State is in memory, like the
// channel log: a restart drops every group.
type groupRegistry struct {
	mu     sync.Mutex
	groups map[string]*channelGroup
}

func newGroupRegistry() *groupRegistry {
	return &groupRegistry{groups: map[string]*channelGroup{}}
}

func (r *groupRegistry) get(channel string) (*channelGroup, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[channel]
	return g, ok
}

func (r *groupRegistry) put(channel string, g *channelGroup) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.groups[channel]; exists {
		return false
	}
	r.groups[channel] = g
	return true
}

type groupCreateRequest struct {
	Members []string `json:"members"`
}

// createChannelGroup creates a group for the channel with one key pair per
// named member. Private keys never leave the node.
func (s *Server) createChannelGroup(c *echo.Context) error {
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in groupCreateRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid group body")
	}
	if len(in.Members) == 0 || len(in.Members) > mls.MaxMembers {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "members must name 1 to 256 people")
	}
	members := make([]mls.Member, 0, len(in.Members))
	signers := make(map[string]ed25519.PrivateKey, len(in.Members))
	seeds := make(map[string][]byte, len(in.Members))
	for _, id := range in.Members {
		if !validGroupMemberID(id) {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid member id")
		}
		if _, exists := signers[id]; exists {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "duplicate member id")
		}
		member, key, seed, err := newGroupMember(id)
		if err != nil {
			return err
		}
		members = append(members, member)
		signers[id] = key
		seeds[id] = seed
	}
	channel := c.Param("channel")
	group, err := mls.New(channel, members, rand.Reader)
	if err != nil {
		return groupError(err)
	}
	if !s.groups.put(channel, &channelGroup{group: group, signers: signers, seeds: seeds}) {
		return apiErr(http.StatusConflict, "GROUP_EXISTS", "channel already has a group")
	}
	return c.JSON(http.StatusOK, groupView(group))
}

// getChannelGroup returns the member list and current epoch.
func (s *Server) getChannelGroup(c *echo.Context) error {
	channel := c.Param("channel")
	cg, ok := s.groups.get(channel)
	if !ok {
		return apiErr(http.StatusNotFound, "GROUP_NOT_FOUND", "channel has no group")
	}
	cg.mu.Lock()
	defer cg.mu.Unlock()
	return c.JSON(http.StatusOK, groupView(cg.group))
}

type groupCommitRequest struct {
	Action string `json:"action"`
	Member string `json:"member"`
	Signer string `json:"signer,omitempty"`
}

// commitChannelGroup rotates the epoch after an add, remove, or key update.
func (s *Server) commitChannelGroup(c *echo.Context) error {
	channel := c.Param("channel")
	cg, ok := s.groups.get(channel)
	if !ok {
		return apiErr(http.StatusNotFound, "GROUP_NOT_FOUND", "channel has no group")
	}
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in groupCommitRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid commit body")
	}
	signer, err := s.groupSigner(c, cg, in.Signer)
	if err != nil {
		return err
	}
	action := mls.Action(in.Action)
	if action != mls.Add && action != mls.Remove && action != mls.Update {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "action must be add, remove, or update")
	}
	if !validGroupMemberID(in.Member) {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid member id")
	}

	cg.mu.Lock()
	defer cg.mu.Unlock()

	change := mls.Member{ID: in.Member}
	var newKey ed25519.PrivateKey
	var newSeed []byte
	if action == mls.Add || action == mls.Update {
		change, newKey, newSeed, err = newGroupMember(in.Member)
		if err != nil {
			return err
		}
	}
	commit, err := cg.group.Commit(action, change, mls.Signer{ID: signer, Key: cg.signers[signer]}, rand.Reader)
	if err != nil {
		return groupError(err)
	}
	// Any member of the new epoch can unwrap the rotated secret.
	applier := commit.Members[0].ID
	if err := cg.group.Apply(commit, applier, cg.seeds[applier]); err != nil {
		return groupError(err)
	}
	switch action {
	case mls.Add:
		cg.signers[in.Member] = newKey
		cg.seeds[in.Member] = newSeed
	case mls.Update:
		cg.signers[in.Member] = newKey
		cg.seeds[in.Member] = newSeed
	case mls.Remove:
		delete(cg.signers, in.Member)
		delete(cg.seeds, in.Member)
	}
	return c.JSON(http.StatusOK, groupView(cg.group))
}

type groupSealRequest struct {
	Plaintext []byte `json:"plaintext"`
}

// sealChannelMessage encrypts plaintext under the current epoch key.
func (s *Server) sealChannelMessage(c *echo.Context) error {
	cg, err := s.channelGroup(c)
	if err != nil {
		return err
	}
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in groupSealRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || len(in.Plaintext) == 0 {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "plaintext is required")
	}
	cg.mu.Lock()
	defer cg.mu.Unlock()
	sealed, err := cg.group.Seal(in.Plaintext, rand.Reader)
	if err != nil {
		return groupError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"ciphertext": sealed, "epoch": cg.group.Epoch})
}

type groupOpenRequest struct {
	Ciphertext []byte `json:"ciphertext"`
}

// openChannelMessage decrypts a payload from any epoch the node still holds.
func (s *Server) openChannelMessage(c *echo.Context) error {
	cg, err := s.channelGroup(c)
	if err != nil {
		return err
	}
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in groupOpenRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || len(in.Ciphertext) == 0 {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "ciphertext is required")
	}
	cg.mu.Lock()
	defer cg.mu.Unlock()
	plaintext, err := cg.group.Open(in.Ciphertext)
	if err != nil {
		return groupError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"plaintext": plaintext})
}

func (s *Server) channelGroup(c *echo.Context) (*channelGroup, error) {
	cg, ok := s.groups.get(c.Param("channel"))
	if !ok {
		return nil, apiErr(http.StatusNotFound, "GROUP_NOT_FOUND", "channel has no group")
	}
	return cg, nil
}

// groupSigner resolves who signs the commit. A workspace member cannot sign as
// somebody else.
func (s *Server) groupSigner(c *echo.Context, cg *channelGroup, claimed string) (string, error) {
	actor, _ := c.Get("actor").(string)
	if actor == "" {
		if cred := credentialFrom(c); cred != nil && cred.Subject != "" && !strings.HasPrefix(cred.Subject, "api-key:") {
			actor = cred.Subject
		}
	}
	if actor != "" && claimed != "" && claimed != actor {
		return "", apiErr(http.StatusForbidden, "FORBIDDEN", "signer must match the authenticated principal")
	}
	if claimed == "" {
		claimed = actor
	}
	if claimed == "" {
		return "", apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "signer is required")
	}
	if _, ok := cg.signers[claimed]; !ok {
		return "", apiErr(http.StatusForbidden, "NOT_GROUP_MEMBER", "signer is not a group member")
	}
	return claimed, nil
}

func groupView(g *mls.Group) map[string]any {
	members := make([]map[string]string, 0, len(g.Members))
	for _, m := range g.Members {
		members = append(members, map[string]string{"id": m.ID, "identity": hex.EncodeToString(m.Identity)})
	}
	sort.Slice(members, func(i, j int) bool { return members[i]["id"] < members[j]["id"] })
	return map[string]any{"group": g.ID, "epoch": g.Epoch, "members": members}
}

// newGroupMember generates the signing key and memo key for one member.
func newGroupMember(id string) (mls.Member, ed25519.PrivateKey, []byte, error) {
	identity, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return mls.Member{}, nil, nil, err
	}
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return mls.Member{}, nil, nil, err
	}
	receive, err := memo.PublicKey(seed)
	if err != nil {
		return mls.Member{}, nil, nil, err
	}
	return mls.Member{ID: id, Identity: identity, Key: receive}, key, seed, nil
}

// validGroupMemberID keeps member labels printable and URL-safe.
func validGroupMemberID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		switch r {
		case '_', '-', '.', ':', '@':
			continue
		}
		return false
	}
	return true
}

func groupError(err error) error {
	switch {
	case errors.Is(err, mls.ErrDuplicate):
		return apiErr(http.StatusConflict, "MEMBER_EXISTS", err.Error())
	case errors.Is(err, mls.ErrMember), errors.Is(err, mls.ErrNotMember):
		return apiErr(http.StatusNotFound, "MEMBER_NOT_FOUND", err.Error())
	case errors.Is(err, mls.ErrStale):
		return apiErr(http.StatusConflict, "STALE_EPOCH", err.Error())
	case errors.Is(err, mls.ErrSignature):
		return apiErr(http.StatusForbidden, "BAD_SIGNATURE", err.Error())
	default:
		return apiErr(http.StatusBadRequest, "INVALID_GROUP", err.Error())
	}
}

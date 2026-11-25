package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/mls"
)

// channelGroup is the node's view of one channel's group: public member keys
// and the current epoch secret sealed to each member. The node never holds a
// private key or a plaintext epoch secret, so it cannot read channel plaintext.
type channelGroup struct {
	mu  sync.Mutex
	doc mls.Document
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

// createChannelGroup stores a public group document built by a client. The
// document carries member public keys and the epoch secret sealed to each
// member, so the node can relay it without being able to read it.
func (s *Server) createChannelGroup(c *echo.Context) error {
	channel := c.Param("channel")
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var doc mls.Document
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid group document")
	}
	if doc.Group != channel {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "group id must match the channel")
	}
	if doc.Epoch != 0 {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "a new group starts at epoch 0")
	}
	if err := mls.ValidateDocument(doc); err != nil {
		return groupError(err)
	}
	if !s.groups.put(channel, &channelGroup{doc: doc}) {
		return apiErr(http.StatusConflict, "GROUP_EXISTS", "channel already has a group")
	}
	return c.JSON(http.StatusOK, doc)
}

// getChannelGroup returns the public group document.
func (s *Server) getChannelGroup(c *echo.Context) error {
	cg, ok := s.groups.get(c.Param("channel"))
	if !ok {
		return apiErr(http.StatusNotFound, "GROUP_NOT_FOUND", "channel has no group")
	}
	cg.mu.Lock()
	defer cg.mu.Unlock()
	return c.JSON(http.StatusOK, cg.doc)
}

type groupCommitRequest struct {
	Commit mls.Commit `json:"commit"`
}

// commitChannelGroup verifies a signed epoch transition from a member and
// replaces the stored document. The node never sees the new epoch secret.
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
	if in.Commit.Group != channel {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "commit group must match the channel")
	}
	if actor := s.groupActor(c); actor != "" && actor != in.Commit.Signer {
		return apiErr(http.StatusForbidden, "FORBIDDEN", "signer must match the authenticated principal")
	}

	cg.mu.Lock()
	defer cg.mu.Unlock()
	if !hasGroupMember(cg.doc.Members, in.Commit.Signer) {
		return apiErr(http.StatusForbidden, "NOT_GROUP_MEMBER", "signer is not a group member")
	}
	if err := mls.VerifyCommit(cg.doc, in.Commit); err != nil {
		return groupError(err)
	}
	cg.doc = mls.Document{
		V: in.Commit.V, Group: in.Commit.Group, Epoch: in.Commit.Epoch,
		Members: in.Commit.Members, Wrapped: in.Commit.Wrapped,
	}
	return c.JSON(http.StatusOK, cg.doc)
}

func (s *Server) groupActor(c *echo.Context) string {
	if actor, _ := c.Get("actor").(string); actor != "" {
		return actor
	}
	if cred := credentialFrom(c); cred != nil && cred.Subject != "" && !strings.HasPrefix(cred.Subject, "api-key:") {
		return cred.Subject
	}
	return ""
}

func hasGroupMember(members []mls.Member, id string) bool {
	for _, m := range members {
		if m.ID == id {
			return true
		}
	}
	return false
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

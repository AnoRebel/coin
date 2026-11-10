package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/channel"
)

// channelMessageRequest is the writable message surface. The sender is taken
// from the authenticated workspace member; an unauthenticated devnet node
// accepts an explicit sender instead.
type channelMessageRequest struct {
	Sender     string               `json:"sender,omitempty"`
	ClientID   string               `json:"client_id"`
	Kind       channel.Kind         `json:"kind,omitempty"`
	Text       string               `json:"text,omitempty"`
	Payment    string               `json:"payment,omitempty"`
	Notice     string               `json:"notice,omitempty"`
	File       *channel.FilePointer `json:"file,omitempty"`
	Ciphertext []byte               `json:"ciphertext,omitempty"`
}

// publishMessage validates and appends one channel message. A retry with the
// same client ID and body returns the stored message with duplicate=true.
func (s *Server) publishMessage(c *echo.Context) error {
	if s.cfg.Messages == nil {
		return apiErr(http.StatusNotFound, "NOT_FOUND", "message store is not configured")
	}
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in channelMessageRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid message body")
	}
	sender, err := s.messageSender(c, in.Sender)
	if err != nil {
		return err
	}
	message := channel.Message{
		Channel: c.Param("channel"), Sender: sender, ClientID: in.ClientID,
		Kind: in.Kind, Text: in.Text, Payment: in.Payment, Notice: in.Notice,
		File: in.File, Ciphertext: in.Ciphertext,
	}
	s.cfg.Messages.Prune()
	stored, duplicate, err := s.cfg.Messages.Publish(message)
	if err != nil {
		return channelError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"message": stored, "duplicate": duplicate})
}

// listMessages pages a channel after an exclusive sequence cursor.
func (s *Server) listMessages(c *echo.Context) error {
	if s.cfg.Messages == nil {
		return apiErr(http.StatusNotFound, "NOT_FOUND", "message store is not configured")
	}
	if err := checkQuery(c, "after", "limit"); err != nil {
		return err
	}
	var after uint64
	if raw := c.QueryParam("after"); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "after must be a sequence number")
		}
		after = parsed
	}
	limit, err := pageLimit(c, channel.DefaultLimit, channel.MaxLimit)
	if err != nil {
		return err
	}
	s.cfg.Messages.Prune()
	messages, err := s.cfg.Messages.Read(c.Param("channel"), after, limit)
	if err != nil {
		return channelError(err)
	}
	body := map[string]any{"items": messages}
	if len(messages) > 0 {
		body["next_cursor"] = messages[len(messages)-1].Seq
	}
	return c.JSON(http.StatusOK, body)
}

// messageSender resolves the identity a message is published under. A
// workspace member cannot spoof another sender.
func (s *Server) messageSender(c *echo.Context, claimed string) (string, error) {
	actor, _ := c.Get("actor").(string)
	if actor == "" {
		if cred := credentialFrom(c); cred != nil && cred.Subject != "" && !strings.HasPrefix(cred.Subject, "api-key:") {
			actor = cred.Subject
		}
	}
	if actor != "" {
		if claimed != "" && claimed != actor {
			return "", apiErr(http.StatusForbidden, "FORBIDDEN", "sender must match the authenticated principal")
		}
		return actor, nil
	}
	if claimed == "" {
		return "", apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "sender is required when no workspace is configured")
	}
	return claimed, nil
}

func channelError(err error) error {
	switch {
	case errors.Is(err, channel.ErrConflict):
		return apiErr(http.StatusConflict, "CONFLICT", err.Error())
	case errors.Is(err, channel.ErrExpired):
		return apiErr(http.StatusGone, "CURSOR_EXPIRED", err.Error())
	case errors.Is(err, channel.ErrInvalid):
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
	default:
		return err
	}
}

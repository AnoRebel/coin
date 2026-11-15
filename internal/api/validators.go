package api

import (
	"context"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
)

// Validator is one consensus validator as the node's CometBFT reports it.
type Validator struct {
	Address          string `json:"address"`
	PubKeyType       string `json:"pub_key_type"`
	PubKey           string `json:"pub_key"`
	VotingPower      int64  `json:"voting_power"`
	ProposerPriority int64  `json:"proposer_priority"`
}

// ValidatorsPage is the validator set at one height.
type ValidatorsPage struct {
	Height int64       `json:"height"`
	Total  int         `json:"total"`
	Items  []Validator `json:"items"`
}

// ValidatorSource reports the consensus validator set. The API does not own
// consensus, so the command wires this to CometBFT; nil means the node has no
// consensus validator set to show (for example, the devnet ledger loop).
type ValidatorSource func(ctx context.Context) (ValidatorsPage, error)

func (s *Server) listValidators(c *echo.Context) error {
	if err := checkQuery(c); err != nil {
		return err
	}
	if s.cfg.Validators == nil {
		return apiErr(http.StatusServiceUnavailable, "UNAVAILABLE",
			"this node does not expose a consensus validator set")
	}
	ctx, cancel := context.WithTimeout(c.Request().Context(), 3*time.Second)
	defer cancel()
	page, err := s.cfg.Validators(ctx)
	if err != nil {
		return apiErr(http.StatusServiceUnavailable, "UNAVAILABLE", err.Error())
	}
	if page.Items == nil {
		page.Items = []Validator{}
	}
	return c.JSON(http.StatusOK, page)
}

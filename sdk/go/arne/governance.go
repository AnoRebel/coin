package arne

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/anorebel/coin/internal/governance"
)

// Governance types, re-exported so callers and the node agree on field names.
type (
	Proposal         = governance.Proposal
	ProposalAction   = governance.Action
	GovernanceParams = governance.Params
)

// ProposalID derives the stable proposal identifier used by the node.
var ProposalID = governance.ProposalID

// ProposalPage is one page of proposals; Cursor is empty on the last page.
type ProposalPage struct {
	Items  []Proposal `json:"items"`
	Cursor string     `json:"cursor,omitempty"`
}

// GovernanceParams fetches the live governance parameters.
func (c *Client) GovernanceParams(ctx context.Context) (GovernanceParams, error) {
	var out GovernanceParams
	err := c.do(ctx, http.MethodGet, "/v1/governance/params", nil, "", &out)
	return out, err
}

// Proposals lists proposals newest first. An empty status returns every state;
// limit zero uses the server default.
func (c *Client) Proposals(ctx context.Context, status string, limit int, cursor string) (ProposalPage, error) {
	query := url.Values{}
	if status != "" {
		query.Set("status", status)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var out ProposalPage
	path := "/v1/governance/proposals"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	err := c.do(ctx, http.MethodGet, path, nil, "", &out)
	return out, err
}

// Proposal fetches one proposal by ID.
func (c *Client) Proposal(ctx context.Context, id string) (Proposal, error) {
	var out Proposal
	err := c.do(ctx, http.MethodGet, "/v1/governance/proposals/"+url.PathEscape(id), nil, "", &out)
	return out, err
}

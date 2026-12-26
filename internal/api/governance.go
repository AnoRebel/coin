package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/ledger"
)

// proposalID validates a proposal identifier: 32 lowercase hex characters.
func proposalID(raw string) bool {
	if len(raw) != 32 || raw != strings.ToLower(raw) {
		return false
	}
	for _, r := range raw {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func (s *Server) governanceParams(c *echo.Context) error {
	var params governance.Params
	if err := s.node.View(func(st *ledger.State) error {
		gs, err := st.Governance()
		if err != nil {
			return err
		}
		params = gs.Params
		return nil
	}); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, params)
}

type proposalPage struct {
	Items  []*governance.Proposal `json:"items"`
	Cursor string                 `json:"cursor,omitempty"`
}

func (s *Server) listProposals(c *echo.Context) error {
	if err := checkQuery(c, "limit", "cursor", "order", "status"); err != nil {
		return err
	}
	limit, err := pageLimit(c, 50, 500)
	if err != nil {
		return err
	}
	descending, err := pageOrder(c)
	if err != nil {
		return err
	}
	status := c.QueryParam("status")
	if status != "" {
		switch governance.Status(status) {
		case governance.Deposit, governance.Voting, governance.Passed, governance.Rejected,
			governance.Timelocked, governance.Executed, governance.Cancelled, governance.Failed:
		default:
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT",
				"status must be one of: deposit, voting, passed, rejected, timelock, executed, cancelled, failed")
		}
	}
	cursor := c.QueryParam("cursor")
	if cursor != "" && !proposalID(cursor) {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "cursor must be a proposal id")
	}
	var items []*governance.Proposal
	if err := s.node.View(func(st *ledger.State) error {
		gs, err := st.Governance()
		if err != nil {
			return err
		}
		items = make([]*governance.Proposal, 0, len(gs.Proposals))
		for _, p := range gs.Proposals {
			if status != "" && string(p.Status) != status {
				continue
			}
			copy := *p
			items = append(items, &copy)
		}
		return nil
	}); err != nil {
		return err
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt != items[j].CreatedAt {
			if descending {
				return items[i].CreatedAt > items[j].CreatedAt
			}
			return items[i].CreatedAt < items[j].CreatedAt
		}
		if descending {
			return items[i].ID > items[j].ID
		}
		return items[i].ID < items[j].ID
	})
	start := 0
	if cursor != "" {
		for i, p := range items {
			if p.ID == cursor {
				start = i + 1
				break
			}
		}
	}
	page := proposalPage{Items: []*governance.Proposal{}}
	end := start + limit
	if end < len(items) {
		page.Items = items[start:end]
		page.Cursor = items[end-1].ID
	} else if start < len(items) {
		page.Items = items[start:]
	}
	return c.JSON(http.StatusOK, page)
}

func (s *Server) getProposal(c *echo.Context) error {
	id := c.Param("id")
	if !proposalID(id) {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "proposal id must be 32 lowercase hex characters")
	}
	var proposal *governance.Proposal
	if err := s.node.View(func(st *ledger.State) error {
		gs, err := st.Governance()
		if err != nil {
			return err
		}
		p, ok := gs.Get(id)
		if !ok {
			return nil
		}
		copy := *p
		proposal = &copy
		return nil
	}); err != nil {
		return err
	}
	if proposal == nil {
		return apiErr(http.StatusNotFound, "PROPOSAL_NOT_FOUND", fmt.Sprintf("proposal %s not found", id))
	}
	return c.JSON(http.StatusOK, proposal)
}

package api

import (
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/anorebel/coin/internal/ledger"
)

// stakeView is one account's staking position.
type stakeView struct {
	Address    string                  `json:"address"`
	Stake      uint64                  `json:"stake"`
	Delegation string                  `json:"delegation,omitempty"`
	Unbonding  []ledger.UnbondingEntry `json:"unbonding"`
}

// getStake reads bonded stake, delegation, and pending unbonds from the ledger.
// The set of consensus validators is a separate concern; this is the account's
// own position, so it does not need the consensus engine.
func (s *Server) getStake(c *echo.Context) error {
	if err := checkQuery(c); err != nil {
		return err
	}
	address := c.Param("address")
	view := stakeView{Address: address}
	if err := s.node.View(func(st *ledger.State) error {
		unbonding, err := st.Unbonding(address)
		if err != nil {
			return err
		}
		view.Stake = st.Stake(address)
		view.Delegation = st.Delegation(address)
		view.Unbonding = append([]ledger.UnbondingEntry(nil), unbonding...)
		return nil
	}); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, view)
}

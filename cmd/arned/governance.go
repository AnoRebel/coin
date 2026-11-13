package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

// validProposalID reports whether raw is a 32-character lowercase hex ID.
func validProposalID(raw string) bool {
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

// fetchProposal reads one proposal after checking the node's network.
func fetchProposal(network, id string) (governance.Proposal, error) {
	var proposal governance.Proposal
	if !validProposalID(id) {
		return proposal, errors.New("proposal ID must be 32 lowercase hex characters")
	}
	var status struct {
		Network string `json:"network"`
	}
	if err := getJSON("/v1/status", &status); err != nil {
		return proposal, err
	}
	if status.Network != network {
		return proposal, fmt.Errorf("API network %s conflicts with %s", status.Network, network)
	}
	if err := getJSON("/v1/governance/proposals/"+url.PathEscape(id), &proposal); err != nil {
		return proposal, err
	}
	if proposal.ID != id {
		return proposal, errors.New("API returned a malformed proposal")
	}
	return proposal, nil
}

// decodeAction parses one --action value. JSON numbers are promoted to uint64
// because ledger payloads reject float64 amounts.
func decodeAction(raw string) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var action map[string]any
	if err := decoder.Decode(&action); err != nil {
		return nil, fmt.Errorf("--action must be JSON: %w", err)
	}
	typ, _ := action["type"].(string)
	if typ == "" {
		return nil, errors.New("--action must have a string type")
	}
	if rawParams, ok := action["params"]; ok {
		params, ok := rawParams.(map[string]any)
		if !ok {
			return nil, errors.New("--action params must be an object")
		}
		for name, value := range params {
			number, ok := value.(json.Number)
			if !ok {
				continue
			}
			units, err := strconv.ParseUint(number.String(), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("--action param %s must be an unsigned integer", name)
			}
			params[name] = units
		}
		action["params"] = params
	}
	return action, nil
}

func governanceCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "governance", Short: "Read and drive on-chain proposals"}

	params := &cobra.Command{Use: "params", Short: "Print governance parameters", RunE: func(cmd *cobra.Command, args []string) error {
		var out map[string]any
		if err := getJSON("/v1/governance/params", &out); err != nil {
			return err
		}
		return printJSON(out)
	}}

	var network, status, cursor string
	var limit int
	var order string
	proposals := &cobra.Command{Use: "proposals", Short: "List proposals", RunE: func(cmd *cobra.Command, args []string) error {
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
		if order != "desc" {
			query.Set("order", order)
		}
		path := "/v1/governance/proposals"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		var out struct {
			Items  []governance.Proposal `json:"items"`
			Cursor string                `json:"cursor"`
		}
		if err := getJSON(path, &out); err != nil {
			return err
		}
		return printJSON(out)
	}}
	proposals.Flags().StringVar(&status, "status", "", "filter by lifecycle state")
	proposals.Flags().IntVar(&limit, "limit", 50, "page size (1-500)")
	proposals.Flags().StringVar(&cursor, "cursor", "", "proposal ID from the previous page")
	proposals.Flags().StringVar(&order, "order", "desc", "asc or desc")

	var id string
	show := &cobra.Command{Use: "show", Short: "Print one proposal", RunE: func(cmd *cobra.Command, args []string) error {
		proposal, err := fetchProposal(network, id)
		if err != nil {
			return err
		}
		return printJSON(proposal)
	}}
	show.Flags().StringVar(&network, "network", "arne:devnet", "network ID")
	show.Flags().StringVar(&id, "id", "", "proposal ID")
	_ = show.MarkFlagRequired("id")

	var mnemonic, kind, title, deposit, voteOption string
	var activationHeight uint64
	var rawActions []string
	var wait bool
	submit := &cobra.Command{Use: "submit", Short: "Open a proposal as its proposer", RunE: func(cmd *cobra.Command, args []string) error {
		kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
		if err != nil {
			return err
		}
		info, err := fetchAsset(protocol.NativeAsset(network))
		if err != nil {
			return err
		}
		units, err := parseAmount(deposit, info.Decimals)
		if err != nil {
			return err
		}
		if len(rawActions) == 0 {
			return errors.New("--action is required at least once")
		}
		actions := make([]any, 0, len(rawActions))
		for _, raw := range rawActions {
			action, err := decodeAction(raw)
			if err != nil {
				return err
			}
			actions = append(actions, action)
		}
		payload := map[string]any{
			"kind": kind, "deposit": units,
			"activation_height": activationHeight, "actions": actions,
		}
		if title != "" {
			payload["title"] = title
		}
		tx, err := signTx(kp, network, protocol.TxSubmitProposal, payload)
		if err != nil {
			return err
		}
		fmt.Printf("proposal: %s\n", governance.ProposalID(network, kp.Address, tx.Nonce))
		return submitSigned(tx, wait)
	}}
	submit.Flags().StringVar(&network, "network", "arne:devnet", "network ID")
	submit.Flags().StringVar(&mnemonic, "mnemonic", "", "proposer mnemonic")
	submit.Flags().StringVar(&kind, "kind", "parameter", "proposal kind")
	submit.Flags().StringVar(&title, "title", "", "short title")
	submit.Flags().StringVar(&deposit, "deposit", "", "human deposit amount in native units")
	submit.Flags().Uint64Var(&activationHeight, "activation-height", 0, "height an accepted change activates")
	submit.Flags().StringArrayVar(&rawActions, "action", nil, `action JSON, e.g. '{"type":"set_parameter","params":{"name":"base_fee","value":2}}'`)
	submit.Flags().BoolVar(&wait, "wait", false, "wait for the receipt")
	for _, flag := range []string{"mnemonic", "deposit"} {
		_ = submit.MarkFlagRequired(flag)
	}

	vote := &cobra.Command{Use: "vote", Short: "Cast a ballot as a bonded voter", RunE: func(cmd *cobra.Command, args []string) error {
		if voteOption != "yes" && voteOption != "no" && voteOption != "abstain" {
			return errors.New("--option must be yes, no, or abstain")
		}
		if !validProposalID(id) {
			return errors.New("proposal ID must be 32 lowercase hex characters")
		}
		kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
		if err != nil {
			return err
		}
		tx, err := signTx(kp, network, protocol.TxVoteProposal, map[string]any{"id": id, "option": voteOption})
		if err != nil {
			return err
		}
		return submitSigned(tx, wait)
	}}
	vote.Flags().StringVar(&network, "network", "arne:devnet", "network ID")
	vote.Flags().StringVar(&mnemonic, "mnemonic", "", "voter mnemonic")
	vote.Flags().StringVar(&id, "id", "", "proposal ID")
	vote.Flags().StringVar(&voteOption, "option", "yes", "yes, no, or abstain")
	vote.Flags().BoolVar(&wait, "wait", false, "wait for the receipt")
	for _, flag := range []string{"mnemonic", "id"} {
		_ = vote.MarkFlagRequired(flag)
	}

	lifecycle := func(use, short, txType string) *cobra.Command {
		var network, mnemonic, id string
		var wait bool
		cmd := &cobra.Command{Use: use, Short: short, RunE: func(cmd *cobra.Command, args []string) error {
			if !validProposalID(id) {
				return errors.New("proposal ID must be 32 lowercase hex characters")
			}
			kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
			if err != nil {
				return err
			}
			tx, err := signTx(kp, network, txType, map[string]any{"id": id})
			if err != nil {
				return err
			}
			return submitSigned(tx, wait)
		}}
		cmd.Flags().StringVar(&network, "network", "arne:devnet", "network ID")
		cmd.Flags().StringVar(&mnemonic, "mnemonic", "", "signer mnemonic")
		cmd.Flags().StringVar(&id, "id", "", "proposal ID")
		cmd.Flags().BoolVar(&wait, "wait", false, "wait for the receipt")
		for _, flag := range []string{"mnemonic", "id"} {
			_ = cmd.MarkFlagRequired(flag)
		}
		return cmd
	}

	cmd.AddCommand(params, proposals, show, submit, vote,
		lifecycle("queue", "Start the timelock of a passed proposal", protocol.TxQueueProposal),
		lifecycle("execute", "Execute a timelocked proposal", protocol.TxExecuteProposal),
		lifecycle("cancel", "Cancel your own proposal", protocol.TxCancelProposal))
	return cmd
}

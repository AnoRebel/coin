package tests

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
)

// governanceRecord is one governance corpus case. The operation list drives the
// same lifecycle in both implementations; the Go side writes the expected
// outcome.
type governanceRecord struct {
	Network string            `json:"network"`
	Params  governance.Params `json:"params"`
	Ops     []governanceOp    `json:"ops"`
}

type governanceOp struct {
	Op         string               `json:"op"`
	Now        uint64               `json:"now"`
	TotalPower uint64               `json:"total_power,omitempty"`
	Proposal   *governance.Proposal `json:"proposal,omitempty"`
	ID         string               `json:"id,omitempty"`
	Voter      string               `json:"voter,omitempty"`
	Option     string               `json:"option,omitempty"`
	Weight     uint64               `json:"weight,omitempty"`
	Actor      string               `json:"actor,omitempty"`
}

type governanceProposal struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	Yes            uint64 `json:"yes"`
	No             uint64 `json:"no"`
	Abstain        uint64 `json:"abstain"`
	TimelockEnd    uint64 `json:"timelock_end"`
	Refunded       bool   `json:"refunded"`
	ExecutionError string `json:"execution_error"`
}

type governanceResult struct {
	Proposals []governanceProposal `json:"proposals"`
	Errors    []string             `json:"errors"`
	Changed   [][]string           `json:"changed"`
	Applied   []string             `json:"applied"`
}

// TestDifferentialGovernanceParity replays generated proposal lifecycles in Go
// and Python and requires the same proposal states, tallies, and error codes.
func TestDifferentialGovernanceParity(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the differential check")
	}
	var corpus []differentialRecord
	var expected []governanceResult
	for seed := int64(1); seed <= 8; seed++ {
		record, result := buildGovernanceCase(seed)
		corpus = append(corpus, record)
		expected = append(expected, result)
	}

	got := runGovernanceDiffcheck(t, corpus)
	if len(got) != len(expected) {
		t.Fatalf("python returned %d results, want %d", len(got), len(expected))
	}
	for i := range expected {
		if !reflect.DeepEqual(got[i], expected[i]) {
			t.Fatalf("governance case %d diverged\ngo: %+v\npy: %+v", i, expected[i], got[i])
		}
	}
}

// TestDifferentialGovernanceTally bonds real stake with transactions and
// tallies a two-percent-holder proposal and a full-turnout proposal in both
// nodes.
func TestDifferentialGovernanceTally(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the differential check")
	}
	const network = "arne:devnet"
	const now, height = uint64(1_700_000_100), uint64(1)
	holder, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	whale, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := protocol.ChainID(network)
	if err != nil {
		t.Fatal(err)
	}
	native := protocol.NativeAsset(network)
	params := governance.DefaultParams()
	params.DepositPeriod = 0
	params.VotingPeriod = 10
	params.Timelock = 5
	params.QuorumBps = 2000
	params.ThresholdBps = 5001
	params.ConstitutionalTimelock = 50
	params.MaxVoterBps = 0
	params.MaxActions = 4
	params.MinDeposit = 100_000_000
	genesis := ledger.Genesis{
		Network: network, Chain: chain, Time: 1_700_000_000,
		Params: ledger.DefaultParams(), Governance: &params,
		Allocations: []ledger.Allocation{
			{Address: holder.Address, Asset: native, Amount: 1_000_000_000_000_000 + 1_000_000_000},
			{Address: whale.Address, Asset: native, Amount: 49_000_000_000_000_000 + 1_000_000_000},
		},
	}
	state, err := ledger.NewGenesis(genesis)
	if err != nil {
		t.Fatal(err)
	}
	// Total bonded power is 5e16: holder 1e15 (2%), whale 4.9e16.
	bondHolder := uint64(1_000_000_000_000_000)
	bondWhale := uint64(49_000_000_000_000_000)
	nonces := map[string]uint64{}
	next := func(kp *protocol.KeyPair, typ string, payload map[string]any) protocol.Tx {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: chain,
			Type: typ, Signer: kp.Address, Nonce: nonces[kp.Address],
			CreatedAt: 1_700_000_000, ExpiresAt: 1_700_003_600,
			FeeAsset: native, MaxFee: 10_000, Payload: payload,
		}
		if err := tx.Sign(kp); err != nil {
			t.Fatal(err)
		}
		nonces[kp.Address]++
		return tx
	}
	actions := []any{map[string]any{
		"type":   "set_parameter",
		"params": map[string]any{"name": "base_fee", "value": uint64(2000)},
	}}
	submit := func() (protocol.Tx, string) {
		tx := next(holder, protocol.TxSubmitProposal, map[string]any{
			"kind": "parameter", "title": "differential tally",
			"deposit": uint64(100_000_000), "activation_height": uint64(10),
			"actions": actions,
		})
		return tx, governance.ProposalID(network, holder.Address, tx.Nonce)
	}
	bondHolderTx := next(holder, protocol.TxBond, map[string]any{"amount": bondHolder})
	bondWhaleTx := next(whale, protocol.TxBond, map[string]any{"amount": bondWhale})
	smallSubmit, smallID := submit()
	fullSubmit, fullID := submit()
	smallVote := next(holder, protocol.TxVoteProposal, map[string]any{"id": smallID, "option": "yes"})
	fullVoteHolder := next(holder, protocol.TxVoteProposal, map[string]any{"id": fullID, "option": "yes"})
	fullVoteWhale := next(whale, protocol.TxVoteProposal, map[string]any{"id": fullID, "option": "yes"})
	txs := []protocol.Tx{
		bondHolderTx, bondWhaleTx, smallSubmit, fullSubmit,
		smallVote, fullVoteHolder, fullVoteWhale,
	}
	snapshot := map[string]string{}
	for key, value := range state.Snapshot() {
		snapshot[key] = hex.EncodeToString(value)
	}
	var encoded, roots []string
	var receipts []stateReceipt
	for _, tx := range txs {
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, hex.EncodeToString(raw))
		r := state.ApplyTx(tx, now, height)
		if !r.Success {
			t.Fatalf("tx %s failed: %s %s", tx.Type, r.Code, r.Error)
		}
		root := state.Root()
		roots = append(roots, hex.EncodeToString(root[:]))
		receipts = append(receipts, stateReceipt{Success: r.Success, Code: string(r.Code), Fee: r.Fee})
	}
	advanceAt := now + params.VotingPeriod
	if err := state.AdvanceGovernance(advanceAt); err != nil {
		t.Fatal(err)
	}
	root := state.Root()
	roots = append(roots, hex.EncodeToString(root[:]))
	gov, err := state.Governance()
	if err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for id, proposal := range gov.Proposals {
		statuses[id] = string(proposal.Status)
	}
	if statuses[smallID] != string(governance.Rejected) || statuses[fullID] != string(governance.Passed) {
		t.Fatalf("statuses = %v", statuses)
	}
	record := differentialRecord{
		Kind: "state", Network: network, Chain: chain,
		Snapshot: snapshot, Txs: encoded, Advances: []uint64{advanceAt},
		Now: now, Height: height,
	}
	got := runStateDiff(t, record)
	if len(got.Roots) != len(roots) || len(got.Receipts) != len(receipts) {
		t.Fatalf("python returned %d roots and %d receipts, want %d and %d", len(got.Roots), len(got.Receipts), len(roots), len(receipts))
	}
	for i := range roots {
		if got.Roots[i] != roots[i] {
			t.Fatalf("root %d diverged\ngo: %s\npy: %s", i, roots[i], got.Roots[i])
		}
	}
	for i := range receipts {
		if got.Receipts[i] != receipts[i] {
			t.Fatalf("receipt %d diverged\ngo: %+v\npy: %+v", i, receipts[i], got.Receipts[i])
		}
	}
	if !reflect.DeepEqual(got.ProposalStatus, statuses) {
		t.Fatalf("proposal statuses diverged\ngo: %v\npy: %v", statuses, got.ProposalStatus)
	}
}

// buildGovernanceCase generates a lifecycle that always exercises the happy
// path plus injected rejections: a deposit below the minimum, a duplicate
// submit, a duplicate voter, a vote above snapshot power, an early execute,
// and a cancel by a non-proposer.
func buildGovernanceCase(seed int64) (differentialRecord, governanceResult) {
	rng := rand.New(rand.NewSource(seed))
	const network = "arne:devnet"
	params := governance.Params{
		MinDeposit: 100, DepositPeriod: 20, VotingPeriod: 100, Timelock: 50,
		QuorumBps: 5000, ThresholdBps: 5000,
		ConstitutionalThresholdBps: 6667, ConstitutionalTimelock: 500,
		MaxActions: 8,
	}
	kinds := []governance.Kind{governance.Parameter, governance.Treasury, governance.Constitutional}
	var ops []governanceOp
	for i := 0; i < 3; i++ {
		proposer := fmt.Sprintf("proposer-%d", i)
		kind := kinds[rng.Intn(len(kinds))]
		action := governance.Action{
			Type:   "set",
			Params: map[string]any{"name": fmt.Sprintf("value-%d", i), "value": rng.Intn(100)},
		}
		switch {
		case rng.Intn(6) == 0:
			action = governance.Action{Type: "unsupported"}
		case kind != governance.Constitutional && rng.Intn(5) == 0:
			action = governance.Action{Type: "set_parameter", Params: map[string]any{"name": "supply_cap"}}
		}
		actions := []governance.Action{action}
		if rng.Intn(4) == 0 {
			actions = append(actions, governance.Action{Type: "fail"})
		}
		deposit := uint64(100)
		if rng.Intn(8) == 0 {
			deposit = 50
		}
		proposal := governance.Proposal{
			Kind: kind, Proposer: proposer, Nonce: 1, Title: "differential",
			Actions: actions, Deposit: deposit, ActivationHeight: 500,
		}
		id := governance.ProposalID(network, proposer, 1)
		submitAt := uint64(1000 + i*1000)
		ops = append(ops,
			governanceOp{Op: "submit", Now: submitAt, TotalPower: 1000, Proposal: &proposal},
		)
		// Same proposer and nonce: a duplicate when the first submit succeeded.
		duplicate := proposal
		ops = append(ops,
			governanceOp{Op: "submit", Now: submitAt + 1, TotalPower: 1000, Proposal: &duplicate},
		)

		votingStart := submitAt + params.DepositPeriod
		votingEnd := votingStart + params.VotingPeriod
		ops = append(ops, governanceOp{Op: "advance", Now: votingStart})

		voters := []struct {
			name   string
			option governance.Option
			weight uint64
		}{
			{"voter-a", governance.Yes, 0},
			{"voter-b", governance.No, 0},
			{"voter-c", governance.Abstain, 0},
		}
		switch rng.Intn(4) {
		case 0: // below quorum
			voters[0].weight = 50 + uint64(rng.Intn(150))
			voters[1].weight = uint64(rng.Intn(100))
			voters[2].weight = uint64(rng.Intn(50))
		case 1: // turnout, but the no side wins
			voters[0].weight = 100 + uint64(rng.Intn(200))
			voters[1].weight = 400 + uint64(rng.Intn(200))
			voters[2].weight = uint64(rng.Intn(100))
		default: // passes
			voters[0].weight = 500 + uint64(rng.Intn(300))
			voters[1].weight = uint64(rng.Intn(100))
			voters[2].weight = 1 + uint64(rng.Intn(100))
		}
		now := votingStart + 5
		for _, voter := range voters {
			ops = append(ops, governanceOp{
				Op: "vote", ID: id, Voter: voter.name, Option: string(voter.option),
				Weight: voter.weight, Now: now,
			})
			now++
		}
		ops = append(ops,
			governanceOp{Op: "vote", ID: id, Voter: "voter-a", Option: string(governance.Yes), Weight: 1, Now: now},
			governanceOp{Op: "vote", ID: id, Voter: "voter-big", Option: string(governance.Yes), Weight: 1001, Now: now + 1},
			governanceOp{Op: "advance", Now: votingEnd},
			governanceOp{Op: "queue", ID: id, Now: votingEnd},
		)
		timelock := params.Timelock
		if kind == governance.Constitutional {
			timelock = params.ConstitutionalTimelock
		}
		ops = append(ops,
			governanceOp{Op: "execute", ID: id, Now: votingEnd + timelock - 1},
			governanceOp{Op: "execute", ID: id, Now: votingEnd + timelock},
			governanceOp{Op: "cancel", ID: id, Actor: "intruder", Now: votingEnd + timelock + 1},
			governanceOp{Op: "cancel", ID: id, Actor: proposer, Now: votingEnd + timelock + 2},
		)
	}
	// A fourth proposal is cancelled while voting, before any vote. Only the
	// proposer may cancel, and an unvoted proposal refunds its deposit.
	cancelAt := uint64(4000)
	cancelProposal := governance.Proposal{
		Kind: governance.Parameter, Proposer: "canceller", Nonce: 1,
		Title:   "cancelled",
		Actions: []governance.Action{{Type: "set", Params: map[string]any{"name": "never", "value": 1}}},
		Deposit: 100, ActivationHeight: 500,
	}
	cancelID := governance.ProposalID(network, "canceller", 1)
	ops = append(ops,
		governanceOp{Op: "submit", Now: cancelAt, TotalPower: 1000, Proposal: &cancelProposal},
		governanceOp{Op: "advance", Now: cancelAt + params.DepositPeriod},
		governanceOp{Op: "cancel", ID: cancelID, Actor: "intruder", Now: cancelAt + params.DepositPeriod + 1},
		governanceOp{Op: "cancel", ID: cancelID, Actor: "canceller", Now: cancelAt + params.DepositPeriod + 2},
	)
	record := differentialRecord{
		Kind:       "governance",
		Governance: &governanceRecord{Network: network, Params: params, Ops: ops},
	}
	return record, runGovernance(record.Governance)
}

// runGovernance executes a record in Go and returns the outcome Python must
// reproduce.
func runGovernance(record *governanceRecord) governanceResult {
	state, err := governance.New(record.Network, record.Params)
	if err != nil {
		panic(err)
	}
	applied := map[string]any{}
	registry := governance.NewRegistry()
	if err := registry.Register("set", func(action governance.Action, _ *governance.Proposal) (func(), error) {
		name, _ := action.Params["name"].(string)
		applied[name] = action.Params["value"]
		return func() { delete(applied, name) }, nil
	}); err != nil {
		panic(err)
	}
	if err := registry.Register("fail", func(governance.Action, *governance.Proposal) (func(), error) {
		return nil, errors.New("boom")
	}); err != nil {
		panic(err)
	}

	result := governanceResult{
		Proposals: []governanceProposal{}, Errors: []string{},
		Changed: [][]string{}, Applied: []string{},
	}
	for _, op := range record.Ops {
		var err error
		switch op.Op {
		case "submit":
			err = state.Submit(*op.Proposal, op.TotalPower, op.Now)
		case "advance":
			result.Changed = append(result.Changed, state.Advance(op.Now))
		case "vote":
			err = state.Vote(op.ID, op.Voter, governance.Option(op.Option), op.Weight, op.Now)
		case "queue":
			err = state.Queue(op.ID, op.Now)
		case "execute":
			err = state.Execute(op.ID, op.Now, registry)
		case "cancel":
			err = state.Cancel(op.ID, op.Actor, op.Now)
		default:
			panic("unknown governance op " + op.Op)
		}
		result.Errors = append(result.Errors, governanceErrorCode(err))
	}
	for id, proposal := range state.Proposals {
		result.Proposals = append(result.Proposals, governanceProposal{
			ID: id, Status: string(proposal.Status),
			Yes: proposal.Yes, No: proposal.No, Abstain: proposal.Abstain,
			TimelockEnd: proposal.TimelockEnd, Refunded: proposal.Refunded,
			ExecutionError: proposal.ExecutionError,
		})
	}
	sortGovernanceProposals(result.Proposals)
	keys := make([]string, 0, len(applied))
	for key := range applied {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		result.Applied = append(result.Applied, fmt.Sprintf("%s=%v", key, applied[key]))
	}
	return result
}

func governanceErrorCode(err error) string {
	if err == nil {
		return ""
	}
	for code, sentinel := range map[string]error{
		"invalid": governance.ErrInvalid, "duplicate": governance.ErrDuplicate,
		"unknown": governance.ErrUnknown, "status": governance.ErrStatus,
		"voted": governance.ErrVoted, "power": governance.ErrPower,
		"unauthorized": governance.ErrUnauthorized, "action": governance.ErrAction,
		"constitutional": governance.ErrConstitutional,
	} {
		if errors.Is(err, sentinel) {
			return code
		}
	}
	return "failed"
}

func sortGovernanceProposals(items []governanceProposal) {
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
}

// runGovernanceDiffcheck writes the corpus and parses one Python verdict per
// record.
func runGovernanceDiffcheck(t *testing.T, corpus []differentialRecord) []governanceResult {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "governance.jsonl")
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	for _, item := range corpus {
		if err := encoder.Encode(item); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("uv", "run", "python", "-m", "arne.diffcheck", path)
	cmd.Dir = ".."
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python diffcheck: %v\n%s", err, output)
	}
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<20)
	var results []governanceResult
	for scanner.Scan() {
		var result governanceResult
		if err := json.Unmarshal(scanner.Bytes(), &result); err != nil {
			t.Fatalf("%v: %s", err, scanner.Text())
		}
		results = append(results, result)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return results
}

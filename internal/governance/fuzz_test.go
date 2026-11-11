package governance

import (
	"errors"
	"fmt"
	"testing"
)

// FuzzLifecycle drives random operation sequences against a small proposal set
// and asserts the lifecycle invariants after every step: no tally can exceed
// the voting-power snapshot and no proposal can leave the known status set.
func FuzzLifecycle(f *testing.F) {
	f.Add([]byte{0, 1, 0, 2, 0, 3, 1, 9, 1, 10, 2, 3, 3, 4, 4, 5, 5, 6})
	f.Add([]byte{0, 0, 0, 4, 1, 7, 1, 8, 2, 2, 3, 2, 4, 9})
	f.Fuzz(func(t *testing.T, data []byte) {
		state, err := New("arne:devnet", testParams())
		if err != nil {
			t.Fatal(err)
		}
		applied := map[string]any{}
		registry := NewRegistry()
		_ = registry.Register("set", func(action Action, _ *Proposal) (func(), error) {
			name, _ := action.Params["name"].(string)
			applied[name] = action.Params["value"]
			return func() { delete(applied, name) }, nil
		})
		_ = registry.Register("fail", func(Action, *Proposal) (func(), error) {
			return nil, errors.New("boom")
		})
		ids := make([]string, 3)
		for i := range ids {
			ids[i] = ProposalID("arne:devnet", fmt.Sprintf("p-%d", i), 1)
		}

		for i := 0; i+1 < len(data); i += 2 {
			op, arg := data[i]%6, uint64(data[i+1])
			now := uint64(100) + arg*3
			switch op {
			case 0:
				index := int(arg % 3)
				p := Proposal{
					Kind: Parameter, Proposer: fmt.Sprintf("p-%d", index), Nonce: 1,
					Actions: []Action{{Type: "set", Params: map[string]any{
						"name": fmt.Sprintf("v-%d", index), "value": arg,
					}}},
					Deposit: 100, ActivationHeight: 500,
				}
				if arg%5 == 0 {
					p.Actions = append(p.Actions, Action{Type: "fail"})
				}
				_ = state.Submit(p, 1000, now)
			case 1:
				option := []Option{Yes, No, Abstain}[arg%3]
				_ = state.Vote(ids[arg%3], fmt.Sprintf("v-%d", arg%4), option, arg*8, now)
			case 2:
				state.Advance(now)
			case 3:
				_ = state.Queue(ids[arg%3], now)
			case 4:
				_ = state.Execute(ids[arg%3], now, registry)
			case 5:
				_ = state.Cancel(ids[arg%3], fmt.Sprintf("p-%d", arg%3), now)
			}
			for id, p := range state.Proposals {
				if cast := p.Yes + p.No + p.Abstain; cast > p.TotalPower {
					t.Fatalf("%s cast %d above snapshot %d", id, cast, p.TotalPower)
				}
				switch p.Status {
				case Deposit, Voting, Passed, Rejected, Timelocked, Executed, Cancelled, Failed:
				default:
					t.Fatalf("%s has unknown status %q", id, p.Status)
				}
			}
		}
	})
}

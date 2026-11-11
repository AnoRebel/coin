package contracts

import (
	"errors"
	"testing"
)

type funcExecutor func(Request) (Outcome, error)

func (f funcExecutor) Execute(r Request) (Outcome, error) { return f(r) }

func newTestManager(t *testing.T) (*Manager, Contract, Contract) {
	t.Helper()
	m, err := New("arne:devnet")
	if err != nil {
		t.Fatal(err)
	}
	abi := ABI{Version: 1, Entrypoints: []Entrypoint{
		{Name: "sum", Args: []string{"i64"}, Returns: []string{"i64"}},
		{Name: "add", Args: []string{"i64"}, Returns: []string{"i64"}, Mutating: true},
		{Name: "outer", Mutating: true},
		{Name: "reenter", Mutating: true},
		{Name: "big", Mutating: true},
	}}
	var codes []Code
	for _, name := range []string{"a", "b"} {
		c, err := m.Deploy(name, []byte(name), abi, name)
		if err != nil {
			t.Fatal(err)
		}
		codes = append(codes, c)
	}
	a, err := m.Instantiate("alice", codes[0].Hash, "a", 1, []byte("a0"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Instantiate("alice", codes[1].Hash, "b", 1, []byte("b0"))
	if err != nil {
		t.Fatal(err)
	}
	return m, a, b
}

func stateOf(m *Manager, address string) string {
	return string(m.contracts[address].State)
}

// TestStateIsolation shows that a call only receives and returns its own
// contract's state; the other contract is untouched.
func TestStateIsolation(t *testing.T) {
	m, a, b := newTestManager(t)
	var seen []string
	m.Executor = funcExecutor(func(r Request) (Outcome, error) {
		seen = append(seen, string(r.State))
		return Outcome{Output: 1, GasUsed: 10, State: []byte("a1")}, nil
	})
	if _, err := m.Execute("bob", a.Address, 1, "add", 100, 1); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "a0" {
		t.Fatalf("executor saw state %q, want a0", seen)
	}
	if got := stateOf(m, a.Address); got != "a1" {
		t.Fatalf("a state = %q, want a1", got)
	}
	if got := stateOf(m, b.Address); got != "b0" {
		t.Fatalf("b state = %q, want b0", got)
	}
}

func TestNestedCallCommitsBothStates(t *testing.T) {
	m, a, b := newTestManager(t)
	m.Executor = funcExecutor(func(r Request) (Outcome, error) {
		if r.Contract == a.Address {
			return Outcome{GasUsed: 10, State: []byte("a1"), Calls: []Call{{
				Contract: b.Address, Entrypoint: "add", Args: []int64{2},
			}}}, nil
		}
		return Outcome{Output: r.Args[0], GasUsed: 5, State: []byte("b1")}, nil
	})
	out, err := m.Execute("bob", a.Address, 1, "outer", 100)
	if err != nil {
		t.Fatal(err)
	}
	if out.GasUsed != 15 {
		t.Fatalf("gas = %d, want 15", out.GasUsed)
	}
	if stateOf(m, a.Address) != "a1" || stateOf(m, b.Address) != "b1" {
		t.Fatalf("states = %q/%q, want a1/b1", stateOf(m, a.Address), stateOf(m, b.Address))
	}
}

func TestNestedFailureRollsBackEveryWrite(t *testing.T) {
	m, a, b := newTestManager(t)
	m.Executor = funcExecutor(func(r Request) (Outcome, error) {
		if r.Contract == b.Address {
			return Outcome{State: []byte("b1")}, errors.New("inner boom")
		}
		return Outcome{State: []byte("a1"), Calls: []Call{{
			Contract: b.Address, Entrypoint: "add",
		}}}, nil
	})
	if _, err := m.Execute("bob", a.Address, 1, "outer", 100); err == nil {
		t.Fatal("expected inner failure")
	}
	if stateOf(m, a.Address) != "a0" || stateOf(m, b.Address) != "b0" {
		t.Fatalf("states = %q/%q, want a0/b0", stateOf(m, a.Address), stateOf(m, b.Address))
	}
}

func TestReentrancyRejected(t *testing.T) {
	m, a, _ := newTestManager(t)
	m.Executor = funcExecutor(func(Request) (Outcome, error) {
		return Outcome{Calls: []Call{{Contract: a.Address, Entrypoint: "reenter"}}}, nil
	})
	if _, err := m.Execute("bob", a.Address, 1, "reenter", 100); !errors.Is(err, ErrReentrant) {
		t.Fatalf("err = %v, want ErrReentrant", err)
	}
}

func TestDepthLimit(t *testing.T) {
	m, a, _ := newTestManager(t)
	m.Executor = funcExecutor(func(Request) (Outcome, error) {
		return Outcome{GasUsed: 1, Calls: []Call{{
			Contract: a.Address, Entrypoint: "sum", Args: []int64{1},
		}}}, nil
	})
	if _, err := m.Execute("bob", a.Address, 1, "sum", 1_000_000, 1); !errors.Is(err, ErrDepth) {
		t.Fatalf("err = %v, want ErrDepth", err)
	}
}

func TestStateLimit(t *testing.T) {
	m, a, _ := newTestManager(t)
	m.Executor = funcExecutor(func(Request) (Outcome, error) {
		return Outcome{State: make([]byte, MaxStateBytes+1)}, nil
	})
	if _, err := m.Execute("bob", a.Address, 1, "big", 100); !errors.Is(err, ErrStateLimit) {
		t.Fatalf("err = %v, want ErrStateLimit", err)
	}
	if stateOf(m, a.Address) != "a0" {
		t.Fatalf("state changed to %q", stateOf(m, a.Address))
	}
}

func TestNestedGasBudget(t *testing.T) {
	m, a, b := newTestManager(t)
	m.Executor = funcExecutor(func(r Request) (Outcome, error) {
		if r.Contract == a.Address {
			return Outcome{GasUsed: 90, Calls: []Call{{
				Contract: b.Address, Entrypoint: "add",
			}}}, nil
		}
		return Outcome{GasUsed: 20}, nil
	})
	if _, err := m.Execute("bob", a.Address, 1, "outer", 100); !errors.Is(err, ErrGas) {
		t.Fatalf("err = %v, want ErrGas", err)
	}
}

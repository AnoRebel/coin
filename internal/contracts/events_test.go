package contracts

import (
	"errors"
	"testing"
)

const eventABI = `{"version":1,"entrypoints":[
	{"name":"emit","mutating":true},
	{"name":"nested","mutating":true},
	{"name":"bad","mutating":true},
	{"name":"view"}
],"events":["Transfer","Note"]}`

func newEventManager(t *testing.T) (*Manager, Contract, Contract) {
	t.Helper()
	m, err := New("arne:devnet")
	if err != nil {
		t.Fatal(err)
	}
	abi := ABI{
		Version: 1,
		Entrypoints: []Entrypoint{
			{Name: "emit", Mutating: true},
			{Name: "nested", Mutating: true},
			{Name: "bad", Mutating: true},
			{Name: "view"},
		},
		Events: []string{"Transfer", "Note"},
	}
	var codes []Code
	for _, name := range []string{"a", "b"} {
		code, err := m.Deploy(name, []byte(name), abi, "")
		if err != nil {
			t.Fatal(err)
		}
		codes = append(codes, code)
	}
	a, err := m.Instantiate("alice", codes[0].Hash, "a", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Instantiate("alice", codes[1].Hash, "b", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, a, b
}

func eventExecutor(b Contract) funcExecutor {
	return func(r Request) (Outcome, error) {
		switch r.Entrypoint {
		case "emit":
			return Outcome{
				Output: 1, GasUsed: 10, State: []byte("changed"),
				Events: []Event{
					{Name: "Transfer", Args: []int64{1, 2}},
					{Name: "Transfer", Args: []int64{3, 4}},
				},
			}, nil
		case "nested":
			return Outcome{
				GasUsed: 5,
				Calls:   []Call{{Contract: b.Address, Entrypoint: "emit"}},
				Events:  []Event{{Name: "Note", Args: []int64{9}}},
			}, nil
		case "bad":
			return Outcome{GasUsed: 5, State: []byte("bad"), Events: []Event{{Name: "Ghost"}}}, nil
		case "view":
			return Outcome{Output: 7, GasUsed: 1}, nil
		}
		return Outcome{}, errors.New("unexpected entrypoint")
	}
}

func TestReceiptRecordsEventsAndIndexes(t *testing.T) {
	m, a, _ := newEventManager(t)
	m.Executor = eventExecutor(Contract{})
	if _, err := m.Execute("bob", a.Address, 1, "emit", 100); err != nil {
		t.Fatal(err)
	}
	receipts := m.Receipts("", "")
	if len(receipts) != 1 {
		t.Fatalf("receipts = %d, want 1", len(receipts))
	}
	receipt := receipts[0]
	if receipt.Seq != 1 || receipt.Contract != a.Address || receipt.Entrypoint != "emit" ||
		receipt.Actor != "bob" || receipt.Output != 1 || receipt.GasUsed != 10 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if len(receipt.Events) != 2 || receipt.Events[0].Contract != a.Address {
		t.Fatalf("events = %+v", receipt.Events)
	}
	// Two events with the same name still index the receipt once.
	if got := m.Receipts("", "Transfer"); len(got) != 1 {
		t.Fatalf("by event = %d, want 1", len(got))
	}
	if got := m.Receipts(a.Address, ""); len(got) != 1 {
		t.Fatalf("by contract = %d, want 1", len(got))
	}
	if got := m.Receipts(a.Address, "Note"); len(got) != 0 {
		t.Fatalf("event filter matches %d", len(got))
	}
}

func TestNestedEventsAreAttributedAndCollected(t *testing.T) {
	m, a, b := newEventManager(t)
	m.Executor = eventExecutor(b)
	out, err := m.Execute("bob", a.Address, 1, "nested", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Events) != 3 {
		t.Fatalf("events = %+v", out.Events)
	}
	if out.Events[0].Contract != a.Address || out.Events[0].Name != "Note" {
		t.Fatalf("outer event = %+v", out.Events[0])
	}
	if out.Events[1].Contract != b.Address || out.Events[1].Name != "Transfer" {
		t.Fatalf("nested event = %+v", out.Events[1])
	}
	if got := m.Receipts("", "Note"); len(got) != 1 || got[0].Contract != a.Address {
		t.Fatalf("note index = %+v", got)
	}
	if got := m.Receipts("", "Transfer"); len(got) != 1 || got[0].Contract != a.Address {
		t.Fatalf("transfer index = %+v", got)
	}
	// Receipts belong to the top-level call, not to every emitter.
	if got := m.Receipts(b.Address, ""); len(got) != 0 {
		t.Fatalf("nested contract has receipts: %+v", got)
	}
}

func TestUndeclaredEventRejectsCall(t *testing.T) {
	m, a, _ := newEventManager(t)
	m.Executor = eventExecutor(Contract{})
	_, err := m.Execute("bob", a.Address, 1, "bad", 100)
	if !errors.Is(err, ErrEvent) {
		t.Fatalf("err = %v, want %v", err, ErrEvent)
	}
	if len(m.Receipts("", "")) != 0 {
		t.Fatal("failed call recorded a receipt")
	}
	if got := string(m.contracts[a.Address].State); got != "" {
		t.Fatalf("failed call committed state %q", got)
	}
}

func TestQueryRejectsEventsAndRecordsNothing(t *testing.T) {
	m, a, _ := newEventManager(t)
	m.Executor = eventExecutor(Contract{})
	out, err := m.Query("bob", a.Address, 1, "view")
	if err != nil || out != 7 {
		t.Fatalf("query = %d, %v", out, err)
	}
	if len(m.Receipts("", "")) != 0 {
		t.Fatal("query recorded a receipt")
	}
}

func TestQueryRejectsUndeclaredEvent(t *testing.T) {
	m, a, _ := newEventManager(t)
	m.Executor = funcExecutor(func(Request) (Outcome, error) {
		return Outcome{GasUsed: 1, Events: []Event{{Name: "Ghost"}}}, nil
	})
	if _, err := m.Query("bob", a.Address, 1, "view"); !errors.Is(err, ErrEvent) {
		t.Fatalf("err = %v, want %v", err, ErrEvent)
	}
}

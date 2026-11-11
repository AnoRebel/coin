package contracts

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

type fuzzExecutor struct{}

func (fuzzExecutor) Execute(r Request) (Outcome, error) {
	switch r.Entrypoint {
	case "add":
		var sum int64
		for _, arg := range r.Args {
			sum += arg
		}
		return Outcome{
			Output: sum, GasUsed: 1,
			State: append(append([]byte(nil), r.State...), 'a'),
		}, nil
	case "set":
		return Outcome{GasUsed: 1, State: append(append([]byte(nil), r.State...), 0x01)}, nil
	case "query":
		return Outcome{Output: int64(len(r.State)), GasUsed: 1}, nil
	case "loop":
		return Outcome{GasUsed: 1, Calls: []Call{{Contract: r.Contract, Entrypoint: "loop"}}}, nil
	case "big":
		return Outcome{GasUsed: 1, State: make([]byte, MaxStateBytes)}, nil
	case "huge":
		return Outcome{GasUsed: 1, State: make([]byte, MaxStateBytes+1)}, nil
	}
	return Outcome{}, errors.New("unknown_entrypoint")
}

// FuzzLifecycle drives random operations against two contracts and asserts the
// manager's invariants after every step. A failed call must leave both states
// untouched, addresses stay well formed, state never exceeds the cap, and a
// frozen contract rejects execution while staying queryable.
func FuzzLifecycle(f *testing.F) {
	f.Add([]byte{0, 0, 1, 2, 2, 3, 3, 4, 4, 5, 6, 7})
	f.Add([]byte{7, 9, 6, 5, 5, 4, 4, 3, 1, 0, 2})
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := New("arne:fuzz")
		if err != nil {
			t.Fatal(err)
		}
		m.Executor = fuzzExecutor{}
		abi1 := ABI{Version: 1, Entrypoints: []Entrypoint{
			{Name: "add", Args: []string{"i64"}, Returns: []string{"i64"}, Mutating: true},
			{Name: "set", Args: []string{"i64"}, Mutating: true},
			{Name: "query", Returns: []string{"i64"}},
			{Name: "loop", Mutating: true},
			{Name: "big", Mutating: true},
			{Name: "huge", Mutating: true},
		}}
		abi2 := ABI{Version: 2, Entrypoints: abi1.Entrypoints}

		deploy := func(name string, abi ABI) string {
			code, err := m.Deploy("admin", []byte(name), abi, "admin")
			if err != nil {
				t.Fatalf("deploy %s: %v", name, err)
			}
			return code.Hash
		}
		hashA := deploy("fuzz-a", abi1)
		hashB := deploy("fuzz-b", abi1)
		a, err := m.Instantiate("alice", hashA, "a", 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, err := m.Instantiate("alice", hashB, "b", 1, nil)
		if err != nil {
			t.Fatal(err)
		}
		addresses := []string{a.Address, b.Address}

		stateOf := func(address string) []byte {
			c, ok := m.Contract(address)
			if !ok {
				return nil
			}
			return append([]byte(nil), c.State...)
		}
		check := func() {
			for _, address := range addresses {
				c, ok := m.Contract(address)
				if !ok {
					t.Fatalf("contract %s vanished", address)
				}
				if !strings.HasPrefix(c.Address, "contract:") ||
					len(c.Address) != len("contract:")+40 {
					t.Fatalf("malformed address %q", c.Address)
				}
				if len(c.State) > MaxStateBytes {
					t.Fatalf("state of %s is %d bytes", address, len(c.State))
				}
				if !c.Frozen {
					continue
				}
				if _, err := m.Execute("bob", address, c.ABI.Version, "query", 10); !errors.Is(err, ErrFrozen) {
					t.Fatalf("frozen contract %s executed: %v", address, err)
				}
				if _, err := m.Query("bob", address, c.ABI.Version, "query"); err != nil {
					t.Fatalf("frozen contract %s not queryable: %v", address, err)
				}
			}
		}
		check()

		entrypoints := []string{"add", "set", "query", "big", "huge"}
		for i := 0; i+2 < len(data); i += 3 {
			op, x, y := data[i]%6, data[i+1], data[i+2]
			before := map[string][]byte{}
			frozen := map[string]bool{}
			for _, address := range addresses {
				before[address] = stateOf(address)
				c, _ := m.Contract(address)
				frozen[address] = c.Frozen
			}
			var err error
			switch op {
			case 0:
				_, err = m.Execute("bob", addresses[x%2], 1, entrypoints[y%5], uint64(y), int64(x)-2)
			case 1:
				_, err = m.Query("bob", addresses[x%2], 1, "query")
			case 2:
				_, err = m.Freeze([]string{"alice", "admin", "intruder"}[y%3], addresses[x%2], "fuzz")
			case 3:
				_, err = m.Migrate("admin", addresses[x%2], hashB, abi1, 1, "")
			case 4:
				note := ""
				if y%2 == 1 {
					note = "fuzz"
				}
				_, err = m.Migrate("admin", addresses[x%2], hashB, abi2, uint32(1+y%2), note)
			case 5:
				_, err = m.Execute("bob", addresses[x%2], 1, "loop", uint64(y)+1)
			}
			if err != nil && op != 2 {
				for _, address := range addresses {
					if !bytes.Equal(before[address], stateOf(address)) {
						t.Fatalf("failed op %d changed state of %s", op, address)
					}
				}
			}
			if op == 1 {
				for _, address := range addresses {
					if !bytes.Equal(before[address], stateOf(address)) {
						t.Fatalf("query changed state of %s", address)
					}
				}
			}
			check()
		}
	})
}

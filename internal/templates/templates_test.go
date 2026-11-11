package templates

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

type scenario struct {
	name     string
	kind     Kind
	params   Params
	height   uint64
	actions  []Action
	wantErrs []string
}

func TestReferenceEquivalence(t *testing.T) {
	for _, sc := range lifecycleScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			tmpl, tmplCreate, err := New("arne:devnet", sc.kind, sc.params, sc.height)
			if err != nil {
				t.Fatal(err)
			}
			ref, refCreate, err := NewReference("arne:devnet", sc.kind, sc.params, sc.height)
			if err != nil {
				t.Fatal(err)
			}
			if tmpl.ID != ref.ID {
				t.Fatalf("id %s != %s", tmpl.ID, ref.ID)
			}
			if !reflect.DeepEqual(tmplCreate, refCreate) {
				t.Fatalf("creation effects differ\ntemplate: %+v\nreference: %+v", tmplCreate, refCreate)
			}
			for i, action := range sc.actions {
				before := snapshotOf(tmpl)
				got, gotErr := tmpl.Apply(action)
				want, wantErr := ref.Apply(action)
				if errorCode(gotErr) != errorCode(wantErr) {
					t.Fatalf("step %d: error %q != %q", i, errorCode(gotErr), errorCode(wantErr))
				}
				if sc.wantErrs != nil && errorCode(gotErr) != sc.wantErrs[i] {
					t.Fatalf("step %d: error %q, want %q", i, errorCode(gotErr), sc.wantErrs[i])
				}
				if gotErr == nil {
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("step %d effects differ\ntemplate: %+v\nreference: %+v", i, got, want)
					}
				} else if !reflect.DeepEqual(before, snapshotOf(tmpl)) {
					t.Fatalf("step %d failed but changed template state", i)
				}
				if snapshotOf(tmpl) != snapshotOfRef(ref) {
					t.Fatalf("step %d state differs\ntemplate: %+v\nreference: %+v", i, snapshotOf(tmpl), snapshotOfRef(ref))
				}
			}
		})
	}
}

type stateSnapshot struct {
	Status    string
	Locked    uint64
	Charged   uint32
	Rounds    uint32
	Approvals string
}

func snapshotOf(t *Template) stateSnapshot {
	return stateSnapshot{
		Status: t.Status, Locked: t.Locked, Charged: t.Charged, Rounds: t.Rounds,
		Approvals: strings.Join(t.Approvals, ","),
	}
}

func snapshotOfRef(r *Reference) stateSnapshot {
	return stateSnapshot{
		Status: r.Status, Locked: r.Locked, Charged: r.Charged, Rounds: r.Rounds,
		Approvals: strings.Join(r.Approvals, ","),
	}
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func lifecycleScenarios() []scenario {
	escrow := Params{
		Payer: "alice", Payee: "bob", Arbiter: "carol",
		Asset: "ARCE", Amount: 100, Timeout: 50,
	}
	subscription := Params{
		Payer: "alice", Payee: "bob", Asset: "ARCE",
		Amount: 10, Period: 10, Periods: 2,
	}
	payroll := Params{
		Payer: "acme", Asset: "ARCE", Period: 10, Periods: 2,
		Recipients: []Recipient{{Payee: "bob", Amount: 5}, {Payee: "carol", Amount: 7}},
	}
	multisig := Params{
		Payer: "funder", Payee: "bob", Asset: "ARCE", Amount: 100,
		Owners: []string{"a", "b", "c"}, Threshold: 2,
	}
	invoice := Params{
		Payer: "alice", Payee: "issuer", Asset: "ARCE", Amount: 20,
		Due: 100, Reference: "INV-1",
	}
	conditional := Params{
		Payer: "alice", Payee: "bob", Attestor: "oracle",
		Asset: "ARCE", Amount: 30, Due: 50,
	}
	return []scenario{
		{
			name: "escrow release", kind: Escrow, params: escrow, height: 0,
			actions: []Action{
				{Name: "release", Actor: "bob", Height: 49},
				{Name: "release", Actor: "eve", Height: 49},
				{Name: "released", Actor: "alice", Height: 10},
				{Name: "release", Actor: "alice", Height: 10},
				{Name: "release", Actor: "alice", Height: 10},
			},
			wantErrs: []string{"unauthorized", "unauthorized", "unknown_action", "", "finished"},
		},
		{
			name: "escrow timeline", kind: Escrow, params: escrow, height: 0,
			actions: []Action{
				{Name: "refund", Actor: "alice", Height: 49},
				{Name: "release", Actor: "bob", Height: 50},
			},
			wantErrs: []string{"unauthorized", ""},
		},
		{
			name: "escrow refund", kind: Escrow, params: escrow, height: 0,
			actions: []Action{
				{Name: "refund", Actor: "alice", Height: 49},
				{Name: "refund", Actor: "alice", Height: 50},
			},
			wantErrs: []string{"unauthorized", ""},
		},
		{
			name: "subscription charges", kind: Subscription, params: subscription, height: 100,
			actions: []Action{
				{Name: "charge", Actor: "alice", Height: 100},
				{Name: "charge", Actor: "bob", Height: 100},
				{Name: "charge", Actor: "bob", Height: 105},
				{Name: "charge", Actor: "bob", Height: 110},
				{Name: "charge", Actor: "bob", Height: 120},
			},
			wantErrs: []string{"unauthorized", "", "limit_exceeded", "", "finished"},
		},
		{
			name: "subscription cancel", kind: Subscription, params: subscription, height: 100,
			actions: []Action{
				{Name: "cancel", Actor: "bob", Height: 100},
				{Name: "cancel", Actor: "alice", Height: 100},
				{Name: "charge", Actor: "bob", Height: 120},
			},
			wantErrs: []string{"unauthorized", "", "finished"},
		},
		{
			name: "payroll runs", kind: Payroll, params: payroll, height: 100,
			actions: []Action{
				{Name: "run", Actor: "carol", Height: 100},
				{Name: "run", Actor: "acme", Height: 100},
				{Name: "run", Actor: "acme", Height: 105},
				{Name: "run", Actor: "acme", Height: 110},
			},
			wantErrs: []string{"unauthorized", "", "limit_exceeded", ""},
		},
		{
			name: "payroll cancel", kind: Payroll, params: payroll, height: 100,
			actions: []Action{
				{Name: "cancel", Actor: "bob", Height: 100},
				{Name: "cancel", Actor: "acme", Height: 100},
				{Name: "run", Actor: "acme", Height: 100},
			},
			wantErrs: []string{"unauthorized", "", "finished"},
		},
		{
			name: "multisig approvals", kind: Multisig, params: multisig, height: 0,
			actions: []Action{
				{Name: "approve", Actor: "eve", Height: 0},
				{Name: "approve", Actor: "a", Height: 0},
				{Name: "approve", Actor: "a", Height: 0},
				{Name: "revoke", Actor: "b", Height: 0},
				{Name: "revoke", Actor: "a", Height: 1},
				{Name: "approve", Actor: "b", Height: 2},
				{Name: "approve", Actor: "c", Height: 3},
				{Name: "approve", Actor: "c", Height: 4},
			},
			wantErrs: []string{
				"unauthorized", "", "duplicate_action", "not_approved",
				"", "", "", "finished",
			},
		},
		{
			name: "invoice pays", kind: Invoice, params: invoice, height: 0,
			actions: []Action{
				{Name: "pay", Actor: "bob", Height: 0},
				{Name: "pay", Actor: "alice", Height: 100},
				{Name: "pay", Actor: "alice", Height: 101},
			},
			wantErrs: []string{"unauthorized", "", "finished"},
		},
		{
			name: "invoice late", kind: Invoice, params: invoice, height: 0,
			actions: []Action{
				{Name: "expire", Actor: "bob", Height: 100},
				{Name: "expire", Actor: "bob", Height: 101},
				{Name: "pay", Actor: "alice", Height: 101},
			},
			wantErrs: []string{"expired", "", "finished"},
		},
		{
			name: "invoice cancel", kind: Invoice, params: invoice, height: 0,
			actions: []Action{
				{Name: "cancel", Actor: "alice", Height: 0},
				{Name: "cancel", Actor: "issuer", Height: 0},
			},
			wantErrs: []string{"unauthorized", ""},
		},
		{
			name: "conditional release", kind: Conditional, params: conditional, height: 0,
			actions: []Action{
				{Name: "release", Actor: "alice", Height: 0},
				{Name: "refund", Actor: "alice", Height: 49},
				{Name: "release", Actor: "oracle", Height: 0},
				{Name: "refund", Actor: "alice", Height: 50},
			},
			wantErrs: []string{"unauthorized", "unauthorized", "", "finished"},
		},
		{
			name: "conditional refund", kind: Conditional, params: conditional, height: 0,
			actions: []Action{
				{Name: "refund", Actor: "alice", Height: 49},
				{Name: "refund", Actor: "alice", Height: 50},
			},
			wantErrs: []string{"unauthorized", ""},
		},
	}
}

func TestCreationLocksFunds(t *testing.T) {
	params := Params{
		Payer: "alice", Payee: "bob", Arbiter: "carol",
		Asset: "ARCE", Amount: 100, Timeout: 50,
	}
	tmpl, effects, err := New("arne:devnet", Escrow, params, 0)
	if err != nil {
		t.Fatal(err)
	}
	if tmpl.Locked != 100 {
		t.Fatalf("locked = %d, want 100", tmpl.Locked)
	}
	if len(effects.Transfers) != 1 || effects.Transfers[0].From != "alice" ||
		effects.Transfers[0].To != tmpl.ID || effects.Transfers[0].Amount != 100 {
		t.Fatalf("creation effects = %+v", effects)
	}
	// Unlocked templates create no transfer.
	_, effects, err = New("arne:devnet", Invoice, Params{
		Payer: "alice", Payee: "issuer", Asset: "ARCE", Amount: 20,
		Due: 100, Reference: "INV-1",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(effects.Transfers) != 0 {
		t.Fatalf("invoice locked funds: %+v", effects)
	}
}

func TestUpdateIsImmutable(t *testing.T) {
	tmpl, _, err := New("arne:devnet", Escrow, Params{
		Payer: "alice", Payee: "bob", Arbiter: "carol",
		Asset: "ARCE", Amount: 100, Timeout: 50,
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := tmpl.Update(nil); err != nil {
		t.Fatalf("empty update: %v", err)
	}
	if err := tmpl.Update(map[string]any{"asset": "USDC"}); !errors.Is(err, ErrImmutable) {
		t.Fatalf("asset update: %v", err)
	}
	if err := tmpl.Update(map[string]any{"amount": uint64(1)}); !errors.Is(err, ErrImmutable) {
		t.Fatalf("amount update: %v", err)
	}
}

func TestParameterValidation(t *testing.T) {
	valid := map[Kind]Params{
		Escrow:       {Payer: "a", Payee: "b", Arbiter: "c", Asset: "A", Amount: 1, Timeout: 1},
		Subscription: {Payer: "a", Payee: "b", Asset: "A", Amount: 1, Period: 1, Periods: 1},
		Payroll: {Payer: "a", Asset: "A", Period: 1, Periods: 1,
			Recipients: []Recipient{{Payee: "b", Amount: 1}}},
		Multisig: {Payer: "a", Payee: "b", Asset: "A", Amount: 1,
			Owners: []string{"x", "y"}, Threshold: 1},
		Invoice:     {Payer: "a", Payee: "b", Asset: "A", Amount: 1, Due: 1, Reference: "R-1"},
		Conditional: {Payer: "a", Payee: "b", Attestor: "o", Asset: "A", Amount: 1, Due: 1},
	}
	for kind, params := range valid {
		if err := Validate(kind, params); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	cases := []struct {
		name   string
		kind   Kind
		params Params
	}{
		{"unknown kind", "pledge", Params{}},
		{"extra field", Escrow, Params{Payer: "a", Payee: "b", Arbiter: "c",
			Asset: "A", Amount: 1, Timeout: 1, Period: 2}},
		{"missing arbiter", Escrow, Params{Payer: "a", Payee: "b",
			Asset: "A", Amount: 1, Timeout: 1}},
		{"zero period", Subscription, Params{Payer: "a", Payee: "b",
			Asset: "A", Amount: 1, Periods: 1}},
		{"duplicate recipient", Payroll, Params{Payer: "a", Asset: "A", Period: 1,
			Periods: 1, Recipients: []Recipient{{Payee: "b", Amount: 1}, {Payee: "b", Amount: 2}}}},
		{"threshold too high", Multisig, Params{Payer: "a", Payee: "b", Asset: "A",
			Amount: 1, Owners: []string{"x"}, Threshold: 2}},
		{"duplicate owner", Multisig, Params{Payer: "a", Payee: "b", Asset: "A",
			Amount: 1, Owners: []string{"x", "x"}, Threshold: 1}},
		{"bad reference", Invoice, Params{Payer: "a", Payee: "b", Asset: "A",
			Amount: 1, Due: 1, Reference: "has space"}},
	}
	for _, c := range cases {
		if err := Validate(c.kind, c.params); !errors.Is(err, ErrParams) && !errors.Is(err, ErrKind) {
			t.Fatalf("%s: err = %v", c.name, err)
		}
	}
}

func TestIDIsDeterministic(t *testing.T) {
	params := Params{Payer: "a", Payee: "b", Arbiter: "c",
		Asset: "A", Amount: 1, Timeout: 1}
	first, err := ID("arne:devnet", Escrow, params)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := ID("arne:devnet", Escrow, params)
	if first != second {
		t.Fatalf("id changed: %s != %s", first, second)
	}
	if !strings.HasPrefix(first, "template:") || len(first) != len("template:")+40 {
		t.Fatalf("malformed id %q", first)
	}
	other, _ := ID("arne:mainnet", Escrow, params)
	if other == first {
		t.Fatal("network did not change the id")
	}
	params.Amount = 2
	changed, _ := ID("arne:devnet", Escrow, params)
	if changed == first {
		t.Fatal("amount did not change the id")
	}
}

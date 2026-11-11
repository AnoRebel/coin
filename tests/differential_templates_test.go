package tests

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/anorebel/coin/internal/templates"
)

type templateCase struct {
	Network string             `json:"network"`
	Kind    templates.Kind     `json:"kind"`
	Params  templates.Params   `json:"params"`
	Height  uint64             `json:"height"`
	Actions []templates.Action `json:"actions"`
}

type templateRecord struct {
	Cases []templateCase `json:"cases"`
}

type templateStep struct {
	Error   string             `json:"error,omitempty"`
	Effects *templates.Effects `json:"effects,omitempty"`
}

type templateState struct {
	Status    string   `json:"status"`
	Locked    uint64   `json:"locked"`
	Charged   uint32   `json:"charged"`
	Rounds    uint32   `json:"rounds"`
	Approvals []string `json:"approvals,omitempty"`
}

type templateResult struct {
	Error    string             `json:"error,omitempty"`
	ID       string             `json:"id,omitempty"`
	Creation *templates.Effects `json:"creation,omitempty"`
	Steps    []templateStep     `json:"steps,omitempty"`
	Final    *templateState     `json:"final,omitempty"`
}

type templateRun struct {
	Cases []templateResult `json:"cases"`
}

// TestDifferentialTemplateParity replays generated template lifecycles in Go
// and Python and requires the same identifiers, effects, errors, and state.
func TestDifferentialTemplateParity(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the differential check")
	}
	var corpus []differentialRecord
	var expected []templateRun
	for seed := int64(1); seed <= 6; seed++ {
		record := buildTemplateCase(seed)
		corpus = append(corpus, record)
		expected = append(expected, runTemplateCase(record))
	}
	got := runTemplateDiffcheck(t, corpus)
	if len(got) != len(expected) {
		t.Fatalf("python returned %d results, want %d", len(got), len(expected))
	}
	for i := range expected {
		// Round-trip the Go run through JSON so the comparison sees the same
		// wire form Python emits (nil and empty slices are indistinguishable).
		goJSON, err := json.Marshal(expected[i])
		if err != nil {
			t.Fatal(err)
		}
		var normalized templateRun
		if err := json.Unmarshal(goJSON, &normalized); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got[i], normalized) {
			pyJSON, _ := json.Marshal(got[i])
			t.Fatalf("template case %d diverged\ngo: %s\npy: %s", i, goJSON, pyJSON)
		}
	}
}

type templateSpec struct {
	kind   templates.Kind
	params templates.Params
	height uint64
	actors []string
	names  []string
	base   uint64
	span   uint64
}

func buildTemplateCase(seed int64) differentialRecord {
	rng := rand.New(rand.NewSource(seed))
	const network = "arne:devnet"
	specs := []templateSpec{
		{
			kind: templates.Escrow,
			params: templates.Params{
				Payer: "alice", Payee: "bob", Arbiter: "carol",
				Asset: "ARCE", Amount: 100, Timeout: 50,
			},
			actors: []string{"alice", "bob", "carol", "eve"},
			names:  []string{"release", "refund", "bogus"},
			span:   120,
		},
		{
			kind: templates.Subscription, height: 100,
			params: templates.Params{
				Payer: "alice", Payee: "bob", Asset: "ARCE",
				Amount: 10, Period: 10, Periods: 2,
			},
			actors: []string{"alice", "bob", "eve"},
			names:  []string{"charge", "cancel", "bogus"},
			base:   100, span: 40,
		},
		{
			kind: templates.Payroll, height: 100,
			params: templates.Params{
				Payer: "acme", Asset: "ARCE", Period: 10, Periods: 2,
				Recipients: []templates.Recipient{
					{Payee: "bob", Amount: 5}, {Payee: "carol", Amount: 7},
				},
			},
			actors: []string{"acme", "bob", "eve"},
			names:  []string{"run", "cancel", "bogus"},
			base:   100, span: 30,
		},
		{
			kind: templates.Multisig,
			params: templates.Params{
				Payer: "funder", Payee: "bob", Asset: "ARCE", Amount: 100,
				Owners: []string{"a", "b", "c"}, Threshold: 2,
			},
			actors: []string{"a", "b", "c", "eve"},
			names:  []string{"approve", "revoke", "bogus"},
			span:   5,
		},
		{
			kind: templates.Invoice,
			params: templates.Params{
				Payer: "alice", Payee: "issuer", Asset: "ARCE", Amount: 20,
				Due: 100, Reference: "INV-1",
			},
			actors: []string{"alice", "issuer", "eve"},
			names:  []string{"pay", "cancel", "expire", "bogus"},
			base:   90, span: 20,
		},
		{
			kind: templates.Conditional,
			params: templates.Params{
				Payer: "alice", Payee: "bob", Attestor: "oracle",
				Asset: "ARCE", Amount: 30, Due: 50,
			},
			actors: []string{"alice", "bob", "oracle", "eve"},
			names:  []string{"release", "refund", "bogus"},
			span:   60,
		},
	}
	cases := []templateCase{
		// Invalid configurations must fail in both implementations.
		{Network: network, Kind: templates.Escrow, Params: templates.Params{
			Payer: "a", Payee: "b", Asset: "A", Amount: 1, Timeout: 1,
		}},
		{Network: network, Kind: "pledge", Params: templates.Params{}},
		{Network: "", Kind: templates.Invoice, Params: templates.Params{
			Payer: "a", Payee: "b", Asset: "A", Amount: 1, Due: 1, Reference: "R",
		}},
	}
	for _, spec := range specs {
		actions := make([]templates.Action, 0, 10)
		for i := 0; i < 10; i++ {
			actions = append(actions, templates.Action{
				Name:   spec.names[rng.Intn(len(spec.names))],
				Actor:  spec.actors[rng.Intn(len(spec.actors))],
				Height: spec.base + uint64(rng.Intn(int(spec.span)+1)),
			})
		}
		cases = append(cases, templateCase{
			Network: network, Kind: spec.kind, Params: spec.params,
			Height: spec.height, Actions: actions,
		})
	}
	return differentialRecord{
		Kind:      "templates",
		Templates: &templateRecord{Cases: cases},
	}
}

func runTemplateCase(record differentialRecord) templateRun {
	run := templateRun{Cases: []templateResult{}}
	for _, c := range record.Templates.Cases {
		tmpl, creation, err := templates.New(c.Network, c.Kind, c.Params, c.Height)
		if err != nil {
			run.Cases = append(run.Cases, templateResult{Error: err.Error()})
			continue
		}
		result := templateResult{ID: tmpl.ID, Creation: &creation, Steps: []templateStep{}}
		for _, action := range c.Actions {
			effects, err := tmpl.Apply(action)
			if err != nil {
				result.Steps = append(result.Steps, templateStep{Error: err.Error()})
				continue
			}
			result.Steps = append(result.Steps, templateStep{Effects: &effects})
		}
		result.Final = &templateState{
			Status: tmpl.Status, Locked: tmpl.Locked,
			Charged: tmpl.Charged, Rounds: tmpl.Rounds,
			Approvals: tmpl.Approvals,
		}
		run.Cases = append(run.Cases, result)
	}
	return run
}

func runTemplateDiffcheck(t *testing.T, corpus []differentialRecord) []templateRun {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "templates.jsonl")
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
	var results []templateRun
	for scanner.Scan() {
		var result templateRun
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

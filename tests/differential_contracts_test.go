package tests

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/contracts"
)

// contractOp is one lifecycle step replayed by both implementations.
type contractOp struct {
	Op             string         `json:"op"`
	Actor          string         `json:"actor,omitempty"`
	Wasm           string         `json:"wasm,omitempty"`
	ABI            *contracts.ABI `json:"abi,omitempty"`
	Authority      string         `json:"authority,omitempty"`
	CodeHash       string         `json:"code_hash,omitempty"`
	Salt           string         `json:"salt,omitempty"`
	ABIVersion     uint32         `json:"abi_version,omitempty"`
	Initial        string         `json:"initial,omitempty"`
	Address        string         `json:"address,omitempty"`
	Entrypoint     string         `json:"entrypoint,omitempty"`
	Gas            uint64         `json:"gas"`
	Args           []int64        `json:"args,omitempty"`
	StorageVersion uint32         `json:"storage_version,omitempty"`
	Note           string         `json:"note,omitempty"`
	Reason         string         `json:"reason,omitempty"`
}

// contractRecord drives one manager from an empty state.
type contractRecord struct {
	Network   string       `json:"network"`
	Ops       []contractOp `json:"ops"`
	Addresses []string     `json:"addresses"`
}

// contractResult is what one op must return in both languages.
type contractResult struct {
	Error          string            `json:"error,omitempty"`
	Hash           string            `json:"hash,omitempty"`
	Address        string            `json:"address,omitempty"`
	CodeHash       string            `json:"code_hash,omitempty"`
	ABIVersion     uint32            `json:"abi_version,omitempty"`
	StorageVersion uint32            `json:"storage_version,omitempty"`
	Frozen         bool              `json:"frozen,omitempty"`
	Output         int64             `json:"output,omitempty"`
	Gas            uint64            `json:"gas,omitempty"`
	State          string            `json:"state,omitempty"`
	Events         []contracts.Event `json:"events,omitempty"`
}

type contractSnapshot struct {
	Missing        bool   `json:"missing,omitempty"`
	State          string `json:"state,omitempty"`
	CodeHash       string `json:"code_hash,omitempty"`
	ABIVersion     uint32 `json:"abi_version,omitempty"`
	StorageVersion uint32 `json:"storage_version,omitempty"`
	Frozen         bool   `json:"frozen,omitempty"`
}

type contractRun struct {
	Reject   string                      `json:"reject,omitempty"`
	Results  []contractResult            `json:"results"`
	Snapshot map[string]contractSnapshot `json:"snapshot"`
	Receipts []contracts.Receipt         `json:"receipts,omitempty"`
}

// scriptExecutor is the deterministic runtime both implementations share. The
// deployed wasm is a tiny program name, so the differential test exercises the
// manager, not the host runtime.
type scriptExecutor struct{}

func (scriptExecutor) Execute(r contracts.Request) (contracts.Outcome, error) {
	program := string(r.Wasm)
	switch {
	case strings.HasPrefix(program, "add"):
		var sum int64
		for _, arg := range r.Args {
			sum += arg
		}
		return contracts.Outcome{
			Output: sum, GasUsed: 10,
			State: append(append([]byte(nil), r.State...), 'a'),
		}, nil
	case strings.HasPrefix(program, "set"):
		state := append([]byte(nil), r.State...)
		for _, arg := range r.Args {
			state = append(state, byte(arg&0xff))
		}
		return contracts.Outcome{Output: int64(len(r.Args)), GasUsed: 5, State: state}, nil
	case strings.HasPrefix(program, "query"):
		return contracts.Outcome{Output: int64(len(r.State)), GasUsed: 1}, nil
	case program == "forward":
		return contracts.Outcome{GasUsed: 5, Calls: []contracts.Call{{
			Contract: string(r.State), Entrypoint: "add", Args: r.Args,
		}}}, nil
	case program == "forward_write":
		target := string(r.State)
		return contracts.Outcome{
			GasUsed: 5,
			State:   append(append([]byte(nil), r.State...), 'w'),
			Calls: []contracts.Call{{
				Contract: target, Entrypoint: "set", Args: r.Args,
			}},
		}, nil
	case program == "emit":
		return contracts.Outcome{
			GasUsed: 7,
			State:   append(append([]byte(nil), r.State...), 'e'),
			Events: []contracts.Event{{
				Name: "changed", Args: []int64{int64(len(r.Args))},
			}},
		}, nil
	case program == "burn":
		return contracts.Outcome{GasUsed: r.Gas}, nil
	}
	return contracts.Outcome{}, errors.New("unknown_program")
}

// TestDifferentialContractParity replays generated contract lifecycles in Go
// and Python and requires the same per-op results and final state.
func TestDifferentialContractParity(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the differential check")
	}
	var corpus []differentialRecord
	var expected []contractRun
	for seed := int64(1); seed <= 6; seed++ {
		record, result := buildContractCase(seed)
		corpus = append(corpus, record)
		expected = append(expected, result)
	}

	got := runContractDiffcheck(t, corpus)
	if len(got) != len(expected) {
		t.Fatalf("python returned %d results, want %d", len(got), len(expected))
	}
	for i := range expected {
		// Compare wire form so nil and empty slices match.
		goJSON, err := json.Marshal(expected[i])
		if err != nil {
			t.Fatal(err)
		}
		var normalized contractRun
		if err := json.Unmarshal(goJSON, &normalized); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got[i], normalized) {
			t.Fatalf("contract case %d diverged\ngo: %s\npy: %+v", i, goJSON, got[i])
		}
	}
}

func buildContractCase(seed int64) (differentialRecord, contractRun) {
	rng := rand.New(rand.NewSource(seed))
	const network = "arne:contract-diff"
	manager, err := contracts.New(network)
	if err != nil {
		panic(err)
	}
	manager.Executor = scriptExecutor{}
	record := contractRecord{Network: network}
	run := contractRun{Results: []contractResult{}, Snapshot: map[string]contractSnapshot{}}

	apply := func(op contractOp) contractResult {
		record.Ops = append(record.Ops, op)
		result := applyContractOp(manager, op)
		run.Results = append(run.Results, result)
		return result
	}

	abi1 := contracts.ABI{Version: 1, Entrypoints: []contracts.Entrypoint{
		{Name: "add", Args: []string{"i64"}, Returns: []string{"i64"}, Mutating: true},
		{Name: "set", Args: []string{"i64"}, Returns: []string{"i64"}, Mutating: true},
		{Name: "query", Returns: []string{"i64"}},
		{Name: "forward", Args: []string{"i64"}, Mutating: true},
		{Name: "forward_write", Args: []string{"i64"}, Mutating: true},
		{Name: "burn", Mutating: true},
	}}
	abi2 := contracts.ABI{Version: 2, Entrypoints: append(append([]contracts.Entrypoint(nil),
		abi1.Entrypoints...), contracts.Entrypoint{Name: "emit", Mutating: true}),
		Events: []string{"changed"}}

	programs := []string{"add", "add-v2", "set", "query", "forward", "forward_write", "burn", "emit"}
	hashes := map[string]string{}
	for _, program := range programs {
		abi := abi1
		if strings.HasSuffix(program, "-v2") || program == "emit" {
			abi = abi2
		}
		result := apply(contractOp{
			Op: "deploy", Actor: "alice", Wasm: hex.EncodeToString([]byte(program)),
			ABI: &abi, Authority: "admin",
		})
		hashes[program] = result.Hash
	}
	// Injected deploy failures: duplicate code, empty code, empty ABI.
	apply(contractOp{Op: "deploy", Actor: "alice", Wasm: hex.EncodeToString([]byte("add")), ABI: &abi1, Authority: "admin"})
	apply(contractOp{Op: "deploy", Actor: "alice", ABI: &abi1, Authority: "admin"})
	empty := contracts.ABI{Version: 1}
	apply(contractOp{Op: "deploy", Actor: "alice", Wasm: hex.EncodeToString([]byte("empty")), ABI: &empty})

	instantiate := func(actor, program, salt string, abiVersion uint32, initial []byte) string {
		result := apply(contractOp{
			Op: "instantiate", Actor: actor, CodeHash: hashes[program],
			Salt: salt, ABIVersion: abiVersion, Initial: hex.EncodeToString(initial),
		})
		return result.Address
	}
	addAddr := instantiate("alice", "add", "add-1", 1, nil)
	setAddr := instantiate("alice", "set", "set-1", 1, nil)
	queryAddr := instantiate("alice", "query", "query-1", 1, []byte("seed"))
	forwardAddr := instantiate("alice", "forward", "forward-1", 1, []byte(setAddr))
	forwardWriteAddr := instantiate("alice", "forward_write", "forward-write-1", 1, []byte(addAddr))
	burnAddr := instantiate("alice", "burn", "burn-1", 1, nil)
	instantiate("bob", "add-v2", "add-v2-1", 2, nil)
	emitAddr := instantiate("carol", "emit", "emit-1", 2, nil)
	// Injected instantiate failures: duplicate salt, unknown code, wrong ABI.
	instantiate("alice", "add", "add-1", 1, nil)
	apply(contractOp{Op: "instantiate", Actor: "alice", CodeHash: strings.Repeat("0", 64), Salt: "missing", ABIVersion: 1})
	instantiate("alice", "add", "add-wrong-abi", 2, nil)

	addresses := []string{addAddr, setAddr, queryAddr, forwardAddr, forwardWriteAddr, burnAddr, emitAddr}
	// The v2 code was instantiated under a salt this list does not track, so
	// add it through the result table.
	for _, result := range run.Results {
		if result.Address != "" && !contains(addresses, result.Address) {
			addresses = append(addresses, result.Address)
		}
	}

	entrypoints := []string{"add", "set", "query", "forward", "forward_write", "burn", "missing"}
	for i := 0; i < 40+int(seed)*3; i++ {
		switch rng.Intn(10) {
		case 0, 1, 2, 3:
			op := contractOp{
				Op: "execute", Actor: "bob",
				Address:    addresses[rng.Intn(len(addresses))],
				ABIVersion: 1,
				Entrypoint: entrypoints[rng.Intn(len(entrypoints))],
				Gas:        uint64(20 + rng.Intn(200)),
				Args:       []int64{int64(rng.Intn(40))},
			}
			switch {
			case rng.Intn(9) == 0:
				op.ABIVersion = 2
			case rng.Intn(11) == 0:
				op.Gas = 0
			case rng.Intn(7) == 0:
				op.Gas = 3
			}
			apply(op)
		case 4, 5:
			apply(contractOp{
				Op: "query", Actor: "bob",
				Address:    addresses[rng.Intn(len(addresses))],
				ABIVersion: 1, Entrypoint: "query",
				Args: []int64{int64(rng.Intn(40))},
			})
		case 6:
			op := contractOp{
				Op: "migrate", Actor: "admin",
				Address:        addresses[rng.Intn(len(addresses))],
				CodeHash:       hashes["add-v2"],
				ABI:            &abi2,
				StorageVersion: 1 + uint32(rng.Intn(2)),
			}
			if rng.Intn(5) == 0 {
				op.Actor = "intruder"
			}
			if rng.Intn(5) == 0 {
				op.Note = "migrate"
			}
			if rng.Intn(6) == 0 {
				op.CodeHash = hashes["query"]
			}
			apply(op)
		case 7:
			op := contractOp{
				Op: "freeze", Actor: "admin",
				Address: addresses[rng.Intn(len(addresses))],
				Reason:  "differential",
			}
			switch rng.Intn(3) {
			case 0:
				op.Actor = "alice"
			case 1:
				op.Actor = "intruder"
			}
			apply(op)
		case 8:
			apply(contractOp{
				Op: "deploy", Actor: "carol",
				Wasm: hex.EncodeToString([]byte("set")), ABI: &abi1,
			})
		case 9:
			apply(contractOp{
				Op: "execute", Actor: "bob", Address: forwardWriteAddr,
				ABIVersion: 1, Entrypoint: "forward_write", Gas: 100,
				Args: []int64{int64(rng.Intn(10))},
			})
		}
	}

	// Events and receipts: one direct emit and one unknown event on v1 code.
	apply(contractOp{
		Op: "execute", Actor: "bob", Address: emitAddr, ABIVersion: 2,
		Entrypoint: "emit", Gas: 50, Args: []int64{1, 2},
	})
	apply(contractOp{
		Op: "execute", Actor: "bob", Address: addAddr, ABIVersion: 1,
		Entrypoint: "add", Gas: 50, Args: []int64{3},
	})
	run.Receipts = manager.Receipts("", "")

	record.Addresses = addresses
	for _, address := range addresses {
		c, ok := manager.Contract(address)
		if !ok {
			run.Snapshot[address] = contractSnapshot{Missing: true}
			continue
		}
		run.Snapshot[address] = contractSnapshot{
			State: hex.EncodeToString(c.State), CodeHash: c.CodeHash,
			ABIVersion: c.ABI.Version, StorageVersion: c.StorageVersion,
			Frozen: c.Frozen,
		}
	}
	return differentialRecord{Kind: "contracts", Contracts: &record}, run
}

func applyContractOp(m *contracts.Manager, op contractOp) contractResult {
	switch op.Op {
	case "deploy":
		wasm, err := hex.DecodeString(op.Wasm)
		if err != nil {
			panic(err)
		}
		code, err := m.Deploy(op.Actor, wasm, *op.ABI, op.Authority)
		if err != nil {
			return contractResult{Error: err.Error()}
		}
		return contractResult{Hash: code.Hash}
	case "instantiate":
		initial, err := hex.DecodeString(op.Initial)
		if err != nil {
			panic(err)
		}
		c, err := m.Instantiate(op.Actor, op.CodeHash, op.Salt, op.ABIVersion, initial)
		if err != nil {
			return contractResult{Error: err.Error()}
		}
		return contractResultFrom(c)
	case "execute":
		out, err := m.Execute(op.Actor, op.Address, op.ABIVersion, op.Entrypoint, op.Gas, op.Args...)
		if err != nil {
			return contractResult{Error: err.Error()}
		}
		return contractResult{
			Output: out.Output, Gas: out.GasUsed,
			State: hex.EncodeToString(out.State), Events: out.Events,
		}
	case "query":
		value, err := m.Query(op.Actor, op.Address, op.ABIVersion, op.Entrypoint, op.Args...)
		if err != nil {
			return contractResult{Error: err.Error()}
		}
		return contractResult{Output: value}
	case "migrate":
		c, err := m.Migrate(op.Actor, op.Address, op.CodeHash, *op.ABI, op.StorageVersion, op.Note)
		if err != nil {
			return contractResult{Error: err.Error()}
		}
		return contractResultFrom(c)
	case "freeze":
		c, err := m.Freeze(op.Actor, op.Address, op.Reason)
		if err != nil {
			return contractResult{Error: err.Error()}
		}
		return contractResultFrom(c)
	}
	panic("unknown contract op " + op.Op)
}

func contractResultFrom(c contracts.Contract) contractResult {
	return contractResult{
		Address: c.Address, CodeHash: c.CodeHash, ABIVersion: c.ABI.Version,
		StorageVersion: c.StorageVersion, Frozen: c.Frozen,
	}
}

func contains(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func runContractDiffcheck(t *testing.T, corpus []differentialRecord) []contractRun {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "contracts.jsonl")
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
	var results []contractRun
	for scanner.Scan() {
		var result contractRun
		if err := json.Unmarshal(scanner.Bytes(), &result); err != nil {
			t.Fatalf("%v: %s", err, scanner.Text())
		}
		if result.Reject != "" {
			t.Fatalf("python rejected the contract corpus: %s", result.Reject)
		}
		results = append(results, result)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return results
}

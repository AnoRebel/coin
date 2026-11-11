package contracts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type vectorStep struct {
	Op        string  `json:"op"`
	Actor     string  `json:"actor"`
	Authority string  `json:"authority"`
	Module    int     `json:"module"`
	Code      int     `json:"code"`
	Contract  int     `json:"contract"`
	Salt      string  `json:"salt"`
	ABI       uint32  `json:"abi"`
	Entry     string  `json:"entry"`
	Gas       uint64  `json:"gas"`
	Args      []int64 `json:"args"`
	Storage   uint32  `json:"storage"`
	Note      string  `json:"note"`
	Error     string  `json:"error"`
	Expect    *struct {
		Output  int64  `json:"output"`
		GasUsed uint64 `json:"gas_used"`
	} `json:"expect"`
}

type vectorCase struct {
	Name  string       `json:"name"`
	Steps []vectorStep `json:"steps"`
}

type vectorFile struct {
	Network string       `json:"network"`
	Modules []string     `json:"modules"`
	ABI     ABI          `json:"abi"`
	Cases   []vectorCase `json:"cases"`
}

// fakeExecutor keeps lifecycle tests independent of the optional wasm build.
// Its output is the sum of the arguments and it burns a fixed amount of gas.
type fakeExecutor struct{}

func (fakeExecutor) Execute(_ []byte, _ string, gas uint64, args ...int64) (Outcome, error) {
	if gas == 0 {
		return Outcome{}, ErrGas
	}
	var sum int64
	for _, a := range args {
		sum += a
	}
	return Outcome{Output: sum, GasUsed: 42, State: []byte("state")}, nil
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "vectors", "contracts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vectorFile
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func loadModule(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "wasm", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestLifecycleVectors(t *testing.T) {
	v := loadVectors(t)
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			m, err := New(v.Network)
			if err != nil {
				t.Fatal(err)
			}
			m.Executor = fakeExecutor{}
			var codes []Code
			var deployed []Contract
			for i, step := range c.Steps {
				var (
					gotErr error
					code   Code
					ctr    Contract
					out    Outcome
					value  int64
				)
				switch step.Op {
				case "deploy":
					abi := v.ABI
					code, gotErr = m.Deploy(step.Actor, loadModule(t, v.Modules[step.Module]), abi, step.Authority)
					if gotErr == nil {
						codes = append(codes, code)
					}
				case "instantiate":
					hash := contractCodeHash(codes, step.Code)
					ctr, gotErr = m.Instantiate(step.Actor, hash, step.Salt, step.ABI, nil)
					if gotErr == nil {
						deployed = append(deployed, ctr)
					}
				case "execute":
					out, gotErr = m.Execute(step.Actor, contractAddress(deployed, step.Contract), step.ABI, step.Entry, step.Gas, step.Args...)
					if step.Expect != nil && (out.Output != step.Expect.Output || out.GasUsed != step.Expect.GasUsed) {
						t.Fatalf("step %d execute: output=%d gas=%d, want %d/%d",
							i, out.Output, out.GasUsed, step.Expect.Output, step.Expect.GasUsed)
					}
				case "query":
					value, gotErr = m.Query(step.Actor, contractAddress(deployed, step.Contract), step.ABI, step.Entry, step.Args...)
					if step.Expect != nil && value != step.Expect.Output {
						t.Fatalf("step %d query: value=%d, want %d", i, value, step.Expect.Output)
					}
				case "migrate":
					ctr, gotErr = m.Migrate(step.Actor, contractAddress(deployed, step.Contract), contractCodeHash(codes, step.Code),
						ABI{Version: step.ABI, Entrypoints: v.ABI.Entrypoints, Events: v.ABI.Events},
						step.Storage, step.Note)
				case "freeze":
					ctr, gotErr = m.Freeze(step.Actor, contractAddress(deployed, step.Contract), "test freeze")
				default:
					t.Fatalf("step %d: unknown op %q", i, step.Op)
				}
				if step.Error != "" {
					if gotErr == nil || gotErr.Error() != step.Error {
						t.Fatalf("step %d %s: err=%v, want %q", i, step.Op, gotErr, step.Error)
					}
					continue
				}
				if gotErr != nil {
					t.Fatalf("step %d %s: %v", i, step.Op, gotErr)
				}
				_ = ctr
			}
		})
	}
}

func TestAddressIsStable(t *testing.T) {
	m, err := New("arne:devnet")
	if err != nil {
		t.Fatal(err)
	}
	abi := ABI{Version: 1, Entrypoints: []Entrypoint{{Name: "sum", Args: []string{"i64"}, Returns: []string{"i64"}}}}
	code, err := m.Deploy("alice", []byte("code"), abi, "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.Instantiate("alice", code.Hash, "one", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := New("arne:devnet")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = n.Deploy("alice", []byte("code"), abi, "")
	b, err := n.Instantiate("alice", code.Hash, "one", 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.Address != b.Address {
		t.Fatalf("address %q != %q", a.Address, b.Address)
	}
	if otherwise, _ := n.Instantiate("alice", code.Hash, "two", 1, nil); otherwise.Address == a.Address {
		t.Fatal("different salts share an address")
	}
}

func TestRejectInvalidDeploy(t *testing.T) {
	m, _ := New("arne:devnet")
	if _, err := m.Deploy("alice", nil, ABI{}, ""); err != ErrCode {
		t.Fatalf("empty code: %v", err)
	}
	if _, err := m.Deploy("alice", []byte("x"), ABI{}, ""); err != ErrABI {
		t.Fatalf("empty abi: %v", err)
	}
	abi := ABI{Version: 1, Entrypoints: []Entrypoint{{Name: "a"}, {Name: "a"}}}
	if _, err := m.Deploy("alice", []byte("x"), abi, ""); err != ErrABI {
		t.Fatalf("duplicate entrypoint: %v", err)
	}
	if _, err := New(""); err != ErrNetwork {
		t.Fatalf("empty network: %v", err)
	}
}

func contractCodeHash(codes []Code, idx int) string {
	if idx < 0 || idx >= len(codes) {
		return "missing"
	}
	return codes[idx].Hash
}

func contractAddress(cs []Contract, idx int) string {
	if idx < 0 || idx >= len(cs) {
		return "contract:missing"
	}
	return cs[idx].Address
}

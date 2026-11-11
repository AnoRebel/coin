// Package contracts manages the WebAssembly contract lifecycle: deploy,
// instantiate, execute, query, migrate, and freeze.
//
// Execution is delegated to an Executor. The optional wasm runtime is the
// production implementation; tests and the base build may leave it nil, in
// which case Execute and Query return ErrNoRuntime. State is one blob per
// contract, replaced only after a successful call; key isolation and nested
// calls belong to the next layer.
package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

var (
	// ErrNetwork means the manager has no network identifier.
	ErrNetwork = errors.New("missing_network")
	// ErrCode means the contract code hash is unknown or empty.
	ErrCode = errors.New("unknown_code")
	// ErrABI means the ABI is invalid or the caller's version does not match.
	ErrABI = errors.New("abi_incompatible")
	// ErrContract means the contract address is unknown.
	ErrContract = errors.New("unknown_contract")
	// ErrDuplicateCode means the code hash is already deployed.
	ErrDuplicateCode = errors.New("duplicate_code")
	// ErrDuplicateContract means the derived address already exists.
	ErrDuplicateContract = errors.New("duplicate_contract")
	// ErrAuthority means the actor may not perform this operation.
	ErrAuthority = errors.New("unauthorized")
	// ErrImmutable means the contract declared no upgrade authority.
	ErrImmutable = errors.New("immutable")
	// ErrIncompatible means a storage change lacks a migration note.
	ErrIncompatible = errors.New("incompatible_migration")
	// ErrFrozen means execution is blocked; queries still work.
	ErrFrozen = errors.New("frozen")
	// ErrEntrypoint means the entrypoint is unknown.
	ErrEntrypoint = errors.New("unknown_entrypoint")
	// ErrGas means the gas limit is zero.
	ErrGas = errors.New("gas_limit")
	// ErrNoRuntime means no Executor is configured.
	ErrNoRuntime = errors.New("no_runtime")
	// ErrDepth means the nested-call depth limit was reached.
	ErrDepth = errors.New("call_depth")
	// ErrReentrant means a mutating call reentered an active contract.
	ErrReentrant = errors.New("reentrant")
	// ErrStateLimit means a call returned more state than allowed.
	ErrStateLimit = errors.New("state_limit")
	// ErrEvent means the contract emitted an event its ABI does not declare.
	ErrEvent = errors.New("unknown_event")
)

const (
	// MaxDepth bounds nested contract calls, counting the outer call as zero.
	MaxDepth = 8
	// MaxStateBytes caps one contract's state blob at 1 MiB.
	MaxStateBytes = 1 << 20
)

// Entrypoint describes one callable function in an ABI.
type Entrypoint struct {
	Name     string   `json:"name"`
	Args     []string `json:"args,omitempty"`
	Returns  []string `json:"returns,omitempty"`
	Mutating bool     `json:"mutating"`
}

// ABI is the versioned description of a contract's entrypoints and events.
type ABI struct {
	Version     uint32       `json:"version"`
	Entrypoints []Entrypoint `json:"entrypoints"`
	Events      []string     `json:"events,omitempty"`
}

func (a ABI) validate() error {
	if a.Version == 0 || len(a.Entrypoints) == 0 {
		return ErrABI
	}
	seen := make(map[string]bool, len(a.Entrypoints))
	for _, e := range a.Entrypoints {
		if e.Name == "" || seen[e.Name] || !validTypes(e.Args) || !validTypes(e.Returns) {
			return ErrABI
		}
		seen[e.Name] = true
	}
	events := make(map[string]bool, len(a.Events))
	for _, name := range a.Events {
		if name == "" || events[name] {
			return ErrABI
		}
		events[name] = true
	}
	return nil
}

func validTypes(types []string) bool {
	for _, t := range types {
		if t != "i64" {
			return false
		}
	}
	return true
}

func (a ABI) entry(name string) (Entrypoint, bool) {
	for _, e := range a.Entrypoints {
		if e.Name == name {
			return e, true
		}
	}
	return Entrypoint{}, false
}

func (a ABI) hasEvent(name string) bool {
	for _, e := range a.Events {
		if e == name {
			return true
		}
	}
	return false
}

// queryGas is the fuel given to read-only calls. Queries cannot change state,
// but they still need a bound on execution.
const queryGas uint64 = 10_000_000

// Code is deployed, immutable WebAssembly plus its ABI.
type Code struct {
	Hash      string `json:"hash"`
	Wasm      []byte `json:"wasm"`
	ABI       ABI    `json:"abi"`
	Owner     string `json:"owner"`
	Authority string `json:"authority,omitempty"`
}

// Contract is one instantiated code deployment and its private state blob.
type Contract struct {
	Address        string `json:"address"`
	CodeHash       string `json:"code_hash"`
	ABI            ABI    `json:"abi"`
	StorageVersion uint32 `json:"storage_version"`
	State          []byte `json:"state,omitempty"`
	Owner          string `json:"owner"`
	Authority      string `json:"authority,omitempty"`
	Frozen         bool   `json:"frozen"`
	FreezeReason   string `json:"freeze_reason,omitempty"`
}

// Call asks the runtime to invoke another contract after the current frame.
type Call struct {
	Contract   string  `json:"contract"`
	Entrypoint string  `json:"entrypoint"`
	Args       []int64 `json:"args,omitempty"`
}

// Request is one call frame handed to the executor. State is the sandboxed
// blob of the callee only.
type Request struct {
	Wasm       []byte
	Contract   string
	Entrypoint string
	Gas        uint64
	Args       []int64
	State      []byte
}

// Event is one receipt event emitted by a contract. The manager fills in the
// emitting contract; executors only set the name and arguments.
type Event struct {
	Contract string  `json:"contract"`
	Name     string  `json:"name"`
	Args     []int64 `json:"args,omitempty"`
}

// Outcome is one call's result. State is nil when the contract did not change
// it. Calls are executed after this frame returns; Events from the whole call
// tree are collected here.
type Outcome struct {
	Output  int64
	GasUsed uint64
	State   []byte
	Calls   []Call
	Events  []Event
}

// Receipt is the durable record of one successful top-level call. Events carry
// the contract that emitted them, so a receipt for a nested call tree names
// every emitter.
type Receipt struct {
	Seq        uint64  `json:"seq"`
	Contract   string  `json:"contract"`
	Entrypoint string  `json:"entrypoint"`
	Actor      string  `json:"actor"`
	Output     int64   `json:"output"`
	GasUsed    uint64  `json:"gas_used"`
	Events     []Event `json:"events,omitempty"`
}

// Executor runs one entrypoint against the contract's wasm code.
type Executor interface {
	Execute(request Request) (Outcome, error)
}

// Manager owns deployed code and contracts for one network.
type Manager struct {
	Network   string
	Executor  Executor
	codes     map[string]Code
	contracts map[string]Contract

	receipts   []Receipt
	byContract map[string][]Receipt
	byEvent    map[string][]Receipt
}

// New creates an empty manager. The network scopes contract addresses.
func New(network string) (*Manager, error) {
	if strings.TrimSpace(network) == "" {
		return nil, ErrNetwork
	}
	return &Manager{
		Network:    network,
		codes:      map[string]Code{},
		contracts:  map[string]Contract{},
		byContract: map[string][]Receipt{},
		byEvent:    map[string][]Receipt{},
	}, nil
}

// Deploy records code and its ABI. The code hash is the SHA-256 of the wasm.
// An empty authority makes the code immutable.
func (m *Manager) Deploy(actor string, wasm []byte, abi ABI, authority string) (Code, error) {
	if actor == "" || len(wasm) == 0 {
		return Code{}, ErrCode
	}
	if err := abi.validate(); err != nil {
		return Code{}, err
	}
	sum := sha256.Sum256(wasm)
	hash := hex.EncodeToString(sum[:])
	if _, exists := m.codes[hash]; exists {
		return Code{}, ErrDuplicateCode
	}
	c := Code{Hash: hash, Wasm: wasm, ABI: abi, Owner: actor, Authority: authority}
	m.codes[hash] = c
	return c, nil
}

// Instantiate creates a contract at a deterministic address derived from the
// network, code hash, creator, and salt. The caller's ABI version must match.
func (m *Manager) Instantiate(actor, codeHash, salt string, abiVersion uint32, initial []byte) (Contract, error) {
	code, ok := m.codes[codeHash]
	if !ok {
		return Contract{}, ErrCode
	}
	if code.ABI.Version != abiVersion {
		return Contract{}, ErrABI
	}
	if actor == "" || salt == "" {
		return Contract{}, ErrContract
	}
	address := m.address(codeHash, actor, salt)
	if _, exists := m.contracts[address]; exists {
		return Contract{}, ErrDuplicateContract
	}
	c := Contract{
		Address:        address,
		CodeHash:       codeHash,
		ABI:            code.ABI,
		StorageVersion: 1,
		State:          append([]byte(nil), initial...),
		Owner:          actor,
		Authority:      code.Authority,
	}
	m.contracts[address] = c
	return c, nil
}

// Contract returns one instantiated contract by address.
func (m *Manager) Contract(address string) (Contract, bool) {
	c, ok := m.contracts[address]
	return c, ok
}

func (m *Manager) address(codeHash, actor, salt string) string {
	sum := sha256.Sum256([]byte("arne-contract-v1\x00" + m.Network + "\x00" + codeHash + "\x00" + actor + "\x00" + salt))
	return "contract:" + hex.EncodeToString(sum[:])[:40]
}

// Execute runs one entrypoint. State changes reach the manager only when the
// whole call tree succeeds, so a failed nested call reverts every write in the
// transaction. A frozen contract rejects execution.
func (m *Manager) Execute(actor, address string, abiVersion uint32, entrypoint string, gas uint64, args ...int64) (Outcome, error) {
	sandbox := map[string][]byte{}
	out, err := m.call(sandbox, map[string]bool{}, address, abiVersion, entrypoint, gas, args, 0)
	if err != nil {
		return Outcome{}, err
	}
	for addr, state := range sandbox {
		c := m.contracts[addr]
		c.State = state
		m.contracts[addr] = c
	}
	receipt := Receipt{
		Seq:        uint64(len(m.receipts) + 1),
		Contract:   address,
		Entrypoint: entrypoint,
		Actor:      actor,
		Output:     out.Output,
		GasUsed:    out.GasUsed,
		Events:     out.Events,
	}
	m.record(receipt)
	return out, nil
}

// record appends a receipt and updates the contract and event indexes.
func (m *Manager) record(receipt Receipt) {
	m.receipts = append(m.receipts, receipt)
	m.byContract[receipt.Contract] = append(m.byContract[receipt.Contract], receipt)
	seen := map[string]bool{}
	for _, event := range receipt.Events {
		if seen[event.Name] {
			continue
		}
		seen[event.Name] = true
		m.byEvent[event.Name] = append(m.byEvent[event.Name], receipt)
	}
}

// Receipts returns receipts in execution order. An empty contract or event
// matches anything.
func (m *Manager) Receipts(contract, event string) []Receipt {
	switch {
	case contract != "" && event == "":
		return append([]Receipt(nil), m.byContract[contract]...)
	case contract == "" && event != "":
		return append([]Receipt(nil), m.byEvent[event]...)
	case contract == "" && event == "":
		return append([]Receipt(nil), m.receipts...)
	}
	var matches []Receipt
	for _, receipt := range m.byContract[contract] {
		for _, candidate := range receipt.Events {
			if candidate.Name == event {
				matches = append(matches, receipt)
				break
			}
		}
	}
	return matches
}

func (m *Manager) call(sandbox map[string][]byte, active map[string]bool, address string, abiVersion uint32, entrypoint string, gas uint64, args []int64, depth int) (Outcome, error) {
	c, ok := m.contracts[address]
	if !ok {
		return Outcome{}, ErrContract
	}
	if c.Frozen {
		return Outcome{}, ErrFrozen
	}
	if c.ABI.Version != abiVersion {
		return Outcome{}, ErrABI
	}
	entry, ok := c.ABI.entry(entrypoint)
	if !ok {
		return Outcome{}, ErrEntrypoint
	}
	if gas == 0 {
		return Outcome{}, ErrGas
	}
	if m.Executor == nil {
		return Outcome{}, ErrNoRuntime
	}
	if depth >= MaxDepth {
		return Outcome{}, ErrDepth
	}
	if entry.Mutating {
		if active[address] {
			return Outcome{}, ErrReentrant
		}
		active[address] = true
		defer delete(active, address)
	}
	code, ok := m.codes[c.CodeHash]
	if !ok {
		return Outcome{}, ErrCode
	}
	state, ok := sandbox[address]
	if !ok {
		state = c.State
	}
	out, err := m.Executor.Execute(Request{
		Wasm:       code.Wasm,
		Contract:   address,
		Entrypoint: entrypoint,
		Gas:        gas,
		Args:       args,
		State:      append([]byte(nil), state...),
	})
	if err != nil {
		return Outcome{}, err
	}
	if out.GasUsed > gas {
		return Outcome{}, ErrGas
	}
	if len(out.State) > MaxStateBytes {
		return Outcome{}, ErrStateLimit
	}
	events := make([]Event, 0, len(out.Events))
	for _, event := range out.Events {
		if !code.ABI.hasEvent(event.Name) {
			return Outcome{}, ErrEvent
		}
		event.Contract = address
		events = append(events, event)
	}
	left, total := gas-out.GasUsed, out.GasUsed
	for _, next := range out.Calls {
		callee, ok := m.contracts[next.Contract]
		if !ok {
			return Outcome{}, ErrContract
		}
		sub, err := m.call(sandbox, active, next.Contract, callee.ABI.Version, next.Entrypoint, left, next.Args, depth+1)
		if err != nil {
			return Outcome{}, err
		}
		if sub.GasUsed > left {
			return Outcome{}, ErrGas
		}
		left -= sub.GasUsed
		total += sub.GasUsed
		events = append(events, sub.Events...)
	}
	if out.State != nil {
		sandbox[address] = append([]byte(nil), out.State...)
	}
	final := state
	if s, ok := sandbox[address]; ok {
		final = s
	}
	return Outcome{Output: out.Output, GasUsed: total, State: final, Events: events}, nil
}

// Query runs a read-only entrypoint and never commits state.
func (m *Manager) Query(actor, address string, abiVersion uint32, entrypoint string, args ...int64) (int64, error) {
	c, ok := m.contracts[address]
	if !ok {
		return 0, ErrContract
	}
	if c.ABI.Version != abiVersion {
		return 0, ErrABI
	}
	entry, ok := c.ABI.entry(entrypoint)
	if !ok {
		return 0, ErrEntrypoint
	}
	if entry.Mutating {
		return 0, ErrEntrypoint
	}
	if m.Executor == nil {
		return 0, ErrNoRuntime
	}
	code, ok := m.codes[c.CodeHash]
	if !ok {
		return 0, ErrCode
	}
	out, err := m.Executor.Execute(Request{
		Wasm:       code.Wasm,
		Contract:   address,
		Entrypoint: entrypoint,
		Gas:        queryGas,
		Args:       args,
		State:      append([]byte(nil), c.State...),
	})
	if err != nil {
		return 0, err
	}
	for _, event := range out.Events {
		if !c.ABI.hasEvent(event.Name) {
			return 0, ErrEvent
		}
	}
	return out.Output, nil
}

// Migrate replaces code and ABI under the declared upgrade authority. The ABI
// version must increase. A storage-version change requires a migration note.
func (m *Manager) Migrate(actor, address, codeHash string, abi ABI, storageVersion uint32, note string) (Contract, error) {
	c, ok := m.contracts[address]
	if !ok {
		return Contract{}, ErrContract
	}
	if c.Authority == "" {
		return Contract{}, ErrImmutable
	}
	if actor != c.Authority {
		return Contract{}, ErrAuthority
	}
	if _, ok := m.codes[codeHash]; !ok {
		return Contract{}, ErrCode
	}
	if err := abi.validate(); err != nil || abi.Version <= c.ABI.Version {
		return Contract{}, ErrABI
	}
	if storageVersion != c.StorageVersion && note == "" {
		return Contract{}, ErrIncompatible
	}
	c.CodeHash = codeHash
	c.ABI = abi
	c.StorageVersion = storageVersion
	m.contracts[address] = c
	return c, nil
}

// Freeze blocks execution but keeps the contract queryable. The owner or the
// declared authority may freeze.
func (m *Manager) Freeze(actor, address, reason string) (Contract, error) {
	c, ok := m.contracts[address]
	if !ok {
		return Contract{}, ErrContract
	}
	if actor != c.Owner && actor != c.Authority {
		return Contract{}, ErrAuthority
	}
	c.Frozen = true
	c.FreezeReason = reason
	m.contracts[address] = c
	return c, nil
}

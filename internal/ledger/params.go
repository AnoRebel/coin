package ledger

import (
	"encoding/binary"
	"fmt"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

// Params are consensus parameters. Defaults are governance-configurable and
// pinned in the genesis file; changing them requires a network upgrade.
type Params struct {
	BaseFee          uint64 `json:"base_fee"`
	MinFee           uint64 `json:"min_fee"`
	MaxPriorityFee   uint64 `json:"max_priority_fee"`
	FeeBurnBps       uint32 `json:"fee_burn_bps"`
	FeeValidatorBps  uint32 `json:"fee_validator_bps"`
	FeeTreasuryBps   uint32 `json:"fee_treasury_bps"`
	MaxMemoBytes     int    `json:"max_memo_bytes"`
	MaxBatchItems    int    `json:"max_batch_items"`
	NativeMaxSupply  uint64 `json:"native_max_supply"`
	MaxTxValidity    uint64 `json:"max_tx_validity"` // seconds, 0 = unlimited
	UnbondingSeconds uint64 `json:"unbonding_seconds"`
}

// DefaultParams returns mainnet-class defaults.
func DefaultParams() Params {
	return Params{
		BaseFee:          1000,
		MinFee:           1000,
		MaxPriorityFee:   1_000_000_000_000,
		FeeBurnBps:       5000,
		FeeValidatorBps:  3000,
		FeeTreasuryBps:   2000,
		MaxMemoBytes:     256,
		MaxBatchItems:    100,
		NativeMaxSupply:  100_000_000_000_000_000, // 1e9 ARCE at 8 decimals
		MaxTxValidity:    30 * 24 * 3600,
		UnbondingSeconds: 21 * 24 * 3600,
	}
}

// Validate checks parameter consistency.
func (p Params) Validate() error {
	if uint64(p.FeeBurnBps)+uint64(p.FeeValidatorBps)+uint64(p.FeeTreasuryBps) != 10_000 {
		return fmt.Errorf("%w: fee split must total 10000 bps", protocol.ErrValidation)
	}
	if p.NativeMaxSupply == 0 || p.MaxBatchItems == 0 {
		return fmt.Errorf("%w: zero parameter", protocol.ErrValidation)
	}
	if p.MaxTxValidity > governance.MaxPeriod || p.UnbondingSeconds > governance.MaxPeriod {
		return fmt.Errorf("%w: period above %d seconds", protocol.ErrValidation, uint64(governance.MaxPeriod))
	}
	if p.MinFee > p.BaseFee {
		return fmt.Errorf("%w: min_fee above base_fee", protocol.ErrValidation)
	}
	return nil
}

// State key layout. Every key is consensus-critical and mirrored in Python.
const (
	kNonce       = "account/%s/nonce"
	kAuth        = "account/%s/auth"
	kBalance     = "balance/%s/%s"
	kAsset       = "asset/%s"
	kSupply      = "supply/%s"
	kBurned      = "burned/%s"
	kEscrow      = "escrow/%s"
	kEscrowAmt   = "escrow_held/%s"
	kIntent      = "intent/%s"
	kSub         = "subscription/%s"
	kTransfer    = "transfer/%s"
	kRefunded    = "refunded/%s"
	kAllowance   = "allowance/%s/%s/%s"
	kAllowExp    = "allowance_expiry/%s/%s/%s"
	kPool        = "pool/%s/%s"
	kRoute       = "route/%s"
	kMeta        = "meta/%s"
	kStake       = "stake/%s"
	kDelegate    = "delegation/%s"
	kUnbond      = "unbonding/%s/%020d"
	kUnbondSeq   = "unbond_seq/%s"
	kParams      = "meta/params"
	kGov         = "gov/state"
	kGovDeposit  = "gov/deposit/%s"
	kGovTreasury = "gov/treasury/%s"
	kGovBudget   = "gov/treasury_limit/%s/%s"
)

// Pool names.
const (
	PoolFeeSwap    = "fee_swap"
	PoolValidators = "validators"
	PoolTreasury   = "treasury"
	PoolFaucet     = "faucet"
	PoolCommunity  = "community"
	PoolStaked     = "staked"
	PoolUnbonding  = "unbonding"
	PoolGovernance = "governance"
	PoolShielded   = "shielded"
)

func accountAuth(b []byte) string { return string(b) }
func encodeUint(v uint64) []byte  { b := make([]byte, 8); binary.BigEndian.PutUint64(b, v); return b }
func decodeUint(b []byte) uint64 {
	if len(b) != 8 {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}

// toCBOR returns the canonical state representation. Every field is always
// present so a parameter change has one deterministic encoding.
func (p Params) toCBOR() map[string]any {
	return map[string]any{
		"base_fee": p.BaseFee, "min_fee": p.MinFee,
		"max_priority_fee": p.MaxPriorityFee,
		"fee_burn_bps":     uint64(p.FeeBurnBps), "fee_validator_bps": uint64(p.FeeValidatorBps),
		"fee_treasury_bps": uint64(p.FeeTreasuryBps),
		"max_memo_bytes":   uint64(p.MaxMemoBytes), "max_batch_items": uint64(p.MaxBatchItems),
		"native_max_supply": p.NativeMaxSupply, "max_tx_validity": p.MaxTxValidity,
		"unbonding_seconds": p.UnbondingSeconds,
	}
}

func paramsFromCBOR(m map[string]any) (Params, error) {
	var p Params
	var err error
	if p.BaseFee, err = paramUint(m, "base_fee"); err != nil {
		return p, err
	}
	if p.MinFee, err = paramUint(m, "min_fee"); err != nil {
		return p, err
	}
	if p.MaxPriorityFee, err = paramUint(m, "max_priority_fee"); err != nil {
		return p, err
	}
	var n uint64
	if n, err = paramUint(m, "fee_burn_bps"); err != nil {
		return p, err
	}
	p.FeeBurnBps = uint32(n)
	if n, err = paramUint(m, "fee_validator_bps"); err != nil {
		return p, err
	}
	p.FeeValidatorBps = uint32(n)
	if n, err = paramUint(m, "fee_treasury_bps"); err != nil {
		return p, err
	}
	p.FeeTreasuryBps = uint32(n)
	if n, err = paramUint(m, "max_memo_bytes"); err != nil {
		return p, err
	}
	p.MaxMemoBytes = int(n)
	if n, err = paramUint(m, "max_batch_items"); err != nil {
		return p, err
	}
	p.MaxBatchItems = int(n)
	if p.NativeMaxSupply, err = paramUint(m, "native_max_supply"); err != nil {
		return p, err
	}
	if p.MaxTxValidity, err = paramUint(m, "max_tx_validity"); err != nil {
		return p, err
	}
	if p.UnbondingSeconds, err = paramUint(m, "unbonding_seconds"); err != nil {
		return p, err
	}
	return p, p.Validate()
}

func paramUint(m map[string]any, key string) (uint64, error) {
	v, ok := m[key]
	if !ok {
		return 0, fmt.Errorf("%w: params missing %s", protocol.ErrValidation, key)
	}
	n, ok := v.(uint64)
	if !ok {
		return 0, fmt.Errorf("%w: params %s is not unsigned", protocol.ErrValidation, key)
	}
	return n, nil
}

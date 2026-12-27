# Tokenomics

## Assets

- **ARCE (AnoRebelCoin)** is the native utility asset: fees, and later staking
  and governance. It is a capped asset with 8 decimals.
- **ARNE (AnoRebelNetwork)** is the network/protocol name, not a second token.
- Any other asset is registered on-chain with its own decimals, supply policy,
  issuer, and metadata. ARCE never wraps or holds those assets; each asset has
  its own conserved supply.

## Supply

| Parameter | Value |
| --- | --- |
| Max ARCE supply | 1,000,000,000 ARCE |
| Base units | 1e17 (8 decimals) |
| Genesis supply | Sum of genesis allocations + pools; nothing is implicitly minted |
| Tail emission | Bounded: starts at the cap, at most 5% a year, security purposes only |
| Mint authority | No issuer; ordinary mints stop at the cap |

The native asset is created in genesis with `policy: capped` and
`max_supply: native_max_supply`. `mint` rejects it because the native asset has
no issuer and its policy is not mintable. Changing the cap is a constitutional
change and then a new genesis; ordinary governance cannot raise it. That rule
is implemented as the `supply_cap` invariant and applied when a proposal is
submitted.

Genesis caps cover allocations and pools for every asset, native or registered.
Building genesis fails when an asset's allocations plus pools exceed its
`max_supply`, or when any amount or sum falls outside 0 to 2^64−1. An asset with
`max_supply` 0 is bounded only by 2^64−1. Minting checks the same bounds: a mint
fails with `SUPPLY_LIMIT` when supply is already above the cap or amount would
pass it, and an uncapped asset cannot be minted past 2^64−1.

Devnet genesis (for reference only, not a mainnet allocation):

| Account | ARCE |
| --- | --- |
| Funder | 1,000 |
| Faucet | 10,000 |
| `fee_swap` reserve | 1,000,000 |
| **Total** | **1,011,000** |

Verify on a running node:

```sh
curl -s http://127.0.0.1:8080/v1/supply/arce:devnet
curl -s http://127.0.0.1:8080/v1/assets/arce:devnet
```

`supply = balances + escrow_held + burned` for every asset, checked after each
transaction and block. A violation halts the node.

## Tail emission

`internal/economics` (mirrored by `python/arne/economics.py`) implements the
terminal emission policy:

- Ordinary mints stop at the cap. A mint that would pass it is refused with
  `cap`; it is never silently reduced.
- Tail emission starts only once circulating supply has reached the cap.
- The annual rate is governance-set in basis points but hard-bounded at 500 bps
  (5%). A rate above the bound is refused with `rate`.
- Each epoch's mint is checked against the rate:
  `amount × 365 days × 10000 ≤ supply × rate_bps × epoch_seconds`. A mint above
  the annualized allowance is refused with `rate`.
- Only `validator_rewards` and `protocol_security` are accepted purposes; any
  other purpose is refused with `purpose`, so tail emission cannot fund grants
  or marketing.
- Every ordinary mint, tail mint, and burn is appended to the supply journal
  with its amount, purpose, and time.

The node does not call the tail-emission module yet; `native_max_supply` and
the ledger's ordinary mint cap are the live checks.

## Genesis allocation and vesting

A genesis allocation is published in full: beneficiary, category, amount,
cliff, and duration. Categories are `community`, `contributors`, `treasury`,
`validators`, and `liquidity`. Validation refuses a blank beneficiary, an
unknown category, a zero amount, and a total above the cap.

`Vesting` gates one schedule:

- Nothing is transferable before `cliff`.
- Between `cliff` and `cliff + duration`, the unlocked amount grows linearly;
  a duration of zero unlocks the whole schedule at the cliff.
- A transfer above the unlocked amount is refused with `locked`.
- When the schedule has fully elapsed, `Advance` records one `vested` event and
  the remaining units become transferable.

```go
schedule := economics.Schedule{
    Beneficiary: "arce1team", Category: "contributors", Amount: 300,
    Cliff: launch + 365*24*60*60, Duration: 2 * 365 * 24 * 60 * 60,
}
vesting, err := economics.NewVesting(schedule)
err = vesting.Transfer(100, now)   // locked: 0 unlocked before the cliff
vesting.Unlocked(now)              // linear after the cliff
vesting.Advance(now)               // true once, when fully vested
```

The ledger stores genesis balances today; the vesting gate is not wired into
transfer validation yet.

## Fees

Default parameters:

| Parameter | Value |
| --- | --- |
| `base_fee` | 1,000 base units (0.00001 ARCE) |
| `min_fee` | 1,000 |
| `max_priority_fee` | 1e12 |
| Split | 50% burn, 30% validators, 20% treasury |

```text
fee = base_fee * units + priority_fee
units = 1 + 100 * outputs for shield, shielded_transfer, and unshield; otherwise 1
```

The fee must be ≤ the signed `max_fee`, otherwise `FEE_TOO_LOW`. A payment in
another asset must also respect the optional `max_arce_fee` payload field (ARCE
base units), which bounds the converted ARCE fee and fails with
`LIMIT_EXCEEDED`; a native fee is capped directly by it. A transaction that
passes admission pays its fee even if execution fails; the fee is split and
burned like any other. Admission failures and ledger invariant failures are
not charged, so a bug in the ledger never costs the sender.

Split mechanics:

- **Burn** increases `burned/<asset>` and reduces circulating supply.
- **Validators** and **treasury** credit named pools (`pool/validators/<asset>`,
  `pool/treasury/<asset>`). Pools are accounting buckets; there is no withdrawal
  or budget-spend transaction yet.
- **Faucet** and **community** pools exist in the schema and devnet genesis but
  have no consensus spending path besides the devnet faucet key.

There is no fee market adjustment algorithm yet; `base_fee` is a genesis
parameter. Congestion-based base-fee updates are specified.

### Base-fee market

`internal/economics` (mirrored by `python/arne/economics.py`) implements the
deterministic congestion rule:

```go
market, err := economics.NewFeeMarket(base, min, max, targetUnits, maxChangeBps)
next := market.Next(unitsUsed)          // the base fee for the next block
fee, err := economics.EffectiveFee(next, priority, maxPriority, minFee)
split, err := economics.SplitFee(fee, burnBps, validatorBps)
```

- If a block uses exactly `targetUnits`, the base fee is unchanged.
- Otherwise the fee moves by `|used - target| / target` of the current base fee,
  in the direction of the imbalance.
- One block moves the fee by at most `maxChangeBps` (default 1250, 12.5%), and
  the result is clamped to `[min, max]`. So a completely empty block lowers the
  fee by at most 12.5%, not to the floor in one step.
- `EffectiveFee` adds the priority fee, refuses a priority above
  `max_priority_fee` with `fee`, and applies `min_fee` as a floor.
- `SplitFee` divides the paid fee by basis points. The treasury receives the
  rounding remainder so burn + validators + treasury always equals the fee. A
  split whose basis points exceed 10,000 is refused.

### Fee sponsorship

A sponsorship pays fees for another account from a declared budget:

```go
sponsorship, err := economics.NewSponsorship(
    sponsor, sponsored, "arce", budget, expiresAt,
)
err = sponsorship.Pay(fee, now)         // charged to the sponsor's budget
sponsorship.Remaining(now)
```

- Sponsor, sponsored, and asset are required, and an account cannot sponsor
  itself.
- The budget is a hard cap. An over-budget payment is refused with `budget`; a
  payment at or after `expires_at` is refused with `expired`; a non-positive
  amount with `invalid`.
- The type has no method that moves the sponsored account's funds. A sponsored
  transaction still needs its own signature; sponsorship only covers the fee.

`shortcut:` the fee market, split, and sponsorship are libraries. The ledger
still uses the genesis `base_fee` and its own split parameters, and no CLI or API
creates a sponsorship yet.

## Paying fees in other assets

An asset can pay fees only if:

1. it is registered on the network, and
2. a `route/<asset>` rate is set (ARCE base units per 1e8 units of that asset),
   and
3. the `fee_swap` pool holds enough ARCE.

The payer's fee moves to the `treasury` pool in the foreign asset; the
`fee_swap` pool pays the ARCE equivalent, which is burned/validated/treasured
normally. No route or an underfunded pool → `NO_FEE_ROUTE`, and the transaction
rolls back with no charge.

Routes are an operator/governance action today (no CLI). A route is a price and
carries risk: an incorrect rate over- or under-charges, and the pool can be
drained. Treat route setting as privileged.

### Reserve commitments

`internal/economics` (mirrored by `python/arne/economics.py`) models a
protocol-operated conversion route as a reserve and a set of liabilities:

```go
route, err := economics.NewReserve("usd:devnet", 100_000_000) // 1:1 with ARCE
route.SetReserves(1_000)
route.SetLiabilities(400)
arce, err := route.Quote(100, 100)     // 100 ARCE, or slippage/unbacked
proof := route.Commit(now)
err = proof.Verify(1_000, 400)         // published commitment vs observed values
```

- Reserves and liabilities are ARCE base units. `Rate` is ARCE base units per
  100,000,000 base units of the converted asset, matching the ledger's route
  key.
- A quote is refused when it delivers less than the caller's `minARCE`
  (`slippage`) or asks for more than `reserves - liabilities` (`unbacked`).
  The route never mints ARCE: it can only promise ARCE it already holds.
- A route is disabled for new conversions whenever reserves are below
  liabilities, and it stays disabled until `Recapitalize` brings reserves back
  above the committed liabilities.
- `Commit` publishes the asset, rate, reserves, liabilities, time, and a
  digest. `Verify` recomputes the digest, requires the observed on-chain
  reserves and liabilities to equal the commitment (`proof` otherwise), and
  then requires coverage (`unbacked` otherwise). An auditor therefore checks
  both that the numbers are the published ones and that they balance.
- The digest is the first 16 bytes of
  `SHA-256("arne-reserve-v1" || 0 || asset || 0 || rate || 0 || reserves || 0 ||
  liabilities || 0 || at)`.

`shortcut:` this is a reserve accounting library. The live ledger's
`fee_swap` pool is still funded and checked directly, and no API publishes or
verifies a commitment yet.

ARCE is a utility asset for fees and staking. It is not a claim on any reserve
and has no protocol-level redemption path for fiat, commodities, or any other
asset. Nothing in the API or CLI redeems ARCE for an external asset.

## Staking rewards and slashing

`internal/staking` (mirrored by `python/arne/staking.py`) splits an epoch
budget across the active validator set:

```go
distribution, err := state.DistributeRewards(budget, treasuryBps)
```

- `treasuryBps` of the budget goes to the treasury. The rest is weighted by each
  active validator's bonded stake.
- Jailed, pending, unbonding, and unbonded validators earn nothing. A validator
  jailed for part of an epoch therefore earns nothing for that epoch, and its
  delegators earn nothing either.
- Each validator keeps its commission from its gross share. The rest is shared
  among its delegators by stake; the validator's own delegation is one of them,
  so it receives commission plus its self-delegation share.
- Rounding dust is added to the treasury. The distribution fails rather than
  report if the treasury plus every validator share does not equal the budget.
- With no eligible validator, the whole budget goes to the treasury.

`internal/slashing` splits a penalty by policy:

```go
split := slashing.SplitPenalty(slashed, slashing.Params{
    ReporterBps: 1000, ReporterCap: 500, BurnBps: 2000,
})
```

- The reporter receives `ReporterBps` of the slashed amount, capped at
  `ReporterCap` when the cap is non-zero.
- The burn receives `BurnBps` of the slashed amount. If the reporter and burn
  shares would exceed the slash, the burn is reduced.
- The treasury receives the remainder, including anything the reporter cap
  removed. The three parts always sum to the slashed amount and are recorded in
  the penalty result beside the evidence.

`spec/vectors/rewards.json` and `spec/vectors/slashsplit.json` are read by both
implementations. `shortcut:` both are accounting libraries. The node does not
distribute live rewards or move slashed stake, and CometBFT still holds a static
validator set.

## Governance and treasury

Specified and implemented as libraries but not wired into the live node:

- proposal deposits, stake-weighted voting, timelocks, upgrades;
- treasury budgets and outflows;
- tail emission and vesting.

No rewards accrue today, and the validator/treasury pools are not claimable.
Do not market yield, staking, or governance rights for this implementation.

## Risks

- Early, unaudited software: loss of funds from bugs is possible.
- Single-producer devnet: no liveness or finality guarantee beyond one process.
- Route mispricing can drain the fee-swap reserve.
- Frozen parameters: changing fees or the cap needs a coordinated new network.
- Regulatory treatment of ARCE is unresolved and jurisdiction-dependent.

This document is descriptive, not an offer, solicitation, or financial advice.

# Connectors

Interoperability adapters live with their implementations:

- `internal/connector/` — Go ISO 20022 (`pacs.008`/`pain.001`), ILP/Open
  Payments, EVM bridge, protocol negotiation, limits, and security checks.
- `python/arne/iso20022.py`, `ilp.py`, `evm_bridge.py`, `connector*.py` — the
  Python implementations.
- `spec/vectors/iso20022.json`, `ilp.json`, `evm_bridge.json`,
  `connector*.json` — shared conformance vectors.

Adapters are libraries today; there is no long-running connector runtime or
settlement worker yet, so connector metrics and live reconciliation remain
open. Keep new adapters in one of those locations and add vectors before
wiring a runtime. Payloads, field rules, and the wiring checklist are in
[`docs/connectors.md`](../docs/connectors.md), and `go test ./tests` runs every
sample published there.

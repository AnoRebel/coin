# Security, privacy, and compliance

## Status

This is an unaudited reference implementation. The ledger, signatures, encoding,
storage, and API have tests and cross-language vectors, but no external audit.
Do not use it to custody real value.

Several controls are implemented as libraries with tests but are not yet wired
into `arned`: slashing, dynamic validator staking and admission, light-client
verification, emergency controls, sanctions screening and settlement policy,
ILP and EVM connectors, social recovery, session keys, passkey verification, and
hardware signer transport. Treat them as building blocks, not as protections in
today's binary. The operator guide lists the same gaps.

These are live in `arned`: on-chain governance with treasury budgets and spends,
bonding and delegation for voting power, the shielded pool with its policy
checks, scoped auditor grants on workspace nodes, the ISO 20022 settlement
connector, consensus key rotation, and the remote file-based signer.

## Assets and trust boundaries

| Asset | Protection |
| --- | --- |
| User funds | Ed25519 signatures over a domain-separated envelope; exact nonce; network/chain binding; expiry; conservation check |
| Mnemonics and account keys | Never sent to the node; held by the client |
| Validator keys | CometBFT `priv_validator_key.json` under the node home, or in a separate `arned signer` process the node reaches over `--priv-validator-laddr`; `node_key.json` stays in the node home. A consensus key can be rotated on chain with signatures from both keys |
| API writes | Bearer keys with `read`/`write`/`admin` scopes, OIDC RS256 JWTs, or client certificates for admin; workspace roles |
| Node data | SHA-256 checksummed records; one synced Pebble batch for block and state; versioned schema |
| Mempool and block space | Per-block transaction and byte caps; 2 MiB request bodies; rate limits |
| Audit evidence | Scoped auditor grants and an append-only workspace log. The hash-chained audit log is a library and is not used by the node |
| Backups and snapshots | AES-256-GCM under an scrypt key; snapshot digest and state-root verification |
| Consensus | CometBFT BFT; the validator set is fixed at genesis and changes only by consensus key rotation, which keeps each validator's power; single producer on devnet |
| Telemetry | Opt-in Prometheus metrics with bounded labels; consortium defaults off |

Trust boundaries:

- The client signs; the node verifies deterministically.
- Storage is trusted to be intact. Checksums catch corruption, not an attacker
  with write access; a host compromise owns the node key and data.
- Validator key files are trusted. A remote signer moves the key out of the
  node process, but the signer reads a key file, and CometBFT does not
  authenticate the signer connection, so it must run over a Unix socket or a
  private link. There is no HSM or cloud KMS signer.
- The indexer and connectors are outside consensus. Losing them loses a read
  model or a bridge session, not the ledger.
- Telemetry leaves the process only through `/metrics` when enabled and through
  logs written to stderr.

## Cryptography

- Account signatures: Ed25519 (`ed25519-v1`), deterministic.
- Validator aggregation: BLS12-381 with proof of possession (`blst`), used by
  the staking and light-client libraries. Not wired into a live validator set.
- Post-quantum accounts: hybrid Ed25519 + ML-DSA-65 with both components
  required. Opt-in, and accepted only on networks that enable them.
- Hashes: SHA-256 for addresses, transaction hashes, state tree, audit chain,
  snapshot digest, and storage checksums. BLAKE3 is not used.
- Encoding: canonical deterministic CBOR with strict decoding (no floats, tags,
  indefinite lengths, duplicate keys, or non-shortest forms).
- Domain separation: signatures cover `dom`, network, chain, suite, purpose, and
  expiry, so a signature cannot be replayed across networks or purposes.
- Sealed memos, channel group secrets, and shielded note envelopes: HPKE with the
  X25519 + ML-KEM-768 hybrid KEM (X-Wing), HKDF-SHA-256, and ChaCha20-Poly1305.
  Sealing to an older 32-byte key uses X25519 alone. The ledger validates
  shape and size and cannot decrypt them.
- Randomness: keys use the OS CSPRNG. The ledger itself uses no randomness.
- Constant-time comparison and zeroization are not comprehensively audited.
  Go and Python `cryptography` primitives are the vetted implementations used.

## Post-quantum readiness

This network is **not quantum-safe**. A large enough quantum computer would break
the public-key algorithms it uses for accounts, consensus, and privacy. No such
computer is known to exist, but two risks differ in urgency:

- **Recorded now, decrypted later.** Encrypted data that is public or captured
  today can be opened once such a computer exists. Sealed memos, channel groups,
  and shielded notes now use a hybrid scheme against this, but only when sealed
  to a hybrid key. Anything sealed earlier, or to an older key, stays exposed.
- **Forged signatures.** This needs the computer to exist while the key is still
  in use, so it can be fixed by migrating in time.

| Area | Uses today | Post-quantum status |
| --- | --- | --- |
| Accounts and transactions | Ed25519, or opt-in hybrid Ed25519 + ML-DSA-65 | Ed25519 accounts are exposed: signatures could be forged and funds spent. Hybrid accounts resist this, on networks that enable them, but validators could still be impersonated (next row) |
| Consensus | CometBFT with Ed25519 validator keys | Exposed. BLS12-381 aggregation is a library and is not post-quantum either |
| Peer connections | CometBFT's secret connection (X25519, Ed25519) | Exposed, both key exchange and authentication |
| Sealed memos | HPKE with X25519 + ML-KEM-768 | Contents protected when sealed to a hybrid key. Version 1 memos and 32-byte keys use X25519 alone and are exposed forever, because the ciphertext is on chain |
| Channel groups | Epoch secrets sealed with the memo scheme, Ed25519 commits | Secrets protected once every member has a hybrid key; one member with an older key exposes the whole group. Commit signatures could be forged |
| Shielded pool | BLS12-381 commitments, range and nullifier proofs, memo-scheme note envelopes | Envelopes protected when sealed to a hybrid key. The proofs are not: an owner key could be recovered and its notes spent, and proofs could be forged to create value |
| Webhooks, attestations, passkeys, OIDC, client certificates | Ed25519, ES256, RS256, X.509 | Exposed to forgery |
| API over TLS | Go's TLS defaults | Key exchange is hybrid (`X25519MLKEM768`) when the client supports it over TLS 1.3. TLS 1.2 clients are still accepted without it, and certificates are classical. Behind a proxy, the proxy decides |
| API keys | Random bearer keys | Not affected if they are long and random |
| Backups | AES-256-GCM under an scrypt key | Acceptable; as strong as the passphrase |
| Hashes and state tree | SHA-256 | Acceptable |

Until the remaining work is done, do not hold real value. The hybrid scheme has
had no external audit, so do not rely on it alone for long-term secrets.

Remaining work, in order of priority:

1. Support hybrid accounts in the browser wallet and remote signer, then make
   them the default for new accounts before any network holds real value.
2. Plan hybrid validator authentication and peer key exchange, which depends on
   CometBFT, and require TLS 1.3 with a hybrid key exchange at node and proxy
   boundaries.
3. Replace the shielded pool's proofs, which need a different proof system.

## Threat model by component

Each row names the package that owns the control. `tests/threatmodel_test.go`
fails when a new top-level package under `internal/` is not named here, so adding
a component requires a threat-model update in the same change.

| Component | Threats | Mitigation | Residual risk |
| --- | --- | --- | --- |
| `internal/ledger` | Double spend, inflation, replay, refund fraud, partial application | Nonce and expiry checks, journaled atomic apply, conservation after every transaction and block, refund caps and no refund-of-refund, `LIMIT_EXCEEDED` before balances move | Account balances and transfer amounts are public, and only the shielded pool hides them |
| `internal/protocol` | Envelope malleability, cross-network replay, parser confusion, memory exhaustion | Closed envelope maps, exactly one signature, deterministic CBOR with bounded preallocation, strict unknown-field rejection, domain separation | Wire-format changes need coordinated releases |
| `internal/crypto` | Signature forgery, suite downgrade, partial hybrid signatures, secret leakage | Ed25519, BLS proof of possession, suite status, hybrid `ErrPartial`, `redact.Secret` with constant-time equality | Unaudited; the shared Rust core is not wired |
| `internal/safemath` | 64-bit overflow in consensus arithmetic | Checked multiply-divide, 128-bit product comparison, and checked add on `math/bits` | None; callers must handle the overflow flag |
| `internal/smt` | Forged inclusion or absence proofs, root mismatch | SHA-256 sparse Merkle proofs verified against the committed root; a proof of absence opens the other key's leaf it ends at | Leaf padding costs O(256 − depth); no pruning proof |
| `internal/storage` | Corruption, torn commits, schema downgrade | Checksums, one synced batch for block and state, schema version refusal | Data at rest is not encrypted by the node |
| `internal/node` | Mempool flooding, halt, invalid block application | Caps, duplicate rejection, signature and replay checks, halt on conservation failure, optional pruning | In-memory receipt and block maps |
| `internal/consensus` | Equivocation, censorship, stalled chain, app divergence | CometBFT BFT finality above two-thirds power; ABCI 2.0 deterministic execution | Static validator set; devnet is a single producer |
| `internal/p2p` | Eclipse, sybil, flooding, MITM, address poisoning | CometBFT's authenticated connections and network ID check, consortium allowlist enforced on every connection with PEX disabled, connectivity reporting | The version handshake, peer scoring, and bans are a library the node does not use; no NAT traversal or relay circuits |
| `internal/profile` | Cross-network join, genesis substitution, seed poisoning | Identity, class, chain, and genesis pin checked before start; strict JSON; seed syntax and duplicate checks | `params` is informational; profile file integrity is the operator's responsibility |
| `internal/timesync` | Clock drift, forged or replayed time responses, signing after unsafe skew | Validated SNTP exchange, warning and unsafe thresholds, signer gate that refuses votes, proposals, and bytes | Trusts the configured NTP source; a degraded source keeps signing on the last measured skew |
| `internal/staking` | Stake grinding, power concentration, unbonding slash evasion | Proof of possession, epoch-boundary power, `max_power_bps`, unbonding remains slashable | Library only; validator set is still static |
| `internal/slashing` | Forged or stale double-sign evidence, under-reporting | Window and duplicate checks, signed evidence, jail height, reporter share | Library only; no live evidence feed |
| `internal/lightclient` | Forged certificates, long-range attacks, outdated sets | BLS certificate above two-thirds trusted power, next-set height linkage, SMT validator set | Library only; no live proof service |
| `internal/admission` | Unauthorized validators, consortium capture | Public admission always allowed; consortium approval threshold; feeds `staking.SetAdmission` | Library only; static genesis set |
| `internal/statesync` | Forged snapshots, truncated state | Chunk verification, state root and ordering checks, digest | Verify-only; no serving path |
| `internal/api` | Authz bypass, CORS abuse, brute force, body exhaustion, replay | Scopes, OIDC RS256, admin mTLS, secure-default validation, per-credential rate limits, 2 MiB cap, capped batches and event streams, idempotency with a per-caller share, templated metric labels | Reads are public by design; idempotency caches are in-process unless a shared Valkey cache is configured |
| `internal/grpcapi` | A second API surface that bypasses REST checks, unbounded streams, schema drift dropping fields, spoofed caller address | Every RPC runs the REST handler in-process (same auth, roles, rate limits, idempotency, body cap); the caller's real peer address and TLS state are passed through; replies decode strictly into the generated proto; a parity test calls every RPC both ways; streams end with the client's context | The Python gRPC listener has no TLS of its own and forwards over loopback with a per-process secret; keep it on loopback or behind a TLS proxy |
| `internal/hostcheck` | A website reaching a local node, its RPC or the connector's metrics, by pointing its own name there or through a WebSocket | Unknown host names get 403: only IP addresses, `localhost`, listed origins and the `--rpc` host pass; the RPC and metrics also refuse other websites' origins | A listed name is trusted, so list only names you control; Safari may look `*.localhost` up in DNS, so whoever runs the DNS server could use such a name there; a port published to a network is open to it, so set an API key there; an API with credentials skips the check; a blind cross-site `GET` can still submit an already signed transaction to the RPC |
| `internal/idem` | Cross-instance replay, cache outage, key collision | Valkey `SET NX PX` claims, 24-hour outcomes, credential-scoped keys, fail-closed on an unreachable cache | Not durable; ledger nonces and intents still prevent duplicate execution |
| `internal/workspace` | Privilege escalation, membership tampering | Roles, owner-only membership changes, atomic saves, audit records | Audit file is process-written; no external append-only store |
| `internal/audit` | Tampering, reordering, truncation | Hash chain over sequence, predecessor, time, actor, action, target, result, and detail; `Open` verifies | Unsigned; truncation is detectable only against a published head |
| `internal/compliance` | Sanctions evasion, policy bypass, privacy leakage, over-retention | Fail-closed provider errors, holds instead of freezes, jurisdiction versions by height, scoped disclosure, retention classes and legal holds | Auditor grants and shielded-transfer policy are wired; screening, monitoring, and retention are libraries |
| `internal/connector` | Bridge replay, asset mismatch, limit bypass, settlement divergence | Capability handshake, asset maps, per-asset limits saved before signing, a payment journal that resends the same signed transaction instead of paying again, strict message parsing, one connector per state file, reconciliation, relayer never holds keys | ISO 20022 settlement only through a polled inbox; no live ILP or EVM settlement |
| `internal/memo` | Memo disclosure, recipient confusion | Opt-in hybrid sealed memos (HPKE, X25519 + ML-KEM-768), 256-byte cap, `memo`/`memo_enc` exclusivity | Metadata stays public; recipients must protect their memo keys; older 32-byte keys are accepted and are not post-quantum; the sender is not authenticated by the envelope |
| `internal/shielded` | Amount/asset disclosure, double spend, forged spend, viewing-key misuse | Algebraic Pedersen note commitments over BLS12-381 G1, a published binding scalar tying each note to its value commitment, Borromean range proofs (circuit 3) with canonical scalars, prime-order subgroup checks on every point, and frozen version 2 vectors, deterministic nullifiers with a Chaum-Pedersen DLEQ proof of the owner key, nullifier and spent-note sets in the SMT, separate incoming/full/auditor keys, version-bound range and nullifier challenges, on-chain circuit commitments that refuse uncommitted proof versions and are only added by genesis or a `suite_change` proposal, and versioned per-asset policy predicates backed by issuer attestations bound to network, asset, policy, and signer | The range proof is linear in size (about 7.4 KiB per output; Bulletproofs need an audit first); inputs are named by commitment, so the anonymity set is only the pool itself; policy predicates are signed attestations rather than zero-knowledge membership proofs, so an issuer sees who it attests for; no third-party audit |
| `internal/mls` | Removed-member access, forged or replayed commits, epoch rollback | Per-epoch secret rotated with fresh randomness, Ed25519 commit over the whole transition, signer checked against the current member list, stale-epoch refusal, epoch-tagged AEAD, keys and epoch secrets kept on member machines | No TreeKEM/HPKE, so it is not RFC 9420 on the wire; group documents are one local file per channel, not replicated |
| `internal/channel` | Message replay, ordering confusion, oversized payloads | Stable message IDs, per-channel sequence, conflict detection, 64 KiB ciphertext cap, one durable local file per channel | No replication and no end-to-end encryption; delivery hints are best effort |
| `internal/paymenturi` | Phishing, lookalike links, overflow | Strict field parsing, markup rejected or rendered inert, preview before `--yes` | Wallet-layer conflict checks are the caller's job |
| `internal/preview` | Silent amount or recipient changes | Human-readable preview, lookalike detection, explicit confirmation | Terminal output may be spoofed by a compromised host |
| `internal/recovery` | Guardian collusion, premature recovery, replay | Two guardians minimum, threshold, delay, unique keys, domain-separated approvals, cancellable requests | In memory; not wired to account keys |
| `internal/session` | Stolen session key, scope escape, overspending | Purpose scopes, asset allowlists, cumulative limits, expiry, watch-only accounts | In memory; not wired to the ledger |
| `internal/passkey` | Phishing, replay, cloned authenticators, wrong origin | WebAuthn challenge binding, single-use challenge records, origin and RPID checks, UV policy, counter advance, Ed25519/ES256 | No attestation/COSE parsing; no browser bridge; single-use records are in memory and per process |
| `internal/signer` | Malicious signing payloads, suite confusion, blind signing | Display-safe details, canonical payload prefix, suite check, signature verification, hardware confirmation | No hardware transport; software signer holds a seed |
| `internal/economics` | Inflation, unbacked tail emission, early vesting unlock | Supply cap, tail rate and purpose checks, linear vesting after cliff, completion event | Library only; no live parameter governance |
| `internal/governance` | Proposal capture, double voting, vote blocking, state growth, invariant override | Proposal kinds and lifecycle, attributed voting, size limits and pruning, voter cap, constitutional changes, timelocks, on-chain deposits and execution | Turnout and stake concentration decide outcomes; the emergency committee is a library |
| `internal/governance` treasury | Budget abuse, overspend, misreporting | Category limits, balance checks, purpose and recipient, reconciling reports | Spends run only through executed proposals; reports are a library |
| `internal/governance` emergency | Unilateral pause, veto abuse, stale emergency state | Two signers minimum, threshold, distinct signers, auto-expiry, ratify or revoke audit trail | Library only; no operator UI |
| `internal/indexer` | Reorg divergence, database exposure | Reorg-safe schema keyed by height and hash, optional service only | Stores headers and transaction positions, not full state |
| `internal/metrics` | Re-identification, cardinality abuse, memo leakage | Bounded method/route/status labels, route templates only, no query strings, consortium opt-out | Connector metrics are not emitted yet |
| `internal/logging` | Secret leakage, correlation gaps, unbounded retention | JSON records, `X-Request-ID`, runtime level control, credential-key redaction including shielded note plaintext, viewing, spending, nullifier, incoming, and auditor keys | Retention is delegated to the log collector; error-message scrubbing is key-based |
| `internal/telemetry` | Header injection, forged trace IDs, identifier leakage, exporter exposure | OpenTelemetry W3C `traceparent` extraction (malformed values dropped, never logged), route templates only, span attributes limited to method, route template, status, ABCI call/height/tx count, and storage operation name | `tracestate` is not propagated; OTLP export is opt-in and the collector must terminate TLS and authenticate |
| `internal/backup` | Backup theft, tampering, partial restore | scrypt-derived key, AES-256-GCM chunks, authenticated end marker, path-safe atomic restore | Backup media must be stored offline; no HSM |
| `internal/snapshot` | Forged or partial snapshots, wrong fork | Gzipped `arne-snapshot/1`, digest over all fields, state root and `tx_root` verification, atomic restore | Snapshots are unencrypted; stop the node first |
| `internal/wasm` | Nondeterministic gas, runaway execution, memory exhaustion | Pinned Wasmtime 50, deterministic engine settings, per-call fuel and resource limits, fresh store per call, no threads/GC/exceptions/component model, shared gas vectors with the Python runtime | No contract state, ABI, or deployment layer yet; optional build tag keeps it out of the base node |
| `internal/contracts` | Unauthorized upgrades, frozen-contract execution, ABI confusion, partial state writes, reentrancy, call-depth or state exhaustion, spoofed or undeclared events | Code hashes over the wasm, deterministic addresses, versioned ABIs checked before execution, upgrade authority and immutability rules, storage-migration notes, a sandbox that commits only when the whole call tree succeeds, depth 8, a reentrancy guard on mutating entrypoints, a 1 MiB state cap, event names checked against the ABI before commit, and receipts that record the emitting contract; shared lifecycle and event vectors with Python | Library only; receipts and indexes are in memory and there are no ledger transactions, REST routes, or CLI yet; wasm modules cannot import host functions, and state is one blob per contract |
| `internal/attest` | Forged build attestations, wrong source, artifact substitution | Ed25519 over a fixed domain-separated manifest, source and artifact digests checked independently, every mismatch reported with a stable reason | Verifier does not run the build or enforce a toolchain; no transparency log |
| `internal/templates` | Parameter tampering, unauthorized release or refund, replay of one-shot actions, locked funds escaping | Immutable typed parameters with a per-kind allowed subset, identifier hashed over the canonical parameters, actor and height rules per action, period and count caps, duplicate-approval rejection, locked principal held under the template identifier, and an independent reference lifecycle plus Python differential parity | Library only; no ledger transaction, REST route, CLI, or event index, so settlement is not enforced on chain yet |
| `internal/sbom` | Incomplete or forged dependency inventory | SPDX 2.3 document generated from the Go module graph, deterministic timestamp, checksummed with release artifacts | Covers Go modules only, not OS packages; release signing itself depends on GitHub OIDC |
| `internal/multinode` | Split brain, peer isolation | Shared genesis, mutual peers, CometBFT consensus | Fixed validator homes; no dynamic membership |
| `internal/webhook` | Delivery replay, forged events, queue loss | Ed25519 over timestamp and body, delivery IDs, skew window, bounded queue and retries | Receiver must verify and deduplicate; queue is in memory |

## Threats not addressed (yet)

- No external audit, bug bounty, or incident-response exercise has been
  completed.
- No MLS (RFC 9420) messaging. Channel groups rotate an epoch secret and keep
  member keys and epoch secrets in member-owned files, so the node cannot read
  group messages; the wire format is ARNE-specific, group documents and the
  channel log are local files on one node with no replication, and the
  workspace chat page still uses a shared passphrase. Sealed memos hide memo
  text only.
- No confidential amounts on the public account path: only the shielded pool
  hides value, and WASM contracts are a library without ledger transactions.
- ISO 20022 settlement works from a file inbox only, with no bank transport.
  ILP/Open Payments and EVM settlement are libraries.
- Validator membership is static. Bonding and delegation give governance voting
  power but do not change the validator set; slashing and light-client proofs
  are not wired.
- MEV and ordering manipulation are unaddressed: deterministic ordering exists,
  but there is no fair ordering or encrypted mempool.
- DoS at internet scale: rate limits, body caps, and stream limits exist, but
  there is no proof of work or scrubbing tier. Admitted transactions pay their
  fee even when they fail, so failing transactions are not free spam in a block.
  Each shielded output costs 100 base fees, because verifying it is far more work than
  an ordinary payment: between 0.1 and 0.3 seconds of processor time on our laptop, in Go
  or in Python with the Rust core, and eight to nine in Python without it. A transaction refused at the mempool
  pays nothing even though its proofs were checked, so a validator limits that work. It
  first checks expiry, nonce, funds, and unspent notes, which is cheap. It then checks
  the proofs of at most two transactions from peers at a time and refuses others as busy
  instead of queueing them. After a refusal the signer waits a minute, and twice as
  long after each further one, up to 64 minutes. An account can have one shielded
  transaction pending, which must use its next nonce, and a node keeps at most 64
  pending ones in all. They cannot crowd out ordinary payments, and they get only the
  cheap checks after each block.
  Someone with very many funded accounts can still keep the two checks busy, or hold the
  64 places by paying their fees, which delays private transfers. The longer waits mean
  they need far more accounts than before. Tests with separate machines under load are
  still missing, so do not open a network with shielded transfers to untrusted peers or
  submitters yet.
  A Python validator runs the proof check in its Go process, then verifies valid proofs
  again itself while consensus waits. A block holds at most 16 shielded outputs and 128
  shielded inputs, which bounds the checking but also the throughput of private
  transfers. A full block that a Python validator has not seen takes it a few seconds of
  processor time with the Rust core, which the platform packages and the container
  image include, and over two minutes without it. Prefer Go validators there.
- Key compromise: no HSM or cloud KMS signer, and key rotation is a manual
  command. `arned signer` moves a consensus key to another process but still
  reads it from a file. Social recovery and passkeys are libraries, not account
  protections.
- Side channels in the Python implementation are not audited for constant time.
- Host, hypervisor, and supply-chain compromise are out of scope. Releases ship
  signed checksums, but no independent party has reproduced or verified one.

## Privacy

- On-chain data is public and permanent: addresses, amounts, asset IDs, memos,
  escrow parties, and timestamps.
- Plaintext memos are public. `memo_enc` encrypts memo text to a recipient memo
  key, but sender, recipient, asset, amount, and time stay visible.
- Payment URIs are untrusted input. They are parsed strictly, displayed before
  signing, and rendered inert with a warning on markup. A URI never overrides an
  explicit amount, recipient, or network; conflicts are refused.
- Intent links are resolved against the API's declared network before signing;
  recipient, asset, and amount must match the stored intent. The ledger repeats
  those checks atomically.
- Transaction-submit idempotency hashes the exact signed bytes and scopes the
  key by credential, network, and signer. Retention is 24 hours. The cache is
  process-local unless `--valkey-url` shares it; a shared cache that cannot
  answer fails closed. Reconcile after restart or expiry before re-signing.
- Webhook deliveries are signed with Ed25519 over the timestamp and body.
  Receivers must verify `X-Arne-Signature`, reject timestamps outside five
  minutes, and deduplicate `X-Arne-Delivery`.
- The node does not require KYC and stores no PII. Keep PII off-chain; store only
  commitments or verifiable credentials.
- Telemetry: `/metrics` is opt-in and off by default for consortium networks.
  Labels are method, route template, and status; no addresses, memos, query
  strings, or participant identifiers. Logs are JSON on stderr and redact
  credential keys, including shielded note plaintext and viewing, spending,
  nullifier, incoming, and auditor keys; retention belongs to the log collector.
- Confidential transfers keep their metadata minimal: a `shielded_transfer`
  carries the asset and output counts that admission and reserve accounting
  require, but never the hidden amount. The API returns the receipt and note
  records, both of which hold ciphertexts and commitments rather than plaintext.
  `shield` and `unshield` are the public boundary with the transparent ledger,
  so their amounts and addresses are intentionally visible.
- Reverse proxies and hosting providers may log IPs. Configure retention and
  access accordingly.

## Compliance

The design targets FATF Travel Rule/IVMS101, EU MiCA, and ISO 20022 profiles.
The policy, profile, sanctions, retention, travel-rule, verifiable-credential,
and disclosure libraries exist and are tested, but they are not wired into
settlement:

- jurisdiction policies activate by height but are not consulted by `arned`;
- sanctions providers are provider-agnostic and fail closed, with no provider
  configured;
- auditor grants limit which payment records an auditor can read on a workspace
  node; disclosure records for sealed memos and shielded-note audit ciphertexts
  have no HTTP workflow;
- the ISO 20022 connector does not screen parties, and there is no ILP or EVM
  connector runtime.

Nothing here is legal advice. Operators are responsible for licensing, KYC/AML,
sanctions, tax, and consumer-protection obligations in their jurisdiction.

## Secure deployment checklist

- [ ] Node bound to localhost, behind a TLS proxy, or serving TLS itself with
      `--tls-cert`/`--tls-key`.
- [ ] `--api-key` set; keys are long, random, and rotated. Writes use `write`,
      block production uses a separate `admin` key or mTLS.
- [ ] OIDC uses `--oidc-issuer`, `--oidc-audience`, and `--oidc-jwks`; the JWKS
      file is `0600` and rotated with the issuer.
- [ ] `--tls-client-ca` points at the intended CA, not a broad public bundle;
      mTLS grants admin to every certificate that CA issues.
- [ ] Rate limits are per credential (`--rate-limit`), not only per address.
- [ ] `--allow-origin` restricted; wildcard and non-loopback HTTP origins fail
      startup.
- [ ] Data directory permissions restricted to the node user.
- [ ] Backups encrypted; restore tested; validator keys backed up separately.
- [ ] Logs do not contain mnemonics, API keys, or raw transactions with memos;
      ship stderr to a collector with retention.
- [ ] `/metrics` disabled on consortium networks unless the members agreed.
- [ ] `/debug/pprof` off outside an active diagnosis; it is admin-only when on.
- [ ] Devnet faucet disabled on any non-devnet network.
- [ ] Monitoring alerts on halt, stalled height, mempool growth, and 5xx rate.

## Release review

Every release that changes a trust boundary, adds a component, or changes a
cryptographic suite must:

1. update this threat model and the affected rows;
2. add the new top-level package under `internal/` here — the
   `tests/threatmodel_test.go` check fails otherwise;
3. state whether the control is wired into `arned` or remains a library;
4. record residual risk and any new operator checklist item;
5. re-run the full Go and Python suites, conformance vectors, and pre-commit.

An external audit, an independently verified release, and an incident-response
exercise remain release blockers for mainnet.

## Disclosure

See [SECURITY.md](https://github.com/AnoRebel/coin/blob/main/SECURITY.md). Report privately; do not open a public issue.

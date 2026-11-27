# Launch checklist

Nothing here holds real value until every item below is checked with evidence
and every role has a named owner. `make launch-check` reads this file and
lists what is still open. Releases from `v1.0.0` on refuse to publish until
the checklist is complete; earlier releases are previews and are not blocked.

How to use it:

- Fill in the owner table first. An item belongs to a role, so a person can
  hold several roles, but a role with no owner blocks launch.
- Check an item only with evidence: a link to a report, a CI run, a dashboard,
  or a dated note in `docs/launch/`. Write it after `Evidence:` on the same
  item. A checked item without evidence fails the check.
- Items marked *(automated)* have a command that produces the evidence.

## Owners and channels

| Role | Responsibility | Owner | Contact |
| --- | --- | --- | --- |
| Release owner | Decides go or no-go, runs the release, owns this checklist | TBD | TBD |
| Security contact | Receives vulnerability reports, runs disclosure and the bug bounty | TBD | security@anorebel.net |
| Protocol lead | Signs off consensus, ledger, and cryptography changes | TBD | TBD |
| Network operations | Validators, monitoring, backups, upgrades | TBD | TBD |
| On-call primary | First responder for pages | TBD | TBD |
| On-call secondary | Escalation when the primary does not acknowledge in 15 minutes | TBD | TBD |
| Support lead | User and integrator questions, status page updates | TBD | TBD |
| Compliance lead | Jurisdiction profiles, Travel Rule counterparties, audit grants | TBD | TBD |

| Channel | Purpose | Address |
| --- | --- | --- |
| Security reports | Private vulnerability reports (also in `SECURITY.md`) | security@anorebel.net |
| Incident room | Live coordination during an incident | TBD |
| Status page | Public incident and maintenance notices | TBD |
| Support | User and integrator help | TBD |
| Paging | Alertmanager receiver that pages on-call | TBD |

## Release gates

- [ ] **R1** *(automated)* Owner: Release owner. Every CI job passes on the release commit: Go, Python, conformance, drift, compatibility, Compose, Helm, mixed testnet, key rotation, and the images build. `gh run list --commit <sha>` Evidence:
- [ ] **R2** *(automated)* Owner: Release owner. The `python` branch carries the release commit and `scripts/python_branch.py check` passes. Evidence:
- [ ] **R3** *(automated)* Owner: Release owner. `scripts/bump_version.sh` set the version, `scripts/release.sh <tag> dist --check` reproduces the checksums, and `docs/compatibility.md` lists the release. Evidence:
- [ ] **R4** Owner: Release owner. The compatibility matrix lists which earlier releases interoperate with this one, and each listed pair was run together on a test network. Evidence:
- [ ] **R5** Owner: Release owner. The `coin` and `coin-python` images and the `charts/arne` chart are public on GHCR, and `cosign verify` and `gh attestation verify` pass for the release images. Evidence:
- [ ] **R6** Owner: Release owner. The full test suite results, including load and chaos runs, are published with the release (task 19.1). Evidence:

## Security

- [ ] **S1** Owner: Security contact. An independent audit covered the ledger, consensus integration, storage, the shielded pool including threshold proofs, consensus key rotation and the remote signer, the Rust crypto core, and the API. All critical and high findings are fixed and retested (task 19.3). Evidence:
- [ ] **S2** Owner: Security contact. `SECURITY.md` names a monitored address that is not a placeholder, and a test report sent to it was acknowledged within the published window. Evidence:
- [ ] **S3** Owner: Security contact. A bug bounty is live with published scope and rewards. Evidence:
- [ ] **S4** Owner: Security contact. Repository secret scanning, push protection, and dependency alerts are on (`gh secure` once the repository is public). Evidence:
- [ ] **S5** Owner: Protocol lead. Every validator signs through `arned signer` with the key off the node host, or through an HSM-backed signer, and each operator has rotated a key once on the test network. Evidence:
- [ ] **S6** Owner: Security contact. The threat model in `docs/security.md` was reviewed against the release and every residual risk is accepted by name. Evidence:

## Network

- [ ] **N1** Owner: Network operations. A public multi-host testnet ran for at least 30 days with Go and Python validators. It met the finality SLO and survived a validator restart, a node resync from scratch, and a coordinated upgrade (task 19.2). Evidence:
- [ ] **N2** Owner: Network operations. A consortium reference network ran with allowlisted validators and private peers. Evidence:
- [ ] **N3** Owner: Network operations. Validators are spread across at least three hosting providers and two regions, and no operator holds a third of the voting power. Evidence:
- [ ] **N4** Owner: Protocol lead. A storage schema migration and a protocol upgrade were each rehearsed end to end on the testnet, including rollback. Evidence:

## Genesis

- [ ] **G1** *(automated)* Owner: Protocol lead. `arned genesis review <genesis.json> --vesting <schedules.json>` passes, and its report is published with the genesis file and its SHA-256 (task 19.5). Evidence:
- [ ] **G2** Owner: Release owner. Allocations, vesting schedules, and network parameters were published for public review at least 14 days before genesis, and the comments were answered. Evidence:
- [ ] **G3** Owner: Protocol lead. Every genesis validator confirmed its consensus public key and that its key is held by a signer, not in the node home. Evidence:
- [ ] **G4** Owner: Compliance lead. The jurisdiction profile and any Travel Rule counterparties for launch are configured and reviewed. Evidence:

## Operations

- [ ] **O1** Owner: Network operations. Prometheus scrapes every node and the alerts in `deploy/monitoring/prometheus/alerts.yml` route to the paging receiver. A test alert paged the on-call primary. Evidence:
- [ ] **O2** Owner: Network operations. The dashboard in `deploy/monitoring/grafana` and the SLOs in `deploy/monitoring/slo.md` are live, with a named owner for the monthly report. Evidence:
- [ ] **O3** Owner: Network operations. A disaster-recovery exercise restored a validator and an API node from encrypted backups on fresh hosts. Recovery point and recovery time were measured against targets, and the runbook was updated (task 19.4). Evidence:
- [ ] **O4** Owner: Security contact. A key-compromise tabletop covered a leaked consensus key (rotation), a leaked API key, and a leaked operator mnemonic, and the runbook was updated (task 19.4). Evidence:
- [ ] **O5** Owner: On-call primary. The escalation path was tested: a page unacknowledged for 15 minutes reached the secondary. Evidence:
- [ ] **O6** Owner: Support lead. The status page and support channel are live and linked from the docs site. Evidence:
- [ ] **O7** Owner: Release owner. The incident-response section of the operator guide names the incident room and the decision maker for halting or upgrading the network. Evidence:

## Documentation and legal

- [ ] **D1** Owner: Release owner. The docs site serves this release's documentation, and the README and guides no longer say the software is unaudited or unsuitable for real value, or say why it still is. Evidence:
- [ ] **D2** Owner: Compliance lead. Legal review covered the token, the jurisdictions served, and the user terms, and the disclaimers in `docs/security.md` and `docs/tokenomics.md` match its outcome. Evidence:

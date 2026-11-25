# ARNE monitoring assets

Prometheus rules, a Grafana dashboard, and the SLO definitions for an ARNE node.
Everything is opt-in: no file here is loaded by the node itself.

## Scrape

`/metrics` is served by the API listener (`--listen`, default
`127.0.0.1:8080`) and is off in consortium mode unless `--telemetry on` is set.

```yaml
scrape_configs:
  - job_name: arne
    scheme: https # http for a local devnet
    metrics_path: /metrics
    static_configs:
      - targets: ["node.example.net:8080"]

  # Optional: blackbox exporter for /v1/health and TLS certificate expiry.
  - job_name: arne-health
    metrics_path: /probe
    params:
      module: [http_2xx]
    static_configs:
      - targets: ["https://node.example.net:8080/v1/health"]
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: blackbox-exporter:9115
```

## Load

- Rules: load `prometheus/alerts.yml` with `rule_files`, or wrap it in a
  Prometheus Operator `PrometheusRule` with `spec.groups` set to this file's
  `groups`.
- Dashboard: import `grafana/arne-node.json` and pick the Prometheus data
  source when prompted.
- SLOs and error budgets: `slo.md`.

Every alert carries `severity` and a `runbook_url` pointing at the operator
guide. The rules are checked by `tests/monitoring_test.go`.

Clock-skew series (`arne_clock_skew_seconds`, `arne_clock_sync_degraded`,
`arne_clock_warn_seconds`, `arne_clock_unsafe_seconds`) appear only when the
node is started with `--time-source`. CometBFT's own `cometbft_*` series
(peers, gossip volumes, block parts, mempool, validator participation) are
merged into the node's `/metrics`; scrape that one endpoint. Connector series
come from `arned connector run` on its own `--metrics-listen` address, so add a
second target labelled with the connector name. Key-rotation series are absent
until that runtime adapter exists; do not add alerts that depend on them.

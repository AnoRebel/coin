# ARNE SLOs

Targets are proposals until a production deployment has 30 days of data.
Measure them from the dashboard and rules in this directory. All windows are
rolling unless stated otherwise.

| SLO | Target | Measurement |
| --- | --- | --- |
| API availability | 99.9% monthly | `1 - sum(rate(arne_api_requests_total{job="arne",status=~"5.."}[30d])) / sum(rate(arne_api_requests_total{job="arne"}[30d]))` |
| API latency | p95 < 300 ms | `histogram_quantile(0.95, sum(rate(arne_api_request_duration_seconds_bucket{job="arne"}[10m])) by (le))` |
| Chain liveness | height increases within 60 s, 99.9% | `max_over_time((time() - arne_consensus_last_block_time_seconds{job="arne"})[5m:1m]) < 60` |
| Finality lag | p99 < 30 s | `time() - arne_consensus_last_block_time_seconds{job="arne"}` sampled per block |
| Scrape coverage | 100% of nodes | `count(up{job="arne"} == 1) / count(up{job="arne"})` |

## Error budgets

| SLO | Monthly budget |
| --- | --- |
| API availability 99.9% | 43m 12s of failed requests |
| API latency p95 300 ms | 43m 12s above threshold |
| Chain liveness 99.9% | 43m 12s of stalled height |

Exhausting a budget requires a reliability review before further feature work
on the affected component. Record the review and the remediation in the
incident notes. Latency, liveness, and certificate alerts page on-call; the
mempool and peer alerts are tickets unless they coincide with a primary alert.

## Reporting

Generate a monthly report from the expressions above and attach the dashboard
snapshot. Compare the target, the actual value, and the remaining error budget.
A missing series is a failure of scrape coverage, not a passing SLO.

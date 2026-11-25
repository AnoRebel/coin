package tests

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// knownArneMetrics is the scrape surface the node actually registers. An alert
// or panel that names anything else is a typo, not a future metric.
var knownArneMetrics = map[string]bool{
	"arne_consensus_height":                          true,
	"arne_consensus_last_block_time_seconds":         true,
	"arne_mempool_transactions":                      true,
	"arne_mempool_rejected_total":                    true,
	"arne_p2p_peers":                                 true,
	"arne_storage_retained_blocks":                   true,
	"arne_storage_operation_duration_seconds":        true,
	"arne_storage_operation_duration_seconds_bucket": true,
	"arne_api_requests_total":                        true,
	"arne_api_request_duration_seconds":              true,
	"arne_api_request_duration_seconds_bucket":       true,
	"arne_clock_skew_seconds":                        true,
	"arne_clock_sync_degraded":                       true,
	"arne_clock_warn_seconds":                        true,
	"arne_clock_unsafe_seconds":                      true,
	// Served by `arned connector run` on its own listen address.
	"arne_connector_settlements_total":           true,
	"arne_connector_settlement_duration_seconds": true,
	"arne_connector_exposure_base_units":         true,
}

var arneMetric = regexp.MustCompile(`arne_[a-z0-9_]+`)

func checkMetrics(t *testing.T, where, expr string) {
	t.Helper()
	for _, name := range arneMetric.FindAllString(expr, -1) {
		// A PromQL suffix such as _bucket or _count is part of the base metric.
		name = strings.TrimSuffix(strings.TrimSuffix(name, "_bucket"), "_count")
		if !knownArneMetrics[name] {
			t.Fatalf("%s references unknown metric %q in %q", where, name, expr)
		}
	}
}

func TestAlertRulesHaveSeverityRunbookAndKnownMetrics(t *testing.T) {
	raw, err := os.ReadFile("../deploy/monitoring/prometheus/alerts.yml")
	if err != nil {
		t.Fatal(err)
	}
	var rules struct {
		Groups []struct {
			Name  string `yaml:"name"`
			Rules []struct {
				Alert       string            `yaml:"alert"`
				Expr        string            `yaml:"expr"`
				For         string            `yaml:"for"`
				Labels      map[string]string `yaml:"labels"`
				Annotations map[string]string `yaml:"annotations"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &rules); err != nil {
		t.Fatalf("alerts.yml: %v", err)
	}
	if len(rules.Groups) == 0 {
		t.Fatal("alerts.yml has no groups")
	}
	required := map[string]bool{
		"ArneNodeDown":            false,
		"ArneChainStalled":        false,
		"ArneFinalityLag":         false,
		"ArneHealthProbeFailing":  false,
		"ArneTLSCertExpiringSoon": false,
		"ArneTLSCertExpired":      false,
	}
	for _, group := range rules.Groups {
		for _, rule := range group.Rules {
			if rule.Alert == "" || rule.Expr == "" || rule.For == "" {
				t.Fatalf("rule in %q is missing alert, expr, or for", group.Name)
			}
			switch rule.Labels["severity"] {
			case "warning", "critical":
			default:
				t.Fatalf("%s severity %q is not warning or critical", rule.Alert, rule.Labels["severity"])
			}
			if !strings.HasPrefix(rule.Annotations["runbook_url"], "https://coin.anorebel.net/operator-guide#") {
				t.Fatalf("%s runbook_url %q is missing", rule.Alert, rule.Annotations["runbook_url"])
			}
			checkMetrics(t, rule.Alert, rule.Expr)
			if _, ok := required[rule.Alert]; ok {
				required[rule.Alert] = true
			}
		}
	}
	for name, seen := range required {
		if !seen {
			t.Fatalf("required alert %s is missing", name)
		}
	}
}

func TestDashboardParsesAndUsesOnlyKnownArneMetrics(t *testing.T) {
	raw, err := os.ReadFile("../deploy/monitoring/grafana/arne-node.json")
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		Title  string `json:"title"`
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(raw, &dashboard); err != nil {
		t.Fatalf("dashboard: %v", err)
	}
	if dashboard.Title == "" {
		t.Fatal("dashboard has no title")
	}
	if len(dashboard.Panels) < 10 {
		t.Fatalf("dashboard has %d panels, want the golden-signal set", len(dashboard.Panels))
	}
	for _, panel := range dashboard.Panels {
		if len(panel.Targets) == 0 {
			t.Fatalf("panel %q has no targets", panel.Title)
		}
		for _, target := range panel.Targets {
			checkMetrics(t, panel.Title, target.Expr)
		}
	}
}

func TestSLOsNameErrorBudgetAndFinalityMetric(t *testing.T) {
	raw, err := os.ReadFile("../deploy/monitoring/slo.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, want := range []string{"Error budget", "arne_api_requests_total", "arne_consensus_last_block_time_seconds"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("slo.md missing %q", want)
		}
	}
}

func TestRunbookAnchorsExistInOperatorGuide(t *testing.T) {
	raw, err := os.ReadFile("../docs/operator-guide.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := string(raw)
	for _, heading := range []string{"## Health and monitoring", "## Incident response"} {
		if !strings.Contains(guide, heading) {
			t.Fatalf("operator guide missing runbook heading %q", heading)
		}
	}
}

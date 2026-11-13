package tests

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/anorebel/coin/internal/compliance/policy"
	"github.com/anorebel/coin/internal/connector/assetmap"
	"github.com/anorebel/coin/internal/connector/evm"
	"github.com/anorebel/coin/internal/connector/ilp"
	"github.com/anorebel/coin/internal/connector/iso20022"
	"github.com/anorebel/coin/internal/connector/reconcile"
	"github.com/anorebel/coin/internal/connector/settle"
)

// sampleBlock matches a fenced JSON block preceded by an arne-sample marker.
var sampleBlock = regexp.MustCompile("(?s)<!-- arne-sample=([a-z0-9-]+) -->\n```json\n(.*?)\n```")

// TestConnectorDocSamples runs every payload published in docs/connectors.md
// through the library it documents, so a payload cannot rot unnoticed.
func TestConnectorDocSamples(t *testing.T) {
	raw, err := os.ReadFile("../docs/connectors.md")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, match := range sampleBlock.FindAllStringSubmatch(string(raw), -1) {
		found++
		kind, body := match[1], match[2]
		t.Run(kind, func(t *testing.T) {
			switch kind {
			case "iso-transfer":
				checkISOMessages(t, body)
			case "iso-statement":
				checkISOStatement(t, body)
			case "settle-config":
				checkSettleConfig(t, body)
			case "ilp-prepare":
				checkILPPrepare(t, body)
			case "evm-submission":
				checkEVMSubmission(t, body)
			case "reconcile-pair":
				checkReconcilePair(t, body)
			case "policy-evaluation":
				checkPolicyEvaluation(t, body)
			default:
				t.Fatalf("unknown sample kind %q", kind)
			}
		})
	}
	if found != 7 {
		t.Fatalf("found %d samples in docs/connectors.md, want 7", found)
	}
}

func checkISOMessages(t *testing.T, body string) {
	var transfer iso20022.Transfer
	unmarshalSample(t, body, &transfer)
	if err := transfer.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	for name, build := range map[string]func(iso20022.Transfer) ([]byte, error){
		"pacs.008": iso20022.BuildPacs008,
		"pain.001": iso20022.BuildPain001,
	} {
		raw, err := build(transfer)
		if err != nil {
			t.Fatalf("%s build: %v", name, err)
		}
		parsed, err := iso20022.ParsePacs008(raw)
		if name == "pain.001" {
			parsed, err = iso20022.ParsePain001(raw)
		}
		if err != nil {
			t.Fatalf("%s parse: %v", name, err)
		}
		if parsed.EndToEndID != transfer.EndToEndID || parsed.Amount != transfer.Amount ||
			parsed.Debtor != transfer.Debtor || parsed.Creditor != transfer.Creditor {
			t.Fatalf("%s round trip = %+v", name, parsed)
		}
	}
}

func checkSettleConfig(t *testing.T, body string) {
	cfg, err := settle.LoadConfig([]byte(body))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	registry, err := assetmap.New(cfg.Assets.Version, cfg.Assets.Mappings)
	if err != nil {
		t.Fatalf("assets: %v", err)
	}
	if _, err := registry.Resolve(assetmap.External{
		Rail: assetmap.Fiat, Scheme: "iso4217", Code: "TZS",
	}); err != nil {
		t.Fatalf("TZS mapping: %v", err)
	}
}

func checkISOStatement(t *testing.T, body string) {
	var statement iso20022.Statement
	unmarshalSample(t, body, &statement)
	raw, err := iso20022.BuildCamt053(statement)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	parsed, err := iso20022.ParseCamt053(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if parsed.MessageID != statement.MessageID || len(parsed.Entries) != len(statement.Entries) ||
		parsed.Entries[0].Amount != statement.Entries[0].Amount {
		t.Fatalf("round trip = %+v", parsed)
	}
}

func checkILPPrepare(t *testing.T, body string) {
	var sample struct {
		Prepare struct {
			Amount      uint64 `json:"amount"`
			ExpiresAt   int64  `json:"expires_at"`
			Condition   string `json:"condition"`
			Destination string `json:"destination"`
		} `json:"prepare"`
		Fulfillment string `json:"fulfillment"`
		Now         int64  `json:"now"`
	}
	unmarshalSample(t, body, &sample)
	condition, err := hex.DecodeString(sample.Prepare.Condition)
	if err != nil {
		t.Fatalf("condition: %v", err)
	}
	preimage, err := hex.DecodeString(sample.Fulfillment)
	if err != nil {
		t.Fatalf("fulfillment: %v", err)
	}
	prepare := ilp.Prepare{
		Amount: sample.Prepare.Amount, ExpiresAt: sample.Prepare.ExpiresAt,
		Condition: condition, Destination: sample.Prepare.Destination,
	}
	got, err := prepare.Fulfill(sample.Now, preimage)
	if err != nil {
		t.Fatalf("fulfill: %v", err)
	}
	if !bytes.Equal(got, preimage) {
		t.Fatal("fulfillment changed")
	}
	if derived, err := ilp.Condition(preimage); err != nil || !bytes.Equal(derived, condition) {
		t.Fatalf("condition = %x, %v", derived, err)
	}
}

func checkEVMSubmission(t *testing.T, body string) {
	var sample struct {
		Config  evm.Config  `json:"config"`
		Message evm.Message `json:"message"`
		Now     int64       `json:"now"`
	}
	unmarshalSample(t, body, &sample)
	if sample.Message.ID != evm.MessageID(sample.Message.ChainID, sample.Message.TxHash, sample.Message.LogIndex) {
		t.Fatalf("message id %q does not match the chain event", sample.Message.ID)
	}
	bridge, err := evm.New(sample.Config)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if err := bridge.Submit(sample.Message, sample.Now); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if err := bridge.Submit(sample.Message, sample.Now); err == nil {
		t.Fatal("replayed message accepted")
	}
}

func checkReconcilePair(t *testing.T, body string) {
	var sample struct {
		Operation    reconcile.Operation    `json:"operation"`
		Confirmation reconcile.Confirmation `json:"confirmation"`
		Now          int64                  `json:"now"`
	}
	unmarshalSample(t, body, &sample)
	ledger := reconcile.New(reconcile.Policy{})
	if _, outcome := ledger.Submit(sample.Operation); outcome != reconcile.Accepted {
		t.Fatalf("submit outcome = %s", outcome)
	}
	if _, outcome := ledger.Confirm(sample.Confirmation, sample.Now); outcome != reconcile.Accepted {
		t.Fatalf("confirm outcome = %s", outcome)
	}
	if report := ledger.Reconcile(sample.Now); report.Matched != 1 {
		t.Fatalf("report = %+v", report)
	}
}

func checkPolicyEvaluation(t *testing.T, body string) {
	var sample struct {
		Policy   json.RawMessage `json:"policy"`
		Height   uint64          `json:"height"`
		Context  policy.Context  `json:"context"`
		Expected struct {
			Decision string `json:"decision"`
			RuleID   string `json:"rule_id"`
		} `json:"expected"`
	}
	unmarshalSample(t, body, &sample)
	set, err := policy.Parse(sample.Policy)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	outcome := set.Evaluate(sample.Height, sample.Context)
	if string(outcome.Decision) != sample.Expected.Decision || outcome.RuleID != sample.Expected.RuleID {
		t.Fatalf("outcome = %+v", outcome)
	}
}

func unmarshalSample(t *testing.T, body string, dst any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), dst); err != nil {
		t.Fatalf("sample JSON: %v", err)
	}
}

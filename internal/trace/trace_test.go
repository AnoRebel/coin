package trace

import (
	"strings"
	"testing"
)

const valid = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestParseValid(t *testing.T) {
	c, ok := Parse(valid)
	if !ok {
		t.Fatal("valid traceparent rejected")
	}
	if c.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || c.SpanID != "00f067aa0ba902b7" || c.Flags != "01" {
		t.Fatalf("parsed = %+v", c)
	}
	if got := c.String(); got != valid {
		t.Fatalf("String = %q", got)
	}
}

func TestParseNormalizesCaseAndSpace(t *testing.T) {
	c, ok := Parse("  " + strings.ToUpper(valid) + "  ")
	if !ok {
		t.Fatal("upper-case traceparent rejected")
	}
	if got := c.String(); got != valid {
		t.Fatalf("String = %q", got)
	}
}

func TestParseRejectsMalformedHeaders(t *testing.T) {
	tests := map[string]string{
		"empty":           "",
		"short":           "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
		"version ff":      "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"zero trace":      "00-00000000000000000000000000000000-00f067aa0ba902b7-01",
		"zero span":       "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
		"bad hex":         "00-4bf92f3577b34da6a3ce929d0e0e473z-00f067aa0ba902b7-01",
		"bad flags":       "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-zz",
		"version 00 tail": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-extra",
		"injection":       "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01\r\nX-Evil: 1",
	}
	for name, header := range tests {
		t.Run(name, func(t *testing.T) {
			if _, ok := Parse(header); ok {
				t.Fatalf("accepted %q", header)
			}
		})
	}
}

func TestChildKeepsTraceAndChangesSpan(t *testing.T) {
	parent, ok := Parse(valid)
	if !ok {
		t.Fatal("valid traceparent rejected")
	}
	child := parent.Child()
	if child.TraceID != parent.TraceID {
		t.Fatalf("trace changed: %s -> %s", parent.TraceID, child.TraceID)
	}
	if child.SpanID == parent.SpanID {
		t.Fatal("span did not change")
	}
	if len(child.SpanID) != 16 || len(child.TraceID) != 32 {
		t.Fatalf("child = %+v", child)
	}
	if _, ok := Parse(child.String()); !ok {
		t.Fatalf("child does not round-trip: %q", child.String())
	}
}

func TestEmptyChildStartsTrace(t *testing.T) {
	child := Context{}.Child()
	if child.Empty() || child.Flags != "01" {
		t.Fatalf("child = %+v", child)
	}
	if _, ok := Parse(child.String()); !ok {
		t.Fatalf("root does not round-trip: %q", child.String())
	}
}

func TestNewIsUnique(t *testing.T) {
	a, b := New(), New()
	if a.TraceID == b.TraceID || a.SpanID == b.SpanID {
		t.Fatalf("duplicate IDs: %+v %+v", a, b)
	}
}

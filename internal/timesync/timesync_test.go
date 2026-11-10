package timesync

import (
	"errors"
	"testing"
	"time"
)

type fixedSource struct {
	offset time.Duration
	err    error
}

func (f fixedSource) Offset() (time.Duration, error) { return f.offset, f.err }

func TestMonitorClassifiesSkewAndGatesSigning(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	m := New(fixedSource{offset: 100 * time.Millisecond}, DefaultThresholds())
	m.Now = func() time.Time { return now }

	r := m.Sample()
	if r.Degraded || r.Warning || r.Unsafe || !r.Sampled {
		t.Fatalf("100ms reading = %+v", r)
	}
	if !m.AllowsSigning() {
		t.Fatal("100ms skew blocks signing")
	}

	m.Source = fixedSource{offset: -900 * time.Millisecond}
	r = m.Sample()
	if !r.Warning || r.Unsafe {
		t.Fatalf("900ms reading = %+v", r)
	}
	if !m.AllowsSigning() {
		t.Fatal("warning skew blocks signing")
	}

	m.Source = fixedSource{offset: 3 * time.Second}
	r = m.Sample()
	if !r.Unsafe || !r.Warning {
		t.Fatalf("3s reading = %+v", r)
	}
	if m.AllowsSigning() {
		t.Fatal("unsafe skew still signs")
	}
	if got := m.Current(); !got.Unsafe || got.Skew != 3*time.Second {
		t.Fatalf("Current() = %+v", got)
	}
}

func TestDegradedSourceKeepsLastSafetyDecision(t *testing.T) {
	m := New(fixedSource{offset: 5 * time.Second}, DefaultThresholds())
	m.Sample()
	if m.AllowsSigning() {
		t.Fatal("unsafe source signs")
	}

	m.Source = fixedSource{err: errors.New("unreachable")}
	r := m.Sample()
	if !r.Degraded || r.Error == "" {
		t.Fatalf("degraded reading = %+v", r)
	}
	if m.AllowsSigning() {
		t.Fatal("degraded source forgot the unsafe reading")
	}

	m.Source = fixedSource{offset: 0}
	r = m.Sample()
	if r.Degraded || r.Unsafe || !m.AllowsSigning() {
		t.Fatalf("recovered reading = %+v", r)
	}
}

func TestNewFallsBackToDefaultThresholds(t *testing.T) {
	for _, thresholds := range []Thresholds{{}, {Warn: 2 * time.Second, Unsafe: time.Second}} {
		m := New(fixedSource{}, thresholds)
		if m.Thresholds != DefaultThresholds() {
			t.Fatalf("thresholds = %+v", m.Thresholds)
		}
	}
}

func TestOffsetFormula(t *testing.T) {
	t1 := time.Unix(1000, 0)
	// Server clock is 250ms ahead; each network leg takes 10ms.
	t2 := t1.Add(260 * time.Millisecond)
	t3 := t2
	t4 := t1.Add(20 * time.Millisecond)
	if got := offset(t1, t2, t3, t4); got != 250*time.Millisecond {
		t.Fatalf("offset = %v", got)
	}
}

func TestNTPEncoding(t *testing.T) {
	for _, want := range []time.Time{
		time.Unix(0, 0).UTC(),
		time.Unix(1_700_000_000, 123_456_789).UTC(),
		time.Unix(2_000_000_000, 999_999_999).UTC(),
	} {
		got := decodeNTP(encodeNTPBytes(want))
		if delta := got.Sub(want); delta < -time.Nanosecond || delta > time.Nanosecond {
			t.Fatalf("round trip %v = %v (%v)", want, got, delta)
		}
	}
}

func encodeNTPBytes(t time.Time) []byte {
	b := make([]byte, 8)
	v := encodeNTP(t)
	for i := 0; i < 8; i++ {
		b[i] = byte(v >> (56 - 8*i))
	}
	return b
}

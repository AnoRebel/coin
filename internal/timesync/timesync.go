// Package timesync measures a node's clock against an external source and
// reports whether the skew is safe for BFT signing.
//
// The source is queried over SNTP (RFC 4330), which is what chrony and ntpd
// serve on UDP 123. A node with no source configured is not gated.
package timesync

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"
)

// ErrUnsafeClock means the last measured skew exceeds the unsafe threshold.
var ErrUnsafeClock = errors.New("timesync: clock skew exceeds the safe threshold")

var errSource = errors.New("timesync: invalid time response")

const (
	ntpEpochOffset = 2208988800
)

// Source returns the remote clock's offset from the local clock.
type Source interface {
	Offset() (time.Duration, error)
}

// SNTP queries one NTP server over UDP.
type SNTP struct {
	Address string
	Timeout time.Duration
}

// Offset performs one SNTP exchange. The result is
// ((t2-t1)+(t3-t4))/2, where t1 and t4 are local send/receive times and t2 and
// t3 are the server's receive/transmit times.
func (s SNTP) Offset() (time.Duration, error) {
	if s.Address == "" {
		return 0, errors.New("timesync: NTP address is required")
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	conn, err := net.DialTimeout("udp", s.Address, timeout)
	if err != nil {
		return 0, fmt.Errorf("timesync: dial %s: %w", s.Address, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return 0, err
	}

	req := make([]byte, 48)
	req[0] = 0x1B // LI 0, version 3, client mode
	t1 := time.Now()
	binary.BigEndian.PutUint64(req[40:], encodeNTP(t1))
	if _, err := conn.Write(req); err != nil {
		return 0, fmt.Errorf("timesync: send: %w", err)
	}

	resp := make([]byte, 48)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return 0, fmt.Errorf("timesync: receive: %w", err)
	}
	t4 := time.Now()
	if mode := resp[0] & 0x7; mode != 4 {
		return 0, fmt.Errorf("%w: mode %d", errSource, mode)
	}
	if stratum := resp[1]; stratum == 0 || stratum > 15 {
		return 0, fmt.Errorf("%w: stratum %d", errSource, stratum)
	}
	if !bytes.Equal(resp[24:32], req[40:48]) {
		return 0, fmt.Errorf("%w: originate timestamp mismatch", errSource)
	}
	t2 := decodeNTP(resp[32:40])
	t3 := decodeNTP(resp[40:48])
	return offset(t1, t2, t3, t4), nil
}

func offset(t1, t2, t3, t4 time.Time) time.Duration {
	return (t2.Sub(t1) + t3.Sub(t4)) / 2
}

func encodeNTP(t time.Time) uint64 {
	secs := uint32(t.Unix() + ntpEpochOffset)
	frac := uint32((uint64(t.Nanosecond()) << 32) / 1e9)
	return uint64(secs)<<32 | uint64(frac)
}

func decodeNTP(b []byte) time.Time {
	secs := binary.BigEndian.Uint32(b[:4])
	frac := binary.BigEndian.Uint32(b[4:])
	nsec := (int64(frac) * 1e9) >> 32
	return time.Unix(int64(secs)-ntpEpochOffset, nsec).UTC()
}

// Thresholds bound the measured skew. Warning is advisory; Unsafe stops
// signing.
type Thresholds struct {
	Warn   time.Duration
	Unsafe time.Duration
}

// DefaultThresholds are conservative for a one-second block time.
func DefaultThresholds() Thresholds {
	return Thresholds{Warn: 500 * time.Millisecond, Unsafe: 2 * time.Second}
}

// Reading is one sample plus the classification the operator sees.
type Reading struct {
	Skew      time.Duration `json:"skew"`
	At        time.Time     `json:"at"`
	Warning   bool          `json:"warning"`
	Unsafe    bool          `json:"unsafe"`
	Degraded  bool          `json:"degraded"`
	Error     string        `json:"error,omitempty"`
	Sampled   bool          `json:"sampled"`
	Threshold Thresholds    `json:"threshold"`
}

// Monitor samples a source and remembers the last good reading.
type Monitor struct {
	Source     Source
	Thresholds Thresholds
	Now        func() time.Time

	mu      sync.RWMutex
	reading Reading
}

// New builds a monitor. Zero thresholds use the defaults.
func New(source Source, thresholds Thresholds) *Monitor {
	if thresholds.Warn <= 0 || thresholds.Unsafe <= thresholds.Warn {
		thresholds = DefaultThresholds()
	}
	return &Monitor{Source: source, Thresholds: thresholds, Now: time.Now}
}

// Sample queries the source and stores the result. A failed query marks the
// reading degraded but keeps the last skew for the signing decision.
func (m *Monitor) Sample() Reading {
	local := m.Now()
	skew, err := m.Source.Offset()
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.reading
	r.At = local
	r.Threshold = m.Thresholds
	if err != nil {
		r.Degraded = true
		r.Error = err.Error()
		m.reading = r
		return r
	}
	r.Degraded = false
	r.Error = ""
	r.Sampled = true
	r.Skew = skew
	r.Warning = abs(skew) > m.Thresholds.Warn
	r.Unsafe = abs(skew) > m.Thresholds.Unsafe
	m.reading = r
	return r
}

// Current returns the last reading without querying the source.
func (m *Monitor) Current() Reading {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.reading
	r.Threshold = m.Thresholds
	return r
}

// AllowsSigning is false only after a sample exceeded the unsafe threshold. A
// degraded source does not stop signing; the last measured skew still does.
func (m *Monitor) AllowsSigning() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return !m.reading.Unsafe
}

// Run samples until ctx ends, logging threshold crossings and degraded sync.
func (m *Monitor) Run(ctx context.Context, every time.Duration, log *slog.Logger) {
	if every <= 0 {
		every = 30 * time.Second
	}
	if log == nil {
		log = slog.Default()
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	previous := Reading{}
	for {
		r := m.Sample()
		switch {
		case r.Unsafe && !previous.Unsafe:
			log.Error("clock skew unsafe; refusing to sign", "skew", r.Skew, "threshold", m.Thresholds.Unsafe, "error", r.Error)
		case r.Warning && !previous.Warning:
			log.Warn("clock skew above warning threshold", "skew", r.Skew, "threshold", m.Thresholds.Warn)
		case r.Degraded && !previous.Degraded:
			log.Warn("time source unavailable; signing continues on the last reading", "error", r.Error)
		case !r.Degraded && previous.Degraded:
			log.Info("time source recovered", "skew", r.Skew)
		case r.Sampled && !r.Warning && previous.Warning:
			log.Info("clock skew back within threshold", "skew", r.Skew)
		}
		previous = r
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func abs(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

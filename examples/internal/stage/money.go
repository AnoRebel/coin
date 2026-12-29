package stage

import (
	"fmt"
	"strconv"
	"strings"
)

// Cents reads a dollar amount without going through a float.
func Cents(text string) (uint64, error) {
	text = strings.ReplaceAll(strings.TrimSpace(text), ",", "")
	whole, cents, _ := strings.Cut(text, ".")
	if len(cents) > 2 || strings.Trim(whole+cents, "0123456789") != "" || whole == "" {
		return 0, fmt.Errorf("%q is not a dollar amount", text)
	}
	value, err := strconv.ParseUint(whole+(cents + "00")[:2], 10, 64)
	if err != nil || value == 0 || value > 1_000_000_00 {
		return 0, fmt.Errorf("%q must be between 0.01 and 1,000,000", text)
	}
	return value, nil
}

// Plain is an amount as a command takes it: 1250.50.
func Plain(cents uint64) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) }

// Money is an amount for people: $1,250.50.
func Money(cents uint64) string {
	whole := strconv.FormatUint(cents/100, 10)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("$%s.%02d", whole, cents%100)
}

// Plural is "1 payment" or "2 payments".
func Plural(n int, thing string) string {
	if n != 1 {
		thing += "s"
	}
	return fmt.Sprintf("%d %s", n, thing)
}

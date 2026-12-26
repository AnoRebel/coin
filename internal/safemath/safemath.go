// Package safemath provides overflow-checked 64-bit integer arithmetic used by
// consensus code.
package safemath

import "math/bits"

// MulDiv returns floor(a*b/d). It reports false when d is zero or the quotient
// does not fit in 64 bits.
func MulDiv(a, b, d uint64) (uint64, bool) {
	if d == 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(a, b)
	if hi >= d {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, d)
	return q, true
}

// CmpMul compares a*b with c*d in 128 bits. It returns -1, 0, or 1.
func CmpMul(a, b, c, d uint64) int {
	ahi, alo := bits.Mul64(a, b)
	chi, clo := bits.Mul64(c, d)
	if ahi < chi {
		return -1
	}
	if ahi > chi {
		return 1
	}
	if alo < clo {
		return -1
	}
	if alo > clo {
		return 1
	}
	return 0
}

// Add returns a+b and reports false on overflow.
func Add(a, b uint64) (uint64, bool) {
	sum, carry := bits.Add64(a, b, 0)
	return sum, carry == 0
}

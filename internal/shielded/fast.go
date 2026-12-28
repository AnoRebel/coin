package shielded

import (
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/cloudflare/circl/ecc/bls12381"
)

// hTable[w][b-1] is b * 256^w * H. Half the work of checking a range proof is
// multiplying this one generator, which the table turns into 32 additions.
var hTable = sync.OnceValue(func() *[32][255]bls12381.G1 {
	table := new([32][255]bls12381.G1)
	base := *hGenerator
	for w := range table {
		row := &table[w]
		row[0] = base
		for b := 1; b < len(row); b++ {
			row[b].Add(&row[b-1], &base)
		}
		base.Add(&row[len(row)-1], &base)
	}
	return table
})

// mulH returns s*H. Its timing depends on s, so it is only for verifying, where
// every scalar is public.
func mulH(s *bls12381.Scalar) *bls12381.G1 {
	table := hTable()
	out := new(bls12381.G1)
	out.SetIdentity()
	for i, b := range scalarBytes(s) { // big-endian
		if b != 0 {
			out.Add(out, &table[31-i][b-1])
		}
	}
	return out
}

func sumPoints(points []*bls12381.G1) *bls12381.G1 {
	sum := new(bls12381.G1)
	sum.SetIdentity()
	for _, p := range points {
		sum.Add(sum, p)
	}
	return sum
}

// inParallel calls f(0) to f(n-1) on half the processors, so that checking a
// proof leaves room for consensus.
func inParallel(n int, f func(int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(n, max(1, runtime.GOMAXPROCS(0)/2)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				f(i)
			}
		})
	}
	wg.Wait()
}

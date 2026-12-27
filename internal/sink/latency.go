package sink

import (
	"math"
	"math/bits"
	"sync"
	"time"
)

// Latency sums up how long requests took.
type Latency struct {
	Requests           uint64
	P50, P95, P99, Max time.Duration
}

// histogram counts durations in buckets at most 1.6% wide, so its size does
// not depend on the length of the run.
type histogram struct {
	mu     sync.Mutex
	counts [59 * 64]uint64 // by microseconds: 0 to 127 exactly, then 64 buckets for each doubling
	total  uint64
	max    time.Duration
}

func (h *histogram) add(d time.Duration) {
	us := uint64(max(0, d.Microseconds()))
	shift := max(0, bits.Len64(us)-7)
	h.mu.Lock()
	h.counts[uint64(shift)*64+us>>shift]++
	h.total++
	h.max = max(h.max, d)
	h.mu.Unlock()
}

func (h *histogram) summary() Latency {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Latency{Requests: h.total, P50: h.quantile(0.5), P95: h.quantile(0.95), P99: h.quantile(0.99), Max: h.max}
}

// quantile returns the top of the bucket that holds it.
func (h *histogram) quantile(q float64) time.Duration {
	rank := uint64(math.Ceil(q * float64(h.total)))
	seen := uint64(0)
	for i, n := range h.counts {
		if seen += n; n > 0 && seen >= rank {
			shift := max(0, i/64-1)
			top := uint64(i-shift*64+1)<<shift - 1
			return min(h.max, time.Duration(top)*time.Microsecond)
		}
	}
	return 0
}

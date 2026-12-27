package sim

import (
	"hash/fnv"
	"math/rand/v2"
)

// newPCG returns the random stream of one device for one purpose (stage). It
// depends on the group's name, not its place, so changing one group leaves the
// streams of the others alone.
func newPCG(master uint64, group string, number int, stage string) rand.PCG {
	s1 := splitmix64(splitmix64(master^hashString(group)) ^ uint64(number))
	s2 := splitmix64(s1 ^ hashString(stage))
	return *rand.NewPCG(s1, s2)
}

// stream lets one rand.Rand read from many PCGs in turn, so that a device only
// has to store its 16-byte PCGs. rand.Rand keeps no state of its own.
type stream struct{ *rand.PCG }

func hashString(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

func splitmix64(x uint64) uint64 {
	x += 0x9E3779B97F4A7C15
	x = (x ^ (x >> 30)) * 0xBF58476D1CE4E5B9
	x = (x ^ (x >> 27)) * 0x94D049BB133111EB
	return x ^ (x >> 31)
}

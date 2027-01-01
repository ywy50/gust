package fleet

import (
	"bytes"
	"crypto/sha256"
	wire "encoding/binary"
	"math/bits"
)

// preferred ranks a bounded set of names by rendezvous hash. The key is
// already available from the client's lookup. Never hash a manifest here.
func (p *Pool) preferred(key string) int {
	n := p.workerCount()
	var action [sha256.Size * 2]byte
	if len(key) != len(action) || n < 2 {
		return -1
	}
	copy(action[:], key)
	if n > sample {
		sum := sha256.Sum256(action[:])
		return jump(wire.BigEndian.Uint64(sum[:]), n)
	}
	var best int
	var high, score [sha256.Size]byte
	h := sha256.New()
	for i := range n {
		h.Reset()
		h.Write(action[:])
		h.Write([]byte(p.workerName(i)))
		h.Sum(score[:0])
		if bytes.Compare(score[:], high[:]) > 0 {
			best, high = i, score
		}
	}
	return best
}

// Jump consistent hash (Lamping and Veach). Positions stay stable as a
// range grows, except for keys that move into the appended part.
func jump(seed uint64, count int) int {
	var current, next uint64
	for next < uint64(count) {
		current = next
		seed = seed*2862933555777941757 + 1
		// floor((current+1) / (seed/2^64)). A quotient that would
		// overflow uint64 is necessarily beyond the last position.
		if seed <= current+1 {
			break
		}
		next, _ = bits.Div64(current+1, 0, seed)
	}
	return int(current)
}

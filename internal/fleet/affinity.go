package fleet

import (
	"bytes"
	"crypto/sha256"
	wire "encoding/binary"
	"math/bits"
)

// preferred ranks a bounded set of names by rendezvous hash. The key is
// already available from the client's lookup. Never hash a manifest here.
func (p *Pool) preferred(key string) preference {
	n := p.workerCount()
	var action [sha256.Size * 2]byte
	if len(key) != len(action) || n < 2 {
		return preference{first: -1}
	}
	copy(action[:], key)
	if n > sample {
		sum := sha256.Sum256(action[:])
		return preference{first: jump(wire.BigEndian.Uint64(sum[:]), n)}
	}
	var ranked preference
	var scores [sample][sha256.Size]byte
	h := sha256.New()
	for i := range n {
		h.Reset()
		h.Write(action[:])
		h.Write([]byte(p.workerName(i)))
		h.Sum(scores[i][:0])
		j := i
		for j > 0 && bytes.Compare(scores[i][:], scores[ranked.order[j-1]][:]) > 0 {
			ranked.order[j] = ranked.order[j-1]
			j--
		}
		ranked.order[j] = uint8(i)
	}
	ranked.first = int(ranked.order[0])
	return ranked
}

type preference struct {
	first int           // -1 for jobs without an action key
	order [sample]uint8 // descending scores for small pools only
}

// Called only when selecting an unused worker. If two jobs prefer the
// same machine, keep the same order of alternatives across builds.
func (p *Pool) unused(pref preference) int {
	if pref.first >= 0 {
		if p.hosts[pref.first] == nil {
			return pref.first
		}
		if n := p.workerCount(); n <= sample {
			for _, i := range pref.order[1:n] {
				if p.hosts[int(i)] == nil {
					return int(i)
				}
			}
		}
	}
	return p.firstUnused()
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

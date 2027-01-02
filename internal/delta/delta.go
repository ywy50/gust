// Package delta implements a deterministic stdlib-only binary delta codec
// (hash-anchored COPY/DIFF/EXTRA/SEEK + raw flate) for compiler artifacts.
package delta

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

const (
	// FormatVersion identifies the encoded delta framing.
	FormatVersion = 1

	// MaxBytes caps in-memory delta coding; larger blobs stream compressed.
	MaxBytes = 64 << 20

	anchorLen  = 16
	maxProbes  = 4
	hashBits   = 20
	minCopyRun = 16
	switchGain = 16

	// Stream encoding flags in the header byte after FormatVersion.
	flagCtrlFlate  = 1 << 0
	flagDiffFlate  = 1 << 1
	flagExtraFlate = 1 << 2

	// Control stream operation tags (low 2 bits of uvarint).
	opCopy  = 0 // copy n exact bytes from base[bPos:bPos+n]
	opDiff  = 1 // out[i] = base[bPos+i] + diff[dPos+i] for n bytes
	opExtra = 2 // copy n literal bytes from extra[ePos:ePos+n]
	opSeek  = 3 // signed varint delta applied to bPos
)

var (
	// ErrCorrupt reports a malformed, truncated, or out-of-bounds patch.
	ErrCorrupt = errors.New("corrupt delta patch")
	// ErrTooLarge reports an input or target exceeding MaxBytes.
	ErrTooLarge = errors.New("delta input exceeds size limit")
)

func hash16(b []byte) uint32 {
	v0 := binary.LittleEndian.Uint64(b[0:8])
	v1 := binary.LittleEndian.Uint64(b[8:16])
	h := (v0 * 0x9e3779b185ebca87) ^ (v1 * 0xc2b2ae3d27d4eb4f)
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	return uint32(h)
}

func isLowEntropy16(b []byte) bool {
	v0 := binary.LittleEndian.Uint64(b[0:8])
	v1 := binary.LittleEndian.Uint64(b[8:16])
	return v0 == v1 && (v0 == 0 || v0 == 0xcccccccccccccccc || v0 == 0x9090909090909090 || v0 == 0xffffffffffffffff)
}

type baseIndex struct {
	head []int32
	prev []int32
	step int
	mask uint32
}

func buildIndex(base []byte) baseIndex {
	step := 8
	if len(base) > 1<<20 {
		step = 16
	}
	if len(base) > 8<<20 {
		step = 32
	}
	if len(base) < anchorLen {
		return baseIndex{step: step}
	}
	nAnchors := (len(base)-anchorLen)/step + 1
	bits := 12
	for (1<<bits) < nAnchors*2 && bits < hashBits {
		bits++
	}
	mask := uint32((1 << bits) - 1)
	head := make([]int32, 1<<bits)
	prev := make([]int32, nAnchors)
	for i := 0; i < nAnchors; i++ {
		off := i * step
		if isLowEntropy16(base[off:]) {
			continue
		}
		h := hash16(base[off:]) & mask
		prev[i] = head[h]
		head[h] = int32(i + 1)
	}
	return baseIndex{head: head, prev: prev, step: step, mask: mask}
}

func matchPrefix(a, b []byte) int {
	n := min(len(a), len(b))
	i := 0
	for n-i >= 512 && bytes.Equal(a[i:i+512], b[i:i+512]) {
		i += 512
	}
	for i+8 <= n && binary.LittleEndian.Uint64(a[i:]) == binary.LittleEndian.Uint64(b[i:]) {
		i += 8
	}
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

type streamWriter struct {
	ctrl  bytes.Buffer
	diff  bytes.Buffer
	extra bytes.Buffer
	vbuf  [binary.MaxVarintLen64]byte
}

func (w *streamWriter) emitOp(op uint64, n int) {
	k := binary.PutUvarint(w.vbuf[:], (uint64(n)<<2)|op)
	w.ctrl.Write(w.vbuf[:k])
}

func (w *streamWriter) emitSeek(delta int64) {
	if delta == 0 {
		return
	}
	w.ctrl.WriteByte(opSeek)
	k := binary.PutVarint(w.vbuf[:], delta)
	w.ctrl.Write(w.vbuf[:k])
}

func (w *streamWriter) emitAligned(base, target []byte) {
	n := len(target)
	i := 0
	diffStart := 0
	flushDiff := func(end int) {
		if end <= diffStart {
			return
		}
		w.emitOp(opDiff, end-diffStart)
		for j := diffStart; j < end; j++ {
			w.diff.WriteByte(target[j] - base[j])
		}
		diffStart = end
	}
	for i < n {
		if base[i] == target[i] {
			m := matchPrefix(base[i:n], target[i:n])
			if m >= minCopyRun {
				flushDiff(i)
				w.emitOp(opCopy, m)
				i += m
				diffStart = i
				continue
			}
			i += m
			continue
		}
		i++
	}
	flushDiff(n)
}

func flateLevel(size int) int {
	switch {
	case size <= 512<<10:
		return flate.BestCompression
	case size <= 16<<20:
		return flate.DefaultCompression
	default:
		return 4
	}
}

// Reset preserves the compression level. Keep levels separate and only
// retain writers for small streams, since each holds its last destination.
var bestWriters, defaultWriters sync.Pool

func maybeCompress(src []byte, level int) ([]byte, bool, error) {
	if len(src) <= 16 {
		return src, false, nil
	}
	var buf bytes.Buffer
	var fw *flate.Writer
	var pool *sync.Pool
	if len(src) <= 64<<10 {
		switch level {
		case flate.BestCompression:
			pool = &bestWriters
		case flate.DefaultCompression:
			pool = &defaultWriters
		}
	}
	if pool != nil {
		fw, _ = pool.Get().(*flate.Writer)
	}
	if fw != nil {
		fw.Reset(&buf)
	} else {
		var err error
		fw, err = flate.NewWriter(&buf, level)
		if err != nil {
			return nil, false, err
		}
	}
	if _, err := fw.Write(src); err != nil {
		return nil, false, err
	}
	if err := fw.Close(); err != nil {
		return nil, false, err
	}
	if pool != nil {
		pool.Put(fw)
	}
	if buf.Len() < len(src) {
		return buf.Bytes(), true, nil
	}
	return src, false, nil
}

// Encode produces a deterministic binary delta transforming base into target.
func Encode(base, target []byte) ([]byte, error) {
	var e Encoder
	return e.Encode("", base, target)
}

// Encoder keeps the most recent anchor index for a single serial stream.
// The index contains offsets only. Its zero value is ready to use.
type Encoder struct {
	hash  string
	size  int
	index baseIndex
}

// Encode requires a verified digest of base. An empty digest disables reuse.
func (e *Encoder) Encode(hash string, base, target []byte) ([]byte, error) {
	if len(base) > MaxBytes || len(target) > MaxBytes {
		return nil, ErrTooLarge
	}
	var w streamWriter
	if len(target) > 0 {
		if len(base) == 0 {
			w.emitOp(opExtra, len(target))
			w.extra.Write(target)
		} else {
			e.encodeStreams(&w, hash, base, target)
		}
	}

	level := flateLevel(len(target))
	cCtrl, ctrlFlate, err := maybeCompress(w.ctrl.Bytes(), level)
	if err != nil {
		return nil, err
	}
	// Drop a stream as soon as compression replaced it, before the next
	// stream is compressed and before the output buffer grows.
	if ctrlFlate {
		w.ctrl = bytes.Buffer{}
	}
	cDiff, diffFlate, err := maybeCompress(w.diff.Bytes(), level)
	if err != nil {
		return nil, err
	}
	if diffFlate {
		w.diff = bytes.Buffer{}
	}
	cExtra, extraFlate, err := maybeCompress(w.extra.Bytes(), level)
	if err != nil {
		return nil, err
	}
	if extraFlate {
		w.extra = bytes.Buffer{}
	}

	var flags byte
	if ctrlFlate {
		flags |= flagCtrlFlate
	}
	if diffFlate {
		flags |= flagDiffFlate
	}
	if extraFlate {
		flags |= flagExtraFlate
	}

	var out bytes.Buffer
	out.Grow(32 + len(cCtrl) + len(cDiff) + len(cExtra))
	out.WriteByte(FormatVersion)
	out.WriteByte(flags)
	var v [binary.MaxVarintLen64]byte
	put := func(n int) {
		k := binary.PutUvarint(v[:], uint64(n))
		out.Write(v[:k])
	}
	put(len(target))
	put(len(cCtrl))
	put(len(cDiff))
	put(len(cExtra))
	out.Write(cCtrl)
	out.Write(cDiff)
	out.Write(cExtra)
	return out.Bytes(), nil
}

// A localized replacement, insertion or deletion needs no anchor index.
// Compare large blocks first and refine only the two boundary blocks.
func localized(w *streamWriter, base, target []byte) bool {
	const block = 4096
	n := min(len(base), len(target))
	p := 0
	for n-p >= block && bytes.Equal(base[p:p+block], target[p:p+block]) {
		p += block
	}
	p += matchPrefix(base[p:n], target[p:n])
	// A localized edit must leave this entire suffix intact. Compare
	// from the edit outward to reject scattered changes early.
	s := max(0, max(len(base), len(target))-p-64)
	if s > n-p || !bytes.Equal(base[len(base)-s:], target[len(target)-s:]) {
		return false
	}
	for s < n-p && base[len(base)-1-s] == target[len(target)-1-s] {
		s++
	}
	if p > 0 {
		w.emitOp(opCopy, p)
	}
	if len(base) == len(target) {
		w.emitAligned(base[p:n-s], target[p:n-s])
		if s > 0 {
			w.emitOp(opCopy, s)
		}
		return true
	}
	if changed := target[p : len(target)-s]; len(changed) > 0 {
		w.emitOp(opExtra, len(changed))
		w.extra.Write(changed)
	}
	if s > 0 {
		w.emitSeek(int64(len(base) - p - s))
		w.emitOp(opCopy, s)
	}
	return true
}

func (e *Encoder) encodeStreams(w *streamWriter, hash string, base, target []byte) {
	if localized(w, base, target) {
		return
	}

	var idx baseIndex
	if hash != "" && hash == e.hash && len(base) == e.size {
		idx = e.index
	} else {
		idx = buildIndex(base)
		// At most 2^20 bucket heads and 2^19 links (6 MiB total).
		if hash != "" && len(base) <= 16<<20 {
			*e = Encoder{hash: hash, size: len(base), index: idx}
		}
	}
	scan := 0
	lastScan := 0
	lastPos := 0
	lastOffset := 0
	// A long exact run fixes the alignment. Commit it once instead of
	// rescanning it for forward scoring and again for copy emission.
	commitRun := func(n int) {
		if n < 64<<10 || scan-lastScan > 4096 {
			return
		}
		pos := scan + lastOffset
		w.emitAligned(base[lastPos:pos], target[lastScan:scan])
		w.emitOp(opCopy, n)
		lastPos = pos + n
		lastScan = scan + n
	}

	for scan < len(target) {
		foundLen := 0
		bestPos := 0
		oldScore := 0
		misses := 0

		for scsc := scan; scan < len(target); {
			bAt := scan + lastOffset
			if bAt >= 0 && bAt < len(base) && base[bAt] == target[scan] {
				m := matchPrefix(base[bAt:], target[scan:])
				if m >= 4 {
					commitRun(m)
					scan += m
					scsc = max(scsc, scan)
					oldScore = 0
					misses = 0
					continue
				}
			}

			bestLen := 0
			candPos := 0
			if len(idx.head) > 0 && scan+anchorLen <= len(target) && !isLowEntropy16(target[scan:]) {
				h := hash16(target[scan:]) & idx.mask
				probes := 0
				for entry := idx.head[h]; entry != 0 && probes < maxProbes; entry = idx.prev[entry-1] {
					probes++
					bOff := int(entry-1) * idx.step
					if !bytes.Equal(base[bOff:bOff+anchorLen], target[scan:scan+anchorLen]) {
						continue
					}
					l := anchorLen + matchPrefix(base[bOff+anchorLen:], target[scan+anchorLen:])
					if l > bestLen {
						bestLen = l
						candPos = bOff
						if l >= 64 {
							break
						}
					}
				}
			}

			if bestLen >= anchorLen {
				for ; scsc < scan+bestLen && scsc < len(target); scsc++ {
					// Even a perfect remaining match cannot prevent a switch.
					if scsc-scan-oldScore > switchGain {
						break
					}
					if scsc+lastOffset >= 0 && scsc+lastOffset < len(base) && base[scsc+lastOffset] == target[scsc] {
						oldScore++
					}
				}
				if bestLen-oldScore > switchGain {
					foundLen = bestLen
					bestPos = candPos
					break
				}
				misses = 0
			} else {
				misses++
			}
			step := 1
			if misses > 64 {
				step = min(16, 1+(misses>>5))
			}
			for k := 0; k < step && scan < len(target); k++ {
				if scsc <= scan {
					scsc = scan + 1
				}
				if scan+lastOffset >= 0 && scan+lastOffset < len(base) && base[scan+lastOffset] == target[scan] {
					oldScore--
				}
				scan++
			}
		}

		pos := bestPos
		if foundLen > 0 || scan == len(target) {
			s, Sf, lenf := 0, 0, 0
			for i := 0; lastPos >= 0 && lastScan+i < scan && lastPos+i < len(base); {
				if base[lastPos+i] == target[lastScan+i] {
					m := matchPrefix(base[lastPos+i:min(len(base), lastPos+scan-lastScan)], target[lastScan+i:scan])
					s += m
					i += m
				} else {
					i++
				}
				if s*2-i > Sf*2-lenf {
					Sf = s
					lenf = i
				}
			}

			lenb := 0
			if scan < len(target) {
				s, Sb := 0, 0
				// Limit overlap scoring to the vicinity of the new anchor.
				for i := 1; i <= min(scan-lastScan, pos, 4096); i++ {
					if base[pos-i] == target[scan-i] {
						s++
					}
					if s*2-i > Sb*2-lenb {
						Sb = s
						lenb = i
					}
				}
			}

			if lastScan+lenf > scan-lenb {
				overlap := (lastScan + lenf) - (scan - lenb)
				s, Ss, lens := 0, 0, 0
				for i := 0; i < overlap; i++ {
					if target[lastScan+lenf-overlap+i] == base[lastPos+lenf-overlap+i] {
						s++
					}
					if target[scan-lenb+i] == base[pos-lenb+i] {
						s--
					}
					if s > Ss {
						Ss = s
						lens = i + 1
					}
				}
				lenf += lens - overlap
				lenb -= lens
			}

			if lenf > 0 {
				w.emitAligned(base[lastPos:lastPos+lenf], target[lastScan:lastScan+lenf])
			}
			extraLen := (scan - lenb) - (lastScan + lenf)
			if extraLen > 0 {
				w.emitOp(opExtra, extraLen)
				w.extra.Write(target[lastScan+lenf : scan-lenb])
			}

			nextPos := pos - lenb
			if scan < len(target) {
				w.emitSeek(int64(nextPos - (lastPos + lenf)))
			}

			lastScan = scan - lenb
			lastPos = nextPos
			lastOffset = pos - scan
			if foundLen > 0 {
				commitRun(foundLen)
				scan += foundLen
			}
		}
	}

	if lastScan < len(target) {
		lenf := 0
		s, Sf := 0, 0
		for i := 0; lastPos >= 0 && lastScan+i < len(target) && lastPos+i < len(base); {
			if base[lastPos+i] == target[lastScan+i] {
				m := matchPrefix(base[lastPos+i:min(len(base), lastPos+len(target)-lastScan)], target[lastScan+i:])
				s += m
				i += m
			} else {
				i++
			}
			if s*2-i > Sf*2-lenf {
				Sf = s
				lenf = i
			}
		}
		if lenf > 0 {
			w.emitAligned(base[lastPos:lastPos+lenf], target[lastScan:lastScan+lenf])
		}
		if extraLen := len(target) - (lastScan + lenf); extraLen > 0 {
			w.emitOp(opExtra, extraLen)
			w.extra.Write(target[lastScan+lenf:])
		}
	}
}

func inflateBounded(src []byte, compressed bool, limit int64) ([]byte, error) {
	if !compressed {
		if int64(len(src)) > limit {
			return nil, ErrCorrupt
		}
		return src, nil
	}
	if len(src) == 0 {
		return nil, nil
	}
	fr := flate.NewReader(bytes.NewReader(src))
	defer fr.Close()
	data, err := io.ReadAll(io.LimitReader(fr, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if int64(len(data)) > limit {
		return nil, ErrCorrupt
	}
	if err := fr.Close(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	return data, nil
}

// Decode applies patch to base, verifying length == wantSize (if >=0) and <= MaxBytes.
func Decode(base, patch []byte, wantSize int64) ([]byte, error) {
	return DecodeInto(nil, base, patch, wantSize)
}

// DecodeInto may reuse dst's backing array. It must not overlap base or patch.
// On failure, discard any partially written output.
func DecodeInto(dst, base, patch []byte, wantSize int64) ([]byte, error) {
	if len(base) > MaxBytes || wantSize > MaxBytes {
		return nil, ErrTooLarge
	}
	if len(patch) < 6 {
		return nil, ErrCorrupt
	}
	if patch[0] != FormatVersion {
		return nil, ErrCorrupt
	}
	flags := patch[1]
	if flags & ^(byte(flagCtrlFlate|flagDiffFlate|flagExtraFlate)) != 0 {
		return nil, ErrCorrupt
	}
	r := bytes.NewReader(patch[2:])
	targetLen, err := binary.ReadUvarint(r)
	if err != nil || targetLen > MaxBytes {
		return nil, ErrCorrupt
	}
	if wantSize >= 0 && targetLen != uint64(wantSize) {
		return nil, ErrCorrupt
	}
	lCtrl, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, ErrCorrupt
	}
	lDiff, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, ErrCorrupt
	}
	lExtra, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, ErrCorrupt
	}
	rem := patch[len(patch)-r.Len():]
	if lCtrl > uint64(len(rem)) || lDiff > uint64(len(rem))-lCtrl || lExtra != uint64(len(rem))-lCtrl-lDiff {
		return nil, ErrCorrupt
	}

	// Bound decompressed streams against hostile inputs (diff/extra <= targetLen).
	ctrlLimit := min(int64(MaxBytes), int64(targetLen)*4+1024)
	ctrl, err := inflateBounded(rem[:lCtrl], flags&flagCtrlFlate != 0, ctrlLimit)
	if err != nil {
		return nil, err
	}
	diff, err := inflateBounded(rem[lCtrl:lCtrl+lDiff], flags&flagDiffFlate != 0, int64(targetLen))
	if err != nil {
		return nil, err
	}
	extra, err := inflateBounded(rem[lCtrl+lDiff:], flags&flagExtraFlate != 0, int64(targetLen))
	if err != nil {
		return nil, err
	}

	var out []byte
	if uint64(cap(dst)) >= targetLen {
		out = dst[:targetLen]
	} else {
		out = make([]byte, targetLen)
	}
	cr := bytes.NewReader(ctrl)
	tPos, bPos, dPos, ePos := 0, 0, 0, 0
	tEnd := int(targetLen)
	for cr.Len() > 0 {
		code, err := binary.ReadUvarint(cr)
		if err != nil {
			return nil, ErrCorrupt
		}
		op := code & 3
		rawN := code >> 2
		if op == opSeek {
			if rawN != 0 {
				return nil, ErrCorrupt
			}
			delta, err := binary.ReadVarint(cr)
			if err != nil {
				return nil, ErrCorrupt
			}
			next := int64(bPos) + delta
			if next < 0 || next > int64(len(base)) {
				return nil, ErrCorrupt
			}
			bPos = int(next)
			continue
		}
		if rawN == 0 || rawN > uint64(tEnd-tPos) {
			return nil, ErrCorrupt
		}
		n := int(rawN)
		switch op {
		case opCopy:
			if bPos < 0 || n > len(base)-bPos {
				return nil, ErrCorrupt
			}
			copy(out[tPos:tPos+n], base[bPos:bPos+n])
			tPos += n
			bPos += n
		case opDiff:
			if bPos < 0 || n > len(base)-bPos || n > len(diff)-dPos {
				return nil, ErrCorrupt
			}
			bSlice := base[bPos : bPos+n]
			dSlice := diff[dPos : dPos+n]
			oSlice := out[tPos : tPos+n]
			for i := range n {
				oSlice[i] = bSlice[i] + dSlice[i]
			}
			tPos += n
			bPos += n
			dPos += n
		case opExtra:
			if n > len(extra)-ePos {
				return nil, ErrCorrupt
			}
			copy(out[tPos:tPos+n], extra[ePos:ePos+n])
			tPos += n
			ePos += n
		}
	}
	if tPos != tEnd || dPos != len(diff) || ePos != len(extra) {
		return nil, ErrCorrupt
	}
	return out, nil
}

// PickBestBase selects the most similar candidate path via ReadAt anchor
// sampling without loading losers (-1 if none qualify).
func PickBestBase(target []byte, paths []string) int {
	if len(paths) == 0 || len(target) < anchorLen {
		return -1
	}
	if len(paths) == 1 {
		return 0
	}
	// Sample 128 evenly spaced 16-byte anchors from target into a small hash set.
	const samples = 128
	anchors := make(map[uint64]struct{}, samples)
	span := len(target) - anchorLen
	for i := range samples {
		off := (i * span) / max(1, samples-1)
		if isLowEntropy16(target[off:]) {
			continue
		}
		v0 := binary.LittleEndian.Uint64(target[off:])
		v1 := binary.LittleEndian.Uint64(target[off+8:])
		anchors[v0^(v1*0x9e3779b185ebca87)] = struct{}{}
	}
	if len(anchors) == 0 {
		return 0
	}

	bestIdx := 0
	bestScore := -1
	var buf [anchorLen]byte
	for idx, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() < anchorLen || st.Size() > MaxBytes {
			f.Close()
			continue
		}
		size := int(st.Size())
		bSpan := size - anchorLen
		score := 0
		for i := range samples {
			off := int64((i * bSpan) / max(1, samples-1))
			if _, err := f.ReadAt(buf[:], off); err != nil {
				break
			}
			v0 := binary.LittleEndian.Uint64(buf[0:8])
			v1 := binary.LittleEndian.Uint64(buf[8:16])
			if _, ok := anchors[v0^(v1*0x9e3779b185ebca87)]; ok {
				score++
			}
		}
		f.Close()
		// Break ties toward earlier (higher-priority) candidates by using strict >.
		if score > bestScore {
			bestScore = score
			bestIdx = idx
			if score == len(anchors) {
				break
			}
		}
	}
	return bestIdx
}

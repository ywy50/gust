// Package worker runs one-shot compiler actions over a full-duplex byte stream
// (never accepts arbitrary remote shell commands or undeclared client paths).
package worker

import (
	"bufio"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/delta"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/zig"
)

const Protocol = 11

const (
	failureRustCPU = "rust-cpu"
	failureCPPCPU  = "cpp-cpu"

	flagCompressed uint32 = 1 << 31
	dictWindow            = 32 << 10
	solidBatchCap         = 4 << 20
	streamChunk           = 64 << 10
	inlineReplyCap        = 256

	blobRaw         byte = 0
	blobFlate       byte = 1
	blobDelta       byte = 2
	blobFlateStream byte = 3
	blobSolid       byte = 4
)

// ErrAction marks a clean rejection leaving the stream reusable; other errors break framing.
var ErrAction = errors.New("worker rejected action")

type Hello struct {
	Protocol        int
	Version, ToolID string
	Compiler        string `json:",omitempty"`
}

// Frame encodes the pipelined handshake frame (contains no build/source data).
func (h Hello) Frame() ([]byte, error) {
	var buf bytes.Buffer
	c := Conn{out: bufio.NewWriterSize(&buf, 256)}
	if err := c.send(h); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type Ready struct {
	Error  string
	ToolID string
	CPUs   int `json:",omitempty"`
}

type answer struct {
	Error                 string
	Failure               string `json:",omitempty"`
	Need                  []string
	Hit                   bool
	Result                store.Result
	ReplyHash             []byte           `json:",omitempty"`
	ReplySize             int64            `json:",omitempty"`
	Push                  []int            `json:",omitempty"` // indexes of outputs that follow
	PushReply             bool             `json:",omitempty"` // the reply follows first
	PushBytes             int64            `json:",omitempty"` // encoded length of what follows
	Spare                 int64            `json:",omitempty"` // input bytes sent unasked that the worker had
	RustState             *RustStateReport `json:",omitempty"`
	Queue, Compile, Stage time.Duration    `json:",omitempty"`
}

type fetchReq struct {
	Need       []int  `json:"n,omitempty"`
	Bases      []byte `json:"b,omitempty"`
	NeedReply  bool   `json:"r,omitempty"`
	ReplyBases []byte `json:"rb,omitempty"`
}

type Conn struct {
	encoder                 delta.Encoder
	in                      *bufio.Reader
	out                     *bufio.Writer
	enableDict              bool
	sendDict                []byte
	recvDict                []byte
	scratch                 []byte
	cpus                    int
	nativeID                string
	setup                   Outcome            // the native compiler's setup, reported with the next action
	offered                 []store.File       // inputs the worker may lack, for the next action
	extras                  extras             // what came with the current action
	pushed                  []byte             // its compressed files, until stored
	spare                   int64              // bytes of them that were not needed
	sentFiles               map[store.File]int // numbered by the client
	knownFiles              []store.File       // numbered by the worker
	ConnectTime             time.Duration
	readBytes, writtenBytes int64
}

func NewConn(in io.Reader, out io.Writer) *Conn {
	c := &Conn{}
	if in != nil {
		c.in = bufio.NewReaderSize(countReader{in, &c.readBytes}, 128<<10)
	}
	if out != nil {
		c.out = bufio.NewWriterSize(countWriter{out, &c.writtenBytes}, 128<<10)
	}
	return c
}

func (c *Conn) inBytes() int64 {
	if c.in == nil {
		return c.readBytes
	}
	return c.readBytes - int64(c.in.Buffered())
}

func (c *Conn) outBytes() int64 {
	if c.out == nil {
		return c.writtenBytes
	}
	return c.writtenBytes + int64(c.out.Buffered())
}

type countReader struct {
	io.Reader
	total *int64
}

func (r countReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	*r.total += int64(n)
	return n, err
}

type countWriter struct {
	io.Writer
	total *int64
}

func (w countWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	*w.total += int64(n)
	return n, err
}

func tailDict(data []byte) []byte {
	if len(data) > dictWindow {
		data = data[len(data)-dictWindow:]
	}
	return bytes.Clone(data)
}

func (c *Conn) send(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > store.MaxRecord {
		return errors.New("control message too large")
	}
	payload := data
	var flags uint32
	if c.enableDict && len(data) > 48 {
		var buf bytes.Buffer
		fw, err := flate.NewWriterDict(&buf, flate.DefaultCompression, c.sendDict)
		if err != nil {
			return err
		}
		if _, err := fw.Write(data); err != nil {
			return err
		}
		if err := fw.Close(); err != nil {
			return err
		}
		if buf.Len() < len(data) {
			payload = buf.Bytes()
			flags = flagCompressed
		}
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload))|flags)
	if _, err = c.out.Write(hdr[:]); err != nil {
		return err
	}
	if _, err = c.out.Write(payload); err != nil {
		return err
	}
	if c.enableDict {
		c.sendDict = tailDict(data)
	}
	return c.out.Flush()
}

func (c *Conn) recv(value any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(c.in, hdr[:]); err != nil {
		return err
	}
	rawHdr := binary.BigEndian.Uint32(hdr[:])
	compressed := rawHdr&flagCompressed != 0
	n := rawHdr &^ flagCompressed
	if n == 0 || n > store.MaxRecord || (compressed && !c.enableDict) {
		return errors.New("invalid control message length")
	}
	wire := make([]byte, n)
	if _, err := io.ReadFull(c.in, wire); err != nil {
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	data := wire
	if compressed {
		fr := flate.NewReaderDict(bytes.NewReader(wire), c.recvDict)
		var err error
		data, err = io.ReadAll(io.LimitReader(fr, store.MaxRecord+1))
		closeErr := fr.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if len(data) == 0 || len(data) > store.MaxRecord {
			return errors.New("invalid compressed control message")
		}
		wire = nil
	}
	if err := json.Unmarshal(data, value); err != nil {
		return err
	}
	if c.enableDict {
		c.recvDict = tailDict(data)
	}
	return nil
}

func (c *Conn) writeUvarint(v uint64) error {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	_, err := c.out.Write(buf[:n])
	return err
}

func (c *Conn) readUvarint() (uint64, error) {
	v, err := binary.ReadUvarint(c.in)
	if err == io.EOF {
		return 0, io.ErrUnexpectedEOF
	}
	return v, err
}

func flateCompress(data []byte) ([]byte, error) {
	return flateBelow(data, 0)
}

type limitedFrame struct {
	buf   bytes.Buffer
	limit int
}

func (f *limitedFrame) Write(p []byte) (int, error) {
	if f.limit > 0 && len(p) >= f.limit-f.buf.Len() {
		return 0, io.ErrShortWrite
	}
	return f.buf.Write(p)
}

// A positive limit excludes ties. Once the encoder reaches it, the
// competing representation has won and the rest of the input can be skipped.
func flateBelow(data []byte, limit int) ([]byte, error) {
	level := flate.DefaultCompression
	if len(data) <= 512<<10 {
		level = flate.BestCompression
	}
	frame := limitedFrame{limit: limit}
	fw, err := flate.NewWriter(&frame, level)
	if err != nil {
		return nil, err
	}
	if _, err = fw.Write(data); err == nil {
		err = fw.Close()
	}
	if err == io.ErrShortWrite {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return frame.buf.Bytes(), nil
}

func (c *Conn) writeBytesBest(data []byte) error {
	if len(data) <= 32 {
		if err := c.out.WriteByte(blobRaw); err != nil {
			return err
		}
		if err := c.writeUvarint(uint64(len(data))); err != nil {
			return err
		}
		_, err := c.out.Write(data)
		return err
	}
	comp, err := flateCompress(data)
	if err != nil {
		return err
	}
	if len(comp) < len(data) {
		if err := c.out.WriteByte(blobFlate); err != nil {
			return err
		}
		if err := c.writeUvarint(uint64(len(comp))); err != nil {
			return err
		}
		_, err := c.out.Write(comp)
		return err
	}
	if err := c.out.WriteByte(blobRaw); err != nil {
		return err
	}
	if err := c.writeUvarint(uint64(len(data))); err != nil {
		return err
	}
	_, err = c.out.Write(data)
	return err
}

type chunkedWriter struct{ c *Conn }

func (cw chunkedWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := min(len(p), streamChunk)
		if err := cw.c.writeUvarint(uint64(n)); err != nil {
			return total, err
		}
		if _, err := cw.c.out.Write(p[:n]); err != nil {
			return total, err
		}
		p = p[n:]
		total += n
	}
	return total, nil
}

type chunkedReader struct {
	c    *Conn
	rem  int64
	done bool
}

func (cr *chunkedReader) Read(p []byte) (int, error) {
	if cr.done {
		return 0, io.EOF
	}
	if cr.rem == 0 {
		n, err := cr.c.readUvarint()
		if err != nil {
			return 0, err
		}
		if n == 0 {
			cr.done = true
			return 0, io.EOF
		}
		if n > store.MaxRecord {
			return 0, errors.New("oversized stream chunk")
		}
		cr.rem = int64(n)
	}
	if int64(len(p)) > cr.rem {
		p = p[:cr.rem]
	}
	k, err := cr.c.in.Read(p)
	cr.rem -= int64(k)
	if err == io.EOF && cr.rem > 0 {
		return k, io.ErrUnexpectedEOF
	}
	return k, err
}

func (c *Conn) writeStream(in io.Reader, size int64) error {
	if err := c.out.WriteByte(blobFlateStream); err != nil {
		return err
	}
	if c.scratch == nil {
		c.scratch = make([]byte, 32<<10)
	}
	fw, err := flate.NewWriter(chunkedWriter{c: c}, flate.DefaultCompression)
	if err != nil {
		return err
	}
	n, err := io.CopyBuffer(fw, io.LimitReader(in, size+1), c.scratch)
	if err != nil {
		return err
	}
	if n != size {
		return errors.New("size changed while streaming")
	}
	if err := fw.Close(); err != nil {
		return err
	}
	return c.writeUvarint(0)
}

func (c *Conn) writeFile(path string, f store.File) error {
	return c.writeOutputBlob(nil, path, f, nil)
}

// writeOutputBlob sends f as the smallest of raw, flate, or delta against s.
func (c *Conn) writeOutputBlob(s *store.Store, path string, f store.File, baseCandidates []string) error {
	if f.Size > delta.MaxBytes {
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		return c.writeStream(in, f.Size)
	}
	data, err := readTransfer(path, f.Size)
	if err != nil {
		return err
	}
	defer releaseBuffer(data)
	if s != nil && len(baseCandidates) > 0 && parallelCheck(len(data)) {
		done := make(chan bool, 1)
		go func() { done <- store.Sum(data) == f.Hash }()
		base, hash := outputBase(s, data, f, baseCandidates)
		if !<-done {
			releaseBuffer(base)
			return fmt.Errorf("blob changed for %q", f.Path)
		}
		patch, useDelta := c.deltaPatch(data, base, hash)
		releaseBuffer(base)
		base = nil
		return c.writeBestOutput(data, patch, hash, useDelta)
	}
	if store.Sum(data) != f.Hash {
		return fmt.Errorf("blob changed for %q", f.Path)
	}
	return c.writeOutputData(s, data, f, baseCandidates)
}

func parallelCheck(n int) bool {
	return n >= 128<<10 && runtime.GOMAXPROCS(0) > 1
}

func (c *Conn) writeOutputData(s *store.Store, data []byte, f store.File, baseCandidates []string) error {
	if f.Size == 0 {
		if err := c.out.WriteByte(blobRaw); err != nil {
			return err
		}
		return c.writeUvarint(0)
	}

	base, hash := outputBase(s, data, f, baseCandidates)
	patch, useDelta := c.deltaPatch(data, base, hash)
	releaseBuffer(base)
	base = nil
	return c.writeBestOutput(data, patch, hash, useDelta)
}

func outputBase(s *store.Store, data []byte, f store.File, baseCandidates []string) ([]byte, string) {
	if s != nil && len(baseCandidates) > 0 && f.Size >= 32 {
		var paths []string
		var hashes []string
		var sizes [4]int64
		for _, bh := range baseCandidates {
			p := s.Blob(bh)
			st, err := os.Lstat(p)
			if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > delta.MaxBytes {
				continue
			}
			if f.Size > 8192 && (st.Size()*8 < f.Size || st.Size() > f.Size*8) {
				continue
			}
			sizes[len(paths)] = st.Size()
			paths = append(paths, p)
			hashes = append(hashes, bh)
			if len(paths) >= len(sizes) {
				break
			}
		}
		if idx := delta.PickBestBase(data, paths); idx >= 0 {
			baseBytes, err := readTransfer(paths[idx], sizes[idx])
			if err == nil && store.Sum(baseBytes) == hashes[idx] {
				return baseBytes, hashes[idx]
			}
			releaseBuffer(baseBytes)
		}
	}

	return nil, ""
}

// writeVerifiedOutput encodes and frames an output after the store checks.
func (c *Conn) writeVerifiedOutput(data, base []byte, baseHash string) error {
	patch, useDelta := c.deltaPatch(data, base, baseHash)
	return c.writeBestOutput(data, patch, baseHash, useDelta)
}

func (c *Conn) deltaPatch(data, base []byte, baseHash string) ([]byte, bool) {
	if base == nil {
		return nil, false
	}
	patch, err := c.encoder.Encode(baseHash, base, data)
	if err == nil && sha256.Size+len(patch) < len(data) {
		return patch, true
	}
	return nil, false
}

func (c *Conn) writeBestOutput(data, patch []byte, baseHash string, useDelta bool) error {
	bestMode := blobRaw
	bestPayload := data
	var bestBase []byte
	if useDelta {
		bestMode = blobDelta
		bestBase, _ = hex.DecodeString(baseHash) // checked against store.Sum
		bestPayload = patch
	}

	// Even a 258-byte DEFLATE match needs at least two bits (length
	// and distance). Below this bound a full compression cannot win.
	bestSize := len(bestBase) + len(bestPayload)
	if len(data) > 32 && bestSize > len(data)/(258*4) {
		comp, err := flateBelow(data, bestSize)
		if err != nil {
			return err
		}
		if comp != nil {
			bestMode = blobFlate
			bestPayload = comp
		}
	}
	if err := c.out.WriteByte(bestMode); err != nil {
		return err
	}
	if bestMode == blobDelta {
		if _, err := c.out.Write(bestBase); err != nil {
			return err
		}
	}
	if err := c.writeUvarint(uint64(len(bestPayload))); err != nil {
		return err
	}
	_, err := c.out.Write(bestPayload)
	return err
}

func (c *Conn) readFile(s *store.Store, f store.File) error {
	return c.readBlob(s, f, nil)
}

func (c *Conn) readBlob(s *store.Store, f store.File, allowedBases map[string]store.File) error {
	mode, err := c.in.ReadByte()
	if err != nil {
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	switch mode {
	case blobRaw:
		n, err := c.readUvarint()
		if err != nil {
			return err
		}
		if int64(n) != f.Size {
			return fmt.Errorf("raw blob size mismatch for %q", f.Path)
		}
		return s.Put(f, io.LimitReader(c.in, f.Size))
	case blobFlate:
		n, err := c.readUvarint()
		if err != nil {
			return err
		}
		if n == 0 || n > uint64(store.MaxBytes) || (f.Size > 0 && int64(n) > f.Size+64<<10) {
			return fmt.Errorf("invalid compressed blob length for %q", f.Path)
		}
		lr := &io.LimitedReader{R: c.in, N: int64(n)}
		fr := flate.NewReader(lr)
		putErr := s.Put(f, fr)
		var extra [1]byte
		trail, trailErr := fr.Read(extra[:])
		closeErr := fr.Close()
		if putErr != nil {
			return putErr
		}
		if trail != 0 || trailErr != io.EOF || closeErr != nil || lr.N != 0 {
			return fmt.Errorf("corrupt flate boundary for %q", f.Path)
		}
		return nil
	case blobFlateStream:
		cr := &chunkedReader{c: c}
		fr := flate.NewReader(cr)
		putErr := s.Put(f, fr)
		var extra [1]byte
		trail, trailErr := fr.Read(extra[:])
		closeErr := fr.Close()
		for !cr.done && putErr == nil {
			var sink [1]byte
			if k, rerr := cr.Read(sink[:]); k != 0 || (rerr != nil && rerr != io.EOF) {
				return fmt.Errorf("trailing stream data for %q", f.Path)
			}
		}
		if putErr != nil {
			return putErr
		}
		if trail != 0 || trailErr != io.EOF || closeErr != nil || !cr.done {
			return fmt.Errorf("corrupt stream boundary for %q", f.Path)
		}
		return nil
	case blobDelta:
		if allowedBases == nil || f.Size < 0 || f.Size > delta.MaxBytes {
			return fmt.Errorf("unexpected delta blob for %q", f.Path)
		}
		var rawBase [sha256.Size]byte
		if _, err := io.ReadFull(c.in, rawBase[:]); err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		baseHash := hex.EncodeToString(rawBase[:])
		baseFile, ok := allowedBases[baseHash]
		if !ok {
			return fmt.Errorf("worker selected unadvertised delta base for %q", f.Path)
		}
		n, err := c.readUvarint()
		if err != nil {
			return err
		}
		if n == 0 || n > delta.MaxBytes || int64(n) > f.Size+64<<10 {
			return fmt.Errorf("invalid delta patch length for %q", f.Path)
		}
		patch := make([]byte, n)
		if _, err := io.ReadFull(c.in, patch); err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
		baseBytes, err := readTransfer(s.Blob(baseHash), baseFile.Size)
		if err != nil {
			return err
		}
		defer releaseBuffer(baseBytes)
		verifyBase := func() error {
			if store.Sum(baseBytes) != baseHash {
				return fmt.Errorf("corrupt local delta base %s", baseHash)
			}
			return nil
		}
		var check func() error
		if parallelCheck(len(baseBytes)) {
			// Decode only into private staging until both hashes match.
			done := make(chan struct{})
			var baseErr error
			go func() { baseErr = verifyBase(); close(done) }()
			defer func() { <-done }()
			check = func() error { <-done; return baseErr }
		} else if err := verifyBase(); err != nil {
			return err
		}
		dst := takeBuffer(int(f.Size))
		decoded, err := delta.DecodeInto(dst, baseBytes, patch, f.Size)
		if err != nil {
			releaseBuffer(dst)
			return fmt.Errorf("decode delta for %q: %w", f.Path, err)
		}
		defer releaseBuffer(decoded)
		patch = nil
		return s.PutChecked(f, bytes.NewReader(decoded), check)
	default:
		return fmt.Errorf("unknown blob mode %d for %q", mode, f.Path)
	}
}

// inputPath resolves the source path (allowing symlinked system compilers; hash still governs).
func inputPath(root *os.Root, f store.File) (string, error) {
	if root.Name() != "/" {
		return f.Path, nil
	}
	real, err := filepath.EvalSymlinks("/" + f.Path)
	return strings.TrimPrefix(real, "/"), err
}

func snapshotSmall(root *os.Root, f store.File) ([]byte, error) {
	path, err := inputPath(root, f)
	if err != nil {
		return nil, err
	}
	info, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != f.Size {
		return nil, fmt.Errorf("source changed: %q", f.Path)
	}
	in, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	data := make([]byte, f.Size+1)
	n, err := io.ReadFull(in, data)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	if int64(n) != f.Size || store.Sum(data[:n]) != f.Hash {
		return nil, fmt.Errorf("source changed: %q", f.Path)
	}
	return data[:n], nil
}

// Verify a stable snapshot before sending; spill large embeds to an unlinked temp file.
func (c *Conn) upload(s *store.Store, root *os.Root, f store.File) error {
	path, err := inputPath(root, f)
	if err != nil {
		return err
	}
	if f.Size <= 1<<20 {
		data, err := snapshotSmall(root, f)
		if err != nil {
			return err
		}
		return c.writeBytesBest(data)
	}
	info, err := root.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != f.Size {
		return fmt.Errorf("source changed: %q", f.Path)
	}
	in, err := root.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	snapshot, err := os.CreateTemp(filepath.Join(s.Dir, "tmp"), "upload-*")
	if err != nil {
		return err
	}
	defer snapshot.Close()
	if err := os.Remove(snapshot.Name()); err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, snapshot), io.LimitReader(in, f.Size+1))
	if err != nil {
		return err
	}
	if n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.Hash {
		return fmt.Errorf("source changed: %q", f.Path)
	}
	if _, err := snapshot.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return c.writeStream(snapshot, f.Size)
}

func (c *Conn) uploadBatch(s *store.Store, root *os.Root, needed []store.File) error {
	if len(needed) > 1 {
		var total int64
		allSmall := true
		for _, f := range needed {
			if f.Size > 1<<20 || total+f.Size > solidBatchCap {
				allSmall = false
				break
			}
			total += f.Size
		}
		if allSmall && total > 32 {
			joined := bytes.NewBuffer(make([]byte, 0, total))
			for _, f := range needed {
				data, err := snapshotSmall(root, f)
				if err != nil {
					return err
				}
				joined.Write(data)
			}
			comp, err := flateCompress(joined.Bytes())
			if err != nil {
				return err
			}
			if int64(len(comp)) < total {
				if err := c.out.WriteByte(blobSolid); err != nil {
					return err
				}
				if err := c.writeUvarint(uint64(len(comp))); err != nil {
					return err
				}
				_, err = c.out.Write(comp)
				return err
			}
		}
	}
	for _, f := range needed {
		if err := c.upload(s, root, f); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) readInputBatch(s *store.Store, needed []store.File) error {
	if len(needed) == 0 {
		return nil
	}
	first, err := c.in.Peek(1)
	if err != nil {
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	if first[0] == blobSolid {
		if len(needed) <= 1 {
			return errors.New("unexpected solid input batch")
		}
		var total int64
		for _, f := range needed {
			total += f.Size
			if total > solidBatchCap {
				return errors.New("oversized solid input batch")
			}
		}
		_, _ = c.in.ReadByte()
		n, err := c.readUvarint()
		if err != nil {
			return err
		}
		if n == 0 || n > uint64(total)+64<<10 {
			return errors.New("invalid solid input batch length")
		}
		lr := &io.LimitedReader{R: c.in, N: int64(n)}
		fr := flate.NewReader(lr)
		for _, f := range needed {
			if err := s.Put(f, io.LimitReader(fr, f.Size)); err != nil {
				_ = fr.Close()
				return err
			}
		}
		var extra [1]byte
		trail, trailErr := fr.Read(extra[:])
		closeErr := fr.Close()
		if trail != 0 || trailErr != io.EOF || closeErr != nil || lr.N != 0 {
			return errors.New("corrupt solid input batch boundary")
		}
		return nil
	}
	for _, f := range needed {
		if err := c.readBlob(s, f, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) Start(h Hello) error {
	if err := c.send(h); err != nil {
		return err
	}
	return c.AwaitReady(h)
}

// AwaitReady verifies worker identity after Hello before accepting actions.
func (c *Conn) AwaitReady(h Hello) error {
	var ready Ready
	if err := c.recv(&ready); err != nil {
		return err
	}
	if ready.Error != "" {
		return errors.New(ready.Error)
	}
	if ready.ToolID != h.ToolID {
		return errors.New("worker toolchain differs")
	}
	c.cpus = ready.CPUs
	c.enableDict = true
	return nil
}

// CPUs reports the worker's effective CPU count, or zero for an older peer.
func (c *Conn) CPUs() int { return c.cpus }

type Outcome struct {
	Result                                         store.Result
	RustState                                      *RustStateReport // set if the worker keeps the crate's state
	Cached                                         bool
	Sent, Received                                 int64
	ToolSent                                       int64
	ToolSetup, Connect                             time.Duration
	WireSent, WireReceived, ToolWireSent           int64
	SpareSent, SpareReceived                       int64 // sent unasked although the other side had them
	Send, Receive, Queue, Compile, Schedule, Stage time.Duration
}

// Submit serializes one action; workers may fetch only declared action hashes.
func (c *Conn) Submit(s *store.Store, p zig.Plan) (Outcome, error) {
	connect := c.ConnectTime
	c.ConnectTime = 0
	out, err := c.submit(s, p.Action, p.Dir, p.Files, func(result store.Result) error {
		return checkReply(p.Action, result.Reply)
	})
	out.Connect = connect
	return out, err
}

// SubmitRust asks the worker to keep the crate's incremental state if state is set.
func (c *Conn) SubmitRust(s *store.Store, a rustcompile.Action, state *RustState) (Outcome, error) {
	if a.Toolchain == nil || a.Toolchain.Key() != a.ToolID {
		return Outcome{}, errors.New("missing Rust toolchain manifest")
	}
	if err := c.PrepareRust(s, a.ToolID, *a.Toolchain, a.Files); err != nil {
		return Outcome{}, err
	}
	setup, connect := c.setup, c.ConnectTime
	c.setup, c.ConnectTime = Outcome{}, 0
	out, err := c.submit(s, rustRequest{a, state}, "/", a.Files, func(result store.Result) error {
		_, err := a.CheckResult(result)
		return err
	})
	out.ToolSetup, out.ToolSent, out.ToolWireSent, out.Connect = setup.ToolSetup, setup.ToolSent, setup.ToolWireSent, connect
	return out, err
}

// PrepareNative uploads client compiler files once per connection (cold upload may take minutes).
func (c *Conn) PrepareNative(s *store.Store, id string, t any, files []store.File) error {
	if c.nativeID == id {
		return nil
	}
	start, wireStart := time.Now(), c.outBytes()
	sent, err := c.setupNative(s, t, files)
	if err != nil {
		return err
	}
	c.setup = Outcome{ToolSetup: time.Since(start), ToolSent: sent, ToolWireSent: c.outBytes() - wireStart}
	c.nativeID = id
	return nil
}

func (c *Conn) SubmitCPP(s *store.Store, t cppcompile.Bundle, p cppcompile.Invocation, a cppcompile.Action) (Outcome, error) {
	if err := c.PrepareNative(s, a.ToolID, t, t.Files); err != nil {
		return Outcome{}, err
	}
	setup, connect := c.setup, c.ConnectTime
	c.setup, c.ConnectTime = Outcome{}, 0
	out, err := c.submit(s, c.packCPP(a), "/", a.Files, func(r store.Result) error { _, err := p.CheckResult(r); return err })
	out.ToolSetup, out.ToolSent, out.ToolWireSent, out.Connect = setup.ToolSetup, setup.ToolSent, setup.ToolWireSent, connect
	return out, err
}

func (c *Conn) setupNative(s *store.Store, t any, files []store.File) (int64, error) {
	if err := c.send(t); err != nil {
		return 0, err
	}
	var transfer Outcome
	response, err := c.receiveAnswer(s, "/", files, &transfer)
	sent := transfer.Sent
	if err != nil {
		return sent, err
	}
	if response.Error != "" {
		return sent, fmt.Errorf("compiler toolchain setup: %s", response.Error)
	}
	if response.Failure != "" || response.Hit || len(response.Result.Reply) != 0 || len(response.ReplyHash) != 0 || len(response.Result.Files) != 0 {
		return sent, errors.New("unexpected compiler toolchain setup response")
	}
	return sent, nil
}

func (c *Conn) submit(s *store.Store, action any, dir string, files []store.File, check func(store.Result) error) (out Outcome, err error) {
	if err := store.Validate(files); err != nil {
		return out, err
	}
	return c.exchange(s, action, dir, files, check)
}

func (c *Conn) exchange(s *store.Store, action any, dir string, files []store.File, check func(store.Result) error) (out Outcome, err error) {
	wireIn, wireOut := c.inBytes(), c.outBytes()
	defer func() {
		out.WireReceived = c.inBytes() - wireIn
		out.WireSent = c.outBytes() - wireOut
	}()
	start := time.Now()
	meta := extractActionMeta(action)
	x, payload, err := c.gather(dir, files)
	if err != nil {
		return out, err
	}
	var heldFiles, heldReplies map[string]store.File
	x.Bases, heldFiles = basisFor(s).candidates(s, meta, nil, maxBasisHints)
	x.ReplyBases, heldReplies = basisFor(s).candidates(s, meta, []store.File{{Path: replyBasisExt}}, maxReplyHints)
	if err := c.send(action); err != nil {
		return out, err
	}
	if err := c.send(x); err != nil {
		return out, err
	}
	if _, err := c.out.Write(payload); err != nil {
		return out, err
	}
	if err := c.out.Flush(); err != nil {
		return out, err
	}
	var pushed int64
	for _, f := range x.Files {
		pushed += f.Size
	}
	out.Send = time.Since(start)
	response, err := c.receiveAnswer(s, dir, files, &out)
	if err != nil {
		return out, err
	}
	if _, reading := action.(resultRequest); reading {
		if response.Failure == missingResult && !response.Hit && response.Error == "" &&
			len(response.Result.Files) == 0 && len(response.Result.Reply) == 0 && len(response.ReplyHash) == 0 && response.ReplySize == 0 {
			return out, ErrNoResult
		}
		if !response.Hit {
			return out, errors.New("worker could not read cached result")
		}
	}
	if response.Error != "" {
		if response.Hit || len(response.Need) != 0 || len(response.Result.Reply) != 0 || len(response.ReplyHash) != 0 || len(response.Result.Files) != 0 {
			return out, errors.New("contradictory worker response")
		}
		if response.Failure == failureCPPCPU {
			return out, fmt.Errorf("%w: %w", ErrAction, cppcompile.ErrCPU)
		}
		if response.Failure == failureBusy {
			return out, fmt.Errorf("%w: %w", ErrAction, ErrBusy)
		}
		if response.Failure == failureRustCPU {
			return out, fmt.Errorf("%w: %w", ErrAction, rustcompile.ErrCPU)
		}
		return out, fmt.Errorf("%w: %s", ErrAction, response.Error)
	}
	if response.Failure != "" {
		return out, errors.New("worker failure without an error")
	}
	if err := store.Validate(response.Result.Files); err != nil {
		return out, err
	}
	if response.Spare < 0 || response.Spare > pushed {
		return out, errors.New("invalid worker input report")
	}
	out.SpareSent = response.Spare
	out.Sent += pushed - response.Spare

	before := c.inBytes()
	reply := response.Result.Reply
	var replyFile store.File
	needReply := false
	if len(response.ReplyHash) > 0 {
		if len(reply) > 0 || len(response.ReplyHash) != sha256.Size || response.ReplySize <= 0 || response.ReplySize > store.MaxRecord {
			return out, errors.New("invalid worker reply metadata")
		}
		replyFile = store.File{Path: "reply" + replyBasisExt, Hash: hex.EncodeToString(response.ReplyHash), Size: response.ReplySize}
		if response.PushReply {
			start = time.Now()
			if validBlob(s, replyFile) {
				out.SpareReceived += replyFile.Size
			}
			if err := c.readBlob(s, replyFile, heldReplies); err != nil {
				return out, err
			}
			out.Receive = time.Since(start)
		}
		if validBlob(s, replyFile) {
			data, err := os.ReadFile(s.Blob(replyFile.Hash))
			if err == nil && int64(len(data)) == replyFile.Size && store.Sum(data) == replyFile.Hash {
				reply = data
				if err := check(store.Result{Reply: reply, Files: response.Result.Files}); err != nil {
					return out, err
				}
			} else {
				needReply = true
			}
		} else {
			needReply = true
		}
	} else {
		if response.ReplySize != 0 {
			return out, errors.New("contradictory worker reply")
		}
		if err := check(response.Result); err != nil {
			return out, err
		}
	}

	start = time.Now()
	for _, i := range response.Push {
		f := response.Result.Files[i]
		if validBlob(s, f) {
			out.SpareReceived += f.Size
		}
		if err := c.readBlob(s, f, heldFiles); err != nil {
			return out, err
		}
	}
	if c.inBytes()-before != response.PushBytes {
		return out, errors.New("invalid length of files with worker answer")
	}
	out.Receive += time.Since(start)

	seenHash := make(map[string]bool, len(response.Result.Files))
	var needIdx []int
	var needFiles []store.File
	for i, f := range response.Result.Files {
		if seenHash[f.Hash] {
			continue
		}
		seenHash[f.Hash] = true
		if validBlob(s, f) {
			continue
		}
		needIdx = append(needIdx, i)
		needFiles = append(needFiles, f)
	}

	var fetch fetchReq
	var allowedBases, allowedReplyBases map[string]store.File
	if needReply {
		fetch.NeedReply = true
		fetch.ReplyBases, allowedReplyBases = basisFor(s).candidates(s, meta, []store.File{replyFile}, maxReplyHints)
		maps.Copy(allowedReplyBases, heldReplies) // It may be encoded already.
	}
	if len(needIdx) > 0 {
		fetch.Need = needIdx
		fetch.Bases, allowedBases = basisFor(s).candidates(s, meta, needFiles, maxBasisHints)
		maps.Copy(allowedBases, heldFiles)
	}
	start = time.Now()
	if err := c.send(fetch); err != nil {
		return out, err
	}
	if needReply {
		if err := c.readBlob(s, replyFile, allowedReplyBases); err != nil {
			return out, err
		}
		data, err := os.ReadFile(s.Blob(replyFile.Hash))
		if err != nil {
			return out, err
		}
		reply = data
		if err := check(store.Result{Reply: reply, Files: response.Result.Files}); err != nil {
			return out, err
		}
		basisFor(s).record(meta, []store.File{replyFile})
	} else if replyFile.Hash != "" {
		basisFor(s).record(meta, []store.File{replyFile})
	}
	for _, f := range needFiles {
		if err := c.readBlob(s, f, allowedBases); err != nil {
			return out, err
		}
	}
	out.Receive += time.Since(start)
	for _, f := range response.Result.Files {
		out.Received += f.Size
	}
	basisFor(s).record(meta, response.Result.Files)
	out.Queue, out.Compile, out.Stage = response.Queue, response.Compile, response.Stage
	out.Cached, out.RustState = response.Hit, response.RustState
	out.Result = store.Result{Reply: reply, Files: response.Result.Files}
	return out, nil
}

func (c *Conn) receiveAnswer(s *store.Store, dir string, files []store.File, out *Outcome) (answer, error) {
	var response answer
	if err := c.recv(&response); err != nil {
		return response, err
	}
	if err := response.checkPush(); err != nil {
		return response, err
	}
	if len(response.Need) > 0 {
		if response.Error != "" || response.Failure != "" || response.Hit || len(response.Result.Reply) != 0 ||
			len(response.ReplyHash) != 0 || len(response.Result.Files) != 0 || len(response.Need) > len(files) {
			return response, errors.New("contradictory worker input request")
		}
		inputs := make(map[string]store.File, len(files))
		for _, f := range files {
			inputs[f.Hash] = f
		}
		needed := make([]store.File, 0, len(response.Need))
		for _, hash := range response.Need {
			f, ok := inputs[hash]
			if !ok {
				return response, errors.New("worker requested an undeclared input")
			}
			delete(inputs, hash)
			needed = append(needed, f)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return response, err
		}
		defer root.Close()
		start := time.Now()
		if err := c.uploadBatch(s, root, needed); err != nil {
			return response, err
		}
		if err := c.out.Flush(); err != nil {
			return response, err
		}
		for _, f := range needed {
			out.Sent += f.Size
		}
		out.Send += time.Since(start)
		response = answer{}
		if err := c.recv(&response); err != nil {
			return response, err
		}
		if response.Hit || len(response.Need) > 0 {
			return response, errors.New("unexpected worker response after upload")
		}
		if err := response.checkPush(); err != nil {
			return response, err
		}
	}
	return response, nil
}

// Validate Zig's report independently (resolve Zig 0.16 job-dir paths without client disk I/O).
func checkReply(a zig.Action, data []byte) error {
	report, err := zig.Parse(data, a.Version)
	if err != nil {
		return err
	}
	var root string
	var project bool
	for _, input := range report.Inputs {
		path := input[1:]
		if input[0] == 1 || input[0] == 5 {
			project = true
		}
		if input[0] == 1 && strings.HasPrefix(a.Version, "0.16.") && filepath.IsAbs(path) {
			i := strings.LastIndex(path, "/tmp/job-")
			if i < 0 || filepath.Clean(path) != path {
				return errors.New("invalid absolute worker input")
			}
			job, file, ok := strings.Cut(path[i+len("/tmp/job-"):], "/src/")
			if !ok || job == "" || strings.Trim(job, "0123456789") != "" || file == "" {
				return errors.New("invalid worker input directory")
			}
			jobRoot := strings.TrimSuffix(path, "/"+file)
			if root != "" && jobRoot != root {
				return errors.New("inconsistent worker input directory")
			}
			root = jobRoot
		} else if !fs.ValidPath(path) || path == "." {
			return errors.New("invalid worker input path")
		}
	}
	if !project {
		return errors.New("worker did not report any project inputs")
	}
	if root == "" {
		root = "/src"
	}
	return a.CheckInputs(report, root, "/cache")
}

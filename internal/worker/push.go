package worker

import (
	"bytes"
	"cmp"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"slices"

	"gust/internal/store"
)

// Each side can send small files before the other asks, which saves one round
// trip per job. The receiver never trusts them more than requested files: it
// checks each digest and still asks for whatever is missing.
const (
	pushInputCap   = 128 << 10 // uncompressed source bytes sent with one request
	pushInputFiles = 256
	pushOutputCap  = 4 << 20 // uncompressed output bytes sent with one answer
)

type pushedFile struct {
	Hash []byte `json:"h"`
	Size int64  `json:"s"`
}

// extras follows every action. Length counts the compressed contents of Files,
// which follow as one stream. Bases and ReplyBases name files the client holds,
// by digest prefix, so that the worker can send differences without asking.
type extras struct {
	Files      []pushedFile `json:"f,omitempty"`
	Length     int64        `json:"l,omitempty"`
	Bases      []byte       `json:"b,omitempty"`
	ReplyBases []byte       `json:"r,omitempty"`
}

func validHints(bases, replies []byte) bool {
	return len(bases)%prefixBytes == 0 && len(bases) <= maxBasisHints*prefixBytes &&
		len(replies)%prefixBytes == 0 && len(replies) <= maxReplyHints*prefixBytes
}

func hinted(packed []byte, hash string) bool {
	for p := range slices.Chunk(packed, prefixBytes) {
		if hex.EncodeToString(p) == hash[:2*prefixBytes] {
			return true
		}
	}
	return false
}

// Offer names inputs of the next action that the worker may lack.
func (c *Conn) Offer(files []store.File) { c.offered = files }

// gather reads the small offered files. If they exceed the limit, the most
// recently changed ones go first, because a kept worker lacks only those.
// A file that changed is left out. The worker asks for it if it needs it.
func (c *Conn) gather(dir string, files []store.File) (x extras, payload []byte, err error) {
	offered := make(map[string]bool, len(c.offered))
	for _, f := range c.offered {
		offered[f.Hash] = true
	}
	c.offered = nil
	if len(offered) == 0 {
		return x, nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return x, nil, nil
	}
	defer root.Close()
	var small []store.File
	var total int64
	for _, f := range files {
		if offered[f.Hash] && f.Size <= pushInputCap {
			small = append(small, f)
			total += f.Size
		}
		delete(offered, f.Hash)
	}
	if total > pushInputCap || len(small) > pushInputFiles {
		changed := make(map[string]int64, len(small))
		for _, f := range small {
			if path, err := inputPath(root, f); err == nil {
				if info, err := root.Lstat(path); err == nil {
					changed[f.Hash] = info.ModTime().UnixNano()
				}
			}
		}
		slices.SortStableFunc(small, func(a, b store.File) int {
			return cmp.Compare(changed[b.Hash], changed[a.Hash])
		})
	}
	var joined []byte
	for _, f := range small {
		if int64(len(joined))+f.Size > pushInputCap || len(x.Files) == pushInputFiles {
			continue
		}
		data, err := snapshotSmall(root, f)
		if err != nil {
			continue
		}
		hash, err := hex.DecodeString(f.Hash)
		if err != nil {
			return x, nil, err
		}
		joined = append(joined, data...)
		x.Files = append(x.Files, pushedFile{hash, f.Size})
	}
	if len(x.Files) == 0 {
		return x, nil, nil
	}
	payload, err = flateCompress(joined)
	x.Length = int64(len(payload))
	return x, payload, err
}

// receiveAction reads an action and the files sent with it. Reading both first
// keeps the stream usable when the worker rejects the action or already has
// its result. Nothing is stored here.
func (c *Conn) receiveAction(action any) error {
	c.extras, c.pushed, c.spare = extras{}, nil, 0
	if err := c.recv(action); err != nil {
		return err
	}
	var x extras
	if err := c.recv(&x); err != nil {
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	if len(x.Files) > pushInputFiles || (len(x.Files) == 0) != (x.Length == 0) || !validHints(x.Bases, x.ReplyBases) {
		return errors.New("invalid files with request")
	}
	var total int64
	seen := make(map[string]bool, len(x.Files))
	for _, f := range x.Files {
		if len(f.Hash) != sha256.Size || seen[string(f.Hash)] || f.Size < 0 || f.Size > pushInputCap-total {
			return errors.New("invalid files with request")
		}
		seen[string(f.Hash)] = true
		total += f.Size
	}
	if x.Length < 0 || x.Length > total+4<<10 {
		return errors.New("invalid files with request")
	}
	if x.Length > 0 {
		c.pushed = make([]byte, x.Length)
		if _, err := io.ReadFull(c.in, c.pushed); err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
	c.extras, c.spare = x, total
	return nil
}

// storePushed keeps only declared inputs that the store lacks.
func (c *Conn) storePushed(s *store.Store, inputs []store.File) error {
	if c.pushed == nil {
		return nil
	}
	data := bytes.NewReader(c.pushed)
	c.pushed = nil
	declared := make(map[string]store.File, len(inputs))
	for _, f := range inputs {
		declared[f.Hash] = f
	}
	fr := flate.NewReader(data)
	defer fr.Close()
	for _, p := range c.extras.Files {
		f, ok := declared[hex.EncodeToString(p.Hash)]
		if !ok || f.Size != p.Size || validBlob(s, f) {
			if _, err := io.CopyN(io.Discard, fr, p.Size); err != nil {
				return errors.New("truncated files with request")
			}
			continue
		}
		if err := s.Put(f, io.LimitReader(fr, f.Size)); err != nil {
			return err
		}
		c.spare -= f.Size
	}
	var extra [1]byte
	if n, err := fr.Read(extra[:]); n != 0 || err != io.EOF || data.Len() != 0 {
		return errors.New("corrupt files with request")
	}
	return nil
}

// choosePush announces outputs to send with the answer. It leaves out files
// that the client says it holds and whatever exceeds the limit.
func (c *Conn) choosePush(reply *answer, replyFile store.File) {
	left := int64(pushOutputCap)
	if replyFile.Hash != "" && replyFile.Size <= left && !hinted(c.extras.ReplyBases, replyFile.Hash) {
		reply.PushReply = true
		left -= replyFile.Size
	}
	seen := make(map[string]bool, len(reply.Result.Files))
	for i, f := range reply.Result.Files {
		if seen[f.Hash] || f.Size > left || hinted(c.extras.Bases, f.Hash) {
			continue
		}
		seen[f.Hash] = true
		reply.Push = append(reply.Push, i)
		left -= f.Size
	}
}

// checkPush rejects an announcement the worker could not have made.
func (a answer) checkPush() error {
	left := int64(pushOutputCap)
	if a.PushReply {
		left -= a.ReplySize
	}
	last := -1
	valid := !a.PushReply || len(a.ReplyHash) != 0
	for _, i := range a.Push {
		if i <= last || i >= len(a.Result.Files) {
			return errors.New("invalid files with worker answer")
		}
		last = i
		left -= a.Result.Files[i].Size
		valid = valid && left >= 0
	}
	if !valid || left < 0 || (a.PushReply || len(a.Push) != 0) && (a.Error != "" || a.Failure != "" || len(a.Need) != 0) {
		return errors.New("invalid files with worker answer")
	}
	return nil
}

package worker

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gust/internal/store"
	"gust/internal/zig"
)

// Serve owns no listening socket. Its parent is the authenticated SSH session.
func Serve(ctx context.Context, s *store.Store, in io.Reader, out io.Writer) error {
	c := NewConn(in, out)
	var h Hello
	if err := c.recv(&h); err != nil {
		return err
	}
	if h.Protocol != Protocol || !store.ValidHash(h.ToolID) {
		return c.send(Ready{Error: "invalid worker handshake"})
	}
	switch h.Compiler {
	case "c3c":
		return c.serveC3(ctx, s, h)
	case "cache":
		return c.serveCache(s, h)
	case "zig-result":
		return c.serveZigResults(s, h)
	case "go":
		return c.serveGo(ctx, s, h)
	case "gcc":
		return c.serveCPP(ctx, s, h)
	case "hare":
		return c.serveHare(ctx, s, h)
	case "rustc":
		return c.serveRust(ctx, s, h)
	case "":
	default:
		return c.send(Ready{Error: "unknown worker compiler"})
	}
	t, err := resolveTool(ctx, s, h)
	if err != nil {
		return c.send(Ready{Error: err.Error()})
	}
	if err := c.send(Ready{ToolID: h.ToolID, CPUs: compileSlots()}); err != nil {
		return err
	}
	c.enableDict = true
	sources := &zig.Sources{Cache: s.Dir}
	for {
		var a zig.Action
		if err := c.receiveAction(&a); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := c.process(ctx, s, h, t, a, sources); err != nil {
			return err
		}
	}
}

func (c *Conn) process(ctx context.Context, s *store.Store, h Hello, t zig.Tool, a zig.Action, sources *zig.Sources) error {
	if a.ToolID != h.ToolID || a.Version != h.Version || !zig.IsCompile(a.Args) || store.Validate(a.Files) != nil {
		return c.send(answer{Error: "invalid compile request"})
	}
	if err := sources.CheckCLibrary(t, a); err != nil {
		return c.send(answer{Error: err.Error()})
	}
	key := a.Key()
	result, hit := s.Lookup(key)
	var reply answer
	var snapshots map[string][]byte
	if hit {
		// Lookup verifies the action record and blob sizes. A same-size
		// damaged blob would otherwise poison every retry from every client.
		hit = checkReply(a, result.Reply) == nil
		if hit {
			snapshots, hit = verifyOutputs(s, result.Files)
		}
	}
	if !hit {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		if err := c.receiveInputs(ctx, s, a.Files); err != nil {
			return err
		}
		staging := time.Now()
		work, err := os.MkdirTemp(filepath.Join(s.Dir, "tmp"), "job-*")
		if err != nil {
			return c.send(answer{Error: err.Error()})
		}
		defer os.RemoveAll(work)
		dir := filepath.Join(work, "src")
		if err := s.Stage(a.Files, dir); err != nil {
			return c.send(answer{Error: err.Error()})
		}
		// Validate the portable command on the worker too. Use an independent
		// cache directory, preserving any generated sources staged under src.
		if err := validate(t, a, dir, sources); err != nil {
			return c.send(answer{Error: err.Error()})
		}
		cache := filepath.Join(work, "cache")
		if a.Args[0] == "build-lib" {
			cache, err = libraryCache(dir)
			if err != nil {
				return c.send(answer{Error: err.Error()})
			}
		}
		queued := time.Now()
		reply.Stage = queued.Sub(staging)
		result, err = withCompileSlot(ctx, s, func() (store.Result, error) {
			start := time.Now()
			reply.Queue = start.Sub(queued)
			defer func() { reply.Compile = time.Since(start) }()
			return a.Compile(ctx, t, dir, cache, s)
		})
		if err != nil {
			return c.send(answer{Error: err.Error()})
		}
		// The key names the toolchain that opened this connection.
		if err := sources.SameFiles(t, h.ToolID); err != nil {
			return c.send(answer{Error: err.Error()})
		}
		if err := s.Save(key, result); err != nil {
			return c.send(answer{Error: err.Error()})
		}
	}
	reply.Result, reply.Hit = result, hit
	return c.sendResult(s, reply, snapshots)
}

// Zig records the absolute job path in archive members if its cache is
// outside the working directory. Never reuse a staged source directory.
func libraryCache(dir string) (string, error) {
	base := filepath.Join(dir, ".zig-cache")
	path := base
	for i := 1; ; i++ {
		err := os.Mkdir(path, 0700)
		if !os.IsExist(err) {
			return path, err
		}
		if i > store.MaxFiles {
			return "", errors.New("too many Zig cache directories")
		}
		path = fmt.Sprintf("%s-%d", base, i)
	}
}

// Keep verified bytes only until the fetch for this action. A damaged file
// invalidates the entire hit, including any snapshots already collected.
func verifyOutputs(s *store.Store, files []store.File) (map[string][]byte, bool) {
	data, err := checkedOutputs(s, files)
	return data, err == nil
}

func checkedOutputs(s *store.Store, files []store.File) (map[string][]byte, error) {
	remaining := int64(16 << 20)
	var snapshots map[string][]byte
	for _, f := range files {
		if data, ok := snapshots[f.Hash]; ok {
			if int64(len(data)) != f.Size {
				return nil, store.ErrContent
			}
			continue
		}
		path := s.Blob(f.Hash)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() != f.Size {
			return nil, store.ErrContent
		}
		if f.Size <= 0 || f.Size > remaining {
			got, err := store.Describe(path, f.Path)
			if err != nil {
				return nil, err
			}
			if got.Hash != f.Hash || got.Size != f.Size {
				return nil, store.ErrContent
			}
			continue
		}
		in, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		data := make([]byte, f.Size+1)
		n, err := io.ReadFull(in, data)
		in.Close()
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return nil, err
		}
		if int64(n) != f.Size || store.Sum(data[:n]) != f.Hash {
			return nil, store.ErrContent
		}
		if snapshots == nil {
			snapshots = make(map[string][]byte)
		}
		snapshots[f.Hash] = data[:n:n]
		remaining -= f.Size
	}
	return snapshots, nil
}

func (c *Conn) sendResult(s *store.Store, reply answer, snapshots map[string][]byte) error {
	return c.writeResult(s, reply, snapshots, true)
}

func (c *Conn) writeResult(s *store.Store, reply answer, snapshots map[string][]byte, rememberReply bool) error {
	var replyFile store.File
	replyData := reply.Result.Reply
	if len(reply.Result.Reply) > inlineReplyCap {
		replyHash := store.Sum(reply.Result.Reply)
		replyFile = store.File{Path: "reply" + replyBasisExt, Hash: replyHash, Size: int64(len(reply.Result.Reply))}
		if rememberReply && !validBlob(s, replyFile) {
			if err := s.Put(replyFile, bytes.NewReader(reply.Result.Reply)); err != nil {
				return c.send(answer{Error: err.Error()})
			}
		}
		rawReplyHash, err := hex.DecodeString(replyHash)
		if err != nil {
			return c.send(answer{Error: err.Error()})
		}
		reply.Result.Reply = nil
		reply.ReplyHash = rawReplyHash
		reply.ReplySize = replyFile.Size
	}
	reply.Spare = c.spare
	resolveBases := func(packed []byte) []string {
		var out []string
		seen := make(map[string]bool)
		for off := 0; off+prefixBytes <= len(packed); off += prefixBytes {
			if hash, _, ok := resolvePrefix(s, packed[off:off+prefixBytes]); ok && !seen[hash] {
				seen[hash] = true
				out = append(out, hash)
			}
		}
		return out
	}
	replyBases, bases := resolveBases(c.extras.ReplyBases), resolveBases(c.extras.Bases)
	write := func(idx int) error {
		if idx < 0 {
			return c.writeOutputData(s, replyData, replyFile, replyBases)
		}
		f := reply.Result.Files[idx]
		if data, ok := snapshots[f.Hash]; ok {
			delete(snapshots, f.Hash)
			return c.writeOutputData(s, data, f, bases)
		}
		return c.writeOutputBlob(s, s.Blob(f.Hash), f, bases)
	}
	encoded, err := c.encodeOutputs(&reply, replyFile, write)
	if err != nil {
		return err
	}
	if err := c.send(reply); err != nil {
		return err
	}
	if reply.PushReply {
		if _, err := c.out.Write(encoded[-1]); err != nil {
			return err
		}
		delete(encoded, -1)
	}
	for _, idx := range reply.Push {
		if _, err := c.out.Write(encoded[idx]); err != nil {
			return err
		}
		delete(encoded, idx)
	}
	if err := c.out.Flush(); err != nil {
		return err
	}

	var fetch fetchReq
	if err := c.recv(&fetch); err != nil {
		return err
	}
	if len(fetch.Need) > len(reply.Result.Files) || !validHints(fetch.Bases, fetch.ReplyBases) ||
		(fetch.NeedReply && replyFile.Hash == "") {
		return errors.New("invalid client fetch request")
	}
	if !fetch.NeedReply && len(fetch.Need) == 0 {
		return nil
	}
	seenIdx := make(map[int]bool, len(fetch.Need))
	for _, idx := range fetch.Need {
		if idx < 0 || idx >= len(reply.Result.Files) || seenIdx[idx] {
			return errors.New("invalid client fetch index")
		}
		seenIdx[idx] = true
	}

	replyBases, bases = resolveBases(fetch.ReplyBases), resolveBases(fetch.Bases)
	need := fetch.Need
	if fetch.NeedReply {
		need = append([]int{-1}, need...)
	}
	for _, idx := range need {
		if data, ok := encoded[idx]; ok {
			if _, err := c.out.Write(data); err != nil {
				return err
			}
			delete(encoded, idx)
		} else if err := write(idx); err != nil {
			return err
		}
	}
	return c.out.Flush()
}

func validBlob(s *store.Store, f store.File) bool {
	if !s.Has(f) {
		return false
	}
	got, err := store.Describe(s.Blob(f.Hash), f.Path)
	return err == nil && got.Hash == f.Hash && got.Size == f.Size
}

func validate(t zig.Tool, a zig.Action, dir string, sources *zig.Sources) error {
	// Worker arguments are already normalized. Replanning must be idempotent,
	// and SOURCE_DATE_EPOCH must come from the action rather than the worker.
	plan := zig.PlanWorker
	if a.CLibrary != "" {
		plan = sources.PlanCObject
	}
	p, err := plan(t, a, dir)
	if err != nil {
		return fmt.Errorf("validate worker request: %w", err)
	}
	if p.Key() != a.Key() {
		return errors.New("worker plan differs from client plan")
	}
	for _, arg := range a.Args {
		if strings.IndexByte(arg, 0) >= 0 {
			return errors.New("invalid worker argument")
		}
	}
	return nil
}

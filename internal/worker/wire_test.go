package worker

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gust/internal/delta"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/zig"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func artifact(name, content string) store.File {
	return store.File{Path: name, Hash: store.Sum([]byte(content)), Size: int64(len(content))}
}

// Build protocol messages independently of the compiler adapter.
func zigReply(version string, inputs ...string) []byte {
	var data []byte
	add := func(tag uint32, body []byte) {
		data = binary.LittleEndian.AppendUint32(data, tag)
		data = binary.LittleEndian.AppendUint32(data, uint32(len(body)))
		data = append(data, body...)
	}
	add(0, []byte(version))
	if len(inputs) != 0 {
		add(6, []byte(strings.Join(inputs, "\x00")))
	}
	add(2, make([]byte, 17))
	add(1, make([]byte, 8))
	return data
}

func packet(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := NewConn(nil, &buf).send(v); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPipelinedGreetingMatchesStart(t *testing.T) {
	for _, compiler := range []string{"", "rustc", "gcc", "cache"} {
		h := Hello{Protocol: Protocol, Compiler: compiler, Version: "0.17.1", ToolID: store.Sum(nil)}
		frame, err := h.Frame()
		if err != nil || !bytes.Equal(frame, packet(t, h)) {
			t.Fatalf("%q greeting changed: %v", compiler, err)
		}
	}
}

func rawHash(t *testing.T, hexHash string) []byte {
	t.Helper()
	b, err := hex.DecodeString(hexHash)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func compressed(t *testing.T, content string) []byte {
	t.Helper()
	var comp bytes.Buffer
	w, err := flate.NewWriter(&comp, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.WriteByte(blobFlate)
	var v [binary.MaxVarintLen64]byte
	out.Write(v[:binary.PutUvarint(v[:], uint64(comp.Len()))])
	out.Write(comp.Bytes())
	return out.Bytes()
}

func plan(t *testing.T) zig.Plan {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.zig"), []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	return zig.Plan{Dir: dir, Cache: filepath.Join(dir, ".zig-cache"), Action: zig.Action{
		ToolID: store.Sum([]byte("tool")), Version: "0.17.1",
		Args:  []string{"build-obj", "-target", "x86_64-linux-musl", "-mcpu", "baseline", "main.zig"},
		Files: []store.File{artifact("main.zig", "source")},
	}}
}

func TestRejectBrokenFrames(t *testing.T) {
	valid := packet(t, Ready{ToolID: "tool"})
	for i := range len(valid) {
		if err := NewConn(bytes.NewReader(valid[:i]), nil).recv(&Ready{}); err == nil {
			t.Fatalf("accepted frame cut at %d/%d", i, len(valid))
		}
	}
	for _, n := range []uint32{0, store.MaxRecord + 1, ^uint32(0)} {
		wire := binary.BigEndian.AppendUint32(nil, n)
		if err := NewConn(bytes.NewReader(wire), nil).recv(&Ready{}); err == nil || errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("did not reject illegal length %d before reading body: %v", n, err)
		}
	}
	valid[len(valid)-1] = '!'
	if err := NewConn(bytes.NewReader(valid), nil).recv(&Ready{}); err == nil {
		t.Fatal("accepted invalid JSON")
	}
}

func TestMembersAndFollowingControlMessage(t *testing.T) {
	s := testStore(t)
	var wire bytes.Buffer
	c := NewConn(nil, &wire)
	var files []store.File
	for _, data := range []string{"", strings.Repeat("source", 25000), "next"} {
		f := artifact("input", data)
		path := filepath.Join(t.TempDir(), f.Path)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := c.writeFile(path, f); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if err := c.send(Ready{ToolID: "marker"}); err != nil {
		t.Fatal(err)
	}
	c = NewConn(&wire, nil)
	for _, f := range files {
		if err := c.readFile(s, f); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(s.Blob(f.Hash))
		if err != nil || store.Sum(b) != f.Hash {
			t.Fatalf("bad blob: %v", err)
		}
	}
	var next Ready
	if err := c.recv(&next); err != nil || next.ToolID != "marker" {
		t.Fatalf("lost next frame: %+v %v", next, err)
	}
}

func TestDamagedMembersNeverPublish(t *testing.T) {
	s := testStore(t)
	f := artifact("x", "hello")
	data := compressed(t, "hello")
	bad := slices.Clone(data)
	bad[len(bad)-1] ^= 1
	for _, member := range [][]byte{data[:1], data[:len(data)-1], bad, compressed(t, "hell"), compressed(t, "world"), compressed(t, strings.Repeat("a", 1<<20)), {99, 0}} {
		if err := NewConn(bytes.NewReader(member), nil).readFile(s, f); err == nil || s.Has(f) {
			t.Fatal("damaged blob was accepted")
		}
	}
}

func TestRejectUnadvertisedAndCorruptDelta(t *testing.T) {
	s := testStore(t)
	base := artifact("base", "hello world from base")
	target := artifact("target", "hello world from target")
	if err := s.Put(base, strings.NewReader("hello world from base")); err != nil {
		t.Fatal(err)
	}
	patch, err := delta.Encode([]byte("hello world from base"), []byte("hello world from target"))
	if err != nil {
		t.Fatal(err)
	}
	buildDeltaFrame := func(baseHash string, p []byte) []byte {
		var buf bytes.Buffer
		buf.WriteByte(blobDelta)
		buf.Write(rawHash(t, baseHash))
		var v [binary.MaxVarintLen64]byte
		buf.Write(v[:binary.PutUvarint(v[:], uint64(len(p)))])
		buf.Write(p)
		return buf.Bytes()
	}

	frame := buildDeltaFrame(base.Hash, patch)
	if err := NewConn(bytes.NewReader(frame), nil).readBlob(s, target, map[string]store.File{}); err == nil || s.Has(target) {
		t.Fatal("accepted unadvertised delta base")
	}
	badPatch := slices.Clone(patch)
	badPatch[len(badPatch)-1] ^= 0xff
	allowed := map[string]store.File{base.Hash: base}
	if err := NewConn(bytes.NewReader(buildDeltaFrame(base.Hash, badPatch)), nil).readBlob(s, target, allowed); err == nil || s.Has(target) {
		t.Fatal("accepted corrupt delta patch")
	}
	if err := NewConn(bytes.NewReader(frame), nil).readBlob(s, target, allowed); err != nil || !s.Has(target) {
		t.Fatalf("rejected valid delta: %v", err)
	}
}

func TestParallelDeltaVerification(t *testing.T) {
	old := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(old)
	source, dest := testStore(t), testStore(t)
	base := transferFixture()
	data := bytes.Clone(base)
	data[4096]++
	baseFile, target := artifact("base", string(base)), artifact("target", string(data))
	for _, s := range []*store.Store{source, dest} {
		if err := s.Put(baseFile, bytes.NewReader(base)); err != nil {
			t.Fatal(err)
		}
	}
	path := source.Blob(target.Hash)
	if err := source.Put(target, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	tx := NewConn(nil, &wire)
	send := func() error { return tx.writeOutputBlob(source, path, target, []string{baseFile.Hash}) }
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if err := tx.out.Flush(); err != nil {
		t.Fatal(err)
	}
	if wire.Bytes()[0] != blobDelta {
		t.Fatal("expected delta frame")
	}
	// A changed byte in an unused region must invalidate the base even
	// when the reconstructed target still has the expected hash.
	var patch bytes.Buffer
	patch.WriteByte(blobDelta)
	patch.Write(rawHash(t, baseFile.Hash))
	extra, err := delta.Encode(nil, data)
	if err != nil {
		t.Fatal(err)
	}
	patch.Write(binary.AppendUvarint(nil, uint64(len(extra))))
	patch.Write(extra)
	allowed := map[string]store.File{baseFile.Hash: baseFile}
	if err := os.WriteFile(dest.Blob(baseFile.Hash), data, 0600); err != nil {
		t.Fatal(err)
	}
	err = NewConn(&patch, nil).readBlob(dest, target, allowed)
	if err == nil || !strings.Contains(err.Error(), "corrupt local delta base") || dest.Has(target) {
		t.Fatalf("failed base check: %v", err)
	}
	if err := dest.Put(baseFile, bytes.NewReader(base)); err != nil {
		t.Fatal(err)
	}
	if err := NewConn(&wire, nil).readBlob(dest, target, allowed); err != nil || !validBlob(dest, target) {
		t.Fatalf("verified round trip: %v", err)
	}
	if err := os.WriteFile(path, base, 0600); err != nil {
		t.Fatal(err)
	}
	before := tx.outBytes()
	if err := send(); err == nil || tx.outBytes() != before {
		t.Fatal("sent a corrupt output")
	}
}

func TestControlFrameDictCompression(t *testing.T) {
	var files []store.File
	for i := range 200 {
		name := "src/module/file_" + string(rune('a'+(i%26))) + "_" + string(rune('0'+(i/26))) + ".zig"
		files = append(files, store.File{Path: name, Hash: store.Sum([]byte(name)), Size: int64(1000 + i)})
	}
	a1 := zig.Action{ToolID: store.Sum(nil), Version: "0.17.1", Args: []string{"build-obj", "-target", "x86_64-linux-musl", "-mcpu", "baseline", "-Odebug"}, Files: files}
	a2 := a1
	a2.Files = slices.Clone(files)
	a2.Files[0].Hash = store.Sum([]byte("edited"))

	var wire bytes.Buffer
	tx := NewConn(nil, &wire)
	tx.enableDict = true
	if err := tx.send(a1); err != nil {
		t.Fatal(err)
	}
	firstLen := wire.Len()
	if err := tx.send(a2); err != nil {
		t.Fatal(err)
	}
	secondLen := wire.Len() - firstLen
	if secondLen >= firstLen/5 {
		t.Fatalf("expected strong dict compression on 2nd action: first=%d second=%d", firstLen, secondLen)
	}
	rx := NewConn(&wire, nil)
	rx.enableDict = true
	var got1, got2 zig.Action
	if err := rx.recv(&got1); err != nil || len(got1.Files) != 200 {
		t.Fatalf("recv 1: %v", err)
	}
	if err := rx.recv(&got2); err != nil || got2.Files[0].Hash != a2.Files[0].Hash {
		t.Fatalf("recv 2: %v", err)
	}
}

func TestSolidInputBatchRoundTrip(t *testing.T) {
	dir := t.TempDir()
	client, server := testStore(t), testStore(t)
	var files []store.File
	for _, name := range []string{"a.zig", "b.zig", "c.zig"} {
		body := strings.Repeat("const std = @import(\"std\"); pub fn "+name+"() void {}\n", 50)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		files = append(files, artifact(name, body))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var wire bytes.Buffer
	tx := NewConn(nil, &wire)
	if err := tx.uploadBatch(client, root, files); err != nil {
		t.Fatal(err)
	}
	if err := tx.out.Flush(); err != nil {
		t.Fatal(err)
	}
	if wire.Bytes()[0] != blobSolid {
		t.Fatalf("expected solid batch mode, got %d", wire.Bytes()[0])
	}
	rx := NewConn(&wire, nil)
	if err := rx.readInputBatch(server, files); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !validBlob(server, f) {
			t.Fatalf("missing or invalid blob %s", f.Path)
		}
	}
}

func TestRejectAmbiguousWorkerRequestBeforeUpload(t *testing.T) {
	p := plan(t)
	id := p.Files[0].Hash
	s := testStore(t)
	cases := map[string]answer{
		"undeclared":             {Need: []string{store.Sum(nil)}},
		"undeclared after valid": {Need: []string{id, store.Sum(nil)}},
		"duplicate":              {Need: []string{id, id}},
		"error with request":     {Error: "failed", Need: []string{id}},
		"request on hit":         {Hit: true, Need: []string{id}},
		"rejection with hit":     {Hit: true, Error: "failed"},
	}
	for _, name := range slices.Sorted(maps.Keys(cases)) {
		t.Run(name, func(t *testing.T) {
			a := cases[name]
			var sent bytes.Buffer
			c := NewConn(bytes.NewReader(packet(t, a)), &sent)
			out, err := c.Submit(s, p)
			if err == nil || errors.Is(err, ErrAction) || out.Sent != 0 || !bytes.Equal(sent.Bytes(), append(packet(t, p.Action), packet(t, extras{})...)) || c.out.Buffered() != 0 {
				t.Fatalf("malformed request accepted or source bytes sent: %+v, %v", out, err)
			}
		})
	}
}

func TestStaleAndEscapingSourcesNeverUpload(t *testing.T) {
	for _, kind := range []string{"edit", "symlink", "parent symlink", "traversal"} {
		t.Run(kind, func(t *testing.T) {
			s, p := testStore(t), plan(t)
			file := filepath.Join(p.Dir, "main.zig")
			outside := t.TempDir()
			other := filepath.Join(outside, "main.zig")
			if err := os.WriteFile(other, []byte("source"), 0600); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "edit":
				if err := os.WriteFile(file, []byte("secret"), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, file); err != nil {
					t.Fatal(err)
				}
			case "parent symlink":
				if err := os.Symlink(outside, filepath.Join(p.Dir, "linked")); err != nil {
					t.Fatal(err)
				}
				p.Files[0].Path = "linked/main.zig"
			case "traversal":
				p.Files[0].Path = "../main.zig"
			}
			var sent bytes.Buffer
			c := NewConn(bytes.NewReader(packet(t, answer{Need: []string{p.Files[0].Hash}})), &sent)
			out, err := c.Submit(s, p)
			if err == nil || out.Sent != 0 || sent.Len() > len(packet(t, p.Action))+len(packet(t, extras{})) || c.out.Buffered() != 0 {
				t.Fatalf("stale input uploaded: %+v %v", out, err)
			}
		})
	}
}

func TestRejectionPreservesBoundaries(t *testing.T) {
	p, s := plan(t), testStore(t)
	rejected := packet(t, answer{Error: "compile failed"})
	request := packet(t, answer{Need: []string{p.Files[0].Hash}})
	data := bytes.Join([][]byte{rejected, request, rejected}, nil)
	c := NewConn(bytes.NewReader(data), io.Discard)
	for _, size := range []int64{0, p.Files[0].Size} {
		got, err := c.Submit(s, p)
		if !errors.Is(err, ErrAction) || got.Sent != size {
			t.Fatalf("rejection after %d bytes: %+v %v", size, got, err)
		}
	}
	if _, err := c.Submit(s, p); !errors.Is(err, io.EOF) {
		t.Fatalf("trailing response: %v", err)
	}
}

func TestRustCPUFailureIsCompleteRejection(t *testing.T) {
	p, s := plan(t), testStore(t)
	r := answer{Error: "incompatible CPU", Failure: failureRustCPU}
	c := NewConn(bytes.NewReader(packet(t, r)), io.Discard)
	_, err := c.Submit(s, p)
	if !errors.Is(err, ErrAction) || !errors.Is(err, rustcompile.ErrCPU) {
		t.Fatalf("CPU error must be handled as a complete action rejection: %v", err)
	}
}

func TestNoSecondRequest(t *testing.T) {
	p, s := plan(t), testStore(t)
	need := packet(t, answer{Need: []string{p.Files[0].Hash}})
	for _, next := range []answer{{Need: []string{p.Files[0].Hash}}, {Hit: true}, {Error: "failed", Need: []string{"extra"}}} {
		c := NewConn(bytes.NewReader(append(slices.Clone(need), packet(t, next)...)), io.Discard)
		got, err := c.Submit(s, p)
		if err == nil || errors.Is(err, ErrAction) || got.Sent != p.Files[0].Size {
			t.Fatalf("ambiguous final response: %v %v", got, err)
		}
	}
}

func TestWorkerOutputChecks(t *testing.T) {
	file := artifact("unit.o", "binary")
	p := plan(t)
	cases := map[string]struct {
		version string
		inputs  []string
		ok      bool
	}{
		"normal":             {"0.17.1", []string{"\x05main.zig", "\x02std/std.zig"}, true},
		"legacy":             {"0.16.0", []string{"\x01main.zig", "\x01/cache/tmp/job-123/src/main.zig"}, true},
		"legacy-unknown":     {"0.16.0", []string{"\x01/cache/tmp/job-123/src/unknown.zig"}, false},
		"legacy-mixed-jobs":  {"0.16.0", []string{"\x01/cache/tmp/job-1/src/main.zig", "\x01/cache/tmp/job-2/src/main.zig"}, false},
		"legacy-wrong-root":  {"0.16.0", []string{"\x01/cache/tmp/job-not-a-number/src/main.zig"}, false},
		"unknown":            {"0.17.1", []string{"\x05unknown.zig"}, false},
		"no-project":         {"0.17.1", []string{"\x02std/std.zig"}, false},
		"unverified-runtime": {"0.17.1", []string{"\x05main.zig", "\x02libc/inc.h"}, false},
		"traversal":          {"0.17.1", []string{"\x05main.zig", "\x04b/../builtin.zig"}, false},
		"empty":              {"0.17.1", nil, false},
	}
	for _, name := range slices.Sorted(maps.Keys(cases)) {
		t.Run(name, func(t *testing.T) {
			tt := cases[name]
			s := testStore(t)
			p := p
			p.Version = tt.version
			response := answer{Hit: true, Result: store.Result{Reply: zigReply(tt.version, tt.inputs...), Files: []store.File{file}}}
			wire := append(packet(t, response), compressed(t, "binary")...)
			out, err := NewConn(bytes.NewReader(wire), io.Discard).Submit(s, p)
			if (err == nil) != tt.ok || s.Has(file) != tt.ok || (tt.ok && (!out.Cached || out.Received != file.Size)) {
				t.Fatalf("unexpected result: %+v %v", out, err)
			}
		})
	}
}

func TestFlateBelow(t *testing.T) {
	for _, data := range [][]byte{[]byte("short"), transferFixture()} {
		full, err := flateCompress(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, limit := range []int{1, len(full) - 1, len(full), len(full) + 1} {
			got, err := flateBelow(data, limit)
			if err != nil {
				t.Fatal(err)
			}
			if limit <= len(full) && got != nil || limit > len(full) && !bytes.Equal(got, full) {
				t.Fatalf("limit %d, full size %d, got %d bytes", limit, len(full), len(got))
			}
		}
	}
}

func TestVerifiedOutputSnapshots(t *testing.T) {
	s := testStore(t)
	a, b := artifact("a", "first"), artifact("b", "second")
	for f, content := range map[store.File]string{a: "first", b: "second"} {
		if err := s.Put(f, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}
	alias := a
	alias.Path = "alias"
	files := []store.File{a, alias, b}
	snapshots, ok := verifyOutputs(s, files)
	if !ok || len(snapshots) != 2 {
		t.Fatal("expected two verified digests")
	}
	if err := os.WriteFile(s.Blob(b.Hash), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if string(snapshots[b.Hash]) != "second" {
		t.Fatal("snapshot changed after verification")
	}
	if stale, ok := verifyOutputs(s, files); ok || stale != nil {
		t.Fatal("reused a partially corrupt result")
	}
}

func TestSnapshotBudget(t *testing.T) {
	s := testStore(t)
	data := make([]byte, 9<<20)
	files := make([]store.File, 2)
	for i, name := range []string{"a", "b"} {
		data[0] = byte(i)
		files[i] = store.File{Path: name, Size: int64(len(data)), Hash: store.Sum(data)}
		if err := s.Put(files[i], bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	snapshots, ok := verifyOutputs(s, files)
	if !ok || len(snapshots) != 1 || snapshots[files[0].Hash] == nil {
		t.Fatal("snapshot budget exceeded or wrong output retained")
	}
	data[0]++
	if err := os.WriteFile(s.Blob(files[1].Hash), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := verifyOutputs(s, files); ok {
		t.Fatal("unchecked output beyond snapshot budget")
	}
}

func TestVerifiedOutput(t *testing.T) {
	base := bytes.Repeat([]byte("abcd"), 65536)
	edited := bytes.Clone(base)
	edited[4096]++
	s := testStore(t)
	f := artifact("base", string(base))
	if err := s.Put(f, bytes.NewReader(base)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		data []byte
		mode byte
	}{
		{edited, blobDelta},
		{bytes.Repeat([]byte("z"), 8192), blobFlate},
		{[]byte("abc"), blobRaw},
	} {
		var buf bytes.Buffer
		c := NewConn(nil, &buf)
		if err := c.writeVerifiedOutput(tc.data, base, f.Hash); err != nil {
			t.Fatal(err)
		}
		if err := c.out.Flush(); err != nil {
			t.Fatal(err)
		}
		if got := buf.Bytes()[0]; got != tc.mode {
			t.Fatalf("mode %d, want %d", got, tc.mode)
		}
		out := artifact("out", string(tc.data))
		if err := NewConn(&buf, nil).readBlob(s, out, map[string]store.File{f.Hash: f}); err != nil {
			t.Fatal(err)
		}
	}
}

func transferFixture() []byte {
	rng := rand.New(rand.NewPCG(1, 2))
	raw := make([]byte, 1<<18)
	for i := range raw {
		raw[i] = byte(rng.Uint32())
	}
	return raw
}

func BenchmarkFlateBelow(b *testing.B) {
	data := transferFixture()
	for _, tc := range []struct {
		name  string
		limit int
	}{{"full", 0}, {"patch", 1024}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := flateBelow(data, tc.limit); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func transferPair(b *testing.B) ([]byte, []byte) {
	raw := transferFixture()
	edited := bytes.Clone(raw)
	edited[1024] ^= 0xff
	if base, target := os.Getenv("GUST_BENCH_BASE"), os.Getenv("GUST_BENCH_TARGET"); base != "" || target != "" {
		read := func(path string) []byte {
			data, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			if len(data) == 0 || len(data) > delta.MaxBytes {
				b.Fatalf("expected 1..%d bytes in %q", delta.MaxBytes, path)
			}
			return data
		}
		raw, edited = read(base), read(target)
	}
	return raw, edited
}

// BenchmarkWorkerTransfer measures an incremental binary edit without SSH or Zig.
func BenchmarkWorkerTransfer(b *testing.B) {
	raw, edited := transferPair(b)
	for _, stage := range []string{"frame", "first-frame"} {
		b.Run(stage, func(b *testing.B) {
			c := NewConn(nil, io.Discard)
			hash := store.Sum(raw)
			b.ReportAllocs()
			for b.Loop() {
				if stage == "first-frame" {
					c.encoder = delta.Encoder{}
				}
				if err := c.writeVerifiedOutput(edited, raw, hash); err != nil {
					b.Fatal(err)
				}
				if err := c.out.Flush(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(c.outBytes())/float64(b.N), "wire-B/op")
		})
	}

	for _, stage := range []string{"send", "hit-reread", "hit-snapshot"} {
		b.Run(stage, func(b *testing.B) {
			s, err := store.Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			put := func(data []byte) store.File {
				f := store.File{Path: "out", Hash: store.Sum(data), Size: int64(len(data))}
				if err := s.Put(f, bytes.NewReader(data)); err != nil {
					b.Fatal(err)
				}
				return f
			}
			base, f := put(raw), put(edited)
			path := s.Blob(f.Hash)
			c := NewConn(nil, io.Discard)
			b.ReportAllocs()
			for b.Loop() {
				if stage == "hit-reread" && !validBlob(s, f) {
					b.Fatal("invalid cached output")
				}
				if stage == "hit-snapshot" {
					data, ok := verifyOutputs(s, []store.File{f})
					if !ok {
						b.Fatal("invalid cached output")
					}
					if data[f.Hash] == nil {
						b.Skip("output exceeds snapshot budget")
					}
					if err := c.writeOutputData(s, data[f.Hash], f, []string{base.Hash}); err != nil {
						b.Fatal(err)
					}
				} else if err := c.writeOutputBlob(s, path, f, []string{base.Hash}); err != nil {
					b.Fatal(err)
				}
				if err := c.out.Flush(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(c.outBytes())/float64(b.N), "wire-B/op")
		})
	}

	b.Run("delta", func(b *testing.B) {
		b.SetBytes(int64(len(edited)))
		b.ReportAllocs()
		for b.Loop() {
			p, err := delta.Encode(raw, edited)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := delta.Decode(raw, p, int64(len(edited))); err != nil {
				b.Fatal(err)
			}
		}
	})
}

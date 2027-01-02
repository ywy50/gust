package worker

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

// request frames an action with files as a client would send it.
func request(t *testing.T, action any, x extras, payload []byte) []byte {
	t.Helper()
	return slices.Concat(packet(t, action), packet(t, x), payload)
}

func flated(t *testing.T, content string) []byte {
	t.Helper()
	data, err := flateCompress([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPushedInputsAreChecked(t *testing.T) {
	p := plan(t)
	file := p.Files[0]
	sent := func(content string, size int64) extras {
		return extras{Files: []pushedFile{{rawHash(t, file.Hash), size}}, Length: int64(len(flated(t, content)))}
	}
	take := func(wire []byte) (*store.Store, *Conn, error) {
		s := testStore(t)
		c := NewConn(bytes.NewReader(wire), nil)
		var action any
		err := c.receiveAction(&action)
		if err == nil {
			err = c.storePushed(s, p.Files)
		}
		return s, c, err
	}
	good := request(t, p.Action, sent("source", 6), flated(t, "source"))
	if s, c, err := take(good); err != nil || !validBlob(s, file) || c.spare != 0 {
		t.Fatalf("refused valid files: %v", err)
	}
	for cut := len(packet(t, p.Action)); cut < len(good); cut++ {
		if s, _, err := take(good[:cut]); err == nil || s.Has(file) {
			t.Fatalf("accepted a request cut at %d of %d bytes", cut, len(good))
		}
	}
	hash := rawHash(t, file.Hash)
	many := make([]pushedFile, pushInputFiles+1)
	for i := range many {
		many[i].Hash = rawHash(t, store.Sum([]byte{byte(i), byte(i >> 8)}))
	}
	for name, wire := range map[string][]byte{
		"wrong digest":      request(t, p.Action, sent("secret", 6), flated(t, "secret")),
		"short contents":    request(t, p.Action, sent("sour", 6), flated(t, "sour")),
		"trailing contents": request(t, p.Action, sent("source and more", 6), flated(t, "source and more")),
		"not compressed":    request(t, p.Action, extras{Files: sent("", 6).Files, Length: 6}, []byte("source")),
		"trailing bytes":    request(t, p.Action, extras{Files: sent("", 6).Files, Length: int64(len(flated(t, "source")) + 1)}, append(flated(t, "source"), 0)),
		"negative size":     request(t, p.Action, sent("source", -1), flated(t, "source")),
		"over the limit":    request(t, p.Action, sent("source", pushInputCap+1), flated(t, "source")),
		"overflowing sizes": request(t, p.Action, extras{Files: []pushedFile{{hash, 6}, {rawHash(t, store.Sum(nil)), 1<<63 - 1}}, Length: 1}, []byte{0}),
		"huge contents":     request(t, p.Action, extras{Files: sent("", 6).Files, Length: 1 << 40}, nil),
		"negative length":   request(t, p.Action, extras{Files: sent("", 6).Files, Length: -1}, nil),
		"missing contents":  request(t, p.Action, extras{Files: sent("", 6).Files}, nil),
		"unnamed contents":  request(t, p.Action, extras{Length: 6}, []byte("source")),
		"repeated file":     request(t, p.Action, extras{Files: []pushedFile{{hash, 6}, {hash, 6}}, Length: 1}, []byte{0}),
		"short digest":      request(t, p.Action, extras{Files: []pushedFile{{hash[:8], 6}}, Length: 1}, []byte{0}),
		"too many files":    request(t, p.Action, extras{Files: many, Length: 1}, []byte{0}),
		"uneven hints":      request(t, p.Action, extras{Bases: make([]byte, 7)}, nil),
		"too many hints":    request(t, p.Action, extras{Bases: make([]byte, (maxBasisHints+1)*prefixBytes)}, nil),
		"too many replies":  request(t, p.Action, extras{ReplyBases: make([]byte, (maxReplyHints+1)*prefixBytes)}, nil),
	} {
		// Trailing bytes show up after the file itself has passed its check.
		if s, _, err := take(wire); err == nil || s.Has(file) && !(strings.HasPrefix(name, "trailing") && validBlob(s, file)) {
			t.Errorf("%s: accepted", name)
		}
	}

	// A file that the action does not declare is dropped and never stored.
	other := artifact("other.zig", "others")
	both := extras{Files: []pushedFile{{rawHash(t, other.Hash), 6}, {hash, 6}}, Length: int64(len(flated(t, "otherssource")))}
	s, c, err := take(request(t, p.Action, both, flated(t, "otherssource")))
	if err != nil || s.Has(other) || !validBlob(s, file) || c.spare != 6 {
		t.Fatalf("undeclared file: stored=%t spare=%d %v", s.Has(other), c.spare, err)
	}
}

func TestPushedOutputsAreChecked(t *testing.T) {
	p := plan(t)
	first, second := artifact("unit.o", "object"), artifact("unit.h", "header")
	reply := zigReply(p.Version, "\x05main.zig")
	long := zigReply(p.Version, strings.Split(strings.Repeat("\x05main.zig ", 40)+"\x05main.zig", " ")...)
	result := store.Result{Reply: reply, Files: []store.File{first, second}}
	object, header := compressed(t, "object"), compressed(t, "header")
	submit := func(a answer, bodies ...[]byte) (*store.Store, Outcome, []byte, error) {
		s := testStore(t)
		for i := range min(len(a.Push)+map[bool]int{true: 1}[a.PushReply], len(bodies)) {
			a.PushBytes += int64(len(bodies[i]))
		}
		var sent bytes.Buffer
		out, err := NewConn(bytes.NewReader(slices.Concat(packet(t, a), slices.Concat(bodies...))), &sent).Submit(s, p)
		return s, out, sent.Bytes(), err
	}
	s, _, sent, err := submit(answer{Result: result, Push: []int{0, 1}}, object, header)
	if err != nil || !validBlob(s, first) || !validBlob(s, second) {
		t.Fatalf("refused valid outputs: %v", err)
	}
	if want := slices.Concat(request(t, p.Action, extras{}, nil), packet(t, fetchReq{})); !bytes.Equal(sent, want) {
		t.Fatal("asked again for outputs that came with the answer")
	}
	// An output the worker left out is still requested.
	if s, _, _, err := submit(answer{Result: result, Push: []int{1}}, header, object); err != nil || !validBlob(s, first) {
		t.Fatalf("output was not fetched: %v", err)
	}
	longResult := store.Result{Files: []store.File{first}}
	if _, out, _, err := submit(answer{Result: longResult, ReplyHash: rawHash(t, store.Sum(long)), ReplySize: int64(len(long)), PushReply: true, Push: []int{0}}, compressed(t, string(long)), object); err != nil || !bytes.Equal(out.Result.Reply, long) {
		t.Fatalf("refused a reply that came with the answer: %v", err)
	}

	big := artifact("big.o", "x")
	big.Size = pushOutputRaw
	bad := slices.Clone(object)
	bad[len(bad)-1] ^= 1
	unknown := slices.Concat([]byte{blobDelta}, rawHash(t, store.Sum(nil)), []byte{1, 0})
	for name, c := range map[string]struct {
		answer answer
		body   []byte
	}{
		"truncated":         {answer{Result: result, Push: []int{0}}, object[:len(object)-1]},
		"missing":           {answer{Result: result, Push: []int{0}}, nil},
		"corrupt":           {answer{Result: result, Push: []int{0}}, bad},
		"wrong digest":      {answer{Result: result, Push: []int{0}}, compressed(t, "abject")},
		"oversized body":    {answer{Result: result, Push: []int{0}}, compressed(t, strings.Repeat("object", 1<<15))},
		"unknown base":      {answer{Result: result, Push: []int{0}}, unknown},
		"wrong length":      {answer{Result: result, Push: []int{0}, PushBytes: 1}, object},
		"too much to send":  {answer{Result: result, Push: []int{0}, PushBytes: pushOutputCap}, object},
		"index past end":    {answer{Result: result, Push: []int{2}}, object},
		"negative index":    {answer{Result: result, Push: []int{-1}}, object},
		"repeated index":    {answer{Result: result, Push: []int{0, 0}}, slices.Concat(object, object)},
		"over the limit":    {answer{Result: store.Result{Reply: reply, Files: []store.File{big, first}}, Push: []int{0, 1}}, object},
		"reply not named":   {answer{Result: result, PushReply: true}, object},
		"outputs and error": {answer{Error: "failed", Result: result, Push: []int{0}}, object},
		"outputs and need":  {answer{Need: []string{p.Files[0].Hash}, Result: result, Push: []int{0}}, object},
		"no outputs":        {answer{Error: "failed", Push: []int{0}}, object},
		"impossible spare":  {answer{Result: result, Spare: 1}, nil},
		"negative spare":    {answer{Result: result, Spare: -1}, nil},
	} {
		s, _, _, err := submit(c.answer, c.body)
		// A wrong length shows up after the output itself has passed its check.
		kept := err != nil && s.Has(first) && !(strings.Contains(err.Error(), "invalid length") && validBlob(s, first))
		if err == nil || errors.Is(err, ErrAction) || kept {
			t.Errorf("%s: accepted or kept the stream: %v", name, err)
		}
	}
}

// The extra traffic is reported apart from the bytes a worker needed.
func TestPushAccounting(t *testing.T) {
	client, server := testStore(t), testStore(t)
	h, _ := fakeTool(t, server)
	conn := pair(t, server, h)
	p := plan(t)
	p.ToolID = h.ToolID
	submit := func(s *store.Store, sent, spareSent, spareReceived int64) {
		t.Helper()
		conn.Offer(p.Files)
		out, err := conn.Submit(s, p)
		if err != nil || out.Sent != sent || out.SpareSent != spareSent || out.SpareReceived != spareReceived {
			t.Fatalf("sent=%d spare=%d/%d: %v", out.Sent, out.SpareSent, out.SpareReceived, err)
		}
	}
	submit(client, 6, 0, 0)
	// A hit needs no input. The client named its copy, so no output either.
	submit(client, 0, 6, 0)
	// A client that has the output but no longer remembers it gets it again.
	forgetful := testStore(t)
	if err := forgetful.Put(artifact("unit.o", "object"), strings.NewReader("object")); err != nil {
		t.Fatal(err)
	}
	submit(forgetful, 0, 6, 6)

	// Files that came with a rejected action leave the stream usable.
	bad := p
	bad.Args = []string{"build-obj", "main.zig", "-fincremental"}
	conn.Offer(p.Files)
	if _, err := conn.Submit(client, bad); !errors.Is(err, ErrAction) {
		t.Fatalf("expected compile rejection: %v", err)
	}
	submit(client, 0, 6, 0)

	// A damaged local copy is not taken for the real output.
	object := artifact("unit.o", "object")
	if err := os.WriteFile(client.Blob(object.Hash), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	submit(client, 0, 6, 0)
	if !validBlob(client, object) {
		t.Fatal("damaged output was not replaced")
	}
}

func TestGatherChoosesRecentSmallFiles(t *testing.T) {
	dir := t.TempDir()
	var files []store.File
	add := func(name, data string, age time.Duration) store.File {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(-age)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		f := artifact(name, data)
		files = append(files, f)
		return f
	}
	gather := func() []string {
		t.Helper()
		x, payload, err := (&Conn{offered: files}).gather(dir, files)
		if err != nil || int64(len(payload)) != x.Length {
			t.Fatal(err)
		}
		var names []string
		for _, sent := range x.Files {
			i := slices.IndexFunc(files, func(f store.File) bool { return bytes.Equal(rawHash(t, f.Hash), sent.Hash) })
			names = append(names, files[i].Path)
		}
		return names
	}
	add("old", strings.Repeat("a", 60<<10), 3*time.Hour)
	add("older", strings.Repeat("b", 60<<10), 4*time.Hour)
	add("huge", strings.Repeat("c", pushInputCap+1), 0)
	if got := gather(); !slices.Equal(got, []string{"old", "older"}) {
		t.Fatalf("sent %q", got)
	}
	add("edited", strings.Repeat("d", 20<<10), 0)
	if got := gather(); !slices.Equal(got, []string{"edited", "old"}) {
		t.Fatalf("over the limit: sent %q", got)
	}
	// A file that changed after planning never leaves the machine.
	if err := os.WriteFile(filepath.Join(dir, "edited"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := gather(); slices.Contains(got, "edited") {
		t.Fatalf("sent a changed file: %q", got)
	}
	if x, payload, err := (&Conn{}).gather(dir, files); err != nil || len(x.Files) != 0 || payload != nil {
		t.Fatal("sent files that were not offered")
	}
}

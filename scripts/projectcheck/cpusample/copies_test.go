package main

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func TestReadOnlyCopies(t *testing.T) {
	dir := t.TempDir()
	key := store.Sum([]byte("action"))
	f := store.File{Path: "part0", Size: 3, Hash: store.Sum([]byte("abc")), Exec: true}
	b, err := json.Marshal([][2]string{{key, f.Hash}, {store.Sum(nil), f.Hash}})
	if err != nil {
		t.Fatal(err)
	}
	line := string(b)
	if _, err := checkCopies(dir, line); err == nil {
		t.Fatal("missing store accepted")
	}
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", "[]", "[[\"bad\",\"hash\"]]"} {
		if _, err := checkCopies(dir, invalid); err == nil {
			t.Fatal("invalid request")
		}
	}
	want := func(value string) {
		t.Helper()
		if got, err := checkCopies(dir, line); err != nil || got != value {
			t.Fatal(got, err)
		}
	}
	want("--")
	var reply []byte
	frame := func(tag uint32, body []byte) {
		reply = binary.LittleEndian.AppendUint32(reply, tag)
		reply = binary.LittleEndian.AppendUint32(reply, uint32(len(body)))
		reply = append(reply, body...)
	}
	frame(0, []byte("0.17.1"))
	frame(6, []byte("\x05part0.zig"))
	frame(2, make([]byte, 17))
	frame(1, make([]byte, 8))
	if err := s.Save(key, store.Result{Files: []store.File{f}, Reply: reply}); err != nil {
		t.Fatal(err)
	}
	want("!-")
	if err := s.Put(f, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	path := s.Blob(f.Hash)
	stamp := time.Unix(11000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	want("+-")
	if st, err := os.Stat(path); err != nil || !st.ModTime().Equal(stamp) {
		t.Fatal("modified worker blob")
	}
	if state, err := copyStatus(s, key, store.Sum(nil)); err != nil || state != '!' {
		t.Fatal("wrong reference")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("xyz"), 0600); err != nil {
		t.Fatal(err)
	}
	want("!-")
}

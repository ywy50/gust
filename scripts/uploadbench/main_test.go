package main

import (
	"bytes"
	"compress/flate"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTransferNeedsOneFreshRemoteJob(t *testing.T) {
	const good = `{"event":"remote","worker":"gust-1","sent_bytes":100,"wire_sent_bytes":50,"duration_ms":1000,"connect_ms":100,"stage_ms":10,"compile_ms":200,"receive_ms":5,"send_ms":600}` + "\n"
	if e, ms, err := transfer([]byte("note\n"+good+`{"event":"summary"}`), "gust-1", 100); err != nil || ms != 685 || e.Wire != 50 {
		t.Fatalf("%+v %d %v", e, ms, err)
	}
	for name, trace := range map[string]string{
		"nothing": "", "two": good + good, "retry": good + `{"event":"retry"}`, "local": `{"event":"local"}`,
		"hit":     `{"event":"remote","worker":"gust-1","cached":true,"sent_bytes":100}`,
		"partial": `{"event":"remote","worker":"gust-1","sent_bytes":99}`,
		"other":   `{"event":"remote","worker":"gust-2","sent_bytes":100}`,
	} {
		if _, _, err := transfer([]byte(trace), "gust-1", 100); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestContent(t *testing.T) {
	size := func(data []byte) int {
		var b bytes.Buffer
		w, _ := flate.NewWriter(&b, flate.DefaultCompression)
		_, _ = w.Write(data)
		_ = w.Close()
		return b.Len()
	}
	random, text := content("random", 1<<20, "s", 1), content("text", 1<<20, "s", 1)
	if n := size(random); n < 1<<20 {
		t.Errorf("random data shrank to %d bytes", n)
	}
	if n := size(text); n < 1<<17 || n > 1<<19 {
		t.Errorf("text shrank to %d bytes", n)
	}
	if !bytes.Equal(text, content("text", 1<<20, "s", 1)) || bytes.Equal(text, content("text", 1<<20, "s", 2)) {
		t.Error("the seed does not decide the content")
	}
}

func TestPlainChecksEveryPart(t *testing.T) {
	provider := filepath.Join(t.TempDir(), "provider")
	run := func(script string) error {
		if err := os.WriteFile(provider, []byte("#!/bin/sh\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		_, err := plain(ctx, []string{provider}, "gust-1", [][]byte{[]byte("one"), []byte("two")})
		return err
	}
	if err := run(`test "$1 $2 $3" = "exec gust-1 --" && eval "$4"`); err != nil {
		t.Fatal(err)
	}
	if run("echo ready; cat >/dev/null; echo 0000") == nil || run("exit 1") == nil {
		t.Fatal("accepted a lost transfer")
	}
}

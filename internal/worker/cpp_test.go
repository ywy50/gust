package worker

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gust/internal/cppcompile"
)

func TestCPPStagedToolchainChange(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("GCC workers need Linux x86-64")
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		t.Skip("worker GCC isolation requires Bubblewrap")
	}
	tool, err := cppcompile.Inspect(t.Context(), "/usr/bin/gcc", "c")
	if err != nil {
		t.Skip(err)
	}
	s := testStore(t)
	for _, f := range tool.Files {
		data, err := os.ReadFile("/" + f.Path)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Put(f, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	h := Hello{Protocol: Protocol, Compiler: "gcc", Version: cppcompile.Version, ToolID: tool.Key()}
	if err := pair(t, s, h).PrepareNative(s, h.ToolID, tool.Bundle, tool.Files); err != nil {
		t.Fatal(err)
	}
	target := tool.Files[0]
	staged := filepath.Join(s.Dir, "gcc-tools", h.ToolID, target.Path)
	original, err := os.ReadFile(staged)
	if err != nil || len(original) == 0 {
		t.Fatal("missing staged compiler file", err)
	}
	changed := bytes.Clone(original)
	changed[0] ^= 0xff
	info, err := os.Stat(staged)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, changed, info.Mode()); err != nil {
		t.Fatal(err)
	}
	if err := pair(t, s, h).PrepareNative(s, h.ToolID, tool.Bundle, tool.Files); err == nil || !strings.Contains(err.Error(), "staged C toolchain changed") {
		t.Fatal("continued with a same-size compiler replacement", err)
	}
}

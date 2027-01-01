package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestMissingCCacheIsSkipped(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	tc := nestedCase{env: []string{"CCACHE_DISABLE="}}
	if err := checkNestedCase(t.Context(), "/unused", tc); !errors.Is(err, errNoCCache) {
		t.Fatalf("missing ccache returned %v, want skip", err)
	}
}

func TestCompare(t *testing.T) {
	a := result{[]byte("same input"), []byte("same output"), "20", "29"}
	b := a
	b.native = "28"
	if err := compare(a, b); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*result)
	}{
		{"preprocessed input", func(r *result) { r.preprocessed = []byte("changed") }},
		{"isolated object", func(r *result) { r.isolated = []byte("changed") }},
		{"isolated value", func(r *result) { r.worker = "30" }},
		{"same original outcome", func(r *result) { r.native = a.native }},
	} {
		bad := b
		tc.change(&bad)
		if compare(a, bad) == nil {
			t.Errorf("accepted invalid pair with %s", tc.name)
		}
	}
	a.isolated, b.isolated = nil, nil
	if compare(a, b) == nil {
		t.Fatal("accepted a pair with no isolated objects")
	}
}

func TestDiagnosticRequiresNamedError(t *testing.T) {
	for _, tc := range []struct {
		message string
		match   bool
	}{
		{"unit.c:2: error: detail [-Werror=documentation]", true},
		{"unit.c:2: error: detail [-Werror,-Wdocumentation]", true},
		{"error: unknown warning option '-Wdocumentation'", false},
		{"error: detail [-Werror=documentation-other]", false},
		{"error: unrelated\nnote: [-Werror=documentation]", false},
	} {
		if hasDiagnostic(tc.message, "documentation") != tc.match {
			t.Errorf("misclassified %q", tc.message)
		}
	}
}

func TestMissingDriverCleansUp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	if err := run([]string{"--family", "gcc", "--gcc", filepath.Join(dir, "missing")}, io.Discard); err == nil {
		t.Fatal("missing driver succeeded")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("temporary directory contains %v, read error %v", files, err)
	}
}

func TestAssemblyPlacement(t *testing.T) {
	want := map[string]string{"assembly.S": "remote"}
	remote := compilerEvent{Name: "assembly.S", Event: "remote", Worker: "gust-gcc-fixture"}
	if err := checkCompilerEvents("cold", []compilerEvent{{Event: "local"}, remote}, want); err != nil {
		t.Fatal(err)
	}
	for _, events := range [][]compilerEvent{
		nil, {remote, remote}, {{Name: "assembly.S", Event: "local"}},
		{{Name: "assembly.S", Event: "remote", Worker: "wrong"}},
	} {
		if err := checkCompilerEvents("cold", events, want); err == nil {
			t.Fatalf("accepted invalid assembly placement %v", events)
		}
	}
}

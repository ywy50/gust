package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gust/internal/fleet"
	"gust/internal/store"
)

// A complete but tiny ELF header lets a faulty launcher produce a readable
// output with the wrong bytes. The real compiler comparison runs in fleetcheck.
func cHarness(t *testing.T, zig, gust string) suite {
	t.Helper()
	root := t.TempDir()
	s := suite{root: root, project: filepath.Join(root, "project"), zig: filepath.Join(root, "zig"), gust: filepath.Join(root, "gust"), cfg: fleet.Config{Workers: []string{"gust-1"}}, out: new(bytes.Buffer)}
	if err := os.Mkdir(s.project, 0700); err != nil {
		t.Fatal(err)
	}
	h := elf.Header64{Machine: uint16(elf.EM_AARCH64), Version: uint32(elf.EV_CURRENT), Type: uint16(elf.ET_REL)}
	copy(h.Ident[:], "\x7fELF\x02\x01\x01")
	var data bytes.Buffer
	if err := binary.Write(&data, binary.LittleEndian, h); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{filepath.Join(root, "object"): data.String(), s.zig: "#!/bin/sh\nset -eu\n" + zig, s.gust: "#!/bin/sh\nset -eu\n" + gust} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestCGraphRefusesBadBuilds(t *testing.T) {
	const emit = `mkdir -p zig-out
cp ../object zig-out/unit0.o
cp ../object zig-out/unit1.o
`
	local := fmt.Sprintf(`printf '%%s\n' '{"event":"local","key":"%s","command":"build-obj","name":"unit0"}' '{"event":"local","key":"%s","command":"build-obj","name":"unit1"}' '{"event":"summary","local":2}' >&2
`, store.Sum([]byte("a")), store.Sum([]byte("b")))
	graph := emit + `if test ! -e built; then
    touch built
    echo '{"event":"remote","worker":"gust-1","received_bytes":1,"key":"` + store.Sum([]byte("a")) + `","command":"build-obj","name":"unit0"}' >&2
    echo '{"event":"remote","worker":"gust-1","received_bytes":1,"key":"` + store.Sum([]byte("b")) + `","command":"build-obj","name":"unit1"}' >&2
    echo '{"event":"summary","remote":2}' >&2
elif test ! -e rebuilt; then
    touch rebuilt
    echo '{"event":"hit","cached":true,"key":"` + store.Sum([]byte("a")) + `","command":"build-obj","name":"unit0"}' >&2
    echo '{"event":"hit","cached":true,"key":"` + store.Sum([]byte("b")) + `","command":"build-obj","name":"unit1"}' >&2
    echo '{"event":"summary","hits":2}' >&2
else
    echo changed >> zig-out/unit0.o
    echo '{"event":"remote","worker":"gust-1","received_bytes":1,"key":"` + store.Sum([]byte("c")) + `","command":"build-obj","name":"unit0"}' >&2
    echo '{"event":"hit","cached":true,"key":"` + store.Sum([]byte("b")) + `","command":"build-obj","name":"unit1"}' >&2
    echo '{"event":"summary","remote":1,"hits":1}' >&2
fi
`
	for _, tc := range []struct {
		label, zig, gust, want string
		baseline               bool
	}{
		{"plain-failure", "exit 1", emit, "plain Zig:", false},
		{"no-plain-object", "true", emit, "unit0.o", false},
		{"invalid-object", emit + "echo malformed > zig-out/unit0.o", emit, "AArch64 ELF", false},
		{"ineffective-edit", emit, graph, "header edit did not change", false},
		{"direct-after-graph", emit + "if test -e rebuilt; then echo changed >> zig-out/unit0.o; fi", graph, "direct.o", false},
		{"no-worker-output", emit, local, "unit0.o", false},
		{"wrong-worker-bytes", emit, emit + local + "echo stale >> zig-out/unit0.o", "differs from plain", false},
		{"silent-fallback", emit, emit + local, "expected remote", false},
		{"missing-trace", emit, emit, "trace summary", false},
		{"baseline-failure", emit, "exit 1", "old-cold", true},
		{"baseline-fallback", emit, `echo '{"event":"summary"}' >&2`, "baseline did not", true},
		{"baseline-bytes", emit, emit + local + "echo stale >> zig-out/unit1.o", "differs from plain", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			s := cHarness(t, tc.zig, tc.gust)
			baseline := ""
			if tc.baseline {
				baseline = s.gust
			}
			if err := s.cObjects(t.Context(), baseline); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
			if tc.label == "direct-after-graph" {
				log := s.out.(*bytes.Buffer).String()
				for _, field := range []string{"client CPU", "peak RSS", "block I/O"} {
					if strings.Count(log, field) != 6 {
						t.Fatalf("expected %s for both binaries in all three phases:\n%s", field, log)
					}
				}
			}
		})
	}
}

func TestCDirectRefusesBadBuilds(t *testing.T) {
	const plain = "echo original >direct.o\n"
	cmd := plain + fmt.Sprintf(`echo '{"event":"remote","command":"build-obj","name":"unit0","key":"%s","worker":"gust-1","received_bytes":8,"cached":true}' >&2
echo '{"event":"summary","remote":1}' >&2
`, store.Sum(nil))
	local := fmt.Sprintf(`case "$*" in
  *" -L .") echo original >direct.o; echo '{"event":"local","command":"build-obj","name":"unit0","key":"%s"}' >&2; echo '{"event":"summary","local":1}' >&2; exit 0 ;;
esac
`, store.Sum(nil))
	for _, tc := range []struct{ label, zig, gust, want string }{
		{"plain-failure", "exit 1", cmd, "plain C object"},
		{"missing-output", "true", cmd, "direct.o"},
		{"compiler-error", plain, "exit 1", "c-first"},
		{"wrong-bytes", plain, cmd + "echo stale >direct.o", "differs from plain"},
		{"wrong-worker", plain, strings.ReplaceAll(cmd, "gust-1", "gust-2"), "expected one remote"},
		{"worker-miss", plain, strings.ReplaceAll(cmd, "true", "false"), "expected identical worker hit"},
		{"leaked-include-path", plain, cmd, "client-only"},
		{"leaked-fingerprint", plain + "mkdir support\n", local + cmd, "fingerprint cache leaked"},
		{"missing-header-fixture", plain, local + cmd, "value.h"},
		{"hidden-error", plain + "touch value.h\n", local + cmd, "expected missing-header error"},
		{"changed-diagnostic", "if test -f tried; then echo 'value.h missing' >&2; exit 1; fi\ntouch tried value.h\n" + plain, "if ! test -f value.h; then echo 'value.h changed' >&2; exit 1; fi\n" + local + cmd, "unexpected missing-header route"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			s := cHarness(t, tc.zig, tc.gust)
			if err := s.cDirect(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestCFixtureCreationFailure(t *testing.T) {
	for _, dir := range []bool{true, false} {
		client := cHarness(t, "true", "true")
		path := filepath.Join(client.project, "include")
		if dir {
			if err := os.MkdirAll(filepath.Join(path, "mixed.h"), 0700); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := client.cBuild(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "include") {
			t.Fatalf("expected include fixture failure: %v", err)
		}
	}
	for _, name := range []string{"build.zig", "extra.zig", "unit0.c", "value.h"} {
		client := cHarness(t, "true", "true")
		if err := os.Mkdir(filepath.Join(client.project, name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := client.cBuild(t.Context(), ""); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("expected %s creation failure: %v", name, err)
		}
	}
	s := cHarness(t, "true", "true")
	if err := os.Mkdir(filepath.Join(s.root, "cproject"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.cObjects(t.Context(), ""); !os.IsExist(err) {
		t.Fatalf("expected occupied fixture directory: %v", err)
	}
	s = cHarness(t, "true", "true")
	if err := os.Mkdir(filepath.Join(s.root, "workers.json"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, check := range []func() error{
		func() error { return s.cObjects(t.Context(), "") },
		func() error { return s.cDirect(t.Context()) },
	} {
		if err := check(); err == nil || !strings.Contains(err.Error(), "workers.json") {
			t.Fatalf("expected configuration error: %v", err)
		}
	}
}

// Never compare against an old output if a clean phase could not remove it.
func TestCChecksRefuseDirtyOutputs(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can remove read-only fixture contents")
	}
	const stuck = "mkdir -p zig-out; touch zig-out/old; chmod 500 zig-out\n"
	const produce = "mkdir -p zig-out; cp ../object zig-out/unit0.o; cp ../object zig-out/unit1.o\n"
	for _, tc := range []struct {
		name, zig        string
		baseline, direct bool
	}{
		{"initial", produce, false, false},
		{"before-baseline", produce + stuck, true, false},
		{"before-candidate", produce + stuck, false, false},
		{"direct-object", "echo example >direct.o; chmod 500 .", false, true},
		{"direct-tree", "echo example >direct.o\n" + stuck, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := cHarness(t, tc.zig, "true")
			t.Cleanup(func() { _ = os.Chmod(s.project, 0700); _ = os.Chmod(filepath.Join(s.project, "zig-out"), 0700) })
			if tc.name == "initial" {
				dir := filepath.Join(s.project, "zig-out")
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "old"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0500); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if tc.direct {
				err = s.cDirect(t.Context())
			} else {
				baseline := ""
				if tc.baseline {
					baseline = s.gust
				}
				err = s.cBuild(t.Context(), baseline)
			}
			if !os.IsPermission(err) {
				t.Fatalf("expected cleanup refusal, got %v", err)
			}
		})
	}
}

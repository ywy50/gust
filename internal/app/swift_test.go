package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSwiftDelegation(t *testing.T) {
	for _, tool := range []string{"swift", "xcodebuild"} {
		t.Run(tool, func(t *testing.T) {
			f := newShellFixture(t)
			f.tool(tool, `
read -r line
printf '%s\n' "$PWD" "$line" "$CC" "$CXX" "$SWIFT_EXEC" "$SWIFT_EXEC_MANIFEST" "$DEVELOPER_DIR" "$SDKROOT" "$CCACHE_PREFIX"
printf '<%s>\n' "$@"
printf 'original diagnostic\n' >&2
exit 23`)
			f.env = append(f.env, "CC=/tools/clang 1", "CXX=/tools/clang++", "SWIFT_EXEC=/tools/swiftc",
				"SWIFT_EXEC_MANIFEST=/tools/manifest", "DEVELOPER_DIR=/Xcode beta", "SDKROOT=custom",
				"CCACHE_PREFIX=selected", "GUST_WORKERS=-invalid", "GUST_ROUTE=remote")
			args := []string{tool, "build", "--scratch-path", "out folder", "-Xcc", "-DLEVEL=2", "--", "", "--local"}
			want := f.root + "\nstdin payload\n/tools/clang 1\n/tools/clang++\n/tools/swiftc\n/tools/manifest\n/Xcode beta\ncustom\nselected\n" +
				"<build>\n<--scratch-path>\n<out folder>\n<-Xcc>\n<-DLEVEL=2>\n<-->\n<>\n<--local>\n"
			for _, prefix := range [][]string{nil, {"--local"}, {"--no-cache"}, {"--trace=json"}} {
				out, diag := f.run(23, append(prefix, args...)...)
				if len(prefix) > 0 && prefix[0] == "--trace=json" {
					line, rest, _ := strings.Cut(diag, "\n")
					var e event
					if json.Unmarshal([]byte(line), &e) != nil || e.Event != "pass" || e.Command != tool || e.Reason == "" || e.Worker != "" {
						t.Fatal("unexpected delegation event", line)
					}
					diag = rest
				}
				if out != want || diag != "original diagnostic\n" {
					t.Fatalf("stdout %q stderr %q", out, diag)
				}
			}
			if _, err := os.Stat(f.cache); !os.IsNotExist(err) {
				t.Fatal("delegation touched the Gust cache")
			}
		})
	}
}

func TestSwiftNestedLookup(t *testing.T) {
	bin := t.TempDir()
	shims := filepath.Join(bin, "aliases")
	t.Setenv("PATH", shims+":"+bin)
	t.Setenv("GUST_INTERNAL_TRAD_DIR", shims)
	t.Setenv("GUST_INTERNAL_CPP_SOCKET", filepath.Join(bin, "retired"))
	t.Setenv("CCACHE_PREFIX", filepath.Join(bin, cppLauncher))
	t.Setenv("GUST_INTERNAL_DEPTH", "0")
	for _, tool := range []string{"swift", "xcodebuild"} {
		if status, ok := runTool(t.Context(), options{}, tool, nil); !ok || status != 127 {
			t.Fatal("missing tool", status, ok)
		}
		err := os.WriteFile(filepath.Join(bin, tool), []byte(`#!/bin/sh
test "$PATH" = "$1" && test -z "$GUST_INTERNAL_TRAD_DIR$CCACHE_PREFIX$GUST_INTERNAL_CPP_SOCKET" || exit 1
exit 17
`), 0700)
		if err != nil {
			t.Fatal(err)
		}
		if status, ok := runTool(t.Context(), options{}, tool, []string{bin}); !ok || status != 17 {
			t.Fatal("nested delegation", status, ok)
		}
	}
	t.Setenv("GUST_INTERNAL_DEPTH", "40")
	if status, _ := runTool(t.Context(), options{}, "swift", nil); status != 126 {
		t.Fatal("recursion guard", status)
	}
}

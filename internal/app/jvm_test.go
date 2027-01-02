package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJVMCommands(t *testing.T) {
	f := newShellFixture(t)
	f.env = append(f.env, "GUST_WORKERS=-invalid", "GUST_ROUTE=remote", "JAVA_HOME=selected JDK",
		"GUST_INTERNAL_TRAD_C=parent", "GUST_INTERNAL_CPP_SOCKET=old", "CCACHE_PREFIX=/tmp/gust-cpp-compiler")
	for _, name := range []string{"gradle", "./gradlew", "mvn", "./mvnw", "sbt", "./sbt"} {
		dir := f.bin
		if strings.HasPrefix(name, "./") {
			dir = f.root
		}
		script := `#!/bin/sh
set -eu
test -z "${GUST_INTERNAL_TRAD_C-}${GUST_INTERNAL_CPP_SOCKET-}${CCACHE_PREFIX-}"
printf '%s\n' "$JAVA_HOME" "$@"
cat
echo diagnostic >&2
exit 29
`
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		for _, arg := range []string{"--trace=json", "--local", "--no-cache", "--trace"} {
			out, diag := f.run(29, arg, name, "two words", "-Dsecret=private")
			if out != "selected JDK\ntwo words\n-Dsecret=private\nstdin payload\n" {
				t.Fatalf("%s changed arguments, stdin or JAVA_HOME: %q", name, out)
			}
			if arg == "--trace=json" || arg == "--trace" {
				first, rest, _ := strings.Cut(diag, "\n")
				var e event
				if !strings.Contains(first, "controls JVM compilation") || strings.Contains(first, "private") ||
					arg == "--trace=json" && (json.Unmarshal([]byte(first), &e) != nil || e.Event != "pass" || e.Command != name || e.Worker != "") {
					t.Fatalf("%s trace: %s", name, first)
				}
				diag = rest
			}
			if diag != "diagnostic\n" {
				t.Fatalf("%s stderr: %q", name, diag)
			}
		}
	}
}

func TestJVMGuard(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	t.Setenv("GUST_INTERNAL_DEPTH", "")
	run := func(tool string, want int) {
		t.Helper()
		if code, ok := runTool(t.Context(), options{}, tool, nil); !ok || code != want {
			t.Fatalf("%s returned %d, expected %d", tool, code, want)
		}
	}
	run("gradle", 127)
	run("./gradlew", 127)
	if err := os.WriteFile("gradlew", nil, 0600); err != nil {
		t.Fatal(err)
	}
	run("./gradlew", 126)
	if err := os.WriteFile("sbt", []byte("#!/bin/sh\nexit 13\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run("./sbt", 13)
	t.Setenv("GUST_INTERNAL_DEPTH", "40")
	run("./sbt", 126)
}

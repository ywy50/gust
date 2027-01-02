package zig

import (
	"os"
	"slices"
	"testing"
)

func TestCompilerEnvPreservesTZ(t *testing.T) {
	t.Setenv("TZ", "America/Los_Angeles")
	got := compilerEnv([]string{"CC=cc"})
	if !slices.Contains(got, "TZ=America/Los_Angeles") {
		t.Fatalf("compiler env %q omitted the caller TZ", got)
	}
	if slices.Contains(got, "TZ=UTC") {
		t.Fatalf("compiler env %q replaced the caller TZ", got)
	}
	if !slices.Contains(got, "CC=cc") {
		t.Fatalf("compiler env %q dropped extra settings", got)
	}
}

func TestCompilerEnvOmitsUnsetTZ(t *testing.T) {
	t.Setenv("TZ", "UTC")
	if err := os.Unsetenv("TZ"); err != nil {
		t.Fatal(err)
	}
	got := compilerEnv(nil)
	for _, kv := range got {
		if len(kv) >= 3 && kv[:3] == "TZ=" {
			t.Fatalf("compiler env %q forced TZ when the caller left it unset", got)
		}
	}
}

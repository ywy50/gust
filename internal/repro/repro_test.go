package repro

import (
	"errors"
	"os"
	"slices"
	"testing"
)

func TestParseSourceDateEpoch(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
	}{
		{"0", 0},
		{"1", 1},
		{"00042", 42},
		{"1700000000", 1700000000},
		{"3000000000", 3000000000},
		{"9999999999", 9999999999},
		{"253402300799", MaxCompilerEpoch},
		{"9223372036854775807", 9223372036854775807},
	} {
		got, err := ParseSourceDateEpoch(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ParseSourceDateEpoch(%q) = (%d, %v), want (%d, nil)", tc.raw, got, err, tc.want)
		}
	}
	for _, bad := range []string{
		"", " ", " 100", "100 ", "100\n", "-1", "+1", "1.0", "1e3", "0x10", "abc", "9223372036854775808", "99999999999999999999999",
	} {
		if _, err := ParseSourceDateEpoch(bad); !errors.Is(err, ErrInvalidEpoch) {
			t.Errorf("ParseSourceDateEpoch(%q) error = %v, want ErrInvalidEpoch", bad, err)
		}
	}
}

func TestCanonicalSourceDateEpoch(t *testing.T) {
	for raw, want := range map[string]string{
		"0":     "0",
		"000":   "0",
		"00123": "123",
		"1000":  "1000",
	} {
		got, err := CanonicalSourceDateEpoch(raw)
		if err != nil || got != want {
			t.Errorf("CanonicalSourceDateEpoch(%q) = (%q, %v), want (%q, nil)", raw, got, err, want)
		}
	}
	for _, bad := range []string{
		"", " ", " 100", "100 ", "100\n", "-1", "+1", "1.0", "1e3", "0x10", "abc", "9223372036854775808",
	} {
		if _, err := CanonicalSourceDateEpoch(bad); !errors.Is(err, ErrInvalidEpoch) {
			t.Errorf("CanonicalSourceDateEpoch(%q) error = %v, want ErrInvalidEpoch", bad, err)
		}
	}
}

func TestLookupSourceDateEpoch(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		// Ensure unset even if caller environment defines it.
		t.Setenv("SOURCE_DATE_EPOCH", "0")
		if err := os.Unsetenv("SOURCE_DATE_EPOCH"); err != nil {
			t.Fatal(err)
		}
		got, ok, err := LookupSourceDateEpoch()
		if ok || err != nil || got != "" {
			t.Fatalf("got (%q, %v, %v), want (\"\", false, nil)", got, ok, err)
		}
	})
	t.Run("valid", func(t *testing.T) {
		t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
		got, ok, err := LookupSourceDateEpoch()
		if !ok || err != nil || got != "1700000000" {
			t.Fatalf("got (%q, %v, %v)", got, ok, err)
		}
	})
	t.Run("empty", func(t *testing.T) {
		t.Setenv("SOURCE_DATE_EPOCH", "")
		_, ok, err := LookupSourceDateEpoch()
		if !ok || !errors.Is(err, ErrInvalidEpoch) {
			t.Fatalf("got (ok=%v, err=%v), want (true, ErrInvalidEpoch)", ok, err)
		}
	})
}

func TestPrefixMapRoundTripAndApply(t *testing.T) {
	// Test spec escapes: % -> %#, = -> %+, : -> %.
	mappings := []PrefixMapping{
		{Target: "home", Source: "/home/user"},
		{Target: "opam", Source: "/home/user/.opam"},
		{Target: "dst:a=b%c", Source: "/src:x=y%z"},
		{Target: ".", Source: "/build/pkg"},
	}
	encoded := EncodePrefixMap(mappings)
	wantEncoded := "home=/home/user:opam=/home/user/.opam:dst%.a%+b%#c=/src%.x%+y%#z:.=/build/pkg"
	if encoded != wantEncoded {
		t.Fatalf("EncodePrefixMap = %q, want %q", encoded, wantEncoded)
	}
	// Empty segments between, before, and after colons must be ignored.
	parsed, err := ParsePrefixMap("::" + encoded + ":::")
	if err != nil {
		t.Fatalf("ParsePrefixMap: %v", err)
	}
	if !slices.Equal(parsed, mappings) {
		t.Fatalf("ParsePrefixMap = %+v, want %+v", parsed, mappings)
	}

	// Right-to-left precedence: /home/user/.opam must match "opam", not "home".
	for path, want := range map[string]string{
		"/home/user/.opam/foo.ml": "opam/foo.ml",
		"/home/user/src/a.c":      "home/src/a.c",
		"/src:x=y%z/file.c":       "dst:a=b%c/file.c",
		"/build/pkg/main.zig":     "./main.zig",
		"/usr/include/stdio.h":    "/usr/include/stdio.h",
	} {
		if got := ApplyPrefixMap(parsed, path); got != want {
			t.Errorf("ApplyPrefixMap(%q) = %q, want %q", path, got, want)
		}
	}

	// Invalid cases per specification.
	for _, bad := range []string{
		"noequals",
		"a=b=c",
		"a=b%",
		"a=%x",
		"%x=b",
		"a=b%=",
		"a=%:",
		"%",
	} {
		if _, err := ParsePrefixMap(bad); !errors.Is(err, ErrInvalidPrefixMap) {
			t.Errorf("ParsePrefixMap(%q) error = %v, want ErrInvalidPrefixMap", bad, err)
		}
	}

	if got, err := ParsePrefixMap(""); err != nil || len(got) != 0 {
		t.Fatalf("ParsePrefixMap(\"\") = (%v, %v)", got, err)
	}
}

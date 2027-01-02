package cppcompile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gust/internal/compiler"
	"gust/internal/store"
)

const crossDriver = "/usr/bin/aarch64-linux-gnu-gcc"

func TestProgramResolutionStaysInToolchain(t *testing.T) {
	arm := Bundle{Exe: crossDriver, Assembler: "/usr/aarch64-linux-gnu/bin/as", Objcopy: "/usr/aarch64-linux-gnu/bin/objcopy"}
	clang := Bundle{Clang: true, Frontend: "/usr/bin/clang-20"}
	fil := filcBundle()
	for _, tc := range []struct {
		b               Bundle
		path, good, bad string
	}{
		{arm, arm.Assembler, "/usr/bin/aarch64-linux-gnu-as", "/usr/bin/as"},
		{arm, arm.Objcopy, arm.Objcopy, "/usr/bin/mipsel-linux-gnu-objcopy"},
		{arm, arm.Exe, arm.Exe, fil.Frontend},
		{clang, clang.Frontend, clang.Frontend, fil.Frontend},
		{fil, fil.Frontend, fil.Frontend, clang.Frontend},
	} {
		if !tc.b.validProgram(tc.path, tc.good) || tc.b.validProgram(tc.path, tc.bad) {
			t.Errorf("incorrect resolution of %s to %s or %s", tc.path, tc.good, tc.bad)
		}
	}
}

func TestPrefixedGCC(t *testing.T) {
	if got := strings.Join(CrossDrivers(), " "); got != "aarch64-linux-gnu-gcc aarch64-linux-gnu-g++ mipsel-linux-gnu-gcc mipsel-linux-gnu-g++" {
		t.Fatal(got)
	}
	for _, target := range []string{"mipsel-linux-gnu", "aarch64-linux-gnu"} {
		for _, driver := range []string{"gcc", "g++"} {
			b := Bundle{Exe: "/usr/bin/" + target + "-" + driver}
			if !b.cross() || !b.supportsTarget(target) || b.supportsTarget("x86_64-linux-gnu") {
				t.Fatal("incorrect target for", b.Exe)
			}
			for _, name := range []string{"as", "objcopy"} {
				if !b.binutil("/usr/"+target+"/bin/"+name) || !b.binutil("/usr/bin/"+target+"-"+name) ||
					b.binutil("/usr/bin/"+name) || b.binutil("/usr/bin/"+target+"-"+name+".other") {
					t.Fatal("invalid binutils admission for", b.Exe, name)
				}
			}
			for _, other := range []string{"aarch64-linux-gnu", "mipsel-linux-gnu", "other-linux-gnu"} {
				if other != target && (b.supportsTarget(other) || b.binutil("/usr/"+other+"/bin/as") || b.binutil("/usr/bin/"+other+"-as")) {
					t.Fatal("mixed target toolchains", b.Exe, other)
				}
			}
		}
	}
}

func TestGCCProgramIdentity(t *testing.T) {
	cross := Bundle{Exe: crossDriver}
	host := Bundle{Exe: "/usr/bin/gcc"}
	if !cross.supportsTarget("aarch64-linux-gnu") || cross.supportsTarget("x86_64-linux-gnu") ||
		host.supportsTarget("aarch64-linux-gnu") || !host.supportsTarget("x86_64-pc-linux-gnu") {
		t.Fatal("GCC driver and reported target must agree")
	}
	for _, path := range []string{"/usr/aarch64-linux-gnu/bin/as", "/usr/aarch64-linux-gnu/bin/objcopy"} {
		if !cross.binutil(path) || host.binutil(path) {
			t.Fatalf("incorrect cross binutils selection for %s", path)
		}
	}
	if cross.binutil("/usr/aarch64-linux-gnu/bin/other") || cross.binutil("/usr/aarch64-linux-gnu/bin/../as") {
		t.Fatal("accepted an unverified binutils path")
	}
	if _, err := cross.programPath("as", "as", cross.binutil); err == nil {
		t.Fatal("cross GCC silently borrowed a native assembler")
	}
	if p, err := host.programPath("as", "as", host.binutil); err != nil || p != "/usr/bin/as" {
		t.Fatal(p, err)
	}
	dir := fixture(t, map[string]string{"as": "one", "sub/file": "", "elsewhere/as": "two", "elsewhere/sub/file": ""})
	if err := os.Symlink("elsewhere/sub", filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	valid := func(p string) bool { return p == filepath.Join(dir, "as") }
	if p, err := cross.programPath("as", dir+"/sub/../as", valid); err != nil || !valid(p) {
		t.Fatal(p, err)
	}
	for _, name := range []string{"other", "absent"} {
		if _, err := cross.programPath("as", dir+"/"+name+"/../as", valid); err == nil {
			t.Fatal("accepted ambiguous path through", name)
		}
	}
}

func TestGCCFrontendDirectories(t *testing.T) {
	for frontend, want := range map[string]bool{
		"/usr/lib/gcc/x86_64-pc-linux-gnu/16/cc1":           true,
		"/usr/libexec/gcc/x86_64-linux-gnu/13/cc1":          true,
		"/usr/libexec/gcc-cross/aarch64-linux-gnu/13/cc1":   false,
		"/usr/libexec/gcc/../../../home/builder/gcc/13/cc1": false,
		"/usr/local/libexec/gcc/x86_64-linux-gnu/13/cc1":    false,
	} {
		b := Bundle{
			Exe: "/usr/bin/gcc", Frontend: frontend, Assembler: "/usr/bin/as", Objcopy: "/usr/bin/objcopy",
			Loader: loader, Runtime: []compiler.Library{{Name: filepath.Base(loader), Path: "/usr/lib/x86_64-linux-gnu/ld-linux-x86-64.so.2"}},
		}
		for _, path := range []string{b.Exe, b.Frontend, b.Assembler, b.Objcopy, locale, b.Runtime[0].Path} {
			b.Files = append(b.Files, store.File{Path: path[1:], Hash: store.Sum([]byte(path)), Exec: true})
		}
		if err := b.Check(); (err == nil) != want {
			t.Errorf("%s: %v", frontend, err)
		}
	}
}

func TestGCCCrossAction(t *testing.T) {
	cross := Bundle{
		Exe: crossDriver, Frontend: "/usr/lib/gcc/aarch64-linux-gnu/16/cc1",
		Assembler: "/usr/aarch64-linux-gnu/bin/as", Objcopy: "/usr/aarch64-linux-gnu/bin/objcopy",
		Loader: loader, Runtime: []compiler.Library{{Name: filepath.Base(loader), Path: "/usr/lib/ld-linux-x86-64.so.2"}},
	}
	for _, path := range []string{cross.Exe, cross.Frontend, cross.Assembler, cross.Objcopy, locale, cross.Runtime[0].Path} {
		cross.Files = append(cross.Files, store.File{Path: path[1:], Hash: store.Sum([]byte(path)), Exec: true})
	}
	if err := cross.Check(); err != nil {
		t.Fatal(err)
	}
	host := cross
	host.Exe = "/usr/bin/gcc"
	if host.Check() == nil || host.Key() == cross.Key() {
		t.Fatal("accepted the cross toolchain with a native driver")
	}
	a := Action{Dir: "/work", ToolID: cross.Key(), Files: []store.File{{Path: "work/a.c", Hash: store.Sum(nil)}}}
	a.Args = []string{"-c", "a.c", "-Wa,--noexecstack,-march=armv8.5-a", "-Wa,--fatal-warnings"}
	if _, err := a.Validate(cross); err != nil {
		t.Fatal(err)
	}
	key := a.Key()
	a.ToolID = host.Key()
	if key == a.Key() {
		t.Fatal("target change reused action key")
	}
	reject := func(b Bundle) {
		t.Helper()
		a.ToolID = b.Key()
		if _, err := a.Validate(b); err == nil {
			t.Fatalf("worker accepted %v", a.Args)
		}
		if p, err := Parse(a.Dir, a.Args); err == nil {
			if _, _, err := new(Planner).Plan(t.Context(), &Tool{Bundle: b}, a.Dir, a.Args, nil, p); err == nil || !strings.Contains(err.Error(), "requires AArch64") && !strings.Contains(err.Error(), "native CPU") {
				t.Fatalf("planner missed target guard for %v: %v", a.Args, err)
			}
		}
	}
	reject(host)
	mips := Bundle{Exe: "/usr/bin/mipsel-linux-gnu-g++"}
	reject(mips)
	for _, flag := range []string{"-march=native", "-mtune=native", "-mcpu=native", "-march=native+crypto", "-mcpu=native+crc", "-Wa,-march=native", "-Wa,--noexecstack,-mcpu=native+crc"} {
		a.Args = []string{"-c", "a.c", flag}
		reject(cross)
		reject(mips)
	}
}

func TestInstalledAArch64GCC(t *testing.T) {
	tool, err := Inspect(t.Context(), crossDriver, "c")
	if err != nil {
		if os.Getenv("GUST_TEST_CROSS_GCC") == "" {
			t.Skip("unsupported system GCC layout", err)
		}
		t.Fatal(err)
	}
	dir := fixture(t, map[string]string{"a.c": "#include <stdint.h>\n#include \"scale.h\"\nuint32_t f(void) {return SCALE;}\n", "scale.h": "#define SCALE 3\n"})
	args := []string{"-c", "a.c", "-Wa,-march=armv8.5-a", "-MMD", "-o", "a.o"}
	p, err := Parse(dir, args)
	if err != nil {
		t.Fatal(err)
	}
	pl := new(Planner)
	plan := func() string {
		t.Helper()
		a, check, err := pl.Plan(t.Context(), tool, dir, args, []string{"LC_ALL=C"}, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Validate(tool.Bundle); err != nil {
			t.Fatal(err)
		}
		if err := check(); err != nil {
			t.Fatal(err)
		}
		return a.Key()
	}
	key := plan()
	if err := os.WriteFile(filepath.Join(dir, "scale.h"), []byte("#define SCALE 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan() == key {
		t.Fatal("changed project header reused the cross object key")
	}
}

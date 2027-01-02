package cppcompile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPrivateInput(t *testing.T) {
	for _, path := range []string{"/home/u/.ssh/id_rsa", "/proj/id_ecdsa", "/proj/secret.key", "/proj/.env"} {
		if !privateInput(path) {
			t.Errorf("accepted %s", path)
		}
	}
	for _, path := range []string{"/usr/include/stdio.h", "/proj/src/main.c", "/proj/include/openssl/ssl.h"} {
		if privateInput(path) {
			t.Errorf("rejected %s", path)
		}
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		args, object, dep, dwo, language string
	}{
		{"-c a.c", "/w/a.o", "", "", "c"},
		{"-O2 -c ../w/a.cpp -o out/a.o -MD -MF out/a.d -MT a.o", "/w/out/a.o", "/w/out/a.d", "", "c++"},
		{"-Wp,-MMD,x/.a.d -nostdinc -Iinclude -include k.h -c -o x/a.o a.c", "/w/x/a.o", "/w/x/.a.d", "", "c"},
		{"-MMD -c a.cc -ofoo.bar.o", "/w/foo.bar.o", "/w/foo.bar.d", "", "c++"},
		{"-gsplit-dwarf -g -fPIC -fPIE -c a.c -o b.o", "/w/b.o", "", "/w/b.dwo", "c"},
		{"-gsplit-dwarf=split -g -c a.c -o b.o", "/w/b.o", "", "/w/b.dwo", "c"},
		{"-x c++ -c a.c -march=native", "/w/a.o", "", "", "c++"},
		{"-c a.S -Wa,--noexecstack", "/w/a.o", "", "", "assembler-with-cpp"},
		{"-c a.c -Wa,-march=armv8.5-a", "/w/a.o", "", "", "c"},
		{"-isystem /usr/include/x --sysroot /r -D A=1 -DB -UC -c a.c -L/x -lfoo -Wl,-z,now", "/w/a.o", "", "", "c"},
	} {
		p, err := Parse("/w", strings.Fields(c.args))
		if err != nil || p.Object != c.object || p.Dep != c.dep || p.Dwo != c.dwo || p.Language != c.language {
			t.Errorf("%s: %+v, %v", c.args, p, err)
		}
		if slices.Contains(p.scan, "-c") || slices.Contains(p.scan, "-o") || slices.Contains(p.scan, "-MD") {
			t.Errorf("%s: scan writes outputs: %q", c.args, p.scan)
		}
	}
}

func TestParseLocal(t *testing.T) {
	for _, args := range []string{
		"", "--version", "a.c -o a", "-c a.c b.c", "-E a.c", "-S a.c", "-c -", "-c a.s", "-c a.f90", "-c a.i",
		"-c x.h", "-x c++-header -c x.h -o x.gch", "-c a.c -o", "-c a.c -MF a.d",
		"-c a.c -save-temps", "-c a.c -specs=x", "-c a.c -B/opt/bin", "-c a.c -wrapper gdb",
		"-c a.c -fplugin=x.so", "-c a.c -fprofile-use", "-c a.c --coverage", "-c a.c -ftest-coverage", "-c a.c -fstack-usage",
		"-c a.c -fdump-tree-all", "-c a.c -fcallgraph-info", "-c a.c -Wa,-al=list", "-c a.c -Wa,@file", "-c a.c -Xassembler -I.",
		"-c a.c -Wp,-MD", "-c a.c -Wp,-include,x", "-c a.c -mcpu=native", "-c a.c -march=native -m32", "-c a.c -unknown",
		"-c a.cc -fmodule-mapper=|cmd", "-c a.cc -fmodule-mapper=localhost:80", "-c a.c -o a.c", "-c a.c -o /dev/null",
		"-c a.c @more", "-c a.c -MD -MF a.o", "-c a.c -ObjC", "-c a.c -ObjC++",
	} {
		if p, err := Parse("/w", strings.Fields(args)); err == nil {
			t.Errorf("%q was accepted: %+v", args, p)
		}
	}
}

func TestExpand(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a", "-DX='a b' \"-DY=\\\"q\\\"\"\n@b -I\\ z ''")
	write("b", "-c\tb.c")
	got, err := Expand(dir, []string{"-O2", "@a", "@missing", "end"})
	want := []string{"-O2", "-DX=a b", `-DY="q"`, "-c", "b.c", "-I z", "", "@missing", "end"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q, %v", got, err)
	}
	write("loop", "@loop")
	if _, err := Expand(dir, []string{"@loop"}); err == nil {
		t.Fatal("a recursive response file was accepted")
	}
}

func TestEnvironment(t *testing.T) {
	for _, c := range []struct {
		env  []string
		want string
	}{
		{[]string{"HOME=/h", "LANG=en_US.UTF-8", "CPATH=/x"}, "CPATH=/x LC_ALL=C.UTF-8"},
		{[]string{"LANG=en_US.UTF-8", "LC_ALL=C"}, "LC_ALL=C"},
		{[]string{"SECRET=1"}, "LC_ALL=C"},
		{[]string{"LANG=de_DE.UTF-8"}, ""},
		{[]string{"LANG=en_US.UTF-8", "LANGUAGE=de"}, ""},
		{[]string{"LD_PRELOAD=libfakeroot.so"}, ""},
		{[]string{"COMPILER_PATH=/x"}, ""},
	} {
		got, err := Environment(c.env)
		if (err != nil) != (c.want == "") || err == nil && strings.Join(got, " ") != c.want {
			t.Errorf("%q: %q, %v", c.env, got, err)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("-c\x00a.c\x00-o\x00b.o")
	f.Add("-Wp,-MMD,x\x00-c\x00a.c")
	f.Fuzz(func(t *testing.T, line string) {
		p, err := Parse("/w", strings.Split(line, "\x00"))
		if err != nil {
			return
		}
		for _, path := range p.outputs() {
			if !absolute(path) || path == p.Source {
				t.Fatalf("unsafe output %q", path)
			}
		}
	})
}

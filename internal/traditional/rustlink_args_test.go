package traditional

import (
	"slices"
	"strings"
	"testing"

	"gust/internal/rustcompile"
)

func TestRustLinkSkip(t *testing.T) {
	for _, args := range []string{
		"src/main.rs",
		"--crate-name p --crate-type=bin -Copt-level=3 -C debuginfo=2 --emit=dep-info,link src/main.rs -L native=lib -l static=fixture",
		"--test --target " + rustcompile.Host + " -C incremental=tmp src/main.rs",
	} {
		if reason := rustLinkSkip(strings.Fields(args)); reason != "" {
			t.Errorf("skipped %q: %s", args, reason)
		}
	}
	for _, args := range []string{
		"-vV", "--print=link-args", "--target", "--target=aarch64-unknown-linux-gnu", "--target custom.json",
		"--crate-type lib", "--crate-type=proc-macro", "--emit=dep-info,metadata", "--sysroot=custom",
		"@options.rs", "-o @options", "more.rs", "-Clto", "-C lto=thin", "-Clinker-plugin-lto",
		"-C linker=cc", "-Clinker=project-ld", "-C linker-features=-lld", "-C link_args=-Bcustom",
		"--codegen=link-arg=-fuse-ld=lld", "--codegen linker-flavor=ld", "-C link-self-contained=-linker",
	} {
		if rustLinkSkip(strings.Fields("src/main.rs "+args)) == "" {
			t.Errorf("would intercept %q", args)
		}
	}
	if rustLinkSkip(nil) == "" {
		t.Error("would intercept empty rustc command")
	}
}

func TestRustLinkArgs(t *testing.T) {
	const root = "/sdk/lib/rustlib/" + rustcompile.Host
	base := []string{"-m64", "hello.o", "-Wl,-Bstatic", "libstd.rlib", "libc.a", "-Wl,-Bdynamic", "-lc",
		"-L", root + "/lib", "-o", "program with spaces", "-pie", "-nodefaultlibs"}
	for _, extra := range [][]string{nil, {"-fuse-ld=lld"}, {"-B" + root + "/bin/gcc-ld/", "-fuse-ld=lld"}} {
		original := slices.Insert(base, 2, extra...)
		backup := slices.Clone(original)
		got, prefix, ok := rustLinkArgs(original)
		wantPrefix := ""
		if len(extra) == 2 {
			wantPrefix = extra[0]
		}
		if !ok || prefix != wantPrefix || !slices.Equal(got, base) || !slices.Equal(original, backup) {
			t.Errorf("wrong candidate %q or changed original %q", got, original)
		}
	}
	for _, extra := range []string{
		"-o", "-L @dir", "-o -", "-o another", "-fuse-ld=mold", "--ld-path=/ld",
		"-fuse-ld=lld -fuse-ld=lld", "-B/usr/bin -fuse-ld=lld", "-B" + root + "/bin/gcc-ld",
		"-B" + root + "/bin/gcc-ld -Bcustom -fuse-ld=lld", "-Wl,-T,script", "-flto", "file.ld",
		"@args.o", "-m32", "-shared", "-static-pie", "-Wl,@opts", "-B/ -fuse-ld=lld",
		"-L " + root + "/lib", "-L /sdk/../lib/rustlib/" + rustcompile.Host + "/lib",
	} {
		if _, _, ok := rustLinkArgs(append(slices.Clone(base), strings.Fields(extra)...)); ok {
			t.Errorf("would change link with %q", extra)
		}
	}
	for _, i := range []int{0, 1, 8, 9, 12} {
		changed := slices.Clone(base)
		changed[i] = "libx.a"
		if _, _, ok := rustLinkArgs(changed); ok {
			t.Errorf("would change link without %s", base[i])
		}
	}
}

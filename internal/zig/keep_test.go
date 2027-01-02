package zig

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestKeepReason(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("compilers are kept on x86-64 Linux only")
	}
	base := strings.Fields("build-exe --name app -Odebug -target x86_64-linux.6.1...6.1-gnu.2.40 -mcpu baseline --dep options -Mroot=main.zig -Moptions=options.zig")
	plan := func(change func(*Plan)) Plan {
		p := Plan{Action: Action{Version: "0.17.1", Args: slices.Clone(base)}, Listen: true}
		change(&p)
		return p
	}
	with := func(args ...string) func(*Plan) {
		return func(p *Plan) { p.Args = append(p.Args, args...) }
	}
	for _, tc := range []struct {
		change func(*Plan)
		want   string
	}{
		{func(*Plan) {}, ""},
		{func(p *Plan) { p.Args[0] = "test" }, ""},
		{with("--test-filter", "-fllvm"), ""},
		{with("-fllvm"), "-fllvm"},
		{with("-fno-incremental"), "-fno-incremental"},
		{with("-Ofast"), "not a debug build"},
		{with("-target", "aarch64-linux-musl"), "not for x86-64 Linux"},
		{func(p *Plan) { p.Args[0] = "build-lib" }, "only programs and tests"},
		{func(p *Plan) { p.Listen = false }, "only programs and tests"},
		{func(p *Plan) { p.Foreign = &Foreign{} }, "C code or native libraries"},
		{func(p *Plan) { p.Version = "0.16.0" }, "Zig 0.17"},
	} {
		p := plan(tc.change)
		if got := p.KeepReason(); (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%q: %q, want %q", p.Args, got, tc.want)
		}
	}
}

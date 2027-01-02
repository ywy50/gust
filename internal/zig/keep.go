package zig

import (
	"bytes"
	"os"
	"runtime"
	"slices"
	"strings"

	"gust/internal/store"
)

// Options that -fincremental accepts without selecting LLVM or another linker.
var keepFlags = []string{
	"-Odebug", "-ODebug", "-static", "-fno-llvm", "-fno-lld", "-fno-libllvm", "-fsingle-threaded", "-fno-single-threaded",
	"-fno-strip", "-fstrip", "-ferror-tracing", "-fno-error-tracing", "-fno-fuzz",
}

// KeepReason explains why no compiler is kept for this step, or returns "".
func (p Plan) KeepReason() string {
	switch {
	case runtime.GOOS != "linux" || runtime.GOARCH != "amd64":
		return "compilers are kept on x86-64 Linux only"
	case !strings.HasPrefix(p.Version, "0.17."):
		return "compilers are kept with Zig 0.17 only"
	case p.Foreign != nil:
		return "the program uses C code or native libraries"
	case !p.Listen || p.Args[0] != "build-exe" && p.Args[0] != "test":
		return "only programs and tests are kept"
	}
	for i := 1; i < len(p.Args); i++ {
		switch arg := p.Args[i]; {
		case slices.Contains([]string{"--name", "--dep", "-mcpu", "--test-filter", "--test-runner", "--error-limit", "--color"}, arg):
			i++
		case arg == "-target":
			if i++; !strings.HasPrefix(p.Args[i], "x86_64-linux") {
				return "the program is not for x86-64 Linux"
			}
		case strings.HasPrefix(arg, "-M"), strings.HasPrefix(arg, "-freference-trace"), slices.Contains(keepFlags, arg):
		case strings.HasPrefix(arg, "-O"):
			return "the program is not a debug build"
		default:
			return "no compiler is kept with " + arg
		}
	}
	return ""
}

// KeepCommand is the compiler command without a local cache directory.
func (p Plan) KeepCommand(t Tool) (args, env []string) {
	args = append([]string{t.Exe}, p.Args...)
	args = append(args, "--global-cache-dir", t.Global, "--zig-lib-dir", t.Lib, "--build-root", ".")
	env = compilerEnv(nil)
	if p.SourceDateEpoch != "" {
		env = append(env, "SOURCE_DATE_EPOCH="+p.SourceDateEpoch)
	}
	return args, env
}

// Renamed returns the reply with another output digest.
func (r Report) Renamed(data []byte, digest [16]byte) []byte {
	data = bytes.Clone(data)
	copy(data[r.flagOffset+1:], digest[:])
	return data
}

// Program names the output among Zig's files in dir.
func (p Plan) Program(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var files []store.File
	for _, e := range entries {
		files = append(files, store.File{Path: e.Name()})
	}
	program, err := p.Primary(files)
	return program.Path, err
}

package traditional

import (
	"path/filepath"
	"slices"
	"strings"

	"gust/internal/rustcompile"
)

// Inspect the resolved rustc arguments. A lone -fuse-ld=lld at the driver
// cannot distinguish a user selection from rustc's own default.
func rustLinkSkip(args []string) string {
	var source bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-C") && len(arg) > 2 {
			arg = "-C=" + arg[2:]
		}
		key, value, inline := strings.Cut(arg, "=")
		switch key {
		case "--test", "-g", "-O", "-v", "--verbose":
			continue
		case "--print", "-vV", "-V", "--version", "--help", "-":
			return "compiler query"
		case "--crate-name", "--crate-type", "--target", "--emit", "--edition", "--out-dir",
			"--error-format", "--json", "--cfg", "--check-cfg", "--cap-lints", "--force-warn",
			"--allow", "--warn", "--deny", "--forbid", "--remap-path-prefix", "--extern", "--color",
			"-A", "-W", "-D", "-F", "-C", "--codegen", "-L", "-l", "-o":
			if !inline {
				i++
				if i == len(args) || strings.HasPrefix(args[i], "@") {
					return "incomplete rustc option"
				}
				value = args[i]
			}
		default:
			if source || strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "@") || !strings.HasSuffix(arg, ".rs") {
				return "unsupported rustc input or option"
			}
			source = true
			continue
		}
		switch key {
		case "--target":
			if value != rustcompile.Host {
				return "cross target"
			}
		case "--crate-type":
			if value != "bin" {
				return "non-binary crate"
			}
		case "--emit":
			if !slices.Contains(strings.Split(value, ","), "link") {
				return "no link requested"
			}
		case "-C", "--codegen":
			name, _, _ := strings.Cut(value, "=")
			switch strings.ReplaceAll(name, "_", "-") {
			case "extra-filename", "metadata", "opt-level", "panic", "embed-bitcode", "strip", "debuginfo",
				"debug-assertions", "overflow-checks", "codegen-units", "incremental", "split-debuginfo":
			case "linker", "linker-flavor", "linker-features", "link-self-contained", "link-arg", "link-args":
				return "explicit Rust linker settings"
			default:
				return "unsupported Rust code generation option"
			}
		}
	}
	if !source {
		return "no Rust source"
	}
	return ""
}

// Keep rustc's original driver invocation intact for fallback. Accept only
// native GNU program links, with at most one bundled linker search path.
func rustLinkArgs(args []string) ([]string, string, bool) {
	var lib, bundled string
	var lld, machine, object, output, native bool
	keep := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "-m64":
			machine = true
		case "-nodefaultlibs":
			native = true
		case "-o", "-L":
			i++
			if i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "@") || strings.HasPrefix(args[i], "-") {
				return nil, "", false
			}
			path := args[i]
			if arg == "-o" {
				if output {
					return nil, "", false
				}
				output = true
			} else if filepath.IsAbs(path) && strings.HasSuffix(path, "/rustlib/"+rustcompile.Host+"/lib") {
				if lib != "" || filepath.Clean(path) != path {
					return nil, "", false
				}
				lib = path
			}
			keep = append(keep, arg, path)
			continue
		case "-fuse-ld=lld":
			if lld {
				return nil, "", false
			}
			lld = true
			continue
		case "-pie", "-Wl,--as-needed", "-Wl,--no-as-needed", "-Wl,-Bstatic", "-Wl,-Bdynamic",
			"-Wl,--eh-frame-hdr", "-Wl,-z,noexecstack", "-Wl,--gc-sections", "-Wl,-z,relro,-z,now",
			"-Wl,-O1", "-Wl,--strip-debug", "-Wl,--strip-all":
		default:
			switch {
			case strings.HasPrefix(arg, "-B/") && bundled == "":
				bundled = arg
				continue
			case strings.HasPrefix(arg, "-l") && len(arg) > 2:
			case strings.HasPrefix(arg, "-"), strings.HasPrefix(arg, "@"):
				return nil, "", false
			case strings.HasSuffix(arg, ".o"):
				object = true
			case strings.HasSuffix(arg, ".rlib"), strings.HasSuffix(arg, ".a"):
			default:
				return nil, "", false
			}
		}
		keep = append(keep, arg)
	}
	if bundled != "" && (!lld || strings.TrimSuffix(bundled[2:], "/") != filepath.Join(filepath.Dir(lib), "bin/gcc-ld")) {
		return nil, "", false
	}
	return keep, bundled, machine && object && output && native && lib != ""
}

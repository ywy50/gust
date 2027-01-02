// Package linker selects an optional local linker for native compiler drivers.
package linker

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"gust/internal/compiler"
	"gust/internal/store"
)

var Candidates = []string{"mold", "lld", "wild"}

func Enabled() bool {
	setting := os.Getenv("GUST_LINKER")
	return setting != "" && setting != "default"
}

func Validate(setting string) error {
	if setting != "" && setting != "default" && setting != "auto" && !slices.Contains(Candidates, setting) {
		return errors.New("GUST_LINKER must be default, auto, mold, lld or wild")
	}
	return nil
}

var (
	host       = map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]
	driverName = regexp.MustCompile(`^((x86_64|aarch64)-([a-z0-9_]+-)?linux-(gnu|musl)-)?(c\+\+|cc|gcc|g\+\+|clang(\+\+)?)(-[0-9.]+)?$`)
	errDriver  = errors.New("requires a native Linux GCC or Clang driver")
)

func native(path string) bool {
	f, err := elf.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return runtime.GOOS == "linux" && host != elf.EM_NONE && f.Class == elf.ELFCLASS64 &&
		f.Data == elf.ELFDATA2LSB && f.Machine == host && (f.Type == elf.ET_EXEC || f.Type == elf.ET_DYN)
}

// The driver name alone cannot distinguish an alias, a cross driver or a wrapper.
func driverKind(ctx context.Context, path string) (bool, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || !driverName.MatchString(filepath.Base(path)) ||
		!driverName.MatchString(filepath.Base(real)) || !native(path) {
		return false, errDriver
	}
	cmd := exec.CommandContext(ctx, path, "-v")
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	return identifyDriver(string(out), err)
}

func identifyDriver(info string, err error) (bool, error) {
	arch := map[elf.Machine]string{elf.EM_X86_64: "x86_64", elf.EM_AARCH64: "aarch64"}[host]
	_, suffix, _ := strings.Cut(info, "Target: ")
	target, _, _ := strings.Cut(suffix, "\n")
	if err != nil || !strings.HasPrefix(target, arch+"-") || (!strings.HasSuffix(target, "-linux-gnu") && !strings.HasSuffix(target, "-linux-musl")) ||
		strings.Contains(info, "Configuration file:") || strings.Contains(info, "Reading specs from") {
		return false, errDriver
	}
	clang := strings.Contains(info, "clang version ")
	if !clang && !strings.Contains(info, "gcc version ") {
		return false, errDriver
	}
	return clang, nil
}

// Probe returns a flag only after the requested driver has linked and run
// both probes. A successful compiler exit alone could hide an ignored flag.
func Probe(ctx context.Context, driver, name string) (string, error) {
	return probeDriver(ctx, driver, name, true)
}

// Check revalidates the driver and linker without reading or writing marker files.
func Check(ctx context.Context, driver, name string) error {
	_, err := probeDriver(ctx, driver, name, false)
	return err
}

func probeDriver(ctx context.Context, driver, name string, cached bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	clang, err := driverKind(ctx, driver)
	if err != nil {
		return "", err
	}
	return probe(ctx, driver, name, clang, cached)
}

func probe(ctx context.Context, driver, name string, clang, cached bool) (string, error) {
	if !slices.Contains(Candidates, name) {
		return "", errors.New("unknown linker")
	}
	program := "ld." + name
	if name == "wild" {
		program = name
	}
	path, err := exec.LookPath(program)
	if err != nil || !filepath.IsAbs(path) || !native(path) {
		return "", fmt.Errorf("no native %s on PATH", program)
	}
	flag := "-fuse-ld=" + name
	if clang {
		flag = "--ld-path=" + path
	}
	var marker string
	if cached {
		marker = probeMarker(driver, path)
	}
	return qualify(ctx, driver, name, flag, marker)
}

func qualify(ctx context.Context, driver, name, flag, marker string, extra ...string) (string, error) {
	if marker != "" {
		if data, err := os.ReadFile(marker); err == nil && string(data) == store.Sum([]byte(flag)) {
			return flag, nil
		}
	}
	dir, err := os.MkdirTemp("", "gust-link-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	for _, lang := range []string{"c", "c++"} {
		output := filepath.Join(dir, "probe-"+lang)
		cmd := exec.CommandContext(ctx, driver, "-x", lang, "-", flag, "-Wl,-v", "-o", output)
		cmd.Args = append(cmd.Args, extra...)
		cmd.Stdin = strings.NewReader("int main(void) { return 0; }\n")
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%s link probe failed: %w: %.240s", lang, err, out)
		}
		if !hasBanner(string(out), name) || !native(output) {
			return "", fmt.Errorf("%s link probe failed or did not identify %s: %.240s", lang, name, out)
		}
		if err := exec.CommandContext(ctx, output).Run(); err != nil {
			return "", fmt.Errorf("%s run probe failed: %w", lang, err)
		}
	}
	if marker != "" {
		_ = store.Atomic(marker, 0600, func(w io.Writer) error {
			_, err := io.WriteString(w, store.Sum([]byte(flag)))
			return err
		})
	}
	return flag, nil
}

func hasBanner(text, name string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		first, _, ok := strings.Cut(line, " ")
		if ok && strings.EqualFold(first, name) {
			return true
		}
	}
	return false
}

func probeMarker(paths ...string) string {
	cache, err := store.UserDir()
	if err != nil {
		return ""
	}
	var key strings.Builder
	key.WriteString("link-probe-v1")
	for _, path := range paths {
		st, err := os.Stat(path)
		if err != nil {
			return ""
		}
		s := st.Sys().(*syscall.Stat_t)
		fmt.Fprintf(&key, "\x00%s\x00%d/%d/%d/%d/%d", path, s.Dev, s.Ino, st.Size(), st.ModTime().UnixNano(), compiler.ChangeTime(st).UnixNano())
	}
	for _, k := range []string{"PATH", "LIBRARY_PATH", "LD_LIBRARY_PATH", "COMPILER_PATH", "GCC_EXEC_PREFIX"} {
		key.WriteByte(0)
		key.WriteString(os.Getenv(k))
	}
	return filepath.Join(cache, "link-probes", store.Sum([]byte(key.String())))
}

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gust/scripts/internal/zigcheck"
)

// Transfer only self-contained, stripped benchmark programs. All fixtures are
// generated and checked on each machine. Installation and SSH time stay
// outside the measured windows.
func (c config) bundle() ([]byte, error) {
	var archive bytes.Buffer
	z := gzip.NewWriter(&archive)
	t := tar.NewWriter(z)
	write := func(name string, data []byte) error {
		if err := t.WriteHeader(&tar.Header{Name: name, Mode: 0700, Size: int64(len(data))}); err != nil {
			return err
		}
		_, err := t.Write(data)
		return err
	}
	var sums strings.Builder
	files := []string{"enginebench", "engine-go", "engine-zig", "gust", "zig-shim"}
	if c.tuned {
		files = append(files, "engine-zig-tuned")
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(c.dir, f))
		if err != nil {
			return nil, err
		}
		if len(data) > 32<<20 || !bytes.HasPrefix(data, []byte("\x7fELF")) {
			return nil, fmt.Errorf("invalid Linux benchmark file %s", f)
		}
		if home := os.Getenv("HOME"); len(home) > 1 && bytes.Contains(data, []byte(home+"/")) {
			return nil, fmt.Errorf("rebuild %s without local paths", f)
		}
		if err := write(f, data); err != nil {
			return nil, err
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), f)
	}
	if err := write("checksums.txt", []byte(sums.String())); err != nil {
		return nil, err
	}
	if err := t.Close(); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return archive.Bytes(), nil
}

func (c config) remote(ctx context.Context, add func(sample) error) error {
	cfg, err := zigcheck.Enrolled()
	if err != nil {
		return err
	}
	if len(cfg.Workers) == 0 {
		return errors.New("no enrolled workers")
	}
	if err := c.validate(); err != nil {
		return err
	}
	archive, err := c.bundle()
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(cfg.Workers))
	var mu sync.Mutex
	for i, name := range cfg.Workers {
		wg.Go(func() {
			// All substitutions have been restricted to integers, fixed
			// identifiers and validated Sortie names.
			body := fmt.Sprintf(`set -eu
umask 077
d=$(mktemp -d)
trap "rm -r \"$d\"" EXIT
cd "$d"
tar -xzf -
sha256sum -c checksums.txt >/dev/null
export PATH="$HOME/.cache/gust/worker/tools/0.17.1:$PATH"
unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET DBUS_SESSION_BUS_ADDRESS XAUTHORITY
./enginebench -bin . -out - -host %s -slots %d -jobs %d -cold %d -samples %d -variants %s -cases %s -tuned=%t -large=%t`,
				name, c.slots, c.jobs, c.cold, c.n, c.variants, c.scenarios, c.tuned, c.large)
			cmd, err := cfg.Exec(ctx, name, body)
			if err != nil {
				errs[i] = err
				return
			}
			cmd.Stdin = bytes.NewReader(archive)
			cmd.Stderr = os.Stderr
			data, err := cmd.Output()
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", name, err)
				return
			}
			rows, err := readData(bytes.NewReader(data))
			if err != nil {
				errs[i] = err
				return
			}
			want := len(strings.Split(c.variants, ",")) * len(strings.Split(c.scenarios, ",")) * c.n
			if len(rows) != want {
				errs[i] = fmt.Errorf("%s returned %d of %d records", name, len(rows), want)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, r := range rows {
				if r.Host != name {
					errs[i] = errors.New("wrong benchmark host")
					return
				}
				if err := add(r); err != nil {
					errs[i] = err
					return
				}
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

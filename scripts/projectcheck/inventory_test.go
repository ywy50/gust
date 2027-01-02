package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type sourceInventory struct {
	Trial, Programs, Records, Fields               int
	MinBytes, MaxBytes, LinesPerFile, ProgramBytes int
	SourceFiles, SourceBytes, SourceLines          int
}

func inventory(p loadProfile, seed uint64) (sourceInventory, error) {
	r := sourceInventory{Trial: p.Trial, Records: p.Records, Fields: p.Extra + 2}
	add := func(name, body string) {
		if strings.HasSuffix(name, ".zig") || strings.HasSuffix(name, ".c") {
			r.SourceFiles++
			r.SourceBytes += len(body)
			r.SourceLines += strings.Count(body, "\n")
		}
	}
	files, err := sources(p.Size, seed)
	if err != nil {
		return r, err
	}
	// The JSON generator replaces these originals. Count each final file once.
	for _, name := range programs(p.Size) {
		delete(files, name+".zig")
	}
	for name, body := range files {
		add(name, body)
	}
	// Include the local package as extracted by zig fetch. Skip the archive,
	// manifests and embedded data, just as for the rest of the project.
	z, err := gzip.NewReader(strings.NewReader(files["fetched.tar.gz"]))
	if err != nil {
		return r, err
	}
	defer z.Close()
	ar := tar.NewReader(z)
	for {
		h, err := ar.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return r, err
		}
		data, err := io.ReadAll(ar)
		if err != nil {
			return r, err
		}
		add(h.Name, string(data))
	}
	err = renderRecords(p.Size, seed, p.Extra, p.Records, func(name, body string) error {
		lines := strings.Count(body, "\n")
		if name != fmt.Sprintf("part%d.zig", r.Programs) || !strings.HasSuffix(body, "\n") ||
			strings.Count(body, "std.json.parseFromSlice(") != p.Records ||
			strings.Count(body, "total +%=") != p.Extra*p.Records ||
			strings.Count(body, ": u64,") < (r.Fields-1)*p.Records {
			return fmt.Errorf("unexpected JSON parser in %s", name)
		}
		if r.Programs == 0 {
			r.MinBytes = len(body)
			r.LinesPerFile = lines
		}
		if lines != r.LinesPerFile {
			return fmt.Errorf("different line counts in trial %d", p.Trial)
		}
		r.MinBytes = min(r.MinBytes, len(body))
		r.MaxBytes = max(r.MaxBytes, len(body))
		r.Programs++
		r.ProgramBytes += len(body)
		add(name, body)
		return nil
	})
	return r, err
}

func TestSourceInventory(t *testing.T) {
	dir := filepath.Join("..", "..", "docs", "reports", "cache-discovery")
	data, err := os.ReadFile(filepath.Join(dir, "workloads.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	for i := 1; ; i++ {
		p := loadDeclaration{loadProfile: loadProfile{Records: 1}}
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if p.Trial != i || p.Size < 1 {
			t.Fatalf("invalid workload %d", i)
		}
		if err := p.checkPlan(); err != nil {
			t.Fatal(err)
		}
		a, err := inventory(p.loadProfile, loadSeed(i, 0))
		if err != nil {
			t.Fatal(err)
		}
		b, err := inventory(p.loadProfile, loadSeed(i, 1))
		if err != nil {
			t.Fatal(err)
		}
		if a != b || a.Programs != p.Size {
			t.Fatalf("report both inputs separately: %+v vs %+v", a, b)
		}
		if err := json.NewEncoder(&got).Encode(a); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(filepath.Join(dir, "source-sizes.jsonl"))
	if err != nil || !bytes.Equal(want, got.Bytes()) {
		t.Fatalf("published source counts differ from the generated inputs. Review the measured rows:\n%s", got.Bytes())
	}
}

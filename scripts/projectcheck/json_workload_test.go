package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Keep the import graph and expected exit values from part(). The
// executable now reads the seed and part number from a JSON record.
func writeJSONPrograms(root string, size int, seed uint64) error {
	return writeTypedPrograms(root, size, seed, 0)
}

func writeTypedPrograms(root string, size int, seed uint64, fields int) error {
	return writeRecords(root, size, seed, fields, 1)
}

func writeRecords(root string, size int, seed uint64, fields, records int) error {
	return renderRecords(size, seed, fields, records, func(name, body string) error {
		return write(root, name, body)
	})
}

// Use the same bytes for the build and for the published source counts.
func renderRecords(size int, seed uint64, fields, records int, emit func(string, string) error) error {
	if fields < 0 || records < 1 || records > 1 && fields == 0 {
		return fmt.Errorf("invalid JSON field count")
	}
	if records > 1 {
		return writeRecordGroups(size, seed, fields, records, emit)
	}
	var types, checks strings.Builder
	if fields > 0 {
		types.WriteString(",")
	}
	for j := range fields {
		fmt.Fprintf(&types, " metric%d: u64,", j)
		fmt.Fprintf(&checks, "    total +%%= data.value.metric%d *%% %d;\n", j, j+1)
	}
	for i := range size {
		_, body, ok := strings.Cut(part(i, seed, false), "pub fn main() u8 { return ")
		expr := fmt.Sprintf("(seed +%% %d)", i)
		if !ok || !strings.Contains(body, expr) {
			return fmt.Errorf("numbered program %d no longer has the expected inputs", i)
		}
		var values strings.Builder
		var sum uint64
		for j := range fields {
			v := (seed+uint64(i))%97 + uint64(j+1)*uint64(i+1)
			fmt.Fprintf(&values, `,"metric%d":%d`, j, v)
			sum += v * uint64(j+1)
		}
		validation := ""
		if fields > 0 {
			validation = fmt.Sprintf("    var total: u64 = 0;\n%s    if (total != %d) return 254;\n", checks.String(), sum)
		}
		input := fmt.Sprintf(`{"seed":%d,"part":%d%s}`, seed, i, values.String())
		source := fmt.Sprintf(`const std = @import("std");
const Request = struct { seed: u64, part: u64%s };

pub fn main() u8 {
    var buffer: [%d]u8 = undefined;
    var arena = std.heap.FixedBufferAllocator.init(&buffer);
    const data = std.json.parseFromSlice(Request, arena.allocator(), %q, .{}) catch return 255;
    defer data.deinit();
%s    return %s`, types.String(), 8192+fields*64, input, validation, strings.Replace(body, expr, "(data.value.seed +% data.value.part)", 1))
		if err := emit(fmt.Sprintf("part%d.zig", i), source); err != nil {
			return err
		}
	}
	return nil
}

func writeRecordGroups(size int, seed uint64, fields, records int, emit func(string, string) error) error {
	for i := range size {
		_, body, found := strings.Cut(part(i, seed, false), "pub fn main() u8 { return ")
		if !found {
			return fmt.Errorf("invalid program %d", i)
		}
		var source strings.Builder
		fmt.Fprintf(&source, "const std = @import(\"std\");\npub fn main() u8 {\n    var buffer: [%d]u8 = undefined;\n", 8192+64*fields)
		for group := range records {
			var input, checks strings.Builder
			fmt.Fprintf(&input, `{"seed":%d,"part":%d`, seed, i)
			source.WriteString("    {\n        const Record = struct { seed: u64, part: u64,")
			sum := seed + uint64(i)
			for k := range fields {
				j := group*fields + k
				value := (seed+uint64(i))%97 + uint64(j+1)*uint64(i+1)
				sum += value * uint64(j+1)
				fmt.Fprintf(&source, " metric%d: u64,", j)
				fmt.Fprintf(&input, `,"metric%d":%d`, j, value)
				fmt.Fprintf(&checks, "        total +%%= data.value.metric%d *%% %d;\n", j, j+1)
			}
			fmt.Fprintf(&source, ` };
        var arena = std.heap.FixedBufferAllocator.init(&buffer);
        const data = std.json.parseFromSlice(Record, arena.allocator(), %q, .{}) catch return 255;
        defer data.deinit();
        var total = data.value.seed +%% data.value.part;
%s        if (total != %d) return 254;
`, input.String()+"}", checks.String(), sum)
			if group == records-1 {
				expr := fmt.Sprintf("(seed +%% %d)", i)
				fmt.Fprintf(&source, "        return %s", strings.Replace(body, expr, "(data.value.seed +% data.value.part)", 1))
			} else {
				source.WriteString("    }\n")
			}
		}
		source.WriteString("}\n")
		if err := emit(fmt.Sprintf("part%d.zig", i), source.String()); err != nil {
			return err
		}
	}
	return nil
}

func TestRecordGroups(t *testing.T) {
	dir := t.TempDir()
	if err := writeRecords(dir, 1, 97, 2, 4); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "part0.zig"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Count(src, "parseFromSlice") != 4 || strings.Count(src, "return 254") != 4 ||
		!strings.Contains(src, "total != 210") || !strings.Contains(src, "metric7") || !strings.Contains(src, `@import("generated")`) {
		t.Fatal("record validation missing")
	}
}

var calibrate = flag.Bool("calibrate-load", false, "measure single-machine cost for the typed JSON fixture")

func loadArgs(mode string) ([]string, error) {
	if mode != "small" && mode != "fast" {
		return nil, fmt.Errorf("unknown Zig optimization %q", mode)
	}
	return []string{"build", "-Doptimize=" + mode}, nil
}

func TestLoadArgs(t *testing.T) {
	for _, mode := range []string{"small", "fast"} {
		args, err := loadArgs(mode)
		if err != nil || len(args) != 2 || args[0] != "build" || args[1] != "-Doptimize="+mode {
			t.Fatal(args, err)
		}
	}
	if _, err := loadArgs("fast -j64"); err == nil {
		t.Fatal("accepted an override")
	}
}

func TestCalibrateLoad(t *testing.T) {
	if !*calibrate {
		t.Skip("opt in with -calibrate-load")
	}
	if *liveFields < 0 || *liveSize < 1 {
		t.Fatal("expected nonnegative fields and positive size")
	}
	zig, err := absolute("zig")
	if err != nil {
		t.Fatal(err)
	}
	s := suite{options: options{size: *liveSize, seed: 700000000, zig: zig}, dir: t.TempDir(), env: os.Environ()}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	if _, err = generate(ctx, s.dir, zig, s.env, s.size, s.seed); err != nil {
		t.Fatal(err)
	}
	if err = writeRecords(s.dir, s.size, s.seed, *liveFields, *liveRecords); err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, name := range programs(s.size) {
		st, err := os.Stat(filepath.Join(s.dir, name+".zig"))
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
	}
	args, err := loadArgs(*liveOptimization)
	if err != nil {
		t.Fatal(err)
	}
	cmd := s.command(ctx, zig, args...)
	start := time.Now()
	raw, err := cmd.CombinedOutput()
	duration := time.Since(start)
	if cmd.ProcessState == nil {
		t.Fatal(err)
	}
	o := resourceSample(1, s.seed, "plain", duration, cmd.ProcessState)
	if encErr := json.NewEncoder(os.Stdout).Encode(struct {
		Fields, Programs, Records                   int
		Optimization                                string
		Bytes                                       int64
		Exit                                        int
		WallUS, CPUUS, PeakKiB, InBlocks, OutBlocks int64
	}{*liveFields, s.size, *liveRecords, *liveOptimization, total, cmd.ProcessState.ExitCode(), o.WallUS, o.CPUUS, o.PeakKiB, o.InBlocks, o.OutBlocks}); encErr != nil {
		t.Fatal(encErr)
	}
	if err != nil {
		t.Fatalf("%v %.1400s", err, raw)
	}
	if _, err = s.outputs(ctx, phase{name: "plain"}); err != nil {
		t.Fatal(err)
	}
}

func TestTypedPrograms(t *testing.T) {
	dir := t.TempDir()
	if err := writeTypedPrograms(dir, 2, 97, 2); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "part1.zig"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"metric0: u64", "metric1: u64", `\"metric0\":3,\"metric1\":5`, "if (total != 13) return 254", "data.value.metric1 *% 2"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestJSONProgramInputs(t *testing.T) {
	dir := t.TempDir()
	for _, seed := range []uint64{134800211, 134800308} {
		if err := writeJSONPrograms(dir, 2, seed); err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("part%d.zig", i)))
			if err != nil {
				t.Fatal(err)
			}
			s := string(b)
			if !strings.Contains(s, fmt.Sprintf("%q", fmt.Sprintf(`{"seed":%d,"part":%d}`, seed, i))) ||
				!strings.Contains(s, "data.value.seed +% data.value.part") ||
				!strings.Contains(s, `@import("shared")`) || strings.Contains(s, `@import("generated")`) != (i == 0) {
				t.Fatal(s)
			}
		}
	}
}

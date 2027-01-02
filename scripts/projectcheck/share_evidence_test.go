package main

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var shareImport = flag.String("share-import", "", "comma-separated private directories whose worker share measurements to publish, oldest first")

const shareEvidence = "../../docs/reports/worker-share"

// publishedBuild joins the record saved before verification with its result.
type publishedBuild struct {
	shareBuild
	// CPUTicks holds compiler CPU per sampled second, client first. One tick
	// is 10 ms. Client samples last 950 ms and worker samples 650 ms.
	CPUTicks [][]int `json:",omitempty"`
}

func readBuilds(path string) ([]publishedBuild, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var builds []publishedBuild
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 64<<20)
	for lines.Scan() {
		b := publishedBuild{shareBuild: shareBuild{shareCounts: &shareCounts{}}}
		if err := json.Unmarshal(lines.Bytes(), &b); err != nil {
			return nil, err
		}
		if b.Slots == 0 { // Plain Zig or a failed build has no trace.
			b.shareCounts = nil
		}
		for _, w := range b.Windows {
			ticks := make([]int, len(w.Machines))
			for i, m := range w.Machines {
				ticks[i] = m.Ticks
			}
			b.CPUTicks = append(b.CPUTicks, ticks)
		}
		b.Windows = nil
		if n := len(builds); b.Verified && n > 0 && !builds[n-1].Verified && builds[n-1].Seed == b.Seed && builds[n-1].Route == b.Route {
			b.CPUTicks = builds[n-1].CPUTicks
			builds[n-1] = b
			continue
		}
		builds = append(builds, b)
	}
	return builds, lines.Err()
}

// TestShareImport replaces the published copy with every recorded build,
// including unverified ones.
func TestShareImport(t *testing.T) {
	if *shareImport == "" {
		t.Skip("opt in with -share-import")
	}
	var builds []publishedBuild
	jobs := [][]string{shareHeader}
	for dir := range strings.SplitSeq(*shareImport, ",") {
		more, err := readBuilds(filepath.Join(dir, "builds.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		builds = append(builds, more...)
		f, err := os.Open(filepath.Join(dir, "jobs.csv"))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(f).ReadAll()
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			// Block 0 predates the last columns. Leave them empty.
			jobs = append(jobs, append(row, make([]string, len(shareHeader)-len(row))...))
		}
	}
	var out strings.Builder
	for _, b := range builds {
		if !b.Live {
			t.Fatal("publish live builds only")
		}
		line, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "%s\n", line)
	}
	var packed bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	if err := errors.Join(csv.NewWriter(gz).WriteAll(jobs), gz.Close()); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"live-builds.jsonl": []byte(out.String()), "live-jobs.csv.gz": packed.Bytes()} {
		if err := os.WriteFile(filepath.Join(shareEvidence, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// raceSummary answers who finished first and why, from the per-job rows.
type raceSummary struct {
	Held, Raced, ClientWon int
	HeadStart              int64 // median ms the worker had the job before the client copy
	WorkerRunning          int   // lost jobs whose worker compiler had started before the client copy
	// Medians over jobs that the client finished first, in ms.
	ClientCompile, WorkerCompile, WorkerOther int64
	WorkerNotSlower                           int // lost although the worker compiled at least as fast
	Ended                                     int // lost attempts that reported their spans
	ClientCPU, LostClientCPU, LostWorkerMS    int64
}

func middle(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return v[len(v)/2]
}

func summarizeRaces(rows []map[string]string) raceSummary {
	var s raceSummary
	num := func(r map[string]string, c string) int64 { n, _ := strconv.ParseInt(r[c], 10, 64); return n }
	client := map[string]map[string]string{}
	var head, here, there, other []int64
	for _, r := range rows {
		if r["event"] == "overtaken" {
			continue
		}
		s.ClientCPU += num(r, "client_cpu_ms")
		if r["event"] == "remote" {
			s.LostClientCPU += num(r, "client_cpu_ms")
		}
		if r["event"] == "remote" || r["client_won"] == "true" {
			s.Held++
		}
		if r["raced"] == "true" {
			s.Raced++
			head = append(head, num(r, "race_after_ms"))
		}
		if r["client_won"] == "true" {
			s.ClientWon++
			client[r["program"]] = r
		}
	}
	for _, r := range rows {
		won := client[r["program"]]
		if r["event"] != "overtaken" || won == nil {
			continue
		}
		s.LostWorkerMS += num(r, "compile_ms")
		if num(r, "compile_ms") == 0 {
			continue // Stopped when the build ended.
		}
		s.Ended++
		mine, theirs := num(won, "compile_ms"), num(r, "compile_ms")
		here, there, other = append(here, mine), append(there, theirs), append(other, num(r, "duration_ms")-theirs)
		if theirs <= mine {
			s.WorkerNotSlower++
		}
		if num(r, "connect_ms")+num(r, "send_ms")+num(r, "stage_ms")+num(r, "queue_ms") < num(won, "race_after_ms") {
			s.WorkerRunning++
		}
	}
	s.HeadStart, s.ClientCompile, s.WorkerCompile, s.WorkerOther = middle(head), middle(here), middle(there), middle(other)
	return s
}

func TestSummarizeRaces(t *testing.T) {
	data := strings.Join(shareHeader, ",") + `
1,auto,0,local,1,true,true,false,0,0,0,0,0,0,0,0,0,900,0,0,1000,100,800
1,auto,1,remote,1,true,false,false,0,0,0,0,0,0,0,0,0,700,0,0,1200,300,250
1,auto,2,local,,false,false,false,0,0,0,0,0,0,0,0,0,900,0,0,900,0,850
1,auto,0,overtaken,1,false,false,false,0,0,0,0,0,0,5,5,20,800,0,0,1500,0,0
`
	rows, err := jobRows(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	want := raceSummary{Held: 2, Raced: 2, ClientWon: 1, HeadStart: 300, WorkerRunning: 1, ClientCompile: 900, WorkerCompile: 800, WorkerOther: 700, WorkerNotSlower: 1, Ended: 1, ClientCPU: 1900, LostClientCPU: 250, LostWorkerMS: 800}
	if got := summarizeRaces(rows); got != want {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func jobRows(in io.Reader) ([]map[string]string, error) {
	records, err := csv.NewReader(in).ReadAll()
	if err != nil {
		return nil, err
	}
	var rows []map[string]string
	for _, record := range records[1:] {
		row := map[string]string{}
		for i, name := range records[0] {
			row[name] = record[i]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// TestShareEvidence recounts the published builds from their jobs and prints
// the figures that the report quotes.
func TestShareEvidence(t *testing.T) {
	builds, err := readBuilds(filepath.Join(shareEvidence, "live-builds.jsonl"))
	if os.IsNotExist(err) {
		t.Skip("no live builds published")
	}
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(shareEvidence, "live-jobs.csv.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	all, err := jobRows(gz)
	if err != nil {
		t.Fatal(err)
	}
	seen, later := 0, ""
	for _, b := range builds {
		if b.Block > 60 {
			if later = cmp.Or(later, b.Gust); b.Gust != later {
				t.Errorf("block %d ran %s, the stage started with %s", b.Block, b.Gust, later)
			}
		}
		routes, workers, size := sharePlan(b.Block)
		if !slices.Contains(shareBlocks, b.Block) || b.Workers != workers || b.Programs != size || len(b.LoadBefore) != workers+1 {
			t.Errorf("block %d %s: unexpected plan", b.Block, b.Route)
			continue
		}
		at := (int(b.Seed-900_000_000) / 97) - b.Block*len(shareRoutes)
		if at < 0 || at >= len(routes) || b.Seed != shareSeed(b.Block, at) || b.Route != routes[at] && b.Route != "reference" {
			t.Errorf("block %d %s: seed %d is not in the manifest", b.Block, b.Route, b.Seed)
		}
		if b.shareCounts == nil {
			continue
		}
		var rows []map[string]string
		for _, r := range all {
			if r["block"] == strconv.Itoa(b.Block) && r["route"] == b.Route {
				rows = append(rows, r)
			}
		}
		s := summarizeRaces(rows)
		accepted := 0
		for _, n := range b.Results {
			accepted += n
		}
		if s.Raced != b.Raced || s.ClientWon != b.ClientWon || s.Held != accepted+s.ClientWon+sum(b.WorkerCacheHits) || s.ClientCPU != b.ClientCPUMS || s.LostClientCPU != b.LostClientCPUMS {
			t.Errorf("block %d %s: jobs give %+v, the build recorded %+v", b.Block, b.Route, s, *b.shareCounts)
		}
		seen += len(rows)
		t.Logf("block=%d workers=%d route=%s wall=%.1f results=%v share=%.2f waiting=%.1f client=%.1f mem=%d tasks=%d cpu=%.0f %+v", b.Block, b.Workers, b.Route, float64(b.WallUS)/1e6, b.Results, b.SharePct, b.WaitingPct, b.ClientBusyPct, b.PeakMemoryMiB, b.PeakTasks, float64(b.CPUUS)/1e6, s)
	}
	if seen != len(all) {
		t.Errorf("%d of %d job rows belong to a published build", seen, len(all))
	}
}

func sum(v []int) (n int) {
	for _, x := range v {
		n += x
	}
	return n
}

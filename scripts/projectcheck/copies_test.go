package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
	"gust/scripts/internal/zigcheck"
)

// Only positions and copy states enter the journal. Keys and executable
// digests are private to the controller and four trusted observers.
type copyProbe struct {
	observers *observers
	queries   [][2]string
}

type copySnapshot struct {
	Trial       int
	Seed        uint64
	Arm         string
	InventoryUS int64
	Stores      [4]string
}

func (p *copyProbe) prepare(trace zigcheck.Trace, reference map[string][32]byte, size int) error {
	seen := make(map[string]bool)
	for _, name := range programs(size) {
		a := trace.Actions[name]
		sum, ok := reference["bin/"+name]
		if !ok || a.Command != "build-exe" || a.Event != "local" || !store.ValidHash(a.Key) || seen[a.Key] {
			return fmt.Errorf("missing reference or duplicate key for %s", name)
		}
		seen[a.Key] = true
		p.queries = append(p.queries, [2]string{a.Key, fmt.Sprintf("%x", sum)})
	}
	return nil
}

func (p *copyProbe) match(trace zigcheck.Trace) error {
	if len(p.queries) == 0 {
		return fmt.Errorf("missing worker inventory")
	}
	for i, name := range programs(len(p.queries)) {
		if trace.Actions[name].Key != p.queries[i][0] {
			return fmt.Errorf("rebuild changed key for %s", name)
		}
	}
	return nil
}

func checkBatch(m *meter, batch [][2]string) (string, error) {
	buf, err := json.Marshal(batch)
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(m.in, "copies %s\n", buf); err != nil {
		return "", err
	}
	line, err := m.reader.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	var s string
	if json.Unmarshal(line, &s) != nil || len(s) != len(batch) || strings.Trim(s, "+-!") != "" {
		return "", fmt.Errorf("invalid worker inventory response")
	}
	return s, nil
}

func (p *copyProbe) inspect(trial int, seed uint64, arm string) (copySnapshot, error) {
	r := copySnapshot{Trial: trial, Seed: seed, Arm: arm}
	if len(p.queries) == 0 {
		return r, fmt.Errorf("missing reference keys")
	}
	start := time.Now()
	for i := range r.Stores {
		m := &(*p.observers)[i+1]
		var s strings.Builder
		for batch := range slices.Chunk(p.queries, 128) {
			timer := time.AfterFunc(30*time.Second, func() { _ = m.cmd.Process.Kill() })
			state, err := checkBatch(m, batch)
			if !timer.Stop() || err != nil {
				return r, fmt.Errorf("incomplete worker %d inventory", i+1)
			}
			s.WriteString(state)
		}
		r.Stores[i] = s.String()
	}
	r.InventoryUS = time.Since(start).Microseconds()
	return r, nil
}

type probeWriter struct{ io.Writer }

func (probeWriter) Close() error { return nil }

func TestCopyProbe(t *testing.T) {
	k := store.Sum([]byte("one"))
	a := zigcheck.Event{Key: k, Event: "local", Command: "build-exe"}
	tr := zigcheck.Trace{Actions: map[string]zigcheck.Event{"part0": a}}
	var p copyProbe
	if p.prepare(tr, nil, 1) == nil || p.match(tr) == nil {
		t.Fatal("missing reference")
	}
	if err := p.prepare(tr, map[string][32]byte{"bin/part0": {}}, 1); err != nil {
		t.Fatal(err)
	}
	if err := p.match(tr); err != nil {
		t.Fatal(err)
	}
	delete(tr.Actions, "part0")
	if p.match(tr) == nil {
		t.Fatal("accepted changed action")
	}
	for _, line := range []string{"", "\"+\"", "\"1\"\n", "\"++\"\n", "junk\n", "\"+\"\n"} {
		var buf strings.Builder
		m := meter{in: probeWriter{&buf}, reader: bufio.NewReader(strings.NewReader(line))}
		r, err := checkBatch(&m, p.queries)
		if !strings.HasPrefix(buf.String(), "copies [[\""+k+"\"") || (err == nil) != (line == "\"+\"\n") || err == nil && r != "+" {
			t.Fatal("invalid inventory protocol", line)
		}
	}
}

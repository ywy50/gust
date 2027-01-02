package main

import (
	"bytes"
	"testing"
)

func TestScenarioFinalize(t *testing.T) {
	sc := scenario{Name: "test", RawBytes: 10_000_000, V1WireBytes: 2_500_000, V2WireBytes: 10_000, MinTarget: 99.0}
	sc.finalize()
	if !sc.Passed {
		t.Fatalf("expected pass, got %.2f%%", sc.ReductionV1)
	}
	if sc.ReductionV1 < 99.5 || sc.ReductionRaw < 99.8 {
		t.Fatalf("unexpected reductions: v1=%.2f raw=%.2f", sc.ReductionV1, sc.ReductionRaw)
	}

	fail := scenario{Name: "fail", RawBytes: 1000, V1WireBytes: 500, V2WireBytes: 100, MinTarget: 99.0}
	fail.finalize()
	if fail.Passed {
		t.Fatal("expected failure below target")
	}
}

func TestHelpOutput(t *testing.T) {
	var buf bytes.Buffer
	err := run([]string{"--help"}, &buf)
	if err == nil || !bytes.Contains(buf.Bytes(), []byte("scripts/wirebench")) {
		t.Fatalf("unexpected help: %v %q", err, buf.String())
	}
}

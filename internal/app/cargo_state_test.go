package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gust/internal/store"
)

func TestRustClientNumber(t *testing.T) {
	if cache := os.Getenv("GUST_TEST_CLIENT_NUMBER"); cache != "" {
		r, err := openRustStates(cache)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("client=" + r.client)
		return
	}
	for name, content := range map[string]string{
		"missing": "", "empty after a crash": "", "cut short": strings.Repeat("a", 20), "not a number": strings.Repeat("x", 64),
	} {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			path := filepath.Join(rustStateDir(cache), "client")
			if name != "missing" {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Processes that start together must use the same number.
			var started []*exec.Cmd
			var outputs []*strings.Builder
			for range 8 {
				cmd := exec.Command(os.Args[0], "-test.run=^TestRustClientNumber$")
				cmd.Env = append(os.Environ(), "GUST_TEST_CLIENT_NUMBER="+cache)
				out := new(strings.Builder)
				cmd.Stdout, cmd.Stderr = out, out
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				started, outputs = append(started, cmd), append(outputs, out)
			}
			for i, cmd := range started {
				if err := cmd.Wait(); err != nil {
					t.Fatalf("%v\n%s", err, outputs[i])
				}
			}
			data, err := os.ReadFile(path)
			if err != nil || !store.ValidHash(string(data)) {
				t.Fatalf("stored number %q: %v", data, err)
			}
			for _, out := range outputs {
				if !strings.Contains(out.String(), "client="+string(data)+"\n") {
					t.Fatalf("another number than %s in\n%s", data, out)
				}
			}
			if r, err := openRustStates(cache); err != nil || r.client != string(data) {
				t.Fatalf("a later build changed the number: %v", err)
			}
		})
	}
}

// Nothing about Rust state may keep a user from clearing the workers.
func TestWorkersClearWithDamagedRustState(t *testing.T) {
	number := store.Sum([]byte("client"))
	for _, tc := range []struct{ name, client, hint, warning string }{
		{"no state", "", "", ""},
		{"empty number", "", "gust-1", "damaged client number"},
		{"broken number", "xyz", "gust-1", "damaged client number"},
		{"empty hint", number, "", ""},
		{"unreachable worker", number, "gust-1", "could not delete Rust compiler state on gust-1"},
		{"worker no longer enrolled", number, "gust-other", "could not delete Rust compiler state on gust-other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			config, cache := filepath.Join(root, "workers.json"), filepath.Join(root, "cache")
			files := map[string]string{config: `{"workers":["gust-1"],"sortie":"/usr/bin/false"}`}
			if tc.name != "no state" {
				files[filepath.Join(rustStateDir(cache), "client")] = tc.client
				files[filepath.Join(rustStateDir(cache), store.Sum([]byte("crate")))] = tc.hint
			}
			for path, text := range files {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), gustBinary(t), "workers", "clear")
			cmd.Env = []string{"HOME=" + root, "PATH=/usr/bin:/bin", "GUST_CONFIG=" + config, "GUST_CACHE_DIR=" + cache,
				"XDG_RUNTIME_DIR=" + root, "GUST_KEEPALIVE=off"}
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil || !strings.Contains(stdout.String(), "No workers configured") {
				t.Fatalf("workers were not cleared: %v\n%s\n%s", err, &stdout, &stderr)
			}
			if tc.warning == "" && stderr.Len() != 0 || !strings.Contains(stderr.String(), tc.warning) {
				t.Errorf("warning %q, want %q", &stderr, tc.warning)
			}
			if data, err := os.ReadFile(config); err != nil || strings.Contains(string(data), "gust-1") {
				t.Errorf("still enrolled: %s %v", data, err)
			}
			if _, err := os.Stat(rustStateDir(cache)); err == nil {
				t.Error("the client still remembers Rust state")
			}
		})
	}
}

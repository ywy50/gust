package rebrewcompile

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestStockEnv(t *testing.T) {
	t.Setenv("PYTHONPATH", "")
	root, dir := t.TempDir(), t.TempDir()
	if env := StockEnv(dir, root); env != nil {
		t.Fatalf("unrelated build modified: %q", env)
	}
	if err := os.WriteFile(filepath.Join(root, "rebrew-project.toml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "relative", dir + ":other"} {
		if env := StockEnv(bad, root); env != nil {
			t.Fatalf("unsafe directory accepted: %q", env)
		}
	}
	if env := StockEnv(dir, root); !slices.Equal(env, []string{"PYTHONPATH=" + dir}) {
		t.Fatal(env)
	}
	path := filepath.Join(dir, "rebrew", "__init__.py")
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, stockAdapter) {
		t.Fatalf("adapter was not staged: %v", err)
	}
	if env := StockEnv(dir, root); env != nil {
		t.Fatalf("adapter reused existing directory: %q", env)
	}
	t.Setenv("PYTHONPATH", "first:second")
	dir = t.TempDir()
	if env := StockEnv(dir, root); !slices.Equal(env, []string{"PYTHONPATH=first:second:" + dir}) {
		t.Fatal(env)
	}
}

func TestStockAdapter(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "uv", "run", "--offline", "--no-project", "stock_test.py")
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1", "UV_CACHE_DIR="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stock Rebrew adapter: %v\n%s", err, out)
	}
}

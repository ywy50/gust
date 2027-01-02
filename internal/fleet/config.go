// Package fleet manages user-enrolled worker sessions (never provisions VMs or scans sessions).
package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gust/internal/store"
)

type Config struct {
	Workers     []string `json:"workers"`
	Via         string   `json:"via,omitempty"`
	Sortie      string   `json:"sortie,omitempty"`
	Rustc       string   `json:"rustc,omitempty"`
	Rebrew      bool     `json:"rebrew,omitempty"`
	Provider    string   `json:"provider,omitempty"`
	WorkerSlots int      `json:"slots,omitempty"`
	// Idle is how long an unused session stays open for the next build.
	Idle time.Duration `json:"-"`
	// Route is auto|remote|local (empty = default); LocalJobs caps local compilers (0 = calculated).
	Route     string `json:"-"`
	LocalJobs int    `json:"-"`
}

var hostPattern = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var binPattern = regexp.MustCompile(`^[a-zA-Z0-9_./][a-zA-Z0-9_./+-]*$`)

func (c Config) Validate() error {
	return c.validateNames(make(map[string]int, len(c.Workers)))
}

// Keep the positions already visited for duplicate detection when a Zig
// pool needs reverse lookup. A symbolic range costs one entry at most.
func (c Config) validateNames(positions map[string]int) error {
	if err := c.validateProvider(); err != nil {
		return err
	}
	r, err := c.interval()
	if err != nil {
		return err
	}
	for i, name := range c.Workers {
		if i == 0 && r.count > 0 {
			continue
		}
		if !c.validName(name) {
			if c.provider() != sortieProvider {
				return fmt.Errorf("invalid worker name %q", name)
			}
			return fmt.Errorf("invalid worker %q: a Sortie session name has 1 to 63 letters, digits, dots, underscores or dashes and starts with a letter, but not with bc-", name)
		}
		if _, duplicate := positions[name]; duplicate || r.contains(name) {
			return fmt.Errorf("duplicate worker %q", name)
		}
		positions[name] = i + max(0, r.count-1)
	}
	if c.Via != "" && !hostPattern.MatchString(c.Via) {
		return errors.New("invalid SSH host alias")
	}
	if c.Sortie != "" && !binPattern.MatchString(c.Sortie) {
		return errors.New("invalid sortie command path")
	}
	if c.WorkerSlots < 0 {
		return errors.New("the number of worker slots cannot be negative")
	}
	return nil
}

func configPath() (string, error) {
	if v := os.Getenv("GUST_CONFIG"); v != "" {
		return filepath.Abs(v)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gust", "workers.json"), nil
}

func (c Config) Save() error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := ValidateRustc(c.Rustc); err != nil {
		return err
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	return store.Atomic(path, 0600, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(c)
	})
}

func ValidateRustc(path string) error {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("Rust compiler path %q must be absolute", path)
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("Rust compiler %q is missing or is not a regular file", path)
	}
	if _, err := exec.LookPath(path); err != nil {
		return fmt.Errorf("Rust compiler %q is not executable: %w", path, err)
	}
	return nil
}

func enrollment() (Config, error) {
	var c Config
	path, err := configPath()
	if err != nil {
		return c, err
	}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || int(owner.Uid) != os.Getuid() || st.Mode().Perm()&0022 != 0 {
		return c, errors.New("worker config must be a regular file writable only by its owner")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("worker config: %w", err)
	}
	return c, nil
}

// Load is for bulk operations that need an explicit list.
func Load(names, via string) (Config, error) {
	c, err := LoadPool(names, via)
	if err != nil {
		return Config{}, err
	}
	return c.Explicit()
}

// LoadPool preserves compact enrollment. Only the trusted file or an
// explicit set operation may introduce range syntax.
func LoadPool(names, via string) (Config, error) {
	if names == "" {
		names = os.Getenv("GUST_WORKERS")
	}
	if strings.ContainsAny(names, "[]") {
		return Config{}, errors.New("use literal names in worker overrides, or enroll with gust workers set --ranges")
	}
	return load(names, via)
}

func load(names, via string) (Config, error) {
	var c Config
	saved, err := enrollment()
	if names == "" {
		if err != nil {
			return c, err
		}
		c = saved
	} else {
		// A per-invocation worker selection changes the route, while the
		// saved compiler remains the default for the build.
		if err == nil {
			c.Rustc = saved.Rustc
			c.Rebrew = saved.Rebrew
		}
		if names != "off" {
			c.Workers = strings.Fields(strings.ReplaceAll(names, ",", " "))
		}
	}
	if via == "" {
		via = os.Getenv("GUST_VIA")
	}
	if via != "" {
		c.Via = via
	}
	if bin := os.Getenv("GUST_SORTIE"); bin != "" {
		c.Sortie = bin
	}
	if provider := os.Getenv("GUST_PROVIDER"); provider != "" {
		if c.Provider = provider; provider != sortieProvider && os.Getenv("GUST_SORTIE") == "" {
			c.Sortie = "" // A saved path belongs to the saved provider.
		}
	}
	if slots := os.Getenv("GUST_WORKER_SLOTS"); slots != "" {
		c.WorkerSlots, err = strconv.Atoi(slots)
		if err != nil {
			return c, fmt.Errorf("invalid GUST_WORKER_SLOTS: %q", slots)
		}
	}
	if c.Idle, err = parseIdle(os.Getenv("GUST_KEEPALIVE")); err != nil {
		return c, err
	}
	switch c.Route = os.Getenv("GUST_ROUTE"); c.Route {
	case "", "auto", "remote", "local":
	default:
		return c, errors.New("GUST_ROUTE must be auto, remote or local")
	}
	if v := os.Getenv("GUST_LOCAL_JOBS"); v != "" {
		if c.LocalJobs, err = strconv.Atoi(v); err != nil || c.LocalJobs < 1 || c.LocalJobs > MaxLocalJobs {
			return c, fmt.Errorf("GUST_LOCAL_JOBS must be a number from 1 to %d", MaxLocalJobs)
		}
	}
	return c, c.Validate()
}

// Ready verifies offline prerequisites (gateway/Sortie CLI and worker binary).
func (c Config) Ready() error {
	if err := c.Validate(); err != nil {
		return err
	}
	for _, name := range c.Workers {
		if r, _ := c.interval(); r.count > 0 {
			name = r.name(0)
		}
		cmd, err := c.Exec(context.Background(), name, "true")
		if err != nil {
			return err
		}
		if cmd.Err != nil {
			return cmd.Err
		}
		if _, err := exec.LookPath(cmd.Path); err != nil {
			return fmt.Errorf("cannot run the %s provider: %w", c.provider(), err)
		}
		break
	}
	_, err := loadBinary()
	return err
}

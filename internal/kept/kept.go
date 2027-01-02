// Package kept keeps Zig's incremental compilers running between builds.
//
// A keeper process owns the compilers. Builds reach it over a private socket
// in Gust's cache directory and use one compiler at a time.
package kept

import (
	"errors"
	"os"
	"time"

	"gust/internal/store"
)

const (
	defaultIdle = 10 * time.Minute
	maxIdle     = 24 * time.Hour

	maxCompilers = 4
	maxMemory    = 4 << 30 // of all compilers, after an update
	maxReply     = 32 << 20
)

// Command is set only by the real gust binary, as in the fleet package.
var Command string

// ErrBusy means that another build is using the compiler.
var ErrBusy = errors.New("another build is using the kept compiler")

// Idle parses GUST_ZIG_KEEP. Zero means off.
func Idle() (time.Duration, error) {
	switch text := os.Getenv("GUST_ZIG_KEEP"); text {
	case "", "off", "0":
		return 0, nil
	case "on", "1":
		return defaultIdle, nil
	default:
		d, err := time.ParseDuration(text)
		if err != nil || d < time.Second || d > maxIdle {
			return 0, errors.New("GUST_ZIG_KEEP must be on, off or a duration from 1s to 24h")
		}
		return d, nil
	}
}

// Input is one file that the program is compiled from.
type Input struct {
	Path, Hash string
	Zig        bool
	Stamp      store.Stamp
}

// unseen reports an edit that Zig cannot notice. It compares only these values.
func (i Input) unseen(old Input) bool {
	return i.Hash != old.Hash && i.Stamp.Size == old.Stamp.Size && i.Stamp.Modified == old.Stamp.Modified && i.Stamp.Ino == old.Stamp.Ino
}

// Request describes one update.
type Request struct {
	Key    string // of everything that selects a compiler
	Dir    string
	Args   []string // the compiler and its arguments, without a cache directory
	Env    []string
	Inputs []Input // sorted by path
	Idle   time.Duration
	Since  time.Time // start of the build. Newer compilers are never evicted for it
	Fresh  bool      // the last answer was wrong, so start over

	// Stage, if set, writes the named inputs into the compiler's own source
	// directory, where the compiler then runs. It must replace files, not
	// write into them. The keeper fills in Dir and the stamps.
	Stage func(dir string, paths []string) error `json:"-"`
}

// Update is the answer to a request.
type Update struct {
	Started bool   // a new compiler did the work
	Reason  string // why it was started
	Reply   []byte // a complete compiler conversation
	Log     string // what the compiler wrote to stderr
	Dir     string // the compiler's private cache directory
	Sources string // where Stage wrote
	PID     int
	Updates int
	Read    int64 // bytes that the compiler read for it
}

// Compiler describes one kept compiler.
type Compiler struct {
	Name    string    `json:"name"`
	Project string    `json:"project"`
	PID     int       `json:"pid"`
	InUse   bool      `json:"in_use"`
	Updates int       `json:"updates"`
	Memory  int64     `json:"memory_bytes"`
	Used    time.Time `json:"used"`
}

// restart explains why an update could miss a change, or returns "".
func restart(old, now []Input) string {
	if len(old) != len(now) {
		return "the set of input files changed"
	}
	for i, in := range now {
		switch was := old[i]; {
		case in.Path != was.Path:
			return "the set of input files changed"
		case in.Hash != was.Hash && !in.Zig:
			return in.Path + " changed"
		}
	}
	return ""
}

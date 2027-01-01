package linker

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type Options struct {
	Trace, TraceJSON bool
	// Rust's linker shim has already classified its arguments. Preserve the
	// bundled linker arguments for retry and keep traces outside rustc stderr.
	Rust        bool
	RustLLD     string // rustc's validated -B prefix, including the option
	Original    []string
	TraceWriter io.Writer
	Verify      func(name string) error
}

func (o Options) Report(driver, name, reason string) {
	w := o.TraceWriter
	if w == nil {
		w = os.Stderr
	}
	command := filepath.Base(driver)
	if o.TraceJSON {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"event": "linker", "command": command, "name": name, "reason": reason,
		})
	} else if o.Trace {
		fmt.Fprintf(w, "gust: linker    %s %s   %s\n", command, name, reason)
	}
}

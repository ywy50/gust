package app

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"gust/internal/kept"
	"gust/internal/report"
	"gust/internal/store"
)

const compilersHelp = `USAGE
  gust compilers [list | stop] [--json]

COMMANDS
  list  Show the Zig compilers that wait for the next edit
  stop  Stop all of them

SETTING
  GUST_ZIG_KEEP  on, off or an idle limit from 1s to 24h. The default is off

EXAMPLES
  GUST_ZIG_KEEP=on gust zig build  Recompile only what changed after an edit
  gust compilers stop              Free the memory now
`

type compilersReport struct {
	Compilers []kept.Compiler `json:"compilers"`
}

type stoppedReport struct {
	Stopped int `json:"stopped"`
}

func compilers(p parsed) (int, error) {
	dir, err := store.UserDir()
	if err != nil {
		return 0, err
	}
	const hint = "Kept compilers stop by themselves when idle"
	if p.name == "compilers stop" {
		n, err := kept.Stop(dir)
		if err != nil {
			return 0, report.As("internal", hint, err)
		}
		if p.json {
			return 0, json.NewEncoder(os.Stdout).Encode(stoppedReport{n})
		}
		fmt.Printf("Stopped %d kept compiler%s.\n", n, plural(n))
		return 0, nil
	}
	list, err := kept.List(dir)
	if err != nil {
		return 0, report.As("internal", hint, err)
	}
	if p.json {
		return 0, json.NewEncoder(os.Stdout).Encode(compilersReport{append([]kept.Compiler{}, list...)})
	}
	if len(list) == 0 {
		fmt.Println("No compiler is kept.")
	}
	for _, c := range list {
		state := "idle " + time.Since(c.Used).Round(time.Second).String()
		if c.InUse {
			state = "in use"
		}
		fmt.Printf("%-20s %-12s %5d MiB   %d updates   %s\n", c.Name, state, c.Memory>>20, c.Updates, c.Project)
	}
	return 0, nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

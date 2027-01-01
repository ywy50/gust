package fleet

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Only bulk consumers materialize the names. Native pools index the range.
const maxRangeListing = 256

type workerRange struct {
	prefix              string
	first, count, width int
}

func suffix(name string) (string, string) {
	i := len(name)
	for i > 0 && name[i-1] >= '0' && name[i-1] <= '9' {
		i--
	}
	return name[:i], name[i:]
}

func (c Config) interval() (workerRange, error) {
	if len(c.Workers) == 0 || !strings.HasPrefix(c.Workers[0], "[") {
		return workerRange{}, nil
	}
	text, closed := strings.CutSuffix(c.Workers[0][1:], "]")
	start, end, ok := strings.Cut(text, "..")
	prefix, lo := suffix(start)
	other, hi := suffix(end)
	if !closed || !ok || strings.Contains(end, "..") || prefix == "" || prefix != other ||
		!c.validName(start) || !c.validName(end) {
		return workerRange{}, fmt.Errorf("invalid worker range %q for %s: use two names with the same prefix and numeric suffixes", text, c.Reach())
	}
	first, err1 := strconv.Atoi(lo)
	last, err2 := strconv.Atoi(hi)
	if err1 != nil || err2 != nil || last <= first || last-first > math.MaxInt-len(c.Workers) {
		return workerRange{}, fmt.Errorf("worker range %q needs increasing decimal suffixes that fit in an integer", text)
	}
	width := 0
	if len(lo) > 1 && lo[0] == '0' || len(hi) > 1 && hi[0] == '0' {
		if len(lo) != len(hi) {
			return workerRange{}, fmt.Errorf("worker range %q needs equally padded endpoints", text)
		}
		width = len(lo)
	}
	return workerRange{prefix, first, last - first + 1, width}, nil
}

func (r workerRange) name(offset int) string {
	digits := strconv.Itoa(r.first + offset)
	return r.prefix + strings.Repeat("0", max(0, r.width-len(digits))) + digits
}

func (r workerRange) contains(name string) bool {
	if r.count == 0 {
		return false
	}
	prefix, digits := suffix(name)
	n, err := strconv.Atoi(digits)
	return err == nil && prefix == r.prefix && n >= r.first && n-r.first < r.count && r.name(n-r.first) == name
}

// enrolled follows validation. A declaration itself is never a destination.
func (c Config) enrolled(name string) bool {
	r, _ := c.interval()
	return r.contains(name) || !strings.HasPrefix(name, "[") && slices.Contains(c.Workers, name)
}

// LoadRanges is only for workers set --ranges. Brackets in the saved
// file distinguish the interval from a literal name containing dots.
func LoadRanges(names, via string) (Config, error) {
	first, rest, _ := strings.Cut(names, ",")
	if !strings.Contains(first, "..") || strings.Contains(rest, "..") || strings.ContainsAny(names, "[]") ||
		strings.IndexFunc(names, unicode.IsSpace) >= 0 || strings.Contains(names, ",,") || strings.HasSuffix(names, ",") {
		return Config{}, errors.New("use --ranges START..END followed by optional single worker names")
	}
	return load("["+first+"],"+rest, via)
}

// Explicit returns a bounded list for consumers that inspect every worker.
func (c Config) Explicit() (Config, error) {
	r, err := c.interval()
	if err != nil || r.count == 0 {
		return c, err
	}
	if r.count > maxRangeListing {
		return Config{}, fmt.Errorf("range has %d workers: select explicit names with --workers for this operation", r.count)
	}
	names := make([]string, r.count, r.count+len(c.Workers)-1)
	for i := range names {
		names[i] = r.name(i)
	}
	c.Workers = append(names, c.Workers[1:]...)
	return c, nil
}

func (p *Pool) workerCount() int {
	return len(p.config.Workers) + max(0, p.interval.count-1)
}

func (p *Pool) workerName(i int) string {
	if i < p.interval.count {
		return p.interval.name(i)
	}
	return p.config.Workers[i-max(0, p.interval.count-1)]
}

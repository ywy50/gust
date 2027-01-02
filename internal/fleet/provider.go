package fleet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Provider defines how to run a stdio-connected script on a worker via a built-in
// name or a direct argv template containing {name} and {script} (never via shell).
// Nothing outside this file knows how workers are reached.
const (
	sortieProvider = "sortie"
	sshProvider    = "ssh"
)

// The same rule as Sortie's session.ValidName, which also refuses names beginning with bc-.
var sessionPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,62}$`)

// Other providers accept safe single-argument names.
var machinePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@:/-]{0,252}$`)

func (c Config) provider() string {
	if c.Provider == "" {
		return sortieProvider
	}
	return c.Provider
}

func (c Config) validateProvider() error {
	switch c.provider() {
	case sortieProvider:
		return nil
	case sshProvider:
	default:
		words := strings.Fields(c.Provider)
		if len(words) < 2 {
			return fmt.Errorf("unknown provider %q, expected sortie, ssh or a command with {name} and {script}", c.Provider)
		}
		if strings.HasPrefix(words[0], "-") || strings.Contains(words[0], "{") {
			return errors.New("a provider has to begin with a program")
		}
		for _, field := range []string{"{name}", "{script}"} {
			if !strings.Contains(c.Provider, field) {
				return fmt.Errorf("the provider command needs %s", field)
			}
		}
	}
	if c.Sortie != "" {
		return errors.New("a Sortie path needs the sortie provider")
	}
	return nil
}

func (c Config) validName(name string) bool {
	if c.provider() == sortieProvider {
		return sessionPattern.MatchString(name) && !strings.HasPrefix(name, "bc-")
	}
	return machinePattern.MatchString(name)
}

// A destination ties a worker to the configuration that authorized it.
type destination struct {
	config Config
	name   string
}

// The scheduler retains the worker's index in the pool's private snapshot.
func (p *Pool) destination(h *host) (destination, error) {
	if err := p.validate(); err != nil {
		return destination{}, err
	}
	if h.order < 0 || h.order >= p.workerCount() || p.workerName(h.order) != h.name {
		return destination{}, errors.New("unsafe machine name")
	}
	return destination{p.config, h.name}, nil
}

func (c Config) destination(name string) (destination, error) {
	if err := c.Validate(); err != nil {
		return destination{}, err
	}
	if !c.enrolled(name) {
		return destination{}, errors.New("unsafe machine name")
	}
	return destination{c, name}, nil
}

func (d destination) arguments(script string) []string {
	c, name := d.config, d.name
	switch c.provider() {
	case sortieProvider:
		program := c.Sortie
		if program == "" {
			program = "sortie"
		}
		return []string{program, "exec", name, "--", script}
	case sshProvider:
		// The login shell of the machine may not be a POSIX shell.
		return append(slices.Clone(sshCommand), name, "sh -c "+quote(script))
	}
	words := strings.Fields(c.Provider)
	fill := strings.NewReplacer("{name}", name, "{script}", script)
	for i := range words {
		words[i] = fill.Replace(words[i])
	}
	return words
}

// Exec prepares the worker script command, via gateway if configured.
func (c Config) Exec(ctx context.Context, name, script string) (*exec.Cmd, error) {
	d, err := c.destination(name)
	if err != nil {
		return nil, err
	}
	return d.exec(ctx, script)
}

func (d destination) exec(ctx context.Context, script string) (*exec.Cmd, error) {
	args := d.arguments(script)
	if d.config.Via == "" {
		return command(ctx, args)
	}
	for i := range args {
		args[i] = quote(args[i])
	}
	return ssh(ctx, d.config.Via, strings.Join(args, " ")), nil
}

// command runs here, on the client or on the gateway.
func command(ctx context.Context, args []string) (*exec.Cmd, error) {
	if len(args) == 0 {
		return nil, errors.New("empty provider command")
	}
	program := args[0]
	if program == "sortie" {
		if _, err := exec.LookPath(program); err != nil {
			if home, err := os.UserHomeDir(); err == nil {
				program = filepath.Join(home, "go", "bin", "sortie")
			}
		}
	}
	return exec.CommandContext(ctx, program, args[1:]...), nil
}

var sshCommand = []string{"ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=12", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "--"}

func ssh(ctx context.Context, host, remote string) *exec.Cmd {
	return exec.CommandContext(ctx, sshCommand[0], append(slices.Clone(sshCommand[1:]), host, remote)...)
}

// quote protects one argument from the shell on an SSH host.
func quote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var plainWord = regexp.MustCompile(`^[a-zA-Z0-9_./:@+-]+$`)

// Reach describes in a few words how machines are reached.
func (c Config) Reach() string {
	text, _, _ := strings.Cut(c.provider(), " ")
	text = filepath.Base(text)
	if c.Via != "" {
		text += " on " + c.Via
	}
	return text
}

package cppcompile

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Native holds what GCC's CPU detection reports on the client. Workers use
// it in place of their own detection, so "native" keeps its meaning.
type Native struct{ Arch, Tune []string }

var nativeToken = regexp.MustCompile(`^(-m[a-z0-9.=_-]+|--param|l[12]-cache-(line-)?size=[0-9]+)$`)

func (n Native) valid() bool {
	return !slices.ContainsFunc(slices.Concat(n.Arch, n.Tune), func(s string) bool { return !nativeToken.MatchString(s) })
}

// specs replaces the two detection calls in GCC's own rule. Everything else
// about the driver, including the order of its options, stays unchanged.
func (n Native) specs() string {
	arch, tune := strings.Join(n.Arch, " "), strings.Join(n.Tune, " ")
	return "*cc1_cpu:\n%{march=native:%>march=native " + arch + " %{!mtune=*:%>mtune=native " + tune +
		"}} %{mtune=native:%>mtune=native " + tune + "}\n\n"
}

func wantsNative(args []string) bool {
	return slices.Contains(args, "-march=native") || slices.Contains(args, "-mtune=native")
}

func (t *Tool) frontendArgs(ctx context.Context, args ...string) ([]string, error) {
	cmd := compilerCommand(ctx, t.Exe, append(args, "-###", "-E", "-x", "c", "/dev/null")...)
	var log strings.Builder
	cmd.Stderr = &log
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("could not resolve native CPU options: %w: %.240s", err, log.String())
	}
	for line := range strings.SplitSeq(log.String(), "\n") {
		if strings.HasPrefix(line, " ") && strings.Contains(line, "/cc1 ") {
			return strings.Fields(strings.ReplaceAll(line, `"`, "")), nil
		}
	}
	return nil, fmt.Errorf("could not resolve native CPU options: %.240s", log.String())
}

func (t *Tool) detectNative(ctx context.Context) (Native, error) {
	var n Native
	arch, err := t.frontendArgs(ctx, "-march=native", "-mtune=generic")
	if err != nil {
		return n, err
	}
	tune, err := t.frontendArgs(ctx, "-mtune=native")
	if err != nil {
		return n, err
	}
	first := slices.IndexFunc(arch, func(s string) bool { return strings.HasPrefix(s, "-march=") })
	last := slices.Index(arch, "-mtune=generic")
	begin := slices.IndexFunc(tune, func(s string) bool { return s == "--param" || strings.HasPrefix(s, "-mtune=") })
	end := slices.IndexFunc(tune, func(s string) bool { return strings.HasPrefix(s, "-mtune=") })
	if first < 0 || last <= first || begin < 0 || end < begin {
		return n, errors.New("unrecognized native CPU options")
	}
	n = Native{Arch: arch[first:last], Tune: tune[begin : end+1]}
	if !n.valid() {
		return n, errors.New("unrecognized native CPU options")
	}
	// The specs must rebuild the driver's own command exactly.
	want, err := t.frontendArgs(ctx, "-O2", "-march=native", "-g")
	if err != nil {
		return n, err
	}
	i := slices.Index(want, n.Arch[0])
	if i < 0 || i+len(n.Arch)+len(n.Tune) > len(want) ||
		!slices.Equal(want[i:i+len(n.Arch)+len(n.Tune)], slices.Concat(n.Arch, n.Tune)) {
		return n, errors.New("unrecognized native CPU options")
	}
	return n, nil
}

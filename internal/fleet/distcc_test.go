package fleet

import (
	"slices"
	"strings"
	"testing"
)

func TestDistccSessions(t *testing.T) {
	cfg := Config{Workers: []string{"gust-west", "gust-east"}, Sortie: "/usr/bin/sortie"}
	if list, err := cfg.DistccHosts(); err != nil || list != "@gust-west/1 @gust-east/1" {
		t.Fatalf("hosts %q: %v", list, err)
	}
	for _, workers := range [][]string{nil, {"-other"}, {"gust-west", "gust-west"}, {"gust-name/2"}} {
		if _, err := (Config{Workers: workers}).DistccHosts(); err == nil {
			t.Fatalf("accepted %q", workers)
		}
	}
	args := []string{"gust-west", "distccd", "--inetd"}
	cmd, err := cfg.DistccSession(t.Context(), args, "")
	if err != nil || !slices.Equal(cmd.Args, []string{cfg.Sortie, "exec", "gust-west", "--", "exec distccd --inetd"}) {
		t.Fatalf("unexpected command %v, %v", cmd, err)
	}
	cfg.Via = "buildhost"
	cmd, err = cfg.DistccSession(t.Context(), append(args, "--enable-tcp-insecure"), "/opt/dev/distccd")
	if err != nil || !strings.HasSuffix(cmd.Args[len(cmd.Args)-1], "exec gust-west -- 'exec /opt/dev/distccd --inetd --enable-tcp-insecure'") {
		t.Fatalf("unexpected gateway command %v, %v", cmd, err)
	}
	for _, bad := range [][]string{nil, {"gust-west"}, {"gust-west", "distccd"}, {"gust-unlisted", "distccd", "--inetd"}, {"gust-west", "other", "--inetd"}, {"gust-west", "distccd", "--daemon"}, append(slices.Clone(args), "--port=123"), append(slices.Clone(args), "--enable-tcp-insecure", "--daemon")} {
		if _, err := cfg.DistccSession(t.Context(), bad, ""); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, name := range []string{"../distccd", "/a/../distccd", "/x/other", "/a b/distccd", "/bad'/distccd", "/a;cmd/distccd", "/a\ncmd/distccd", "/bin/distccd --daemon"} {
		if _, err := cfg.DistccSession(t.Context(), args, name); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
}

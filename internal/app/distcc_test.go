package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDistccTransport(t *testing.T) {
	if os.Getenv("GUST_TEST_DISTCC_PEER") == "1" {
		os.Exit(Main(t.Context(), os.Args[len(os.Args)-4:], "test", "test"))
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	transport := filepath.Join(root, "sortie")
	const cli = `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && case "$2" in gust-fixture|make) ;; *) false ;; esac && test "$3" = -- || exit 64
test "$4" = "exec /opt/tools/distccd --inetd --enable-tcp-insecure"
cat
exit 37
`
	if err := os.WriteFile(transport, []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, host, service, ssh, mode string
		code                           int
	}{
		{"pipe", "gust-fixture", "/opt/tools/distccd", exe, "--inetd", 37},
		{"named-like-a-command", "make", "/opt/tools/distccd", exe, "--inetd", 37},
		{"unenrolled", "gust-other", "/opt/tools/distccd", exe, "--inetd", 2},
		{"unselected", "gust-fixture", "/opt/tools/distccd", "ssh", "--inetd", 2},
		{"unexpected-command", "gust-fixture", "/opt/tools/distccd", exe, "--daemon", 2},
		{"unexpected-path", "gust-fixture", "/opt/x;echo/distccd", exe, "--inetd", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDistccTransport$", "--", tc.host, "distccd", tc.mode, "--enable-tcp-insecure")
			cmd.Env = []string{"PATH=/usr/bin:/bin", "GUST_TEST_DISTCC_PEER=1", "GORACE=atexit_sleep_ms=0", "GUST_DISTCC=sortie", "GUST_SORTIE=" + transport, "GUST_WORKERS=gust-fixture,make", "GUST_DISTCCD=" + tc.service, "DISTCC_SSH=" + tc.ssh}
			body := []byte{0x00, 0xff, 'D', 'I', 'S', 'T', 0, 0x0a, 0x0d}
			cmd.Stdin = bytes.NewReader(body)
			got, e := cmd.Output()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code || e == nil {
				t.Fatalf("wrong status %v %v", cmd.ProcessState, e)
			}
			if tc.code == 37 && !bytes.Equal(got, body) || tc.code != 37 && len(got) > 0 {
				t.Fatalf("protocol changed: %x", got)
			}
		})
	}
}

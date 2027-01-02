package traditional

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSortieOptIn(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"ordinary", nil, "unset unset"},
		{"enabled", []string{"GUST_DISTCC=sortie"}, "@gust-first/1 @gust-last/1 gust"},
		{"local", []string{"GUST_DISTCC=sortie", "LOCAL=1"}, "unset unset"},
		{"disabled", []string{"GUST_DISTCC=sortie", "BYPASS=1"}, "unset unset"},
		{"existing", []string{"GUST_DISTCC=sortie", "DISTCC_HOSTS=localhost"}, "localhost unset"},
		{"empty", []string{"GUST_DISTCC=sortie", "DISTCC_HOSTS="}, " unset"},
		{"transport", []string{"GUST_DISTCC=sortie", "DISTCC_SSH=custom"}, "unset custom"},
		{"off", []string{"GUST_DISTCC=sortie", "GUST_WORKERS=off"}, "unset unset"},
		{"other-name", []string{"GUST_DISTCC=sortie", "GUST_WORKERS=team-1"}, "@team-1/1 gust"},
		{"invalid", []string{"GUST_DISTCC=sortie", "GUST_WORKERS=-team-1"}, "unset unset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.toolchain("cc", "distcc")
			cfg := filepath.Join(f.dir, "config.json")
			if err := os.WriteFile(cfg, []byte(`{"workers":["gust-first","gust-last"]}`), 0600); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			f.env = append(f.env, "GUST_CONFIG=config.json", "WANT="+exe)
			f.env = append(f.env, tc.env...)
			f.script("make", `
ssh=${DISTCC_SSH-unset}
if [ "$ssh" = "$WANT" ]; then
    test "$GUST_CONFIG" = "$PWD/config.json"
    ssh=gust
fi
printf '%s %s\n' "${DISTCC_HOSTS-unset}" "$ssh"`)
			out, diag := f.run(0, "make")
			if strings.TrimSuffix(out, "\n") != tc.want || diag != "" {
				t.Fatalf("hosts and transport %q %q, expected %q", out, diag, tc.want)
			}
		})
	}
}

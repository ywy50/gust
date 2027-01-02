package fleet

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gust/internal/worker"
)

// Re-execute the test binary as the relay on a gateway.
func TestRelayPeer(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-1] != "relay" || os.Args[len(os.Args)-2] != "--" {
		return
	}
	if err := Relay(t.Context(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// behindGateway makes p reach its workers through a stand-in for ssh, which
// records each login and starts a relay unless "no-relay" exists.
func behindGateway(t *testing.T, p *Pool) {
	t.Helper()
	p.config.Via = "gateway"
	const ssh = `#!/bin/sh
for last; do :; done
case "$last" in
"sh -c '"*)
    echo relay >> "$HOME/logins"
    if test -e "$HOME/no-relay"; then
        echo 'cannot execute binary file' >&2
        exit 126
    fi
    echo GUST-HAVE
    exec "$FLEET_TEST_BIN" -test.run='^TestRelayPeer$' -- relay ;;
esac
echo direct >> "$HOME/logins"
exec /bin/sh -c "$last"
`
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "ssh"), []byte(ssh), 0700); err != nil {
		t.Fatal(err)
	}
}

func logins(t *testing.T, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "logins"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(data)), " "); got != want {
		t.Fatalf("logins %q, expected %q", got, want)
	}
}

func TestOneLoginServesTheWholeFleet(t *testing.T) {
	var names []string
	for i := range 64 {
		names = append(names, fmt.Sprintf("gust-%d", i))
	}
	p := fakePool(t, names...)
	behindGateway(t, p)
	for i, err := range p.Check() {
		if err != nil {
			t.Fatal(names[i], err)
		}
	}
	if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
		t.Fatal("no answer through the relay", err)
	}
	logins(t, "relay")
}

func TestRelayKeepsWorkersForLaterBuilds(t *testing.T) {
	p := keepPool(t, "gust-1", "gust-2")
	behindGateway(t, p)
	for range 3 {
		for _, err := range p.Check() {
			if err != nil {
				t.Fatal(err)
			}
		}
		p.Close()
		links := Links()
		if len(links) != 2 || links[0].InUse || links[0].Worker == links[1].Worker || links[0].Via != "gateway" {
			t.Fatalf("kept %+v", links)
		}
		p = next(t, p)
	}
	logins(t, "relay")
	if data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "contacts")); err != nil || len(strings.Fields(string(data))) != 2 {
		t.Fatalf("opened sessions %q for two workers, %v", data, err)
	}
	if n, err := Disconnect(); n != 2 || err != nil {
		t.Fatal(n, err)
	}
}

func TestWithoutARelayWorkersConnectDirectly(t *testing.T) {
	p := fakePool(t, "gust-1", "gust-2")
	behindGateway(t, p)
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "no-relay"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var reason error
	p.Unavailable = func(name string, err error) { reason = errors.Join(reason, fmt.Errorf("%s: %w", name, err)) }
	for _, err := range p.Check() {
		if err != nil {
			t.Fatal(err)
		}
	}
	if reason == nil || !strings.Contains(reason.Error(), "the relay: ") || !strings.Contains(reason.Error(), "cannot execute") {
		t.Fatal("did not explain the missing relay", reason)
	}
	logins(t, "relay direct direct")
}

func TestLostRelayIsOpenedOnceMore(t *testing.T) {
	p := fakePool(t, "gust-1", "gust-2", "gust-3", "gust-4")
	behindGateway(t, p)
	for range 3 {
		if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
			t.Fatal(err)
		}
		p.gateway.t.cancel()
		<-p.gateway.t.done
		for deadline := time.Now().Add(5 * time.Second); p.gateway.client.Err() == nil; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("did not notice the lost relay")
			}
		}
		// The stream that was open is gone and reports it once.
		if _, _, err := p.Compile(fixturePlan()); err == nil || errors.Is(err, worker.ErrAction) {
			t.Fatal("a stream survived its relay", err)
		}
		if p.gateway.opened == 2 {
			break
		}
	}
	if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
		t.Fatal("did not continue without the relay", err)
	}
	logins(t, "relay relay direct")
}

func TestRelayRunsOnlySortie(t *testing.T) {
	for _, name := range []string{"1-other", "gust-1;id", "", "-gust-1"} {
		if _, err := (Config{Workers: []string{name}}).Exec(t.Context(), name, "true"); err == nil {
			t.Errorf("accepted session %q", name)
		}
	}
	if _, err := (Config{Workers: []string{"gust-1"}, Sortie: "sh -c id"}).Exec(t.Context(), "gust-1", "true"); err == nil {
		t.Error("accepted a shell command")
	}
}

// All jobs on a machine share one session, and losing one of them leaves the
// others alone.
func TestOneSessionCarriesEveryJobOfAMachine(t *testing.T) {
	for _, via := range []bool{false, true} {
		p := fakePool(t, "gust-multi")
		if via {
			behindGateway(t, p)
		}
		p.config.WorkerSlots = 20
		var held []*slot
		for range 20 {
			s, err := p.take(nil)
			if err == nil {
				err = p.connect(t.Context(), s)
			}
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, s)
		}
		held[3].conn.drop()
		for i, s := range held {
			_, err := s.conn.conn.Submit(p.s, fixturePlan())
			if lost := !errors.Is(err, worker.ErrAction); lost != (i == 3) {
				t.Errorf("job %d: %v", i, err)
			}
		}
		for _, s := range held {
			p.release(s, nil, nil, nil)
		}
		contacts(t, "gust-multi")
	}
}

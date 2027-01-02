package kept

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Keep serves one Gust cache directory until its last compiler stops.
func Keep(cache string) error {
	dir, err := openDir(cache, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	lock, err := os.OpenFile(inDir(dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	// The previous keeper may be about to exit.
	for tries := 0; ; tries++ {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if tries == 100 {
			return nil // Another build started one first.
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Whatever a killed keeper left behind is useless now.
	entries, err := os.ReadDir(dir.Name())
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != "lock" {
			if err := os.RemoveAll(filepath.Join(dir.Name(), e.Name())); err != nil {
				return err
			}
		}
	}
	ln, err := net.Listen("unix", inDir(dir, "socket"))
	if err != nil {
		return err
	}
	k := New(dir.Name())
	exitIfEmpty := func() {
		if k.closeIfEmpty() {
			ln.Close()
		}
	}
	// The next step may need the keeper now.
	k.empty = func() { time.AfterFunc(time.Second, exitIfEmpty) }
	stop := func() { ln.Close(); k.Stop() }
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(signals)
	go func() {
		<-signals
		stop()
	}()
	time.AfterFunc(5*time.Second, exitIfEmpty)
	var builds sync.WaitGroup
	for {
		c, err := ln.Accept()
		if err != nil {
			break
		}
		builds.Go(func() { k.serve(c, stop) })
	}
	stop()
	builds.Wait()
	return os.RemoveAll(filepath.Join(dir.Name(), "socket"))
}

func (k *Keeper) serve(conn net.Conn, stop func()) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var m message
	if err := json.NewDecoder(conn).Decode(&m); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	reply := json.NewEncoder(conn)
	switch m.Op {
	case "list", "stop":
		list := k.List()
		if m.Op == "stop" {
			stop()
		}
		_ = reply.Encode(list)
	case "update":
		// The build sends one byte when it accepts the result. If it goes away
		// first, the compiler's state is unknown.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		accepted := make(chan bool, 1)
		go func() {
			n, _ := conn.Read(make([]byte, 1))
			if n == 0 {
				cancel()
			}
			accepted <- n == 1
		}()
		held, err := k.Lease(ctx, m.Request)
		if err != nil {
			_ = reply.Encode(answer{Busy: errors.Is(err, ErrBusy), Error: err.Error()})
			return
		}
		defer held.Close()
		if reply.Encode(answer{Update: held.Update}) != nil {
			return
		}
		select {
		case ok := <-accepted:
			if ok {
				held.Accept()
				_, _ = conn.Write([]byte{1})
			}
		case <-held.c.dead: // stopped. The build may take long to notice.
		}
	}
}

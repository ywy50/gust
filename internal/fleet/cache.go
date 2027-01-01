package fleet

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"gust/internal/relay"
	"gust/internal/report"
	"gust/internal/worker"
)

// Cache uses the saved route, ignoring build-time overrides. A single
// session goes straight through the configured provider, even via SSH.
func Cache(ctx context.Context, name string, req worker.CacheRequest) (worker.CacheResult, error) {
	var result worker.CacheResult
	c, err := enrollment()
	if err == nil {
		err = c.Validate()
	}
	if err != nil {
		return result, report.As("config", "Check gust workers list", err)
	}
	if !c.enrolled(name) {
		return result, report.New("config", "Select one saved worker from gust workers list", "worker %q is not enrolled", name)
	}
	bin, err := loadBinary()
	if err != nil {
		return result, report.As("config", "Check GUST_WORKER_BIN", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	t, client, err := c.dial(ctx, bin, func(ctx context.Context) (*exec.Cmd, error) {
		return c.Exec(ctx, name, bootstrap(bin, len(relay.Hello()), "__worker"))
	})
	if err != nil {
		return result, report.As("network", "Check the saved worker connection", err)
	}
	defer t.close()
	stream, err := converse(ctx, client, name, worker.CacheHello())
	if err != nil {
		return result, report.As("network", "Check the worker executable and connection", err)
	}
	defer stream.close()
	// Never retry a maintenance request. The worker could already have
	// removed entries if the reply was interrupted.
	if err := stream.within(ctx, 10*time.Minute, func() error {
		var err error
		result, err = stream.conn.Cache(req)
		return err
	}); err != nil {
		return result, report.As("internal", "Inspect the worker cache before retrying", fmt.Errorf("cache on %s: %w", name, err))
	}
	return result, nil
}

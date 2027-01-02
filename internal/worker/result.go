package worker

import (
	"errors"
	"io"
	"os"

	"gust/internal/store"
	"gust/internal/zig"
)

// ErrNoResult is a definitive miss. A transport or permission error is
// not evidence that a worker lost its copy.
var ErrNoResult = errors.New("worker result absent or damaged")

const missingResult = "missing-result"

// ResultHello opens a read-only stream without resolving or installing Zig.
func ResultHello() Hello {
	return Hello{Protocol: Protocol, Compiler: "zig-result", Version: "1", ToolID: store.Sum([]byte("gust-zig-result-v1"))}
}

type resultRequest struct {
	Key    string
	action zig.Action // local metadata for delta selection, never serialized
}

// FetchZig sends only the key calculated for the local lookup. The empty
// upload manifest makes an input request a protocol error.
func (c *Conn) FetchZig(s *store.Store, key string, a zig.Action) (Outcome, error) {
	if !store.ValidHash(key) {
		return Outcome{}, errors.New("invalid result key")
	}
	return c.exchange(s, resultRequest{key, a}, "", nil, func(r store.Result) error {
		return checkReply(a, r.Reply)
	})
}

func (c *Conn) serveZigResults(s *store.Store, h Hello) error {
	if h != ResultHello() {
		return c.send(Ready{Error: "invalid result handshake"})
	}
	if err := c.send(Ready{ToolID: h.ToolID}); err != nil {
		return err
	}
	c.enableDict = true
	for {
		var request resultRequest
		if err := c.receiveAction(&request); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if len(c.extras.Files) != 0 {
			return errors.New("cache-only request included files")
		}
		result, err := s.ReadAction(request.Key)
		var snapshots map[string][]byte
		if err == nil {
			snapshots, err = checkedOutputs(s, result.Files)
		}
		switch {
		case errors.Is(err, os.ErrNotExist) || errors.Is(err, store.ErrContent):
			err = c.send(answer{Failure: missingResult})
		case err != nil:
			err = c.send(answer{Error: "cannot read result"})
		default:
			err = c.writeResult(s, answer{Result: result, Hit: true}, snapshots, false)
		}
		if err != nil {
			return err
		}
	}
}

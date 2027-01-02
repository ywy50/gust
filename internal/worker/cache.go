package worker

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"time"

	"gust/internal/rustcompile"
	"gust/internal/store"
)

// CacheHello uses the worker transport without finding or installing a compiler.
func CacheHello() Hello {
	return Hello{Protocol: Protocol, Compiler: "cache", Version: "1", ToolID: store.Sum([]byte("gust-cache-v1"))}
}

// A prune must include an explicit size. Preview has its own operation so
// losing a field can never turn it into an eviction.
type CacheRequest struct {
	Action string
	Limit  *int64
	Client string `json:",omitempty"` // owner of Rust compiler state
}

// Do not accept conflicting operations, misspelled preview flags, or
// arbitrary paths in a request that can remove files.
func (r *CacheRequest) UnmarshalJSON(data []byte) error {
	type request CacheRequest
	return jsonv2.Unmarshal(data, (*request)(r), jsonv2.RejectUnknownMembers(true))
}

func (r CacheRequest) valid() bool {
	if r.Action == "forget-rust-state" {
		return r.Limit == nil && store.ValidHash(r.Client)
	}
	if r.Client != "" {
		return false
	}
	switch r.Action {
	case "stats":
		return r.Limit == nil
	case "preview", "prune":
		return r.Limit != nil && *r.Limit >= 0 && *r.Limit <= 1<<62
	}
	return false
}

type CacheResult struct {
	Usage   *store.Usage
	Removed *int64
	Error   string
}

func (c *Conn) Cache(req CacheRequest) (CacheResult, error) {
	var reply CacheResult
	if !req.valid() {
		return reply, errors.New("invalid worker cache operation")
	}
	if err := c.send(req); err != nil {
		return reply, err
	}
	if err := c.recv(&reply); err != nil {
		return reply, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	u := reply.Usage
	if u == nil || u.Actions < 0 || u.Blobs < 0 || u.Bytes < 0 || (reply.Removed == nil) != (req.Action == "stats") ||
		(reply.Removed != nil && (*reply.Removed < 0 || req.Action == "preview" && *reply.Removed > u.Bytes)) {
		return reply, errors.New("invalid worker cache report")
	}
	return reply, nil
}

func (c *Conn) serveCache(s *store.Store, h Hello) error {
	if h != CacheHello() {
		return c.send(Ready{Error: "invalid worker cache handshake"})
	}
	if err := c.send(Ready{ToolID: h.ToolID}); err != nil {
		return err
	}
	c.enableDict = true
	var req CacheRequest
	if err := c.recv(&req); err != nil {
		return err
	}
	if !req.valid() {
		return c.send(CacheResult{Error: "invalid worker cache operation"})
	}
	info, err := os.Lstat(s.Dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return c.send(CacheResult{Error: "worker cache must be a real directory writable only by its owner"})
	}
	var u store.Usage
	reply := CacheResult{Usage: &u}
	switch req.Action {
	case "stats":
		u, err = s.Usage()
	case "forget-rust-state":
		reply.Removed = new(int64)
		err = rustcompile.ForgetStates(s, req.Client)
	default:
		var n int64
		u, n, err = s.PruneUsage(*req.Limit, time.Now(), req.Action == "preview")
		reply.Removed = &n
	}
	if err != nil {
		return c.send(CacheResult{Error: "worker cache operation failed, check data directories and permissions"})
	}
	return c.send(reply)
}

package mcpserver

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// wrapupTTL bounds how stale the wrap-up notice can be. The state lives in
// the database because stdio runs one server process per session.
const wrapupTTL = 5 * time.Second

// wrapupReadTimeout bounds the read a tool result waits on.
const wrapupReadTimeout = 2 * time.Second

// wrapupCache holds the active engagement's wrap-up state for wrapupTTL, so
// a burst of tool calls costs one query.
type wrapupCache struct {
	store  tools.Store
	active func() int64
	ttl    time.Duration
	now    func() time.Time

	mu            sync.Mutex
	explorationID int64
	fetched       time.Time
	state         *tools.Wrapup
}

func newWrapupCache(store tools.Store, active func() int64) *wrapupCache {
	return &wrapupCache{store: store, active: active, ttl: wrapupTTL, now: time.Now}
}

var noWrapup = &tools.Wrapup{Level: tools.WrapupNone}

// current returns the wrap-up state agents should see now. A failed read is
// not cached: it keeps the last state read for this engagement, or none,
// and the next call reads again. The read ignores the request's
// cancellation so a client hanging up cannot poison the cache.
func (c *wrapupCache) current(ctx context.Context) *tools.Wrapup {
	if c == nil {
		return noWrapup
	}
	explorationID := c.active()
	if explorationID <= 0 {
		return noWrapup
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.explorationID != explorationID {
		c.explorationID, c.state, c.fetched = explorationID, nil, time.Time{}
	}
	if c.state != nil && now.Sub(c.fetched) < c.ttl {
		return c.state
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wrapupReadTimeout)
	defer cancel()
	w, err := tools.CurrentWrapup(readCtx, c.store, explorationID)
	if err != nil {
		slog.Warn("reading wrap-up state failed", "err", err)
		if c.state == nil {
			return noWrapup
		}
		return c.state
	}
	c.state, c.fetched = w, now
	return c.state
}

func (c *wrapupCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.fetched = time.Time{}
	c.mu.Unlock()
}

// InvalidateWrapup makes the next tool result reread the wrap-up state, for
// a change made outside this server's tools, such as the web UI's.
func (s *Server) InvalidateWrapup() { s.wrapup.invalidate() }

// changesWrapup names the tools after which this process's cache is stale.
func changesWrapup(name string) bool {
	return name == "request_wrapup" || name == "clear_wrapup"
}

package oob

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// Store is where the listener keeps callbacks; *store.Store satisfies it.
type Store interface {
	OOBTokenTask(ctx context.Context, uniqueID string) (int64, error)
	RecordOOBInteraction(ctx context.Context, taskID int64, in tools.OOBInteraction) (tools.OOBInteraction, error)
	PruneOOBInteractions(ctx context.Context, taskID int64, keep int, before time.Time) (int64, error)
}

// Source is what the listener reads callbacks from; *Client satisfies it.
type Source interface {
	Domain() string
	NewSubdomain() (string, error)
	Poll(ctx context.Context) ([]tools.OOBInteraction, error)
	Reregister(ctx context.Context) error
}

// Default stored-callback limits, applied by the caller (cmd) when the
// environment leaves them unset; 0 means no limit.
const (
	DefaultRetention        = 30 * 24 * time.Hour
	DefaultMaxPerEngagement = 10000
)

const (
	// maxPending bounds callbacks held for another Sync after the store
	// refused them. The server drops a callback once polled, so these are the
	// only copy.
	maxPending = 1000
	// maxAttempts is how often the store may refuse one callback before it is
	// dropped, so one it will never take cannot hold up the rest.
	maxAttempts = 10
)

// ListenerConfig tunes a Listener. A callback whose subdomain no live token
// claims is reported through OnUnmatched and not stored. InScope, when set,
// classifies the sender's address against its engagement's scope, for triage
// only. OnRecord sees every callback once stored.
type ListenerConfig struct {
	Retention        time.Duration
	MaxPerEngagement int
	InScope          func(ctx context.Context, taskID int64, host string) (bool, error)
	OnRecord         func(ctx context.Context, in tools.OOBInteraction, taskID int64)
	OnUnmatched      func(ctx context.Context, in tools.OOBInteraction)
}

// Listener fetches callbacks from an interactsh server on demand and stores
// them. It satisfies tools.OOBSource, so oob_interactions drives it instead of
// a background poller. It is safe for concurrent use: Sync runs one poll at a
// time.
type Listener struct {
	src Source
	st  Store
	cfg ListenerConfig

	mu      sync.Mutex
	pending []pendingCallback
}

type pendingCallback struct {
	in       tools.OOBInteraction
	attempts int
}

// NewListener returns a listener reading from src into st.
func NewListener(src Source, st Store, cfg ListenerConfig) *Listener {
	return &Listener{src: src, st: st, cfg: cfg}
}

// Domain is the domain callbacks are sent to.
func (l *Listener) Domain() string { return l.src.Domain() }

// NewSubdomain returns a fresh correlation label.
func (l *Listener) NewSubdomain() (string, error) { return l.src.NewSubdomain() }

// Sync fetches the callbacks the server has queued and stores each under the
// engagement whose token minted its subdomain, then prunes the engagements it
// touched and activeTask to the configured limits. A callback no live token
// claims is reported and not stored under any other engagement. A poll or
// store failure is returned; callbacks the store refused are held for the next
// Sync. One poll runs at a time.
func (l *Listener) Sync(ctx context.Context, activeTask int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	touched := map[int64]bool{}
	if activeTask > 0 {
		touched[activeTask] = true
	}
	defer func() {
		for task := range touched {
			l.prune(ctx, task)
		}
	}()

	// Store callbacks a previous Sync held after the store refused them.
	held, err := l.storeAll(ctx, l.pending, touched)
	l.pending = held
	if err != nil {
		return err
	}
	items, err := l.src.Poll(ctx)
	if errors.Is(err, ErrNotRegistered) {
		if rerr := l.src.Reregister(ctx); rerr != nil {
			return fmt.Errorf("%w; registering again failed: %w", err, rerr)
		}
		slog.Info("registered with the interactsh server again", "reason", err)
		return nil
	}
	if err != nil {
		return err
	}
	fresh := make([]pendingCallback, len(items))
	for i, in := range items {
		fresh[i] = pendingCallback{in: in}
	}
	held, err = l.storeAll(ctx, fresh, touched)
	l.pending = append(l.pending, held...)
	if over := len(l.pending) - maxPending; over > 0 {
		slog.Error("dropping interactsh callbacks the store would not take", "dropped", over)
		l.pending = l.pending[over:]
	}
	return err
}

// storeAll stores batch in order and returns what is held for another Sync.
// When the store itself fails, the rest are held untried and the error is
// returned; that costs them no attempt. A callback the store refuses on its
// own is logged and held without holding up the others, and dropped once
// refused maxAttempts times.
func (l *Listener) storeAll(ctx context.Context, batch []pendingCallback, touched map[int64]bool) ([]pendingCallback, error) {
	var held []pendingCallback
	for i, pc := range batch {
		err := l.record(ctx, pc.in, touched)
		if err == nil {
			continue
		}
		var sd *storeDown
		if errors.As(err, &sd) || ctx.Err() != nil {
			return append(held, batch[i:]...), fmt.Errorf("storing an interactsh callback: %w", err)
		}
		pc.attempts++
		if pc.attempts >= maxAttempts {
			slog.Error("dropping an interactsh callback the store refused", "attempts", pc.attempts, "protocol", pc.in.Protocol, "err", err)
			continue
		}
		slog.Warn("the store refused an interactsh callback; it is held for another try", "attempts", pc.attempts, "protocol", pc.in.Protocol, "err", err)
		held = append(held, pc)
	}
	return held, nil
}

// record stores one callback under the engagement its token belongs to. A
// callback no live token claims — one never minted, or whose engagement was
// deleted (its token cascaded away) — is reported through OnUnmatched and not
// stored under any other engagement.
func (l *Listener) record(ctx context.Context, in tools.OOBInteraction, touched map[int64]bool) error {
	task, err := l.st.OOBTokenTask(ctx, in.UniqueID)
	if err != nil {
		return &storeDown{err}
	}
	if task == 0 {
		if l.cfg.OnUnmatched != nil {
			l.cfg.OnUnmatched(ctx, in)
		}
		return nil
	}
	// A sidecar that takes the sender from a header reports whatever the
	// sender wrote; only an address is classified.
	if l.cfg.InScope != nil && net.ParseIP(in.SourceIP) != nil {
		if ok, err := l.cfg.InScope(ctx, task, in.SourceIP); err == nil {
			in.InScopeSource = &ok
		} else {
			slog.Debug("could not classify an interactsh callback's sender against the scope", "err", err)
		}
	}
	stored, err := l.st.RecordOOBInteraction(ctx, task, in)
	if err != nil {
		return err
	}
	touched[task] = true
	if l.cfg.OnRecord != nil {
		l.cfg.OnRecord(ctx, stored, task)
	}
	return nil
}

func (l *Listener) prune(ctx context.Context, task int64) {
	if task == 0 || (l.cfg.Retention <= 0 && l.cfg.MaxPerEngagement <= 0) {
		return
	}
	var before time.Time
	if l.cfg.Retention > 0 {
		before = time.Now().Add(-l.cfg.Retention)
	}
	if n, err := l.st.PruneOOBInteractions(ctx, task, l.cfg.MaxPerEngagement, before); err != nil {
		slog.Warn("pruning stored interactsh callbacks failed", "task_id", task, "err", err)
	} else if n > 0 {
		slog.Debug("pruned stored interactsh callbacks", "task_id", task, "deleted", n)
	}
}

// storeDown marks a failure of the token lookup that comes before every write:
// the store itself is failing, not one callback.
type storeDown struct{ err error }

func (e *storeDown) Error() string { return e.err.Error() }
func (e *storeDown) Unwrap() error { return e.err }

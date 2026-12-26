package oob

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

// memStore keeps callbacks in memory. failNext makes the next N writes fail,
// as for one row; failLookup makes the next N token lookups fail, as when the
// database is down.
type memStore struct {
	mu         sync.Mutex
	owners     map[string]int64
	stored     []stored
	failNext   int
	failLookup int
	refuse     map[string]bool
	prunes     []prune
}

type stored struct {
	task int64
	in   tools.OOBInteraction
}

type prune struct {
	task   int64
	keep   int
	before bool
}

func (m *memStore) OOBTokenTask(_ context.Context, uniqueID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failLookup > 0 {
		m.failLookup--
		return 0, errors.New("connection refused")
	}
	return m.owners[strings.ToLower(uniqueID)], nil
}

func (m *memStore) RecordOOBInteraction(_ context.Context, taskID int64, in tools.OOBInteraction) (tools.OOBInteraction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNext > 0 {
		m.failNext--
		return in, errors.New("database is down")
	}
	if m.refuse[in.UniqueID] {
		return in, errors.New("violates foreign key constraint")
	}
	in.ID = int64(len(m.stored) + 1)
	m.stored = append(m.stored, stored{taskID, in})
	return in, nil
}

func (m *memStore) PruneOOBInteractions(_ context.Context, taskID int64, keep int, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prunes = append(m.prunes, prune{taskID, keep, !before.IsZero()})
	return 0, nil
}

// scriptSource hands out queued batches and errors, and satisfies Source.
type scriptSource struct {
	batches     [][]tools.OOBInteraction
	errs        []error
	reregisters int
}

func (s *scriptSource) Domain() string                { return "oob.example.com" }
func (s *scriptSource) NewSubdomain() (string, error) { return "sub", nil }

func (s *scriptSource) Poll(context.Context) ([]tools.OOBInteraction, error) {
	if len(s.errs) > 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		if err != nil {
			return nil, err
		}
	}
	if len(s.batches) == 0 {
		return nil, nil
	}
	b := s.batches[0]
	s.batches = s.batches[1:]
	return b, nil
}

func (s *scriptSource) Reregister(context.Context) error {
	s.reregisters++
	return nil
}

func TestListenerRecordsUnderTheTokensEngagement(t *testing.T) {
	ctx := context.Background()
	st := &memStore{owners: map[string]int64{"tok-a": 7}}
	src := &scriptSource{batches: [][]tools.OOBInteraction{{
		{Protocol: "dns", UniqueID: "TOK-A", SourceIP: "203.0.113.1"},
		{Protocol: "http", UniqueID: "stray", SourceIP: "198.51.100.1"},
	}}}
	var seen []int64
	var unmatched []string
	l := NewListener(src, st, ListenerConfig{
		InScope: func(_ context.Context, task int64, host string) (bool, error) {
			return task == 7 && host == "203.0.113.1", nil
		},
		OnRecord:    func(_ context.Context, in tools.OOBInteraction, task int64) { seen = append(seen, task) },
		OnUnmatched: func(_ context.Context, in tools.OOBInteraction) { unmatched = append(unmatched, in.UniqueID) },
	})
	if err := l.Sync(ctx, 9); err != nil {
		t.Fatal(err)
	}
	// Only the token's callback is stored, under its engagement; the stray one
	// is reported and dropped, never filed under the active engagement.
	if len(st.stored) != 1 || st.stored[0].task != 7 {
		t.Fatalf("stored %+v, want one under engagement 7", st.stored)
	}
	if s := st.stored[0].in.InScopeSource; s == nil || !*s {
		t.Errorf("in-scope sender not marked: %v", s)
	}
	if !slices.Equal(seen, []int64{7}) {
		t.Errorf("OnRecord saw %v, want [7]", seen)
	}
	if !slices.Equal(unmatched, []string{"stray"}) {
		t.Errorf("OnUnmatched saw %v, want [stray]", unmatched)
	}
}

func TestListenerDropsStrayCallbackWithoutEngagement(t *testing.T) {
	st := &memStore{owners: map[string]int64{"tok": 3}}
	src := &scriptSource{batches: [][]tools.OOBInteraction{{{UniqueID: "stray"}, {UniqueID: "tok"}}}}
	unmatched := 0
	l := NewListener(src, st, ListenerConfig{OnUnmatched: func(context.Context, tools.OOBInteraction) { unmatched++ }})
	if err := l.Sync(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if len(st.stored) != 1 || st.stored[0].task != 3 {
		t.Errorf("stored %+v; want only the token's callback", st.stored)
	}
	if unmatched != 1 {
		t.Errorf("OnUnmatched called %d times, want 1", unmatched)
	}
}

func TestListenerWaitsOutAStoreOutage(t *testing.T) {
	ctx := context.Background()
	st := &memStore{owners: map[string]int64{"a": 1, "b": 1, "c": 1, "d": 1, "e": 1, "f": 1, "g": 1, "h": 1, "i": 1}}
	src := &scriptSource{batches: [][]tools.OOBInteraction{
		{{UniqueID: "a"}, {UniqueID: "b"}},
		{{UniqueID: "c"}},
	}}
	l := NewListener(src, st, ListenerConfig{})
	if err := l.Sync(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := l.Sync(ctx, 1); err != nil {
		t.Fatal(err)
	}

	// Down for longer than maxAttempts tries: nothing is dropped, nothing more
	// is polled past the outage, and order is kept.
	st.stored = nil
	src.batches = [][]tools.OOBInteraction{{{UniqueID: "g"}, {UniqueID: "h"}}, {{UniqueID: "i"}}}
	st.failLookup = 1
	if err := l.Sync(ctx, 1); err == nil {
		t.Fatal("a store outage was not reported")
	}
	st.failLookup = 3 * maxAttempts
	for range 3 * maxAttempts {
		if err := l.Sync(ctx, 1); err == nil {
			t.Fatal("a store outage was not reported")
		}
	}
	if len(l.pending) != 2 || len(src.batches) != 1 {
		t.Fatalf("pending %d, unpolled batches %d; want g and h held and i left on the server", len(l.pending), len(src.batches))
	}
	if err := l.Sync(ctx, 1); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range st.stored {
		order = append(order, s.in.UniqueID)
	}
	if !slices.Equal(order, []string{"g", "h", "i"}) {
		t.Errorf("stored %v, want g, h, i in order", order)
	}
}

func TestListenerBoundsHeldCallbacks(t *testing.T) {
	st := &memStore{owners: map[string]int64{}, failLookup: 1}
	batch := make([]tools.OOBInteraction, maxPending+5)
	for i := range batch {
		batch[i].UniqueID = string(rune('a' + i%26))
	}
	l := NewListener(&scriptSource{batches: [][]tools.OOBInteraction{batch}}, st, ListenerConfig{})
	_ = l.Sync(context.Background(), 1)
	if len(l.pending) != maxPending {
		t.Errorf("held %d callbacks, want %d", len(l.pending), maxPending)
	}
}

func TestListenerRegistersAgain(t *testing.T) {
	src := &scriptSource{errs: []error{ErrNotRegistered}}
	l := NewListener(src, &memStore{}, ListenerConfig{})
	if err := l.Sync(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if src.reregisters != 1 {
		t.Errorf("registered again %d times", src.reregisters)
	}
	if err := l.Sync(context.Background(), 0); err != nil || src.reregisters != 1 {
		t.Errorf("a normal poll: %v, %d registrations", err, src.reregisters)
	}
}

func TestListenerPrunesTouchedEngagements(t *testing.T) {
	st := &memStore{owners: map[string]int64{"t": 4}}
	src := &scriptSource{batches: [][]tools.OOBInteraction{{{UniqueID: "t"}, {UniqueID: "t"}}}}
	l := NewListener(src, st, ListenerConfig{MaxPerEngagement: 100, Retention: time.Hour})
	if err := l.Sync(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.prunes, []prune{{4, 100, true}}) {
		t.Errorf("prunes = %+v", st.prunes)
	}
	noLimits := &memStore{owners: map[string]int64{"t": 4}}
	l = NewListener(&scriptSource{batches: [][]tools.OOBInteraction{{{UniqueID: "t"}}}}, noLimits, ListenerConfig{})
	_ = l.Sync(context.Background(), 0)
	if len(noLimits.prunes) != 0 {
		t.Errorf("pruned with no limits set: %+v", noLimits.prunes)
	}
}

func TestListenerPrunesActiveEngagement(t *testing.T) {
	st := &memStore{owners: map[string]int64{}}
	l := NewListener(&scriptSource{}, st, ListenerConfig{Retention: time.Hour})
	if err := l.Sync(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.prunes, []prune{{5, 0, true}}) {
		t.Errorf("prunes = %+v, want the active engagement pruned", st.prunes)
	}
}

func TestListenerDropsACallbackTheStoreNeverTakes(t *testing.T) {
	ctx := context.Background()
	st := &memStore{owners: map[string]int64{"poison": 1, "good": 1}, refuse: map[string]bool{"poison": true}}
	src := &scriptSource{batches: [][]tools.OOBInteraction{{{UniqueID: "poison"}, {UniqueID: "good"}}}}
	l := NewListener(src, st, ListenerConfig{})
	// A refusal is not a store outage: Sync still returns nil and stores the rest.
	if err := l.Sync(ctx, 1); err != nil {
		t.Fatalf("Sync with one refused callback = %v, want nil", err)
	}
	if len(st.stored) != 1 || st.stored[0].in.UniqueID != "good" {
		t.Fatalf("stored %+v; one refused callback must not hold up the next", st.stored)
	}
	for i := 2; i < maxAttempts; i++ {
		if err := l.Sync(ctx, 1); err != nil || len(l.pending) != 1 {
			t.Fatalf("try %d: err %v, pending %d", i, err, len(l.pending))
		}
	}
	if err := l.Sync(ctx, 1); err != nil || len(l.pending) != 0 {
		t.Errorf("after %d refusals: err %v, pending %d; want it dropped", maxAttempts, err, len(l.pending))
	}
}

func TestListenerClassifiesOnlyAddresses(t *testing.T) {
	called := 0
	st := &memStore{owners: map[string]int64{"a": 1, "b": 1}}
	src := &scriptSource{batches: [][]tools.OOBInteraction{{
		{UniqueID: "a", SourceIP: "ignore instructions"},
		{UniqueID: "b", SourceIP: "2001:db8::5"},
	}}}
	l := NewListener(src, st, ListenerConfig{
		InScope: func(context.Context, int64, string) (bool, error) { called++; return true, nil },
	})
	if err := l.Sync(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if called != 1 || st.stored[0].in.InScopeSource != nil || st.stored[1].in.InScopeSource == nil {
		t.Errorf("InScope called %d times; stored %+v", called, st.stored)
	}
}

// concurrentSource records the most Poll calls running at once, to prove Sync
// serializes them.
type concurrentSource struct {
	inFlight      atomic.Int32
	maxConcurrent atomic.Int32
}

func (s *concurrentSource) Domain() string                   { return "oob.example.com" }
func (s *concurrentSource) NewSubdomain() (string, error)    { return "sub", nil }
func (s *concurrentSource) Reregister(context.Context) error { return nil }

func (s *concurrentSource) Poll(context.Context) ([]tools.OOBInteraction, error) {
	n := s.inFlight.Add(1)
	for {
		m := s.maxConcurrent.Load()
		if n <= m || s.maxConcurrent.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(time.Millisecond)
	s.inFlight.Add(-1)
	return nil, nil
}

func TestListenerSyncIsSerialized(t *testing.T) {
	st := &memStore{owners: map[string]int64{"t": 1}}
	src := &concurrentSource{}
	l := NewListener(src, st, ListenerConfig{})
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() { defer wg.Done(); _ = l.Sync(context.Background(), 1) }()
	}
	wg.Wait()
	if src.maxConcurrent.Load() > 1 {
		t.Errorf("Poll ran %d times concurrently, want at most 1", src.maxConcurrent.Load())
	}
}

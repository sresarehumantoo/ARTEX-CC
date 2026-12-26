package traffic

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
)

var domainNewRule = audit.Rule{Name: "domain.new", Description: "First request to a registered domain in the engagement", Category: "scope"}

const (
	// maxKnownDomains bounds the domains kept in memory. Past it they start
	// over, and each costs one more lookup in seen_domains.
	maxKnownDomains = 4096
	// maxQueuedDomains bounds the domains waiting for the store. Past it an
	// alert is raised without the lookup, so it may repeat.
	maxQueuedDomains = 1024
	// domainCloseWait is how long Close waits for the store before it raises
	// what is still queued without the lookup.
	domainCloseWait = 2 * time.Second
)

type engagementDomain struct {
	engagement int64
	domain     string
}

// newDomain is a request to a domain this process had not seen, as its alert
// reports it.
type newDomain struct {
	engagementDomain
	at     time.Time
	host   string
	port   int
	egress egressVerdict
	attr   Attribution
}

// domainQueue looks new domains up in seen_domains and raises domain.new on
// one background goroutine, since the store's lock can be held for minutes and
// the request must not wait for it.
type domainQueue struct {
	t         *Traffic
	closeWait time.Duration
	exited    chan struct{}

	mu     sync.Mutex
	cond   *sync.Cond
	known  map[engagementDomain]struct{}
	jobs   []newDomain
	busy   bool // the worker is handling jobs it took
	full   bool
	closed bool
}

func newDomainQueue(t *Traffic) *domainQueue {
	q := &domainQueue{t: t, closeWait: domainCloseWait, exited: make(chan struct{})}
	q.cond = sync.NewCond(&q.mu)
	go q.run()
	return q
}

func (q *domainQueue) add(j newDomain) {
	q.mu.Lock()
	if _, ok := q.known[j.engagementDomain]; ok {
		q.mu.Unlock()
		return
	}
	if q.known == nil || len(q.known) >= maxKnownDomains {
		q.known = map[engagementDomain]struct{}{}
	}
	q.known[j.engagementDomain] = struct{}{}
	queued := !q.closed && len(q.jobs) < maxQueuedDomains
	if queued {
		q.jobs = append(q.jobs, j)
		q.cond.Signal()
	}
	warn := !queued && !q.full
	q.full = !queued
	q.mu.Unlock()
	if queued {
		return
	}
	if warn {
		slog.Warn("cannot queue more new domains; raising domain.new without checking whether they were seen before", "queued", maxQueuedDomains)
	}
	q.t.raiseNewDomain(j)
}

func (q *domainQueue) run() {
	defer close(q.exited)
	for {
		q.mu.Lock()
		for len(q.jobs) == 0 && !q.closed {
			q.cond.Wait()
		}
		done := len(q.jobs) == 0
		q.mu.Unlock()
		if done {
			return
		}
		q.flush()
	}
}

// flush handles what is queued once it has the store's lock. Until then the
// jobs stay in the queue, where close can still raise them.
func (q *domainQueue) flush() {
	q.t.wmu.Lock()
	defer q.t.wmu.Unlock()
	q.mu.Lock()
	jobs := q.jobs
	q.jobs, q.busy = nil, len(jobs) > 0
	q.mu.Unlock()
	if len(jobs) == 0 {
		return
	}
	if err := q.t.raiseUnseen(jobs); err != nil {
		slog.Warn("could not record domains as seen; domain.new may repeat for them", "domains", len(jobs), "err", err)
	}
	q.mu.Lock()
	q.busy = false
	q.mu.Unlock()
}

// close lets the worker finish the queue, or raises what is left itself when
// the store stays locked. It then does not wait for a worker that still waits
// for the store, which a clear can hold for minutes: with the queue empty and
// closed, that worker ends without using the database.
func (q *domainQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
	select {
	case <-q.exited:
		return
	case <-time.After(q.closeWait):
	}
	q.mu.Lock()
	jobs, busy := q.jobs, q.busy
	q.jobs = nil
	q.mu.Unlock()
	if len(jobs) > 0 {
		slog.Warn("the traffic store is busy; raising domain.new without checking whether the domains were seen before", "domains", len(jobs))
		for _, j := range jobs {
			q.t.raiseNewDomain(j)
		}
	}
	if busy || len(jobs) == 0 {
		<-q.exited
	}
}

// checkNewDomain raises domain.new for the engagement's first request to an
// in-scope host of a registered domain. One outside the scope raises
// scope.out instead and does not make its domain a known one.
func (t *Traffic) checkNewDomain(host string, port int, v egressVerdict, attr Attribution) {
	if !v.inScope || v.engagement == 0 || len(canonicalHost(host)) > maxHostLen || t.auditor.Load() == nil || t.allowed(host, port) {
		return
	}
	if d := audit.RegisteredDomain(host); d != "" {
		t.domains.add(newDomain{engagementDomain{v.engagement, d}, time.Now(), host, port, v, attr})
	}
}

// raiseNewDomain reports whether the alert was written.
func (t *Traffic) raiseNewDomain(j newDomain) bool {
	return t.alertDestination(audit.Alert{
		Time:     j.at,
		Rule:     domainNewRule,
		Severity: audit.AlertInfo,
		Reason:   "first request to " + j.domain + " in this engagement",
		NoDedup:  true,
	}, j.host, j.port, j.egress, j.attr)
}

// raiseUnseen raises domain.new for each of jobs whose domain no process on
// the data directory has recorded, then records it. Any failure in between
// leaves the domain unrecorded, so the alert repeats rather than get lost.
// Callers hold wmu.
func (t *Traffic) raiseUnseen(jobs []newDomain) error {
	tx, err := t.db.Begin()
	if err != nil {
		for _, j := range jobs {
			t.raiseNewDomain(j)
		}
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed
	var failed error
	for _, j := range jobs {
		var seen bool
		err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM seen_domains WHERE engagement IN (0, ?) AND domain = ?)`, j.engagement, j.domain).Scan(&seen)
		if err == nil && seen {
			continue
		}
		if !t.raiseNewDomain(j) {
			continue
		}
		if err == nil {
			_, err = tx.Exec(`INSERT INTO seen_domains(engagement, domain) VALUES(?, ?)`, j.engagement, j.domain)
		}
		if err != nil {
			failed = err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return failed
}

// ensureSeenDomains creates seen_domains, which outlives the exchanges it was
// filled from. Traffic recorded before it existed does not say which
// engagement it belongs to, so its domains go in under engagement 0, as seen
// in every one.
func ensureSeenDomains(ctx context.Context, conn *sql.Conn) error {
	if cols, err := tableColumns(ctx, conn, "seen_domains"); err != nil || len(cols) > 0 {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed
	if _, err := tx.ExecContext(ctx, `CREATE TABLE seen_domains (
  engagement INTEGER NOT NULL,
  domain     TEXT NOT NULL,
  PRIMARY KEY (engagement, domain)
) WITHOUT ROWID`); err != nil {
		return err
	}
	domains := map[string]bool{}
	for _, table := range []string{"exchanges", "raw_tcp_streams"} {
		if err := recordedDomains(ctx, tx, table, domains); err != nil {
			return err
		}
	}
	for d := range domains {
		if _, err := tx.ExecContext(ctx, `INSERT INTO seen_domains(engagement, domain) VALUES(0, ?)`, d); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// recordedDomains adds the registered domains of table's hosts to domains. It
// seeks from each host to the next in the host index, since even a DISTINCT
// reads every row's entry, seconds of holding the write lock on a large index.
func recordedDomains(ctx context.Context, tx *sql.Tx, table string, domains map[string]bool) error {
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE h(host) AS (
  SELECT min(host) FROM `+table+`
  UNION ALL
  SELECT (SELECT min(host) FROM `+table+` WHERE host > h.host) FROM h WHERE h.host IS NOT NULL
) SELECT host FROM h WHERE host IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			return err
		}
		if d := audit.RegisteredDomain(host); d != "" {
			domains[d] = true
		}
	}
	return rows.Err()
}

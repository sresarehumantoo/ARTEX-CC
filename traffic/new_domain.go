package traffic

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"

	"github.com/SREsAreHumanToo/ARTEX-CC/audit"
)

var domainNewRule = audit.Rule{Name: "domain.new", Description: "First request to a registered domain in the engagement", Category: "scope"}

// maxKnownDomains bounds the domains kept in memory. Past it they start over,
// and each costs one more write to seen_domains, which knows it already.
const maxKnownDomains = 4096

type engagementDomain struct {
	engagement int64
	domain     string
}

// knownDomains is the domains this process has looked up in seen_domains.
type knownDomains struct {
	mu   sync.Mutex
	seen map[engagementDomain]struct{}
}

// add reports whether d was missing.
func (k *knownDomains) add(d engagementDomain) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.seen[d]; ok {
		return false
	}
	if k.seen == nil || len(k.seen) >= maxKnownDomains {
		k.seen = map[engagementDomain]struct{}{}
	}
	k.seen[d] = struct{}{}
	return true
}

// checkNewDomain raises domain.new for the engagement's first request to an
// in-scope host of a registered domain. One outside the scope raises
// scope.out instead and does not make its domain a known one.
func (t *Traffic) checkNewDomain(host string, port int, v egressVerdict, attr Attribution) {
	if !v.inScope || v.engagement == 0 || t.auditor.Load() == nil || t.allowed(host, port) {
		return
	}
	d := engagementDomain{v.engagement, audit.RegisteredDomain(host)}
	if d.domain == "" || !t.known.add(d) {
		return
	}
	first, err := t.firstSeen(d)
	if err != nil {
		slog.Warn("could not record a domain as seen; domain.new may repeat for it", "domain", d.domain, "err", err)
	} else if !first {
		return
	}
	t.alertDestination(audit.Alert{
		Rule:     domainNewRule,
		Severity: audit.AlertInfo,
		Reason:   "first request to " + d.domain + " in this engagement",
		NoDedup:  true,
	}, host, port, v, attr)
}

// firstSeen records d and reports whether it was new, to every process on the
// data directory.
func (t *Traffic) firstSeen(d engagementDomain) (bool, error) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	res, err := t.db.Exec(`INSERT OR IGNORE INTO seen_domains(engagement, domain)
SELECT ?1, ?2 WHERE NOT EXISTS (SELECT 1 FROM seen_domains WHERE engagement = 0 AND domain = ?2)`, d.engagement, d.domain)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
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
	domains, err := recordedDomains(ctx, tx)
	if err != nil {
		return err
	}
	for d := range domains {
		if _, err := tx.ExecContext(ctx, `INSERT INTO seen_domains(engagement, domain) VALUES(0, ?)`, d); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func recordedDomains(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT host FROM exchanges WHERE host IS NOT NULL UNION SELECT host FROM raw_tcp_streams`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	domains := map[string]bool{}
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			return nil, err
		}
		if d := audit.RegisteredDomain(host); d != "" {
			domains[d] = true
		}
	}
	return domains, rows.Err()
}

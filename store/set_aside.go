package store

import (
	"context"
	"database/sql"
	"log/slog"
)

const engagementAssetsMigration = 21

// announceEngagementAssets says what migration 0021 is about to do to a
// database with assets, and returns how many it has.
func announceEngagementAssets(ctx context.Context, conn *sql.Conn) (int64, error) {
	var assets int64
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM assets`).Scan(&assets); err != nil {
		return 0, err
	}
	if assets > 0 {
		slog.Warn("giving each engagement its own copy of its assets; earlier versions cannot use the database afterwards, "+
			"so going back needs a backup made before this upgrade. This can take minutes on a large database. "+
			"If it is interrupted, nothing changes and the next start does it again", "assets", assets)
	}
	return assets, nil
}

func reportEngagementAssets(ctx context.Context, conn *sql.Conn, before int64) {
	var after int64
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM assets`).Scan(&after); err != nil {
		slog.Warn("each engagement has its own assets, but counting them failed", "err", err)
		return
	}
	c, err := countSetAside(ctx, conn)
	if err != nil {
		slog.Warn("each engagement has its own assets, but counting what was set aside failed", "err", err)
		return
	}
	slog.Info("each engagement has its own copy of its assets", "assets_before", before, "assets", after,
		"set_aside", c.Entries, "set_aside_shared", c.Shared, "set_aside_former", c.Former, "set_aside_orphaned", c.Orphaned,
		"set_aside_logins", c.Logins)
}

// SetAsideCounts counts what migration 0021 could not attribute to an
// engagement, by reason, and the logins in it.
type SetAsideCounts struct {
	Entries, Shared, Former, Orphaned, Logins int64
}

// CountSetAside is all a server reads of asset_set_aside.
func (s *Store) CountSetAside(ctx context.Context) (SetAsideCounts, error) {
	return countSetAside(ctx, s.DB)
}

func countSetAside(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) (SetAsideCounts, error) {
	var c SetAsideCounts
	err := q.QueryRowContext(ctx, `
		SELECT count(*), count(*) FILTER (WHERE reason = 'shared'), count(*) FILTER (WHERE reason = 'former'),
			count(*) FILTER (WHERE reason = 'orphaned'), COALESCE(sum(cardinality(auth)), 0)
		FROM asset_set_aside`).Scan(&c.Entries, &c.Shared, &c.Former, &c.Orphaned, &c.Logins)
	return c, err
}

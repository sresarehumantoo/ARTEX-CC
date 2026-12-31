package store

import (
	"context"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// silentPostgres returns a DSN for a server that accepts and never answers.
func silentPostgres(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, c) }()
		}
	}()
	return "postgres://qa:secret@" + ln.Addr().String() + "/qa"
}

func openWithin(t *testing.T, ctx context.Context, dsn string, limit time.Duration) (time.Duration, error) {
	t.Helper()
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		s, err := Open(ctx, dsn)
		if err == nil {
			s.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("connected")
		}
		return time.Since(start), err
	case <-time.After(limit):
		t.Fatalf("still connecting after %s", limit)
		return 0, nil
	}
}

func TestOpenGivesUpOnSilentServer(t *testing.T) {
	t.Parallel()
	dsn := silentPostgres(t)
	d, err := openWithin(t, context.Background(), dsn, startConnectTimeout+5*time.Second)
	if d < startConnectTimeout {
		t.Errorf("gave up after %s, want %s", d, startConnectTimeout)
	}
	if !strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "secret") {
		t.Errorf("error = %v, want the host and no password", err)
	}
}

func TestOpenKeepsConnectTimeoutOfDSN(t *testing.T) {
	t.Parallel()
	d, _ := openWithin(t, context.Background(), silentPostgres(t)+"?connect_timeout=1", 5*time.Second)
	if d > 3*time.Second {
		t.Errorf("gave up after %s, want 1s", d)
	}
}

func TestOpenEndsWithContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	openWithin(t, ctx, silentPostgres(t), 3*time.Second) //nolint:errcheck // only the time matters
}

func TestOpenWaitingForAnotherUpdateEndsWithContext(t *testing.T) {
	s := testDB(t)
	conn, err := s.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), `SELECT pg_advisory_lock($1)`, schemaMigrationLockKey); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, schemaMigrationLockKey)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	openWithin(t, ctx, os.Getenv("ARTEX_TEST_PG"), 5*time.Second) //nolint:errcheck // only the time matters
}

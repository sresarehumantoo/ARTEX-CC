//go:build linux || darwin

// Package shortwrite makes file writes of a test come up short, as on a full
// disk.
package shortwrite

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
)

// Limit lets no file grow past n bytes until restore runs: a write stores what
// fits and fails. The limit holds for the whole process, so Limit panics in a
// parallel test, and parallel tests wait while any other runs. macOS checks it
// against the offset of the descriptor, also with O_APPEND, so there it does not
// cut an append through a descriptor that has written nothing yet.
func Limit(t *testing.T, n int64) (restore func()) {
	t.Helper()
	t.Setenv("ARTEX_TEST_FILE_LIMIT", "on") // panics in a parallel test
	signal.Ignore(syscall.SIGXFSZ)
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	set := func(lim syscall.Rlimit) {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { set(old) })
	drainTestLog()
	set(syscall.Rlimit{Cur: uint64(n), Max: old.Max})
	return func() { set(old) }
}

// drainTestLog empties the buffer go test logs the files and variables a test
// reads in, so that it does not fill up and flush under the limit, which fails
// the test binary at its end with "can't write testlog.txt: file too large".
// The log buffers 4096 bytes and writes a name longer than that straight to the
// file once the buffer is flushed, leaving only the newline after it buffered.
func drainTestLog() {
	os.Getenv("ARTEX_TEST_FILE_LIMIT_" + strings.Repeat("_", 8192))
}

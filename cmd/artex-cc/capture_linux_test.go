package main

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// A user over fs.pipe-user-pages-soft gets one-page pipes, so captureStdout
// must read while fn writes output larger than that.
func TestCaptureStdoutSmallPipe(t *testing.T) {
	var setErr error
	out := captureStdout(t, func() {
		_, setErr = unix.FcntlInt(os.Stdout.Fd(), unix.F_SETPIPE_SZ, 4096)
		cmdCompletion([]string{"fish"})
	})
	if setErr != nil {
		t.Fatalf("F_SETPIPE_SZ: %v", setErr)
	}
	if out != fishCompletion {
		t.Fatalf("captured %d bytes, want %d", len(out), len(fishCompletion))
	}
}

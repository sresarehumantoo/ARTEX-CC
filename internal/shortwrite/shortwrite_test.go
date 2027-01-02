//go:build linux || darwin

package shortwrite

import (
	"os"
	"strings"
	"testing"
)

// Files a test reads under the limit must not flush go test's log of them into
// testlog.txt, whatever the log held before. A failed flush passes every test
// and fails the binary at its end; go test keeps that log only when it may
// cache the result, so this catches it without -count=1.
func TestLimitKeepsTheTestLogWritable(t *testing.T) {
	for k := 0; k < 4200; k += 37 {
		os.Getenv("X" + strings.Repeat("y", k))
		restore := Limit(t, 10)
		for i := 0; i < 5; i++ {
			os.Stat(t.TempDir() + "/nofile-with-a-longish-name-to-fill-the-log")
		}
		restore()
	}
}

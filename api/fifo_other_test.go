//go:build !unix

package api

import "testing"

func mkfifo(t *testing.T, path string) {
	t.Skip("named pipes need a unix filesystem")
}

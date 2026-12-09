//go:build unix

package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkspaceRefusesFIFO(t *testing.T) {
	dir := t.TempDir()
	do := workspaceDoHelper(t, dir)
	ws := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, filepath.Join(ws, "pipe"))
	if err := os.Symlink("pipe", filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	for _, req := range []struct{ method, path string }{
		{"GET", "pipe"}, {"GET", "link"}, {"PUT", "pipe"}, {"PUT", "link"},
	} {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- do(req.method, "/api/workspace/file?path="+req.path, "x") }()
		select {
		case rec := <-done:
			if rec.Code != 400 {
				t.Errorf("%s %s: %d %s, want 400", req.method, req.path, rec.Code, rec.Body.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s %s blocked on a FIFO", req.method, req.path)
		}
	}
}

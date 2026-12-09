package wordlists

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWordlistsAreFfufReady(t *testing.T) {
	files, err := filepath.Glob("*.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"common.txt": true, "api.txt": true, "subdomains.txt": true, "params.txt": true}
	if len(files) != len(want) {
		t.Fatalf("wordlists = %v, want %d files", files, len(want))
	}
	for _, f := range files {
		if !want[f] {
			t.Errorf("unexpected wordlist %s", f)
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.HasSuffix(s, "\n") {
			t.Errorf("%s: no final newline", f)
		}
		lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
		// ffuf sends every line as a word, comments and blank lines included.
		if len(lines) < 100 {
			t.Errorf("%s: %d entries, want at least 100", f, len(lines))
		}
		seen := map[string]bool{}
		for i, l := range lines {
			switch {
			case l == "":
				t.Errorf("%s:%d: blank line", f, i+1)
			case strings.HasPrefix(l, "#"):
				t.Errorf("%s:%d: comment line %q", f, i+1, l)
			case strings.ContainsAny(l, " \t\r"):
				t.Errorf("%s:%d: whitespace in %q", f, i+1, l)
			case seen[l]:
				t.Errorf("%s:%d: duplicate %q", f, i+1, l)
			}
			seen[l] = true
		}
	}
}

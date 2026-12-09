package mcpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestGuideNamesShippedWordlists(t *testing.T) {
	names := regexp.MustCompile(`\b[a-z]+\.txt\b`).FindAllString(orchestrationGuide, -1)
	if len(names) == 0 {
		t.Fatal("orchestration guide names no wordlists")
	}
	for _, n := range names {
		if _, err := os.Stat(filepath.Join("..", "wordlists", n)); err != nil {
			t.Errorf("guide names %s: %v", n, err)
		}
	}
	shipped, err := filepath.Glob(filepath.Join("..", "wordlists", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]bool{}
	for _, n := range names {
		named[n] = true
	}
	for _, p := range shipped {
		if !named[filepath.Base(p)] {
			t.Errorf("guide does not name %s", filepath.Base(p))
		}
	}
}

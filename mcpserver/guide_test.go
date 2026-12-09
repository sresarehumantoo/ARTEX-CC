package mcpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGuideNamesShippedWordlists(t *testing.T) {
	_, section, ok := strings.Cut(orchestrationGuide, "\n## Content discovery\n")
	if !ok {
		t.Fatal("orchestration guide has no Content discovery section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	names := regexp.MustCompile(`\b[a-z]+\.txt\b`).FindAllString(section, -1)
	named := map[string]bool{}
	for _, n := range names {
		named[n] = true
		if _, err := os.Stat(filepath.Join("..", "wordlists", n)); err != nil {
			t.Errorf("guide names %s: %v", n, err)
		}
	}
	shipped, err := filepath.Glob(filepath.Join("..", "wordlists", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(shipped) == 0 {
		t.Fatal("no wordlists shipped")
	}
	for _, p := range shipped {
		if !named[filepath.Base(p)] {
			t.Errorf("guide does not name %s", filepath.Base(p))
		}
	}
}

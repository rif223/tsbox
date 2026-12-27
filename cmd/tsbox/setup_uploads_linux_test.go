package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Only boxes that should run and whose script is neither uploaded nor readable are named.
func TestUnreadableBoxes(t *testing.T) {
	dir := t.TempDir()
	for name, state := range map[string]string{
		"old":      `{"spec":{"name":"old","scripts":[{"name":"main","entry":"/home/a/main.ts"}]},"desired":"running"}`,
		"stopped":  `{"spec":{"name":"stopped","scripts":[{"name":"main","entry":"/home/a/main.ts"}]},"desired":"stopped"}`,
		"shared":   `{"spec":{"name":"shared","scripts":[{"name":"main","entry":"/srv/main.ts"}]},"desired":"running"}`,
		"uploaded": `{"spec":{"name":"uploaded","scripts":[{"name":"main","entry":"/home/a/main.ts","context":"abc"}]},"desired":"running"}`,
		"damaged":  `{`,
	} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "tsboxd.json"), []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := unreadableBoxes(dir, func(p string) bool { return !strings.HasPrefix(p, "/home/") })
	if !slices.Equal(got, []string{"old"}) {
		t.Fatalf("got %v, want [old]", got)
	}
}

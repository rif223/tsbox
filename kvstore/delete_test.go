package kvstore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func put(ctx context.Context, s *FileStore, ns Namespace, key string) error {
	_, err := s.Update(ctx, ns, key, 1<<20, func(*Entry) (*Entry, error) { return &Entry{Value: json.RawMessage(`1`)}, nil })
	return err
}

func TestDeleteStorage(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s := NewFileStore(root)
	a, b, other := Namespace{"box", "a"}, Namespace{"box", "b"}, Namespace{"box2", "a"}
	for _, ns := range []Namespace{a, b, other} {
		if err := put(ctx, s, ns, "k"); err != nil {
			t.Fatal(err)
		}
	}
	// A file of tsbox <= 0.3 and one this process has not loaded go too, and what an interrupted call left.
	if err := os.WriteFile(filepath.Join(root, "box", "old.json"), []byte(`{"k":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, trashDir, "x", "gone"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteStorage(ctx, "box"); err != nil {
		t.Fatal(err)
	}
	for _, st := range []*FileStore{s, NewFileStore(root)} { // also after a restart
		for _, ns := range []Namespace{a, b, {"box", "old"}} {
			if _, ok, err := st.Get(ctx, ns, "k"); ok || err != nil {
				t.Errorf("%v: found %v, %v", ns, ok, err)
			}
		}
		if _, ok, _ := st.Get(ctx, other, "k"); !ok {
			t.Error("the data of another storage area is gone")
		}
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 || entries[0].Name() != "box2" {
		t.Errorf("left on disk: %v", entries)
	}
	if err := s.DeleteStorage(ctx, "box"); err != nil {
		t.Errorf("an area without data: %v", err)
	}
	if err := put(ctx, s, a, "new"); err != nil { // the name can be used again
		t.Fatal(err)
	}
	if keys, _, err := NewFileStore(root).List(ctx, a, "", "", 0); err != nil || len(keys) != 1 || keys[0] != "new" {
		t.Errorf("keys %v, %v", keys, err)
	}
	for _, name := range []string{"", ".", "..", "../box2", trashDir, "a/b", `a\\b`} {
		if s.DeleteStorage(ctx, name) == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

// TestDeleteStorageLateWrites: calls of a box that ended (their context is canceled) wait for the lock while the
// data is deleted. None may bring it back.
func TestDeleteStorageLateWrites(t *testing.T) {
	root := t.TempDir()
	s := NewFileStore(root)
	ns := Namespace{"box", "a"}
	for range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for {
					if err := put(ctx, s, ns, "k"); err != nil {
						if !errors.Is(err, context.Canceled) {
							t.Error(err)
						}
						return
					}
				}
			})
		}
		cancel()
		if err := s.DeleteStorage(context.Background(), "box"); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if _, err := os.Stat(filepath.Join(root, "box")); !os.IsNotExist(err) {
			t.Fatalf("the data is back: %v", err)
		}
	}
}

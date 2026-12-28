package tsbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/rif223/tsbox/kvstore"
)

// Access to the data of @tsbox/kv for operators (tsboxd: /v1/kv), without going through a script: read it, and
// delete what no box uses any more.

// ErrKVUnavailable: the kv provider was replaced by an embedder, so the engine does not know its store.
var ErrKVUnavailable = errors.New("kv data is not available: the kv provider was replaced")

// ErrKVNotListable: the store cannot enumerate its namespaces (it does not implement kvstore.Lister).
var ErrKVNotListable = errors.New("the kv store cannot list its namespaces")

// ErrKVNotDeletable: the store cannot delete storage areas (it does not implement kvstore.Deleter).
var ErrKVNotDeletable = errors.New("the kv store cannot delete storage areas")

// ErrKVInUse: a box uses the storage area, or it is being deleted while a box that uses it is created.
var ErrKVInUse = errors.New("kv storage area in use")

// ErrKVInvalidName: storage area or script name break the rule [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}.
var ErrKVInvalidName = errors.New("invalid kv namespace")

// MaxKVPage is the largest number of entries KVEntries returns at once.
const MaxKVPage = 500

var kvName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// KVEntry is a stored value as an operator sees it.
type KVEntry struct {
	Key     string          `json:"key"`
	Value   json.RawMessage `json:"value"`
	Version uint64          `json:"version"`
	Expires time.Time       `json:"expires,omitzero"`
}

// KVNamespaces lists the namespaces (storage area and script) that hold data.
func (e *Engine) KVNamespaces(ctx context.Context) ([]kvstore.NamespaceInfo, error) {
	if e.kv == nil {
		return nil, ErrKVUnavailable
	}
	l, ok := e.kv.(kvstore.Lister)
	if !ok {
		return nil, ErrKVNotListable
	}
	return l.Namespaces(ctx)
}

// KVEntries returns up to limit unexpired entries of a namespace in key order, starting after the key
// "after" ("" = from the start); more reports whether further entries follow. limit ≤ 0 means 100; at most
// MaxKVPage.
func (e *Engine) KVEntries(ctx context.Context, ns kvstore.Namespace, after string, limit int) (entries []KVEntry, more bool, err error) {
	if e.kv == nil {
		return nil, false, ErrKVUnavailable
	}
	if !kvName.MatchString(ns.Storage) || !kvName.MatchString(ns.Script) {
		return nil, false, fmt.Errorf("%w %q/%q", ErrKVInvalidName, ns.Storage, ns.Script)
	}
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, MaxKVPage)
	keys, more, err := e.kv.List(ctx, ns, "", after, limit)
	if err != nil {
		return nil, false, err
	}
	entries = make([]KVEntry, 0, len(keys))
	for _, k := range keys {
		en, ok, err := e.kv.Get(ctx, ns, k)
		if err != nil {
			return nil, false, err
		}
		if ok { // expired or deleted between List and Get otherwise
			entries = append(entries, KVEntry{Key: k, Value: en.Value, Version: en.Version, Expires: en.Expires})
		}
	}
	return entries, more, nil
}

// DeleteKV deletes all kv data of a storage area. It refuses with ErrKVInUse while a box of this engine uses
// the area, also a stopped one: remove the box first. An area without data is not an error.
func (e *Engine) DeleteKV(ctx context.Context, storage string) error {
	if e.kv == nil {
		return ErrKVUnavailable
	}
	del, ok := e.kv.(kvstore.Deleter)
	if !ok {
		return ErrKVNotDeletable
	}
	if !kvName.MatchString(storage) {
		return fmt.Errorf("%w %q", ErrKVInvalidName, storage)
	}
	e.mu.Lock()
	var users []string
	for name, b := range e.boxes {
		if b.spec.Storage == storage {
			users = append(users, name)
		}
	}
	if len(users) > 0 {
		e.mu.Unlock()
		sort.Strings(users)
		return fmt.Errorf("%w: %q is used by %s", ErrKVInUse, storage, strings.Join(users, ", "))
	}
	e.kvDeleting[storage]++ // Create refuses boxes with this area until it is gone
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		if e.kvDeleting[storage]--; e.kvDeleting[storage] == 0 {
			delete(e.kvDeleting, storage)
		}
		e.mu.Unlock()
	}()
	return del.DeleteStorage(ctx, storage)
}

// kvFreeLocked refuses a box whose storage area is being deleted. e.mu is held.
func (e *Engine) kvFreeLocked(spec BoxSpec) error {
	if e.kvDeleting[spec.Storage] > 0 {
		return fmt.Errorf("%w: %q is being deleted, try again", ErrKVInUse, spec.Storage)
	}
	return nil
}

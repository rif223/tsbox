# kv storage

The data of [`@tsbox/kv`](/sdks/kv) is organized in **namespaces**: one per storage area and script.

## Default: FileStore

```
<state>/kv/<storage>/v2/<script>.json   snapshot
<state>/kv/<storage>/v2/<script>.log    synced journal, one line per change
```

The journal is compacted into the snapshot once it is larger than the snapshot. Files of tsbox 0.3 are migrated
automatically. This is designed for the default quota of 1 MiB per script; for larger data, use your own store.

## Reading and deleting data as an operator

```bash
curl --unix-socket /run/tsbox/tsboxd.sock http://tsboxd/v1/kv
curl --unix-socket /run/tsbox/tsboxd.sock 'http://tsboxd/v1/kv/bot/main?limit=100'
```

- `GET /v1/kv` lists storage areas and scripts that hold data: keys, bytes, last change.
- `GET /v1/kv/{storage}/{script}?after=&limit=` returns entries page by page (value, version, expiry; ≤ 500 per
  page).

- `DELETE /v1/kv/{storage}` deletes all data of a storage area, of every script. It answers `in_use` (409) while a
  box uses the area, also a stopped one: remove the box first. An area without data is not an error.

All on the socket like the rest of the API – a web UI does not need file access to `<state>/kv`. Go:
`Engine.KVNamespaces`, `Engine.KVEntries`, `Engine.DeleteKV`, and the same names on `client.Client`.

`tsbox rm` keeps the data. `tsbox rm --data bot` deletes it with the box; if another box shares the storage area,
the data stays and the command says so. Deleted data cannot be restored.

## Your own store

Embedding applications can keep kv data anywhere – e.g. PostgreSQL – by implementing `kvstore.Store`:

```go
type Store interface {
	// Get returns the entry of a key; ok is false if it is absent or expired.
	Get(ctx context.Context, ns Namespace, key string) (e Entry, ok bool, err error)
	// Update changes one key atomically (read, fn, write) and returns the entry as stored.
	// quota is the byte limit of the whole namespace; exceeding it gives ErrQuota.
	Update(ctx context.Context, ns Namespace, key string, quota int64, fn UpdateFunc) (*Entry, error)
	// List returns up to limit unexpired keys with the prefix after "after", sorted bytewise.
	List(ctx context.Context, ns Namespace, prefix, after string, limit int) (keys []string, more bool, err error)
}

type Namespace struct{ Storage, Script string }

type Entry struct {
	Value   json.RawMessage
	Version uint64    // assigned by the store; grows with every write (also across delete + re-create)
	Expires time.Time // zero = never
}

// fn gets the current entry (nil if absent/expired) and returns the new one
// (nil = delete, the same pointer = unchanged). An error aborts without changes.
type UpdateFunc func(cur *Entry) (*Entry, error)
```

```go
e, _ := tsbox.New(ctx, tsbox.WithKVStore(myPostgresStore))
```

A store must provide:

- **atomic updates per key** – `Update` reads, calls `fn` and writes as one step;
- **versions** that grow with every write of a key;
- **expiry** – expired entries count as absent and no longer count against the quota;
- **the quota** – keys + values of all unexpired entries of the namespace (`kvstore.Size`).

Implement the optional `kvstore.Lister` (`Namespaces(ctx)`) to support `GET /v1/kv`; without it that endpoint
answers `not_supported`, while reading one namespace still works. Implement `kvstore.Deleter`
(`DeleteStorage(ctx, storage)`) to support `DELETE /v1/kv/{storage}` and `tsbox rm --data`. The context of an
`Update` ends with its box: check it before writing, so a late call does not bring deleted data back.

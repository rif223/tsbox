# @tsbox/kv

A persistent key-value store. Every script has its **own namespace** inside the box's storage area; values are
JSON. Versions per key allow compare-and-set, counters are atomic, keys can expire.

```bash
tsbox run app.ts --driver gvisor --sdk kv
```

```ts
import { kv } from "@tsbox/kv";

await kv.set("user:1", { name: "Ada" });
const user = await kv.get<{ name: string }>("user:1");

await kv.incr("visits");                                   // atomic counter
await kv.set("session:42", { user: 1 }, { ttl: 60_000 });  // expires after a minute

for await (const key of kv.keys("user:")) console.log(key);
```

## API

### `get(key)`

```ts
get<T = unknown>(key: string): Promise<T | undefined>
```

The value, or `undefined` if the key does not exist or has expired.

### `getEntry(key)`

```ts
getEntry<T = unknown>(key: string): Promise<Entry<T> | undefined>

interface Entry<T> {
  value: T;
  version: number;      // grows with every write of the key
  expiresAt?: number;   // ms since the epoch, if the key has a TTL
}
```

### `set(key, value, options?)`

```ts
set(key: string, value: unknown, opts?: { ttl?: number; ifVersion?: number }): Promise<boolean>
```

Stores a JSON value. Returns `false` **only** if `ifVersion` did not match (nothing was written).

- `ttl` – lifetime in milliseconds (1 ms to 10 years); without it the key never expires.
- `ifVersion` – write only if the key has this version; `0` = only if the key does not exist yet.

### `incr(key, by?, options?)`

```ts
incr(key: string, by = 1, opts?: { ttl?: number }): Promise<number>
```

Adds `by` (may be negative) to an integer value atomically and returns the new value. A missing key starts at 0;
`ttl` applies only when the key is created.

### `delete(key, options?)`

```ts
delete(key: string, opts?: { ifVersion?: number }): Promise<boolean>
```

`true` if the key existed (and, with `ifVersion`, had that version).

### `list(prefix?)`

```ts
list(prefix = ""): Promise<string[]>
```

Sorted keys with the prefix – at most 1,000. For more, use `listPage` or `keys`.

### `listPage(prefix?, options?)`

```ts
listPage(prefix = "", opts?: { after?: string; limit?: number }): Promise<{ keys: string[]; more: boolean }>
```

One page (`limit` 1–1,000, default 1,000). Continue with `after: keys[keys.length - 1]` while `more` is `true`.

### `keys(prefix?)`

```ts
keys(prefix = ""): AsyncGenerator<string>
```

Iterates over all keys with the prefix, page by page.

## Compare-and-set

Several scripts – or several restarts of one – may write the same key. Use versions to avoid lost updates:

```ts
for (;;) {
  const e = await kv.getEntry<string[]>("list");
  const next = [...(e?.value ?? []), "item"];
  if (await kv.set("list", next, { ifVersion: e?.version ?? 0 })) break;
  // someone else wrote in between – retry
}
```

## Limits

| | Default | Setting |
|---|---|---|
| Key | ≤ 256 bytes | – |
| Value (JSON) | ≤ 64 KiB | `--sdk-config kv:maxValue=…` |
| Quota (keys + values per script) | 1 MiB | `--sdk-config kv:quota=…` |

Expired keys count as absent and no longer count against the quota. A write over the quota fails with
`quota_exceeded`.

| Method | Rate | Burst | Concurrency |
|---|---|---|---|
| `get` | 200/s | 400 | 16 |
| `set`, `incr`, `delete` | 100/s | 200 | 8 |
| `list` | 20/s | 40 | 4 |

## Where the data lives

Data belongs to the **storage area** (`--storage`, default: the script file's name for `tsbox run`, the box name
otherwise) and the **script name**. It survives `tsbox rm` (without `--data`) and `tsbox down`. Two boxes with the same storage area
and script name share data.

The default store keeps a snapshot `<state>/kv/<storage>/v2/<script>.json` plus a synced journal
`<script>.log` (one line per change, compacted once larger than the snapshot). Embedding applications can replace it
– e.g. with PostgreSQL – via `tsbox.WithKVStore`. See [kv storage](/operations/kv-storage).

Operators can read the data through the API: `GET /v1/kv` and `GET /v1/kv/{storage}/{script}`; `DELETE /v1/kv/{storage}` deletes
the data of a storage area no box uses.

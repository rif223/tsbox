# Go client for tsboxd

To control a **running daemon** – the same one the CLI uses – use the package `client`. It speaks tsboxd's
[HTTP API](/reference/http-api) over the Unix socket or named pipe.

```go
import (
	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/client"
)

c, err := client.New(client.Hosts()[0])
if err != nil {
	log.Fatal(err)
}
defer c.Close()

info, _ := c.Info(ctx)            // version, drivers, gateway …
boxes, _ := c.List(ctx, true)     // all boxes, also ended ones
```

`client.Hosts()` returns the addresses the CLI would try, in order: `TSBOX_HOST`, the system socket on Linux
(`/run/tsbox/tsboxd.sock`, only without `TSBOX_STATE`), then the user daemon.

## Creating boxes

```go
spec := tsbox.BoxSpec{
	Name: "bot", Driver: "gvisor",
	Scripts: []tsbox.ScriptSpec{{Name: "main", Entry: "/abs/path/bot.ts"}},
}

// like "tsbox run -d"
box, err := c.Create(ctx, client.CreateRequest{Spec: spec, Start: true})

// like "tsbox run" in the foreground: logs, events and the final status as a stream
for m, err := range c.Attach(ctx, client.CreateRequest{Spec: spec}) {
	// …
}
```

Paths in the spec should be absolute – the daemon resolves them, not your process. `env:` secrets have to be
sent along: `client.LookupEnv(spec)` collects the variables the spec references from your environment, for
`CreateRequest.Env`.

## Everything else

| Method | CLI equivalent |
|---|---|
| `Inspect(ctx, name)` | `tsbox inspect` |
| `Start(ctx, name, env)` / `Stop(ctx, name, grace)` / `Restart(ctx, name, grace)` | `start` / `stop` / `restart` |
| `Remove(ctx, name, force)` | `rm [-f]` |
| `Update(ctx, name, client.UpdateRequest{…})` | `update` |
| `Emit(ctx, name, client.EmitRequest{…})` | `emit` |
| `CheckHealth(ctx, name, script)` | `health` |
| `Logs(ctx, name, client.LogQuery{…})` | `logs` (iterator) |
| `Stats(ctx, box, stream)` | `stats` (iterator) |
| `Events(ctx, since, box)` | `events` (iterator) |
| `Routes(ctx)` | `GET /v1/routes` |
| `KVNamespaces(ctx)`, `KVEntries(ctx, storage, script, after, limit)` | `GET /v1/kv…` |
| `DeleteKV(ctx, storage)` | `DELETE /v1/kv/{storage}` |
| `ReleaseSDK(ctx, name)` | used by `tsbox sdk add/rm` |
| `Shutdown(ctx)` | `tsbox daemon stop` |

## Security note

Whoever can reach the socket controls the daemon – like the Docker socket. If you build a web UI or a multi-user
service on top of the client, put **your own authenticated API** in front of it; never expose the socket.

# Go library

The engine behind the CLI and tsboxd is a public Go package. Embed it to run boxes inside your own application –
without a daemon.

```bash
go get github.com/rif223/tsbox
```

## A minimal program

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/rif223/tsbox"
)

func main() {
	tsbox.Init() // must come first: the own binary serves as tsbox-init in the box

	ctx := context.Background()
	e, err := tsbox.New(ctx,
		tsbox.WithLogs(func(l tsbox.LogLine) { fmt.Println(l.Script, l.Msg) }),
		tsbox.WithEvents(func(ev tsbox.Event) { fmt.Println("event:", ev.Kind, ev.Box, ev.Script) }),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer e.Close(ctx)

	b, err := e.Run(ctx, tsbox.BoxSpec{
		Name:   "bot",
		Driver: "gvisor",
		Limits: tsbox.Limits{Memory: 256 << 20, CPU: 0.5},
		SDKs: []tsbox.SDKUse{
			{Name: "kv"},
			{Name: "http", Grants: map[string][]string{"host": {"api.github.com"}}},
		},
		Scripts: []tsbox.ScriptSpec{
			{Name: "main", Entry: "bot.ts", Limits: tsbox.ScriptLimits{RSS: 96 << 20}},
		},
		Restart: tsbox.RestartPolicy{Mode: tsbox.RestartOnFailure},
	})
	if err != nil {
		log.Fatal(err)
	}

	st, err := b.Wait(ctx)
	fmt.Println(st.State, err)
}
```

::: warning `tsbox.Init()` first
The gVisor and Firecracker drivers copy **your binary** into the sandbox, where it runs as `tsbox-init` (and in
other internal roles). `tsbox.Init()` detects those roles and never returns in them. Call it at the very start
of `main`, and build with `CGO_ENABLED=0` on Linux.
:::

## Working with boxes

```go
b, _ := e.Create(ctx, spec)  // create without starting
_ = b.Start(ctx)
st := b.Status()             // BoxStatus: state, scripts, health, endpoints …
stats, _ := b.Stats(ctx)     // memory, CPU, PIDs, per-script RSS
_ = b.Stop(ctx, 5*time.Second)
_ = e.Remove(ctx, "bot", true)

// logs from the log files – iterators (Go 1.23+)
for l, err := range b.Logs(ctx, tsbox.LogOptions{Tail: 100, Follow: true}) {
	if err != nil { break }
	fmt.Println(l.At, l.Script, l.Msg)
}

// host → script message (@tsbox/inbox)
n, _ := b.Emit("inbox", "message", map[string]any{"topic": "reload"}, "")

// health check now
results, _ := b.CheckHealth(ctx, "")

// update: build the new spec while the old box runs, then swap
b, _ = e.Update(ctx, newSpec, 5*time.Second)

// build and check only
hashes, _ := e.Check(ctx, spec)
```

## Options

| Option | Effect |
|---|---|
| `WithStateDir(dir)` | state directory (default: `TSBOX_STATE` or the user's data directory) |
| `WithLogs(fn)`, `WithEvents(fn)` | callbacks for log lines and events (never blocking) |
| `WithLogger(*slog.Logger)` | logger for the engine's own messages |
| `WithoutLogFiles()`, `WithLogFileSize(n)` | log files off / rotation size (default 10 MiB) |
| `WithRequireIsolation()` | refuse the dev driver |
| `WithDeno(path)` | Deno binary (default `TSBOX_DENO` or `PATH`) |
| `WithRootFS(dir)`, `WithProfilesDir(dir)` | rootfs of profile `default`, directory of named profiles |
| `WithGVisorPlatform("systrap"\|"kvm")` | gVisor platform |
| `WithFirecracker(path)`, `WithFirecrackerKernel(path)`, `WithFirecrackerJailer(path)` | Firecracker setup |
| `WithOOMScoreAdj(n)` | `oom_score_adj` of box processes (default 500) |
| `WithoutBuildCache()` | always rebuild |
| `WithSDKDir(dir)` | additional directory of SDKs |
| `WithProvider(name, p)` | register a built-in provider written in Go – see [Built-in providers](/sdks/go-providers) |
| `WithKVStore(store)` | replace the kv storage, e.g. with PostgreSQL – see [kv storage](/operations/kv-storage) |
| `WithTenantQuotas(label, fn)` | quotas per tenant label – see [Multi-tenant setups](/operations/tenants) |
| `WithInit(path)` | path of the init binary (default: the own binary) |

## Serving HTTP

```go
http.ListenAndServe("127.0.0.1:8080", e.GatewayHandler())  // exposed boxes at /<box>/
routes := e.Routes()
```

## Counters and introspection

```go
e.List()          // []BoxStatus
e.Drivers()       // usable drivers and why others are not
e.Profiles()      // rootfs profiles with fingerprints
e.SDKCalls()      // finished SDK calls per box, SDK, method and result
e.Tenants()       // usage per tenant
e.KVNamespaces(ctx); e.KVEntries(ctx, ns, after, limit)
```

## Public packages

| Package | Content |
|---|---|
| `github.com/rif223/tsbox` | the engine |
| `github.com/rif223/tsbox/client` | Go client for tsboxd's API – see [Go client](./go-client) |
| `github.com/rif223/tsbox/sdk` | provider API for SDKs written in Go |
| `github.com/rif223/tsbox/manifest` | SDK manifests and grants |
| `github.com/rif223/tsbox/kvstore` | storage interface of `@tsbox/kv` |

Everything else is `internal/`. See the [Go API reference](/reference/go-api) and
[pkg.go.dev](https://pkg.go.dev/github.com/rif223/tsbox).

# Built-in providers (Go)

Applications that [embed tsbox](/guide/go-library) can implement providers directly in Go and register them with
the engine – no extra process, no framing. All bundled SDKs (`log`, `kv`, `http`, `inbox`, `cron`, `serve`) work
this way.

## The interfaces

```go
import "github.com/rif223/tsbox/sdk"

// Provider creates one handler per script instance.
type Provider interface {
	Open(ctx context.Context, s Session) (Handler, error)
}

// Handler processes a script's calls. Call runs concurrently (up to the manifest's concurrency);
// ctx ends with the method's time limit or with the end of the script.
type Handler interface {
	Call(ctx context.Context, method string, params json.RawMessage) (any, error)
	Close() error
}

// Session is the provider's view of a script.
type Session interface {
	Box() BoxRef         // Name, Storage, Labels
	Script() ScriptRef   // Name, SHA256
	Grants() Grants      // right → values
	Config() Config      // resolved settings, secrets included
	Emit(event string, payload any) error  // never blocks; ErrQueueFull, ErrUnknownEvent
	ScriptLog(level, msg string)           // into the script's log (with its rate limit)
	Logger() *slog.Logger                  // the provider's own messages (host log)
}
```

## Example

```go
package weather

import (
	"context"

	"github.com/rif223/tsbox/sdk"
)

type Provider struct{ Client *APIClient }

func (p Provider) Open(_ context.Context, s sdk.Session) (sdk.Handler, error) {
	cities := s.Grants().Values("city")      // --grant weather:city=Berlin
	apiKey := s.Config().String("apiKey")    // --sdk-config weather:apiKey=env:WEATHER_KEY

	r := sdk.NewRouter(s)
	sdk.Method(r, "current", func(ctx context.Context, s sdk.Session, q struct {
		City string `json:"city"`
	}) (any, error) {
		if !contains(cities, q.City) {
			return nil, sdk.Errorf(sdk.PermissionDenied, "city %q not granted", q.City)
		}
		t, err := p.Client.Current(ctx, apiKey, q.City)
		if err != nil {
			return nil, sdk.Errorf(sdk.Unavailable, "weather service: %v", err)
		}
		return map[string]any{"celsius": t}, nil
	})
	return r, nil
}
```

`sdk.NewRouter` and `sdk.Method` decode the parameters into a typed struct and dispatch by method name;
`r.OnClose(fn)` runs cleanup when the script ends.

Register it under the name the manifest uses in `"provider": {"builtin": "weather"}`, and make the SDK directory
known:

```go
e, err := tsbox.New(ctx,
	tsbox.WithProvider("weather", weather.Provider{Client: api}),
	tsbox.WithSDKDir("./sdks"),            // contains weather/tsbox-sdk.json and weather/mod.ts
)
```

## Helpers

| | |
|---|---|
| `Grants.Values(perm)`, `Grants.Value(perm)` | granted values of a right |
| `Config.String/Bool/Int/Duration/Bytes(key)` | typed settings |
| `sdk.Errorf(code, format, …)` | an error the script sees (`code` + message) |
| `sdk.ProviderFunc` | a function as a `Provider` |
| `sdk.GrantValidator` | optional: `ValidateGrants(g, c) error` is called when a box is created, so invalid grants are refused immediately (e.g. `cron` schedules) |

Error codes: `sdk.InvalidArgument`, `PermissionDenied`, `NotFound`, `RateLimited`, `TooLarge`, `Timeout`,
`Unavailable`, `QuotaExceeded`, `Internal`. Any other `error` reaches the script as a neutral `internal`; the
details go to the host log.

## Rules

- `Call` runs concurrently – protect shared state.
- Respect `ctx`: it ends with the method's timeout or the end of the script.
- `Emit` never blocks; handle `sdk.ErrQueueFull` (the event is dropped and counted).
- Never put host secrets into results or events – everything you return goes into the box.

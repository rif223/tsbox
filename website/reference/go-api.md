# Go API

Complete documentation is on [pkg.go.dev/github.com/rif223/tsbox](https://pkg.go.dev/github.com/rif223/tsbox).
This page is an overview; for a walkthrough see [Go library](/guide/go-library).

## Package `tsbox`

### Engine

```go
func Init()                                               // call first in main()
func New(ctx context.Context, opts ...Option) (*Engine, error)

func (e *Engine) Run(ctx, spec BoxSpec) (*Box, error)     // create + start
func (e *Engine) Create(ctx, spec BoxSpec) (*Box, error)
func (e *Engine) Update(ctx, spec BoxSpec, grace time.Duration) (*Box, error)
func (e *Engine) Check(ctx, spec BoxSpec) (map[string]string, error)   // build only: script → sha256
func (e *Engine) Box(name string) (*Box, bool)
func (e *Engine) List() []BoxStatus
func (e *Engine) Remove(ctx, name string, force bool) error
func (e *Engine) Logs(ctx, box string, o LogOptions) iter.Seq2[LogLine, error]
func (e *Engine) Close(ctx) error

func (e *Engine) Drivers() []DriverInfo
func (e *Engine) Profiles() []ProfileInfo
func (e *Engine) StateDir() string
func (e *Engine) GatewayHandler() http.Handler
func (e *Engine) Routes() []Route
func (e *Engine) GatewayCounts() []GatewayCount
func (e *Engine) SDKCalls() []SDKCallCount
func (e *Engine) Tenants() []TenantUsage
func (e *Engine) KVNamespaces(ctx) ([]kvstore.NamespaceInfo, error)
func (e *Engine) KVEntries(ctx, ns kvstore.Namespace, after string, limit int) ([]KVEntry, bool, error)
func (e *Engine) DeleteKV(ctx, storage string) error
func (e *Engine) DroppedEvents() uint64
func (e *Engine) ReleaseSDK(name string) error
```

### Box

```go
func (b *Box) Name() string
func (b *Box) Spec() BoxSpec
func (b *Box) Start(ctx) error
func (b *Box) Stop(ctx, grace time.Duration) error
func (b *Box) Wait(ctx) (BoxStatus, error)
func (b *Box) Status() BoxStatus
func (b *Box) Stats(ctx) (BoxStats, error)
func (b *Box) Logs(ctx, o LogOptions) iter.Seq2[LogLine, error]
func (b *Box) Emit(sdk, event string, payload any, script string) (int, error)
func (b *Box) CheckHealth(ctx, script string) ([]HealthCheckResult, error)
```

### Specification

```go
type BoxSpec struct {
	Name    string            // [a-z0-9-]{1,48}
	Labels  map[string]string
	Limits  Limits
	Restart RestartPolicy
	Scripts []ScriptSpec
	SDKs    []SDKUse
	Storage string            // default: Name
	Profile string            // default: "default"
	Driver  string            // "gvisor" | "firecracker" | "dev" – required
	Expose  bool              // reachable through the gateway; activates serve
}

type Limits struct {
	Memory   int64   // bytes, without swap
	CPU      float64 // cores
	PIDs     int     // processes + threads (Windows: processes)
	StartCPU float64 // boost at start (opt-in)
}

type ScriptSpec struct {
	Name    string          // [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}
	Entry   string          // path to the .ts file
	Params  json.RawMessage // ≤ 64 KiB (8 KiB with dev on Windows)
	Limits  ScriptLimits
	Restart *RestartPolicy  // nil = the box's policy
	Health  *HealthCheck
}

type ScriptLimits struct {
	Heap     int64         // default 64 MiB
	RSS      int64         // 0 = only the box limit
	Threads  int           // default 32
	Timeout  time.Duration // 0 = unlimited
	Watchdog time.Duration // default 10 s, < 0 = off
}

type RestartPolicy struct {
	Mode        RestartMode   // RestartNo | RestartOnFailure | RestartAlways
	MaxFailures int           // default 5
	Window      time.Duration // default 10 min
	BackoffMin  time.Duration // default 1 s
	BackoffMax  time.Duration // default 60 s
}

type HealthCheck struct {
	Interval    time.Duration // default 30 s, at least 1 s
	Timeout     time.Duration // default 5 s, at most Interval
	Retries     int           // default 3 (1 – 100)
	StartPeriod time.Duration // default 0
	OnUnhealthy HealthAction  // HealthActionNone | HealthActionRestart
}

type SDKUse struct {
	Name   string              // name or path
	Grants map[string][]string
	Config map[string]string   // secrets as "env:NAME" / "file:path"
	Env    map[string]string   // values of env: secrets (never serialized)
}
```

`BoxSpec.Validate()` checks a specification as the engine does, without SDKs and entry files.

### Observability

```go
type LogLine struct {
	Seq    int64     // strictly monotonic per engine
	At     time.Time
	Box, Script, Level, Msg string
}

type LogOptions struct {
	Since  time.Time
	Script string
	Tail   int
	Follow bool
}

type Event struct {
	At      time.Time
	Kind    EventKind
	Box     string
	Script  string
	Exit    *ExitStatus
	Detail  string
	Payload json.RawMessage
}
```

### Options

`WithStateDir`, `WithLogs`, `WithEvents`, `WithLogger`, `WithoutLogFiles`, `WithLogFileSize`,
`WithRequireIsolation`, `WithDeno`, `WithInit`, `WithRootFS`, `WithProfilesDir`, `WithoutBuildCache`,
`WithGVisorPlatform`, `WithFirecracker`, `WithFirecrackerKernel`, `WithFirecrackerJailer`, `WithOOMScoreAdj`,
`WithProvider`, `WithSDKDir`, `WithKVStore`, `WithTenantQuotas` – see [Go library](/guide/go-library#options).

### Helpers

```go
func ParseQuota(s string) (Quota, error)   // "boxes=10,memory=2Gi,cpu=4,pids=1024"
func DefaultStateDir() string
func DriverNames() []string
```

## Package `client`

```go
func Hosts() []string
func New(host string) (*Client, error)
func LookupEnv(spec tsbox.BoxSpec) map[string]string

func (c *Client) Info(ctx) (Info, error)
func (c *Client) List(ctx, all bool) ([]Box, error)
func (c *Client) Create(ctx, req CreateRequest) (Box, error)
func (c *Client) Attach(ctx, req CreateRequest) iter.Seq2[AttachMsg, error]
func (c *Client) Inspect(ctx, name string) (Inspect, error)
func (c *Client) Start(ctx, name string, env map[string]string) (Box, error)
func (c *Client) Stop(ctx, name string, grace time.Duration) (Box, error)
func (c *Client) Restart(ctx, name string, grace time.Duration) (Box, error)
func (c *Client) Remove(ctx, name string, force bool) error
func (c *Client) Update(ctx, name string, req UpdateRequest) (Box, error)
func (c *Client) Emit(ctx, name string, req EmitRequest) (int, error)
func (c *Client) CheckHealth(ctx, name, script string) ([]tsbox.HealthCheckResult, error)
func (c *Client) Logs(ctx, name string, q LogQuery) iter.Seq2[tsbox.LogLine, error]
func (c *Client) Stats(ctx, box string, stream bool) iter.Seq2[[]StatsEntry, error]
func (c *Client) Events(ctx, since time.Time, box string) iter.Seq2[tsbox.Event, error]
func (c *Client) Routes(ctx) (RouteList, error)
func (c *Client) KVNamespaces(ctx) ([]kvstore.NamespaceInfo, error)
func (c *Client) DeleteKV(ctx, storage string) error
func (c *Client) KVEntries(ctx, storage, script, after string, limit int) (KVPage, error)
func (c *Client) ReleaseSDK(ctx, name string) error
func (c *Client) Shutdown(ctx) error
```

## Package `sdk`

Provider API – see [Built-in providers](/sdks/go-providers): `Provider`, `Handler`, `Session`, `Router`,
`Method`, `ProviderFunc`, `GrantValidator`, `Grants`, `Config`, `Error`, `Errorf` and the error codes.

## Package `manifest`

`Load(dir)`, `ParseGrant`, `ParseRate`, `ParseBytes`, `FormatBytes`, `CheckHostPattern`, the `Manifest` type and
the core's upper limits (`MaxParamBytes`, `MaxResultBytes`, `MaxTimeout`, `MaxConcurrency`).

## Package `kvstore`

The storage interface of `@tsbox/kv` (`Store`, optional `Lister` and `Deleter`) and the default `FileStore` – see
[kv storage](/operations/kv-storage).

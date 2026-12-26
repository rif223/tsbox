// Package tsbox runs TypeScript code (Deno) in isolation: one sandbox with hard limits per box, inside it one
// Deno process per script with its own identity and its own limits. Drivers: gvisor (Linux, isolated),
// firecracker (Linux with KVM, isolated, opt-in) and dev (all systems, not isolated).
//
//	e, _ := tsbox.New(ctx)
//	b, _ := e.Run(ctx, tsbox.BoxSpec{Name: "hello", Scripts: []tsbox.ScriptSpec{{Name: "main", Entry: "hello.ts"}}})
//	res, _ := b.Wait(ctx)
//
// Applications that embed tsbox call tsbox.Init() at the beginning of main: their own binary serves as
// tsbox-init in the box.
package tsbox

import (
	"encoding/json"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/rif223/tsbox/internal/build"
	"github.com/rif223/tsbox/internal/fcguest"
	"github.com/rif223/tsbox/internal/initbox"
)

// Version of tsbox. Release builds set it from the tag (scripts/release.sh):
//
//	go build -ldflags "-X github.com/rif223/tsbox.Version=0.9.0" ./cmd/tsbox
//
// Without it the module version from the build info is used (go install github.com/rif223/tsbox/cmd/tsbox@v0.9.0,
// a program that requires tsbox, or the VCS stamp of a checkout); "dev" if there is none.
var Version = "dev"

func init() {
	if Version == "dev" {
		if v := moduleVersion(); v != "" {
			Version = v
		}
	}
}

// moduleVersion returns the version of the module github.com/rif223/tsbox in the build info (main module or
// dependency) without the leading "v", or "" for a build without one or with a replaced module.
func moduleVersion() string {
	const path = "github.com/rif223/tsbox"
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	m := &bi.Main
	if m.Path != path {
		m = nil
		for _, d := range bi.Deps {
			if d.Path == path {
				m = d
				break
			}
		}
	}
	if m == nil || m.Replace != nil || m.Version == "" || m.Version == "(devel)" {
		return ""
	}
	return strings.TrimPrefix(m.Version, "v")
}

// Init runs the internal roles of the binary (tsbox-init in the box, UID switch, test probe) and then
// exits the process. Otherwise it returns immediately. Must be at the beginning of main.
func Init() {
	if len(os.Args) < 2 {
		return
	}
	switch os.Args[1] {
	case "__init":
		os.Exit(initbox.Main(os.Args[2:]))
	case "__exec":
		os.Exit(initbox.ExecMain(os.Args[2:]))
	case "__oomexec":
		os.Exit(initbox.OOMExecMain(os.Args[2:]))
	case "__fcjail":
		os.Exit(initbox.FCJailMain(os.Args[2:]))
	case "__probe":
		os.Exit(initbox.ProbeMain(os.Args[2:]))
	case "__fcinit":
		os.Exit(fcguest.InitMain(os.Args[2:]))
	case "__fcexec":
		os.Exit(fcguest.ExecMain(os.Args[2:]))
	case "__bundle":
		os.Exit(build.BundleMain(os.Args[2:]))
	}
}

// Limits are hard limits of the whole box.
type Limits struct {
	Memory int64   `json:"memory"` // bytes, without swap
	CPU    float64 `json:"cpu"`    // cores, e.g. 0.5
	PIDs   int     `json:"pids"`   // processes + threads (on Windows: processes)
	// StartCPU (opt-in, 0 = off) is a temporary CPU boost: the box starts with StartCPU cores and falls back
	// to CPU as soon as all scripts are ready or have ended, after 30 s at the latest. Restarts of single
	// scripts get no boost. If the limit cannot be reset, the box is ended.
	StartCPU float64 `json:"startCpu,omitempty"`
}

// ScriptLimits are limits per script. 0 means the default (heap, watchdog) or no limit of its own.
type ScriptLimits struct {
	Heap     int64         `json:"heap"`     // V8 heap (default 64 MiB)
	RSS      int64         `json:"rss"`      // private memory; 0 = only the box limit
	Threads  int           `json:"threads"`  // default 32; not enforced on Windows
	Timeout  time.Duration `json:"timeout"`  // run time; 0 = unlimited
	Watchdog time.Duration `json:"watchdog"` // blocked event loop; default 10 s, <0 = off
}

// RestartMode is the restart policy of a script.
type RestartMode string

const (
	RestartNo        RestartMode = "no"
	RestartOnFailure RestartMode = "on-failure"
	RestartAlways    RestartMode = "always"
)

// RestartPolicy with backoff (BackoffMin · 2^(n−1) up to BackoffMax) and circuit breaker: MaxFailures
// failures within Window ⇒ script "broken" until the next start of the box.
type RestartPolicy struct {
	Mode        RestartMode   `json:"mode"`
	MaxFailures int           `json:"maxFailures"` // default 5
	Window      time.Duration `json:"window"`      // default 10 min
	BackoffMin  time.Duration `json:"backoffMin"`  // default 1 s
	BackoffMax  time.Duration `json:"backoffMax"`  // default 60 s
}

// HealthAction is what happens when a script becomes unhealthy.
type HealthAction string

const (
	HealthActionNone    HealthAction = "none"    // only report (status, event, metric)
	HealthActionRestart HealthAction = "restart" // end the script (reason unhealthy); the restart policy applies
)

// HealthCheck asks the script's health() handler (@tsbox/core) every Interval. A check fails when the
// handler reports a failure or does not answer within Timeout; after Retries failed checks in a row the
// script is unhealthy, one passed check makes it healthy again. Failures within StartPeriod after the start
// of a run do not count.
type HealthCheck struct {
	Interval    time.Duration `json:"interval"`              // default 30 s, at least 1 s
	Timeout     time.Duration `json:"timeout"`               // default 5 s, at most Interval
	Retries     int           `json:"retries"`               // default 3 (1 to 100)
	StartPeriod time.Duration `json:"startPeriod,omitempty"` // default 0
	OnUnhealthy HealthAction  `json:"onUnhealthy,omitempty"` // default none
}

// HealthState is the result of the health checks of a script run.
type HealthState string

const (
	HealthStarting  HealthState = "starting"  // checked, no result yet
	HealthHealthy   HealthState = "healthy"   // the last check passed
	HealthUnhealthy HealthState = "unhealthy" // Retries checks in a row failed
	HealthNone      HealthState = "none"      // a check is configured, but the script has no health() handler
)

// HealthStatus is the health of the current run of a script.
type HealthStatus struct {
	State         HealthState `json:"state"`
	FailingStreak int         `json:"failingStreak"`       // failed checks in a row
	LastCheck     time.Time   `json:"lastCheck,omitempty"` // end of the last check
	LastError     string      `json:"lastError,omitempty"` // reason of the last failed check
}

// ScriptSpec describes a script of a box.
type ScriptSpec struct {
	Name  string `json:"name"`  // [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}
	Entry string `json:"entry"` // path to the .ts file
	// Context is the SHA-256 of the script's directory as a client uploaded it to tsboxd (package client):
	// the build then uses that snapshot (<state>/contexts/<hash>/<file name of Entry>) instead of reading
	// Entry's directory, and Entry only names the original file. Empty: Entry is read where it is.
	Context string          `json:"context,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"` // JSON, at most MaxParams (MaxParamsWindows with dev on Windows)
	Limits  ScriptLimits    `json:"limits"`
	Restart *RestartPolicy  `json:"restart,omitempty"` // nil = the box's policy
	// Health configures the health check of the script's health() handler. nil: checked with the defaults
	// (only reported, never acted on) as soon as the script registers a handler.
	Health *HealthCheck `json:"health,omitempty"`

	debugExec []string // tests only: replaces the Deno invocation (escape simulation)
}

// BoxSpec describes a box.
type BoxSpec struct {
	Name    string            `json:"name"` // [a-z0-9-]{1,48}
	Labels  map[string]string `json:"labels,omitempty"`
	Limits  Limits            `json:"limits"`
	Restart RestartPolicy     `json:"restart"`
	Scripts []ScriptSpec      `json:"scripts"`
	SDKs    []SDKUse          `json:"sdks,omitempty"`
	// Storage is the storage area of stateful SDKs (kv). Default: the box name. Boxes with the same
	// Storage see the same data (separated per script name).
	Storage string `json:"storage,omitempty"`
	// Profile selects the box's rootfs under gVisor: "" or "default", or a named profile
	// (<profiles dir>/<name>). The dev driver uses the host's Deno and ignores it.
	Profile string `json:"profile,omitempty"`
	// Driver runs the box: "gvisor", "firecracker" or "dev". Required: there is no default driver.
	Driver string `json:"driver,omitempty"`
	// Runtime is the JavaScript runtime of the box's scripts (rtbench prototype), e.g. "v8" or "quickjs": one
	// of the runtimes the operator allows (tsbox daemon --allow-runtime) and the image contains. "" = the
	// daemon's default runtime.
	Runtime string `json:"runtime,omitempty"`
	// Expose makes the box reachable through the gateway of tsboxd at /<box>/ (@tsbox/serve, which it
	// activates): its scripts register endpoints with serve(handler) and serve("name", handler). The box
	// itself keeps no network and gets no port.
	Expose bool `json:"expose,omitempty"`
	// HTTP routes gateway requests by host and path prefix to the script's fetch handler (triggers.go).
	HTTP *HTTPSpec `json:"http,omitempty"`
	// Triggers are cron schedules and queues that call scheduled(event) and queue(batch) (triggers.go).
	Triggers *TriggerSpec `json:"triggers,omitempty"`
}

// ExitReason explains why a script ended.
type ExitReason string

const (
	ReasonExit         ExitReason = "exit"     // code 0
	ReasonCrash        ExitReason = "crash"    // code ≠ 0
	ReasonHeap         ExitReason = "heap"     // V8 heap full
	ReasonRSS          ExitReason = "rss"      // memory limit of the script
	ReasonThreads      ExitReason = "threads"  // thread limit
	ReasonOOM          ExitReason = "oom"      // box memory full, the kernel chose this script
	ReasonWatchdog     ExitReason = "watchdog" // event loop blocked
	ReasonTimeout      ExitReason = "timeout"  // run time limit
	ReasonIntegrity    ExitReason = "integrity"
	ReasonProtocol     ExitReason = "protocol"
	ReasonBackpressure ExitReason = "backpressure"
	ReasonSpawnFailed  ExitReason = "spawn_failed"
	ReasonKilled       ExitReason = "killed" // signal without a known reason
	ReasonStopped      ExitReason = "stopped"
	ReasonUnhealthy    ExitReason = "unhealthy" // health check failed (onUnhealthy: restart)
	ReasonBoxHung      ExitReason = "box_hung"  // box watchdog
	ReasonBoxDied      ExitReason = "box_died"
	ReasonBoxShutdown  ExitReason = "box_shutdown"
)

// Failure reports whether the reason counts as a failure (restart with on-failure, breaker).
func (r ExitReason) Failure() bool {
	switch r {
	case ReasonExit, ReasonStopped, ReasonBoxShutdown:
		return false
	}
	return true
}

// ExitStatus is the end of a script run.
type ExitStatus struct {
	At     time.Time  `json:"at"`
	Reason ExitReason `json:"reason"`
	Code   int        `json:"code"`
	Signal string     `json:"signal,omitempty"`
	Detail string     `json:"detail,omitempty"`
}

// ScriptState is the state of a script.
type ScriptState string

const (
	ScriptPending  ScriptState = "pending"
	ScriptStarting ScriptState = "starting"
	ScriptRunning  ScriptState = "running"
	ScriptReady    ScriptState = "ready"
	ScriptBackoff  ScriptState = "backoff"
	ScriptExited   ScriptState = "exited"
	ScriptBroken   ScriptState = "broken" // breaker open, integrity or protocol error
)

// BoxState is the state of a box.
type BoxState string

const (
	BoxCreated     BoxState = "created"
	BoxStarting    BoxState = "starting"
	BoxRunning     BoxState = "running"
	BoxStopping    BoxState = "stopping"
	BoxExited      BoxState = "exited"
	BoxFailed      BoxState = "failed"
	BoxQuarantined BoxState = "quarantined" // hung or died; no automatic restart
)

// EventKind is the kind of an event.
type EventKind string

const (
	EventBoxStarted      EventKind = "box_started"
	EventBoxExited       EventKind = "box_exited"
	EventBoxQuarantined  EventKind = "box_quarantined"
	EventScriptStarted   EventKind = "script_started"
	EventScriptReady     EventKind = "script_ready"
	EventScriptExited    EventKind = "script_exited"
	EventRestartPlanned  EventKind = "restart_scheduled"
	EventCircuitOpen     EventKind = "circuit_open"
	EventIntegrityFailed EventKind = "integrity_failed"
	EventOOM             EventKind = "oom"
	EventViolation       EventKind = "violation"
	// EventScriptMessage: a script sent a message with @tsbox/inbox (Detail = topic, Payload = data).
	EventScriptMessage EventKind = "script_message"
	// EventScriptUnhealthy: the script became unhealthy (Detail: reason of the last failed check).
	EventScriptUnhealthy EventKind = "script_unhealthy"
	// EventScriptHealthy: an unhealthy script passed a check again.
	EventScriptHealthy EventKind = "script_healthy"
)

// Event is an event for embedding applications (asynchronous, never blocks the engine).
type Event struct {
	At     time.Time   `json:"at"`
	Kind   EventKind   `json:"kind"`
	Box    string      `json:"box"`
	Script string      `json:"script,omitempty"`
	Exit   *ExitStatus `json:"exit,omitempty"`
	Detail string      `json:"detail,omitempty"`
	// Payload carries the data of a script_message (JSON, at most 16 KiB).
	Payload json.RawMessage `json:"payload,omitempty"`
}

// LogLine is a log line of a script. Level: debug, info, warn, error, stderr.
type LogLine struct {
	Seq    int64     `json:"seq"` // strictly monotonic per engine (also across restarts)
	At     time.Time `json:"at"`
	Box    string    `json:"box"`
	Script string    `json:"script"`
	Level  string    `json:"level"`
	Msg    string    `json:"msg"`
}

// ScriptStatus is the view of a script.
type ScriptStatus struct {
	Name     string      `json:"name"`
	State    ScriptState `json:"state"`
	Restarts int         `json:"restarts"`
	Started  time.Time   `json:"started,omitempty"`
	LastExit *ExitStatus `json:"lastExit,omitempty"`
	SHA256   string      `json:"sha256"`
	// Health of the current run; nil if it is not checked (no check configured and no health() handler).
	Health *HealthStatus `json:"health,omitempty"`
	// DroppedLogLines counts the log lines over the rate limit (20 lines/s, burst 100) since the box was
	// created; each gap is also reported by a "log lines dropped" line in the log.
	DroppedLogLines uint64 `json:"droppedLogLines,omitempty"`
}

// BoxStatus is the view of a box.
type BoxStatus struct {
	Name     string            `json:"name"`
	Driver   string            `json:"driver"`
	Runtime  string            `json:"runtime,omitempty"` // JavaScript runtime ("" = image default)
	Isolated bool              `json:"isolated"`
	State    BoxState          `json:"state"`
	Error    string            `json:"error,omitempty"`
	Started  time.Time         `json:"started,omitempty"`
	Limits   Limits            `json:"limits"`
	Labels   map[string]string `json:"labels,omitempty"`
	// Profile and ProfileHash (fingerprint of the rootfs at the last start; gVisor only).
	Profile     string         `json:"profile"`
	ProfileHash string         `json:"profileHash,omitempty"`
	Scripts     []ScriptStatus `json:"scripts"`
	SDKs        []SDKInfo      `json:"sdks,omitempty"`
	// DroppedEvents counts SDK events that were discarded because of a full queue.
	DroppedEvents uint64 `json:"droppedEvents,omitempty"`
	// Expose: reachable through the gateway at /<box>/.
	Expose bool `json:"expose,omitempty"`
	// Endpoints the running scripts serve through the gateway ("" = /<box>/, "admin" = /<box>/admin/).
	Endpoints []string `json:"endpoints,omitempty"`
	// Triggers counts cron runs, wakes, idle stops and queue deliveries (boxes with http or triggers).
	Triggers *TriggerStats `json:"triggers,omitempty"`
	// FromSnapshot: the last start restored a snapshot (rtbench, snapshot.go) instead of booting.
	FromSnapshot bool `json:"fromSnapshot,omitempty"`
}

// ScriptStats are measurements of a script (RSS/threads measured by init, heap reported by the script).
type ScriptStats struct {
	Name     string  `json:"name"`
	RSS      int64   `json:"rss"`
	CPUCores float64 `json:"cpuCores"`
	Threads  int     `json:"threads"`
	HeapUsed int64   `json:"heapUsed"`
}

// BoxStats are measurements of a box.
type BoxStats struct {
	At         time.Time     `json:"at"`
	Memory     int64         `json:"memory"`
	MemoryPeak int64         `json:"memoryPeak"`
	CPUCores   float64       `json:"cpuCores"`
	PIDs       int           `json:"pids"`
	OOMKills   int           `json:"oomKills"`
	Scripts    []ScriptStats `json:"scripts"`
}

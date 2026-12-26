package tsbox

// Triggers in the style of Cloudflare Workers (rtbench prototype): a script exports
//
//	export default { fetch(req) {...}, scheduled(event) {...}, queue(batch) {...} }
//
// and tsboxd calls it for HTTP requests (gateway, routed by host and path prefix), cron schedules and queue
// messages. Boxes with triggers start on the first request/run/message and stop after an idle time.
// HTTP reuses @tsbox/serve (gateway.go, serve.go); cron and queues use the built-in SDK "triggers".

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cronprov "github.com/rif223/tsbox/internal/providers/cron"
	"github.com/rif223/tsbox/sdk"
)

const (
	triggersSDK      = "triggers"
	maxHosts         = 16
	maxRoutes        = 16
	maxCron          = 8
	minCronInterval  = time.Minute
	cronRunTimeout   = 5 * time.Minute
	cronLateLimit    = time.Minute // a run that cannot be delivered within this time after it was due is missed
	wakeTimeout      = 60 * time.Second
	triggerTick      = 200 * time.Millisecond
	maxQueuesPerBox  = 16
	maxIdleTimeout   = 24 * time.Hour
	minIdleTimeout   = time.Second
	labelProjectName = "tsbox.project"
)

// HTTPSpec routes requests of the gateway to the box's fetch handler (tsbox.json "http").
type HTTPSpec struct {
	// Hosts the box answers for (Host header, without port), e.g. "api.example.com" or "*.example.com".
	Hosts []string `json:"hosts,omitempty"`
	// Routes are path prefixes, e.g. "/api/" (default "/" when hosts are given). The path is passed unchanged.
	Routes []string `json:"routes,omitempty"`
	// IdleTimeout stops the box after this long without requests, runs or messages ("" = keeps running);
	// the next request starts it again.
	IdleTimeout string `json:"idleTimeout,omitempty"`
	// Limits of @tsbox/serve: timeout (default 30s), maxBody (512Ki), concurrency (16), rate (50/s), burst.
	Timeout     string `json:"timeout,omitempty"`
	MaxBody     string `json:"maxBody,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	Rate        string `json:"rate,omitempty"`
	Burst       int    `json:"burst,omitempty"`
	// WebSocket allows upgrades in the fetch handler (ws.go); off without it.
	WebSocket *WebSocketSpec `json:"webSocket,omitempty"`
}

// TriggerSpec are cron schedules and queues of a box (tsbox.json "triggers").
type TriggerSpec struct {
	Cron   []string   `json:"cron,omitempty"`
	Queues *QueueSpec `json:"queues,omitempty"`
	// IdleTimeout as in HTTPSpec, for boxes without http.
	IdleTimeout string `json:"idleTimeout,omitempty"`
}

// QueueSpec: the queues the box may send to and the ones it consumes (one consumer box per queue).
type QueueSpec struct {
	Produce []string        `json:"produce,omitempty"`
	Consume []QueueConsumer `json:"consume,omitempty"`
}

// QueueConsumer configures the delivery of one queue to the box's queue(batch) handler.
type QueueConsumer struct {
	Queue      string `json:"queue"`
	MaxBatch   int    `json:"maxBatch,omitempty"`   // messages per batch (default 10, at most 100)
	MaxRetries *int   `json:"maxRetries,omitempty"` // further deliveries after the first (default 3, at most 100)
	RetryDelay string `json:"retryDelay,omitempty"` // first backoff (default 2s), doubled per attempt, at most 15m
	DeadLetter string `json:"deadLetter,omitempty"` // queue for messages without retries left ("" = dropped)
	Timeout    string `json:"timeout,omitempty"`    // time for the handler (default 30s, at most 15m); then retry
}

var (
	hostPattern  = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	routePattern = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@%/-]{0,127}$`)
	queuePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
)

// ErrTriggerConflict: a host, route or queue consumer is claimed by another box.
var ErrTriggerConflict = errors.New("trigger conflict")

func parseDur(s string, def, lo, hi time.Duration, what string) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	if d != 0 && (d < lo || d > hi) {
		return 0, fmt.Errorf("%s %s outside [%s, %s]", what, s, lo, hi)
	}
	return d, nil
}

// normHost lowercases a Host header and removes port and trailing dot.
func normHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	return strings.TrimSuffix(h, ".")
}

func hostMatches(pattern, host string) bool {
	if p, ok := strings.CutPrefix(pattern, "*."); ok {
		return strings.HasSuffix(host, "."+p)
	}
	return pattern == host
}

// cleanRoute reports whether a route is a canonical path prefix (no dot segments, no empty segments).
func cleanRoute(r string) bool {
	if !routePattern.MatchString(r) || strings.Contains(r, "//") {
		return false
	}
	for _, seg := range strings.Split(r, "/") {
		if seg == "." || seg == ".." || strings.Contains(seg, "%") {
			return false
		}
	}
	return true
}

// validateTriggers checks and normalizes http and triggers of a spec (without claims of other boxes).
func validateTriggers(s *BoxSpec) error {
	if h := s.HTTP; h != nil {
		if len(h.Hosts) > maxHosts || len(h.Routes) > maxRoutes {
			return fmt.Errorf("http: at most %d hosts and %d routes", maxHosts, maxRoutes)
		}
		for i, host := range h.Hosts {
			host = strings.ToLower(host)
			if !hostPattern.MatchString(host) || len(host) > 253 {
				return fmt.Errorf("http: invalid host %q (name without port, optionally *.domain)", h.Hosts[i])
			}
			h.Hosts[i] = host
		}
		for _, r := range h.Routes {
			if !cleanRoute(r) {
				return fmt.Errorf("http: invalid route %q (path prefix such as /api/, no . or .. segments)", r)
			}
		}
		if len(h.Hosts) > 0 && len(h.Routes) == 0 {
			h.Routes = []string{"/"}
		}
		if _, err := parseDur(h.IdleTimeout, 0, minIdleTimeout, maxIdleTimeout, "http idleTimeout"); err != nil {
			return err
		}
		if h.WebSocket != nil {
			if _, err := h.wsLimits(); err != nil {
				return err
			}
		}
		s.Expose = true // activates @tsbox/serve
	}
	if t := s.Triggers; t != nil {
		if len(t.Cron) > maxCron {
			return fmt.Errorf("triggers: at most %d cron schedules", maxCron)
		}
		for _, c := range t.Cron {
			if err := checkCron(c); err != nil {
				return fmt.Errorf("triggers: cron %q: %w", c, err)
			}
		}
		if _, err := parseDur(t.IdleTimeout, 0, minIdleTimeout, maxIdleTimeout, "triggers idleTimeout"); err != nil {
			return err
		}
		if q := t.Queues; q != nil {
			if len(q.Produce) > maxQueuesPerBox || len(q.Consume) > maxQueuesPerBox {
				return fmt.Errorf("triggers: at most %d queues to produce and to consume", maxQueuesPerBox)
			}
			for _, n := range q.Produce {
				if !queuePattern.MatchString(n) {
					return fmt.Errorf("triggers: invalid queue name %q (a-z, 0-9, _, -, at most 48)", n)
				}
			}
			seen := map[string]bool{}
			for i := range q.Consume {
				c := &q.Consume[i]
				if !queuePattern.MatchString(c.Queue) || (c.DeadLetter != "" && !queuePattern.MatchString(c.DeadLetter)) {
					return fmt.Errorf("triggers: invalid queue name %q/%q", c.Queue, c.DeadLetter)
				}
				if seen[c.Queue] || c.DeadLetter == c.Queue {
					return fmt.Errorf("triggers: queue %q consumed twice or is its own dead letter queue", c.Queue)
				}
				seen[c.Queue] = true
				if c.MaxBatch == 0 {
					c.MaxBatch = 10
				}
				if c.MaxBatch < 1 || c.MaxBatch > 100 {
					return fmt.Errorf("triggers: queue %s: maxBatch outside [1, 100]", c.Queue)
				}
				if c.MaxRetries == nil {
					n := 3
					c.MaxRetries = &n
				}
				if *c.MaxRetries < 0 || *c.MaxRetries > 100 {
					return fmt.Errorf("triggers: queue %s: maxRetries outside [0, 100]", c.Queue)
				}
				if _, err := parseDur(c.RetryDelay, 0, 0, 15*time.Minute, "retryDelay"); err != nil {
					return err
				}
				if _, err := parseDur(c.Timeout, 0, time.Second, 15*time.Minute, "queue timeout"); err != nil {
					return err
				}
			}
		}
		if has := slices.ContainsFunc(s.SDKs, func(u SDKUse) bool { return u.Name == triggersSDK }); !has {
			s.SDKs = append(append([]SDKUse(nil), s.SDKs...), SDKUse{Name: triggersSDK})
		}
	}
	if h := s.HTTP; h != nil {
		if !slices.ContainsFunc(s.SDKs, func(u SDKUse) bool { return u.Name == serveSDK }) {
			s.SDKs = append(append([]SDKUse(nil), s.SDKs...), SDKUse{Name: serveSDK})
		}
		// http limits become the configuration of @tsbox/serve
		for i := range s.SDKs {
			if s.SDKs[i].Name != serveSDK {
				continue
			}
			cfg := map[string]string{}
			for k, v := range s.SDKs[i].Config {
				cfg[k] = v
			}
			set := func(k, v string) {
				if v != "" {
					cfg[k] = v
				}
			}
			set("timeout", h.Timeout)
			set("maxBody", h.MaxBody)
			set("rate", h.Rate)
			if h.Concurrency > 0 {
				cfg["concurrency"] = fmt.Sprint(h.Concurrency)
			}
			if h.Burst > 0 {
				cfg["burst"] = fmt.Sprint(h.Burst)
			}
			s.SDKs[i].Config = cfg
		}
	}
	return nil
}

// checkCron parses a schedule and refuses ones that run more often than minCronInterval.
func checkCron(expr string) error {
	sc, err := cronprov.Parse(expr)
	if err != nil {
		return err
	}
	t := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	prev := sc.Next(t)
	for i := 0; i < 64; i++ {
		n := sc.Next(prev)
		if n.Sub(prev) < minCronInterval {
			return fmt.Errorf("runs more often than every %s", minCronInterval)
		}
		prev = n
	}
	return nil
}

// idleTimeout of a box (0 = none).
func (s BoxSpec) idleTimeout() time.Duration {
	if s.HTTP != nil && s.HTTP.IdleTimeout != "" {
		d, _ := time.ParseDuration(s.HTTP.IdleTimeout)
		return d
	}
	if s.Triggers != nil && s.Triggers.IdleTimeout != "" {
		d, _ := time.ParseDuration(s.Triggers.IdleTimeout)
		return d
	}
	return 0
}

func (s BoxSpec) hasTriggers() bool { return s.HTTP != nil || s.Triggers != nil }

// tenantLabel is the label that separates tenants (quota or runtime rules), "" without tenants.
func (e *Engine) tenantLabel() string {
	if e.cfg.quotaLabel != "" {
		return e.cfg.quotaLabel
	}
	return e.cfg.rt.tenantLabel
}

// tenantOf returns the tenant of a box ("" without tenants or label).
func (e *Engine) tenantOf(s BoxSpec) string {
	if l := e.tenantLabel(); l != "" {
		return s.Labels[l]
	}
	return ""
}

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// queueNS is the namespace of a box's queues: its tenant, else its project, else the box itself.
func (e *Engine) queueNS(s BoxSpec) string {
	if t := e.tenantOf(s); t != "" {
		return "t-" + shortHash(t)
	}
	if p := s.Labels[labelProjectName]; p != "" {
		return "p-" + shortHash(p)
	}
	return "b-" + shortHash(s.Name)
}

// httpRules: per tenant the host patterns a box may claim (WithTenantHTTPHosts; "*" = default rule).
type httpRules struct {
	hosts      map[string][]string
	tenantRate float64
	tenantBurs int
}

// WithTenantHTTPHosts restricts the hosts boxes of a tenant may claim (patterns as in HTTPSpec.Hosts, a
// rule "*.a.example" allows a.example's subdomains; key "*" = tenants without an own rule). With rules, every
// box with http must name hosts (no routes on hosts nobody claimed).
func WithTenantHTTPHosts(m map[string][]string) Option {
	return func(c *config) { c.httpRules.hosts = m }
}

// WithHTTPTenantRate limits the gateway's requests per tenant (all boxes of the tenant together).
func WithHTTPTenantRate(rate float64, burst int) Option {
	return func(c *config) { c.httpRules.tenantRate, c.httpRules.tenantBurs = rate, burst }
}

func patternCovers(rule, host string) bool {
	if rule == host {
		return true
	}
	if p, ok := strings.CutPrefix(rule, "*."); ok {
		h := strings.TrimPrefix(host, "*.")
		return strings.HasSuffix(h, "."+p)
	}
	return false
}

// checkClaims refuses hosts, routes and consumed queues another box holds, and hosts outside the tenant's
// rule. Under e.mu.
func (e *Engine) checkClaimsLocked(s BoxSpec) error {
	if h := s.HTTP; h != nil && len(e.cfg.httpRules.hosts) > 0 {
		t := e.tenantOf(s)
		rule, ok := e.cfg.httpRules.hosts[t]
		if !ok || t == "" {
			rule = e.cfg.httpRules.hosts["*"]
		}
		if len(h.Hosts) == 0 {
			return fmt.Errorf("%w: http needs hosts on this daemon (tenant %q may use %s)", ErrTriggerConflict, t, strings.Join(rule, ", "))
		}
		for _, host := range h.Hosts {
			if !slices.ContainsFunc(rule, func(r string) bool { return patternCovers(r, host) }) {
				return fmt.Errorf("%w: host %q is not allowed for tenant %q (allowed: %s)", ErrTriggerConflict, host, t, strings.Join(rule, ", "))
			}
		}
	}
	ns := e.queueNS(s)
	for name, o := range e.boxes {
		if name == s.Name {
			continue
		}
		if h, oh := s.HTTP, o.spec.HTTP; h != nil && oh != nil {
			for _, r := range h.Routes {
				for _, or := range oh.Routes {
					if r != or {
						continue
					}
					if len(h.Hosts) == 0 && len(oh.Hosts) == 0 {
						return fmt.Errorf("%w: route %s is served by box %s", ErrTriggerConflict, r, name)
					}
					for _, x := range h.Hosts {
						if slices.Contains(oh.Hosts, x) {
							return fmt.Errorf("%w: %s%s is served by box %s", ErrTriggerConflict, x, r, name)
						}
					}
				}
			}
			// a host of another tenant must not be shared at all
			if e.tenantOf(s) != e.tenantOf(o.spec) {
				for _, x := range h.Hosts {
					for _, y := range oh.Hosts {
						if x == y || hostMatches(x, y) || hostMatches(y, x) {
							return fmt.Errorf("%w: host %s belongs to box %s of another tenant", ErrTriggerConflict, x, name)
						}
					}
				}
			}
		}
		if s.Triggers != nil && s.Triggers.Queues != nil && o.spec.Triggers != nil && o.spec.Triggers.Queues != nil && e.queueNS(o.spec) == ns {
			for _, c := range s.Triggers.Queues.Consume {
				for _, oc := range o.spec.Triggers.Queues.Consume {
					if c.Queue == oc.Queue {
						return fmt.Errorf("%w: queue %s is consumed by box %s", ErrTriggerConflict, c.Queue, name)
					}
				}
			}
		}
	}
	return nil
}

// boxTrig is the trigger state of a box.
type boxTrig struct {
	lastActive  atomic.Int64 // UnixNano
	inflight    atomic.Int32 // requests, runs, batches in progress
	idleStopped atomic.Bool  // stopped by the idle timeout: triggers may start it again
	waking      sync.Mutex

	mu      sync.Mutex
	cron    []*cronJob
	batches map[string]*queueBatch // queue → batch in flight
	stats   TriggerStats
}

// TriggerStats counts what the triggers of a box did (BoxStatus.Triggers).
type TriggerStats struct {
	CronRuns       uint64 `json:"cronRuns,omitempty"`
	CronSkipped    uint64 `json:"cronSkipped,omitempty"` // previous run still in progress
	CronMissed     uint64 `json:"cronMissed,omitempty"`  // box not startable or not ready in time
	Wakes          uint64 `json:"wakes,omitempty"`
	IdleStops      uint64 `json:"idleStops,omitempty"`
	QueueDelivered uint64 `json:"queueDelivered,omitempty"`
	QueueAcked     uint64 `json:"queueAcked,omitempty"`
	QueueRetried   uint64 `json:"queueRetried,omitempty"`
	QueueDead      uint64 `json:"queueDead,omitempty"`
}

type cronJob struct {
	expr     string
	sched    *cronprov.Schedule
	next     time.Time
	due      time.Time // pending run (zero = none)
	runID    string    // run in progress
	deadline time.Time
}

func (b *Box) trigState() *boxTrig { return b.trig } // set by newBox, never nil

func (t *boxTrig) touch() { t.lastActive.Store(time.Now().UnixNano()) }

// wakeable: running already, never started, or stopped by the idle timeout (an explicit stop is respected).
func (b *Box) wakeable() bool {
	b.mu.Lock()
	st := b.state
	b.mu.Unlock()
	t := b.trigState()
	return st == BoxRunning || st == BoxStarting || st == BoxCreated || t.idleStopped.Load()
}

// wake starts a box for a trigger if needed and waits until it runs.
func (e *Engine) wake(ctx context.Context, b *Box) error {
	t := b.trigState()
	t.waking.Lock()
	defer t.waking.Unlock()
	b.mu.Lock()
	st := b.state
	b.mu.Unlock()
	if st == BoxRunning {
		return nil
	}
	if !b.wakeable() {
		return fmt.Errorf("box %s is %s (stopped by its owner, triggers do not start it)", b.spec.Name, st)
	}
	if st == BoxStarting || st == BoxStopping {
		deadline := time.Now().Add(wakeTimeout)
		for time.Now().Before(deadline) {
			b.mu.Lock()
			st = b.state
			b.mu.Unlock()
			if st == BoxRunning {
				return nil
			}
			if st != BoxStarting && st != BoxStopping {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.idleStopped.Store(false)
	t.touch()
	t.mu.Lock()
	t.stats.Wakes++
	t.mu.Unlock()
	sctx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	if err := b.Start(sctx); err != nil && !strings.Contains(err.Error(), "already running") {
		t.idleStopped.Store(true) // try again with the next trigger
		return err
	}
	return nil
}

// waitSubscribed waits until a script of the box subscribed to sdk:event (and serves the endpoint for
// serve:request). Returns the script name.
func (b *Box) waitSubscribed(ctx context.Context, sdkName, event string, d time.Duration) (string, bool) {
	deadline := time.Now().Add(d)
	for {
		b.mu.Lock()
		if b.state == BoxRunning {
			for _, name := range b.order {
				s := b.scripts[name]
				if s.run != nil && s.run.subs[sdkName+":"+event] && (s.state == ScriptRunning || s.state == ScriptReady) &&
					(sdkName != serveSDK || s.run.endpoints[""]) {
					b.mu.Unlock()
					return name, true
				}
			}
		}
		b.mu.Unlock()
		if time.Now().After(deadline) || ctx.Err() != nil {
			return "", false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// triggerLoop drives cron, queues and the idle timeout of all boxes with triggers.
func (e *Engine) triggerLoop(stop <-chan struct{}) {
	tk := time.NewTicker(triggerTick)
	defer tk.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tk.C:
		case <-e.queues.kick:
		}
		e.mu.Lock()
		list := make([]*Box, 0, len(e.boxes))
		for _, b := range e.boxes {
			if b.spec.hasTriggers() {
				list = append(list, b)
			}
		}
		e.mu.Unlock()
		now := time.Now()
		for _, b := range list {
			e.cronTick(b, now)
			e.queueTick(b, now)
			e.idleTick(b, now)
		}
	}
}

func (e *Engine) idleTick(b *Box, now time.Time) {
	idle := b.spec.idleTimeout()
	if idle <= 0 {
		return
	}
	t := b.trigState()
	b.mu.Lock()
	running := b.state == BoxRunning
	b.mu.Unlock()
	if !running {
		return
	}
	last := t.lastActive.Load()
	if last == 0 {
		t.touch()
		return
	}
	if t.inflight.Load() > 0 || now.Sub(time.Unix(0, last)) < idle {
		return
	}
	t.idleStopped.Store(true)
	t.mu.Lock()
	t.stats.IdleStops++
	t.mu.Unlock()
	t.lastActive.Store(0)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = b.Stop(ctx, 5*time.Second)
	}()
}

// cronTick: due schedules of a box. A run is delivered to one script once it is subscribed; a schedule whose
// previous run is still in progress is skipped (no overlap); runs that cannot be delivered within
// cronLateLimit are missed (never caught up later).
func (e *Engine) cronTick(b *Box, now time.Time) {
	if b.spec.Triggers == nil || len(b.spec.Triggers.Cron) == 0 {
		return
	}
	t := b.trigState()
	t.mu.Lock()
	if t.cron == nil {
		for _, c := range b.spec.Triggers.Cron {
			sc, err := cronprov.Parse(c)
			if err != nil {
				continue
			}
			t.cron = append(t.cron, &cronJob{expr: c, sched: sc, next: sc.Next(now)})
		}
	}
	var wake bool
	for _, j := range t.cron {
		if j.runID != "" && now.After(j.deadline) {
			e.triggerLog(b, "warn", fmt.Sprintf("cron %q: run %s did not finish within %s", j.expr, j.runID, cronRunTimeout))
			j.runID = ""
			t.inflight.Add(-1)
		}
		if !now.Before(j.next) {
			if j.runID != "" || !j.due.IsZero() {
				t.stats.CronSkipped++
				e.triggerLog(b, "warn", fmt.Sprintf("cron %q: run due at %s skipped, the previous one is still in progress", j.expr, j.next.UTC().Format(time.RFC3339)))
			} else {
				j.due = j.next
			}
			j.next = j.sched.Next(now)
		}
		if !j.due.IsZero() && now.Sub(j.due) > cronLateLimit {
			t.stats.CronMissed++
			e.triggerLog(b, "warn", fmt.Sprintf("cron %q: run due at %s missed (box not ready)", j.expr, j.due.UTC().Format(time.RFC3339)))
			j.due = time.Time{}
		}
		if !j.due.IsZero() {
			wake = true
		}
	}
	t.mu.Unlock()
	if !wake {
		return
	}
	b.mu.Lock()
	running := b.state == BoxRunning
	b.mu.Unlock()
	if !running {
		if b.wakeable() {
			go func() { _ = e.wake(context.Background(), b) }()
		}
		return
	}
	sid, ok := b.waitSubscribed(context.Background(), triggersSDK, "scheduled", 0)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, j := range t.cron {
		if j.due.IsZero() || j.runID != "" {
			continue
		}
		id := fmt.Sprintf("c%x", time.Now().UnixNano())
		n, err := b.Emit(triggersSDK, "scheduled", map[string]any{"id": id, "cron": j.expr, "scheduledTime": j.due.UnixMilli()}, sid)
		if err != nil || n == 0 {
			continue // queue full or not subscribed: next tick, until cronLateLimit
		}
		j.runID, j.deadline, j.due = id, now.Add(cronRunTimeout), time.Time{}
		t.stats.CronRuns++
		t.inflight.Add(1)
		t.touch()
	}
}

// triggerLog writes a line of the trigger machinery into the box's log.
func (e *Engine) triggerLog(b *Box, level, msg string) {
	e.emit(Event{At: time.Now(), Kind: EventTrigger, Box: b.spec.Name, Detail: level + ": " + msg})
}

// EventTrigger: something about a trigger (cron skipped/missed, queue message dead, idle stop).
const EventTrigger EventKind = "trigger"

// triggersProvider is the built-in SDK "triggers": done (a cron run ended), send (queue), ack (queue batch).
type triggersProvider struct{ e *Engine }

func (p triggersProvider) Open(_ context.Context, s sdk.Session) (sdk.Handler, error) {
	r := sdk.NewRouter(s)
	box := func(s sdk.Session) (*Box, error) {
		b, ok := p.e.Box(s.Box().Name)
		if !ok {
			return nil, sdk.Errorf(sdk.Unavailable, "box is gone")
		}
		return b, nil
	}
	sdk.Method(r, "done", func(_ context.Context, s sdk.Session, q struct {
		ID    string `json:"id"`
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}) (any, error) {
		b, err := box(s)
		if err != nil {
			return nil, err
		}
		t := b.trigState()
		t.mu.Lock()
		defer t.mu.Unlock()
		for _, j := range t.cron {
			if j.runID == q.ID && q.ID != "" {
				j.runID = ""
				t.inflight.Add(-1)
				t.touch()
				return map[string]any{}, nil
			}
		}
		return nil, sdk.Errorf(sdk.NotFound, "no cron run %q in progress", q.ID)
	})
	sdk.Method(r, "send", func(_ context.Context, s sdk.Session, q struct {
		Queue    string    `json:"queue"`
		Messages []queueIn `json:"messages"`
	}) (any, error) {
		b, err := box(s)
		if err != nil {
			return nil, err
		}
		return p.e.queueSend(b, q.Queue, q.Messages)
	})
	sdk.Method(r, "ack", func(_ context.Context, s sdk.Session, q queueAck) (any, error) {
		b, err := box(s)
		if err != nil {
			return nil, err
		}
		return p.e.queueAckBatch(b, q)
	})
	return r, nil
}

var _ = json.Marshal

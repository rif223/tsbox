package tsbox

import (
	"context"
	"fmt"
	"time"

	"github.com/rif223/tsbox/internal/driver"
	"github.com/rif223/tsbox/internal/proto"
)

// healthTick is the resolution of the health checks (probe due, answer late).
const healthTick = 250 * time.Millisecond

const maxHealthMsg = 512

// DefaultHealthCheck is the check of a script that registers a health() handler without a configured check.
var DefaultHealthCheck = HealthCheck{Interval: 30 * time.Second, Timeout: 5 * time.Second, Retries: 3, OnUnhealthy: HealthActionNone}

// normalizeHealth fills in the defaults of a configured check and validates it.
func normalizeHealth(h HealthCheck) (HealthCheck, error) {
	d := DefaultHealthCheck
	if h.Interval == 0 {
		h.Interval = d.Interval
	}
	if h.Timeout == 0 {
		h.Timeout = min(d.Timeout, h.Interval)
	}
	if h.Retries == 0 {
		h.Retries = d.Retries
	}
	if h.OnUnhealthy == "" {
		h.OnUnhealthy = d.OnUnhealthy
	}
	switch {
	case h.Interval < time.Second:
		return h, fmt.Errorf("health interval %s is below the minimum of 1s", h.Interval)
	case h.Timeout < 0 || h.Timeout > h.Interval:
		return h, fmt.Errorf("health timeout %s must be between 0 and the interval (%s)", h.Timeout, h.Interval)
	case h.Retries < 1 || h.Retries > 100:
		return h, fmt.Errorf("health retries %d outside 1 to 100", h.Retries)
	case h.StartPeriod < 0:
		return h, fmt.Errorf("negative health start period %s", h.StartPeriod)
	}
	switch h.OnUnhealthy {
	case HealthActionNone, HealthActionRestart:
	default:
		return h, fmt.Errorf("health onUnhealthy %q unknown (none, restart)", h.OnUnhealthy)
	}
	return h, nil
}

// healthRun is the health state of one script run (reset at every start).
type healthRun struct {
	on        bool
	cfg       HealthCheck
	state     HealthState
	streak    int
	lastCheck time.Time
	lastErr   string
	probeID   uint64            // open probe, 0 = none
	sentAt    time.Time         // of the open probe
	nextAt    time.Time         // next probe
	killing   bool              // the script is being ended because it is unhealthy
	warnedNo  bool              // "no handler" was logged in this run
	waiters   []chan healthDone // CheckHealth calls waiting for the open probe
}

// healthDone is the outcome of one check for CheckHealth.
type healthDone struct {
	result, msg string
	took        time.Duration
	status      *HealthStatus
}

// HealthCheckResult is the outcome of a check triggered by Box.CheckHealth for one script.
type HealthCheckResult struct {
	Script string `json:"script"`
	// Result: ok, fail, none (the script has no health() handler) or not_running.
	Result  string        `json:"result"`
	Message string        `json:"message,omitempty"` // reason of fail, none or not_running
	TookMs  int64         `json:"tookMs,omitempty"`  // time until the answer
	Health  *HealthStatus `json:"health,omitempty"`  // status after the check
}

// resetHealthLocked starts the health state of a new run: checked from the start if a check is configured.
func (s *script) resetHealthLocked(now time.Time) {
	s.health = healthRun{}
	if s.spec.Health != nil {
		s.enableHealthLocked(*s.spec.Health, now)
	}
}

func (s *script) enableHealthLocked(cfg HealthCheck, now time.Time) {
	s.health.on, s.health.cfg, s.health.state = true, cfg, HealthStarting
	s.health.nextAt = now.Add(cfg.Interval)
}

func (s *script) healthStatusLocked() *HealthStatus {
	h := &s.health
	if !h.on {
		return nil
	}
	switch s.state {
	case ScriptStarting, ScriptRunning, ScriptReady:
	default:
		return nil
	}
	return &HealthStatus{State: h.state, FailingStreak: h.streak, LastCheck: h.lastCheck, LastError: h.lastErr}
}

// healthFrameLocked handles a health frame of the script: a registration (ID 0) or the answer to a probe.
func (b *Box) healthFrameLocked(s *script, f *proto.Frame) {
	h := &s.health
	if f.ID == 0 {
		if !h.on {
			s.enableHealthLocked(DefaultHealthCheck, time.Now())
		}
		return
	}
	if h.probeID == 0 || f.ID != h.probeID {
		return // late answer to a probe that already timed out
	}
	var r proto.Health
	if proto.Payload(f, &r) != nil {
		r = proto.Health{Status: "fail", Msg: "invalid answer to the health check"}
	}
	switch r.Status {
	case "ok":
		b.healthResultLocked(s, HealthHealthy, "")
	case "none":
		b.healthResultLocked(s, HealthNone, "")
	default:
		msg := r.Msg
		if msg == "" {
			msg = "health check failed"
		}
		b.healthResultLocked(s, HealthUnhealthy, trunc(msg, maxHealthMsg))
	}
}

// healthResultLocked records the result of one check: healthy, none (no handler) or unhealthy (failed).
func (b *Box) healthResultLocked(s *script, res HealthState, msg string) {
	h := &s.health
	now := time.Now()
	var took time.Duration
	if !h.sentAt.IsZero() {
		took = now.Sub(h.sentAt)
	}
	h.probeID, h.sentAt, h.lastCheck, h.nextAt = 0, time.Time{}, now, now.Add(h.cfg.Interval)
	defer func() {
		if len(h.waiters) == 0 {
			return
		}
		d := healthDone{result: map[HealthState]string{HealthHealthy: "ok", HealthNone: "none"}[res], msg: msg, took: took,
			status: s.healthStatusLocked()}
		if d.result == "" {
			d.result = "fail"
		}
		if res == HealthNone {
			d.msg = "the script registers no health() handler"
		}
		for _, w := range h.waiters {
			w <- d // buffered (1)
		}
		h.waiters = nil
	}()
	switch res {
	case HealthNone:
		h.state, h.streak, h.lastErr = HealthNone, 0, ""
		if !h.warnedNo {
			h.warnedNo = true
			b.logLocked(s, "warn", "tsbox: a health check is configured, but the script registers no health() handler (@tsbox/core)")
		}
	case HealthHealthy:
		if h.state == HealthUnhealthy {
			b.e.emit(Event{At: now, Kind: EventScriptHealthy, Box: b.spec.Name, Script: s.spec.Name})
		}
		h.state, h.streak, h.lastErr = HealthHealthy, 0, ""
	default:
		h.lastErr = msg
		if h.state == HealthStarting && now.Before(s.started.Add(h.cfg.StartPeriod)) {
			return // start period: failures do not count yet
		}
		h.streak++
		if h.streak < h.cfg.Retries || h.state == HealthUnhealthy {
			return
		}
		h.state = HealthUnhealthy
		b.e.emit(Event{At: now, Kind: EventScriptUnhealthy, Box: b.spec.Name, Script: s.spec.Name, Detail: msg})
		if h.cfg.OnUnhealthy == HealthActionRestart && !h.killing {
			h.killing = true
			b.logLocked(s, "warn", fmt.Sprintf("tsbox: unhealthy after %d failed checks (%s), ending the script", h.streak, msg))
			b.sendLocked(&proto.Frame{T: proto.TStop, SID: s.spec.Name})
		}
	}
}

// healthLoop sends due probes and fails probes without an answer, for every script of the box.
func (b *Box) healthLoop(drv driver.Box, gen int) {
	t := time.NewTicker(healthTick)
	defer t.Stop()
	for {
		select {
		case <-drv.Done():
			return
		case <-t.C:
		}
		b.mu.Lock()
		if b.gen != gen || b.out == nil {
			b.mu.Unlock()
			return
		}
		now := time.Now()
		for _, name := range b.order {
			s := b.scripts[name]
			h := &s.health
			if !h.on || h.killing || (s.state != ScriptRunning && s.state != ScriptReady) {
				continue
			}
			switch {
			case h.probeID != 0:
				if now.Sub(h.sentAt) > h.cfg.Timeout {
					b.healthResultLocked(s, HealthUnhealthy, "no answer within "+shortDuration(h.cfg.Timeout))
				}
			case !now.Before(h.nextAt):
				b.sendProbeLocked(s, now)
			}
		}
		b.mu.Unlock()
	}
}

func (b *Box) sendProbeLocked(s *script, now time.Time) {
	b.healthSeq++
	s.health.probeID, s.health.sentAt = b.healthSeq, now
	b.sendLocked(&proto.Frame{T: proto.THealthProbe, SID: s.spec.Name, ID: s.health.probeID})
}

// CheckHealth runs a health check now, for one script or for all ("") of a running box, and waits for the
// answers (at most the check's timeout each). It is a regular check: its result counts towards the
// script's health like a scheduled one, and the next scheduled check follows one interval later. A probe
// that is already open is awaited instead of sending a second one. Scripts that do not run or have no
// health() handler (and no configured check) are reported without a check.
func (b *Box) CheckHealth(ctx context.Context, script string) ([]HealthCheckResult, error) {
	type wait struct {
		i    int
		ch   chan healthDone
		done <-chan struct{}
	}
	b.mu.Lock()
	if script != "" {
		if _, ok := b.scripts[script]; !ok {
			b.mu.Unlock()
			return nil, fmt.Errorf("box %q has no script %q", b.spec.Name, script)
		}
	}
	if b.state != BoxRunning || b.out == nil {
		b.mu.Unlock()
		return nil, ErrNotRunning
	}
	var out []HealthCheckResult
	var waits []wait
	now := time.Now()
	for _, name := range b.order {
		if script != "" && name != script {
			continue
		}
		s := b.scripts[name]
		h := &s.health
		r := HealthCheckResult{Script: name}
		switch {
		case (s.state != ScriptRunning && s.state != ScriptReady) || s.run == nil:
			r.Result, r.Message = "not_running", "script is "+string(s.state)
		case !h.on:
			r.Result, r.Message = "none", "the script registers no health() handler"
		case h.killing:
			r.Result, r.Message, r.Health = "fail", "being ended because it is unhealthy", s.healthStatusLocked()
		default:
			ch := make(chan healthDone, 1)
			h.waiters = append(h.waiters, ch)
			if h.probeID == 0 {
				b.sendProbeLocked(s, now)
			}
			waits = append(waits, wait{len(out), ch, s.run.ctx.Done()})
		}
		out = append(out, r)
	}
	b.mu.Unlock()
	for _, w := range waits {
		r := &out[w.i]
		select {
		case d := <-w.ch:
			r.Result, r.Message, r.TookMs, r.Health = d.result, d.msg, d.took.Milliseconds(), d.status
		case <-w.done:
			r.Result, r.Message = "not_running", "the script ended during the check"
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return out, nil
}

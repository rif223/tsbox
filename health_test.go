package tsbox

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNormalizeHealth(t *testing.T) {
	h, err := normalizeHealth(HealthCheck{})
	if err != nil || h != DefaultHealthCheck {
		t.Fatalf("defaults: %+v %v", h, err)
	}
	h, err = normalizeHealth(HealthCheck{Interval: 2 * time.Second})
	if err != nil || h.Timeout != 2*time.Second {
		t.Fatalf("timeout capped at the interval: %+v %v", h, err)
	}
	for _, bad := range []HealthCheck{
		{Interval: 500 * time.Millisecond},
		{Interval: time.Second, Timeout: 2 * time.Second},
		{Timeout: -time.Second},
		{Retries: -1},
		{Retries: 101},
		{StartPeriod: -time.Second},
		{OnUnhealthy: "explode"},
	} {
		if _, err := normalizeHealth(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	spec := BoxSpec{Name: "x", Driver: "dev", Scripts: []ScriptSpec{{Name: "main", Entry: "a.ts", Health: &HealthCheck{Retries: 200}}}}
	if err := spec.Validate(); err == nil || !strings.Contains(err.Error(), `script "main": health retries`) {
		t.Fatalf("Validate: %v", err)
	}
}

func healthBox(t *testing.T, h *HealthCheck, params string) BoxSpec {
	return one(t, "scripts/health.ts", func(s *BoxSpec) {
		s.Scripts[0].Health = h
		s.Scripts[0].Params = json.RawMessage(params)
	})
}

func startBox(t *testing.T, e *Engine, spec BoxSpec) *Box {
	t.Helper()
	b, err := e.Run(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Stop(context.Background(), time.Second) })
	return b
}

func healthOf(b *Box) HealthStatus {
	if h := b.Status().Scripts[0].Health; h != nil {
		return *h
	}
	return HealthStatus{}
}

func TestHealthUnhealthyAndRecover(t *testing.T) {
	e, rec := newEngine(t)
	b := startBox(t, e, healthBox(t, &HealthCheck{Interval: time.Second, Retries: 2}, `{"okFirst":1,"failFor":2}`))
	if h := healthOf(b); h.State != HealthStarting {
		t.Fatalf("before the first check: %+v", h)
	}
	waitFor(t, "healthy", func() bool { return healthOf(b).State == HealthHealthy })
	waitFor(t, "unhealthy", func() bool { return len(rec.find(EventScriptUnhealthy)) > 0 })
	if ev := rec.find(EventScriptUnhealthy)[0]; ev.Detail != "queue full" || ev.Script != "main" {
		t.Fatalf("event %+v", ev)
	}
	if h := healthOf(b); h.State != HealthUnhealthy || h.FailingStreak != 2 || h.LastError != "queue full" {
		t.Fatalf("unhealthy status %+v", h)
	}
	waitFor(t, "healthy again", func() bool { return len(rec.find(EventScriptHealthy)) > 0 })
	if h := healthOf(b); h.State != HealthHealthy || h.FailingStreak != 0 || h.LastError != "" {
		t.Fatalf("recovered status %+v", h)
	}
	if st := b.Status().Scripts[0].State; st != ScriptReady {
		t.Fatalf("onUnhealthy none must not end the script: %s", st)
	}
}

func TestHealthTimeoutRestarts(t *testing.T) {
	e, rec := newEngine(t)
	spec := healthBox(t, &HealthCheck{Interval: time.Second, Timeout: 300 * time.Millisecond, Retries: 1,
		OnUnhealthy: HealthActionRestart}, `{"mode":"hang"}`)
	spec.Restart = RestartPolicy{Mode: RestartOnFailure}
	b := startBox(t, e, spec)
	waitFor(t, "restart", func() bool { return len(rec.find(EventRestartPlanned)) > 0 })
	ex := b.Status().Scripts[0].LastExit
	if ex == nil || ex.Reason != ReasonUnhealthy || ex.Detail != "no answer within 300ms" {
		t.Fatalf("exit %+v", ex)
	}
	if !ex.Reason.Failure() {
		t.Fatal("unhealthy must count as a failure")
	}
	waitFor(t, "running again", func() bool {
		s := b.Status().Scripts[0]
		return s.Restarts == 1 && s.State == ScriptReady && s.Health != nil && s.Health.State == HealthStarting
	})
}

func TestHealthReasons(t *testing.T) {
	for mode, want := range map[string]string{"false": "health() returned false", "throw": "Error: db down"} {
		t.Run(mode, func(t *testing.T) {
			e, rec := newEngine(t)
			startBox(t, e, healthBox(t, &HealthCheck{Interval: time.Second, Retries: 1}, `{"mode":"`+mode+`"}`))
			waitFor(t, "unhealthy", func() bool { return len(rec.find(EventScriptUnhealthy)) > 0 })
			if got := rec.find(EventScriptUnhealthy)[0].Detail; got != want {
				t.Fatalf("detail %q, want %q", got, want)
			}
		})
	}
}

func TestHealthStartPeriod(t *testing.T) {
	e, rec := newEngine(t)
	b := startBox(t, e, healthBox(t, &HealthCheck{Interval: time.Second, Retries: 1, StartPeriod: time.Minute}, `{}`))
	waitFor(t, "a failed check", func() bool { return healthOf(b).LastError == "queue full" })
	time.Sleep(1500 * time.Millisecond)
	if h := healthOf(b); h.State != HealthStarting || h.FailingStreak != 0 || rec.has(EventScriptUnhealthy) {
		t.Fatalf("failures in the start period counted: %+v", h)
	}
}

func TestHealthHandlerWithoutConfig(t *testing.T) {
	e, _ := newEngine(t)
	b := startBox(t, e, healthBox(t, nil, `{}`))
	waitFor(t, "registration", func() bool { return b.Status().Scripts[0].Health != nil })
	if h := healthOf(b); h.State != HealthStarting {
		t.Fatalf("%+v", h)
	}
}

func TestHealthConfiguredWithoutHandler(t *testing.T) {
	e, rec := newEngine(t)
	b := startBox(t, e, healthBox(t, &HealthCheck{Interval: time.Second, Retries: 1}, `{"mode":"nohandler"}`))
	waitFor(t, "none", func() bool { return healthOf(b).State == HealthNone })
	expectLogs(t, rec, "registers no health() handler")
	if rec.has(EventScriptUnhealthy) {
		t.Fatal("a script without a handler must not be unhealthy")
	}
	// Without a configured check and without a handler nothing is checked.
	b2 := startBox(t, e, healthBox(t, nil, `{"mode":"nohandler"}`))
	waitFor(t, "ready", func() bool { return b2.Status().Scripts[0].State == ScriptReady })
	time.Sleep(300 * time.Millisecond)
	if h := b2.Status().Scripts[0].Health; h != nil {
		t.Fatalf("unexpected health %+v", h)
	}
}

func TestCheckHealthNow(t *testing.T) {
	e, _ := newEngine(t)
	ctx := context.Background()
	// The scheduled checks (every 30 s) do not run during the test: only CheckHealth checks.
	b := startBox(t, e, healthBox(t, &HealthCheck{Interval: 30 * time.Second}, `{"okFirst":1}`))
	waitFor(t, "ready", func() bool { return b.Status().Scripts[0].State == ScriptReady })
	res, err := b.CheckHealth(ctx, "")
	if err != nil || len(res) != 1 || res[0].Result != "ok" || res[0].Health == nil || res[0].Health.State != HealthHealthy {
		t.Fatalf("first check: %+v %v", res, err)
	}
	res, err = b.CheckHealth(ctx, "main")
	if err != nil || res[0].Result != "fail" || res[0].Message != "queue full" ||
		res[0].Health.State != HealthHealthy || res[0].Health.FailingStreak != 1 {
		t.Fatalf("second check counts like a scheduled one: %+v %v", res, err)
	}
	if _, err := b.CheckHealth(ctx, "ghost"); err == nil {
		t.Fatal("unknown script accepted")
	}
	_ = b.Stop(ctx, time.Second)
	if _, err := b.CheckHealth(ctx, ""); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("stopped box: %v", err)
	}
}

func TestCheckHealthTimeoutAndNoHandler(t *testing.T) {
	e, _ := newEngine(t)
	ctx := context.Background()
	b := startBox(t, e, healthBox(t, &HealthCheck{Interval: 30 * time.Second, Timeout: 300 * time.Millisecond}, `{"mode":"hang"}`))
	waitFor(t, "ready", func() bool { return b.Status().Scripts[0].State == ScriptReady })
	waitFor(t, "registration", func() bool { return b.Status().Scripts[0].Health != nil })
	res, err := b.CheckHealth(ctx, "")
	if err != nil || res[0].Result != "fail" || res[0].Message != "no answer within 300ms" || res[0].TookMs < 300 {
		t.Fatalf("hanging handler: %+v %v", res, err)
	}

	b2 := startBox(t, e, healthBox(t, nil, `{"mode":"nohandler"}`))
	waitFor(t, "ready", func() bool { return b2.Status().Scripts[0].State == ScriptReady })
	res, err = b2.CheckHealth(ctx, "")
	if err != nil || res[0].Result != "none" || res[0].Health != nil {
		t.Fatalf("without handler: %+v %v", res, err)
	}
}

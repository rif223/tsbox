package tsbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testDomain = "boxes.test"

func serveBox(t *testing.T, grants map[string][]string, cfg map[string]string, scripts ...string) BoxSpec {
	spec := sdkBox(t, "sdk/serve.ts", SDKUse{Name: "serve", Grants: grants, Config: cfg})
	if len(scripts) > 0 {
		spec.Scripts[0].Name = scripts[0]
		for _, name := range scripts[1:] {
			spec.Scripts = append(spec.Scripts, ScriptSpec{Name: name, Entry: spec.Scripts[0].Entry})
		}
	}
	return spec
}

func startServe(t *testing.T, e *Engine, spec BoxSpec) *Box {
	t.Helper()
	b := startBox(t, e, spec)
	waitFor(t, "ready", func() bool {
		for _, s := range b.Status().Scripts {
			if s.State != ScriptReady {
				return false
			}
		}
		return true
	})
	return b
}

type hit struct {
	code int
	body string
	h    http.Header
}

func do(t *testing.T, h http.Handler, method, host, path, body string, hdr map[string]string) hit {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "http://"+host+path, r)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return hit{w.Code, w.Body.String(), w.Header()}
}

func TestServeHostRoute(t *testing.T) {
	e, _ := newEngine(t)
	h := e.HTTPHandler(ServeOptions{Domain: testDomain})
	label := boxFor(t)
	b := startServe(t, e, serveBox(t, map[string][]string{"host": {label}}, nil))
	host := label + "." + testDomain

	r := do(t, h, "GET", host, "/info?x=1", "", map[string]string{"X-Forwarded-For": "6.6.6.6", "X-Forwarded-Host": "evil"})
	var info map[string]string
	if r.code != 200 || json.Unmarshal([]byte(r.body), &info) != nil {
		t.Fatalf("info: %d %q", r.code, r.body)
	}
	if info["method"] != "GET" || info["script"] != "main" || info["url"] != "http://"+host+"/info?x=1" ||
		info["remote"] != "192.0.2.1" || info["fwdFor"] != "192.0.2.1" || info["fwdHost"] != host {
		t.Fatalf("info %+v", info)
	}
	if r.h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %v", r.h)
	}

	r = do(t, h, "POST", host, "/echo", "hello box", map[string]string{"X-In": "42"})
	if r.code != 201 || r.body != "hello box" || r.h.Get("X-Echo") != "42" {
		t.Fatalf("echo: %d %q %v", r.code, r.body, r.h)
	}
	if r.h.Get("Set-Cookie") != "a=1" || r.h.Get("Connection") != "" || r.h.Get("Content-Security-Policy") != "" {
		t.Fatalf("host mode keeps cookies and drops hop-by-hop headers: %v", r.h)
	}

	if r := do(t, h, "GET", host, "/throw", "", nil); r.code != 500 {
		t.Fatalf("throw: %d %q", r.code, r.body)
	}
	if r := do(t, h, "GET", host, "/big", "", nil); r.code != 500 || !strings.Contains(r.body, "too large") {
		t.Fatalf("big: %d %q", r.code, r.body[:min(len(r.body), 80)])
	}
	if r := do(t, h, "GET", "other."+testDomain, "/info", "", nil); r.code != 404 {
		t.Fatalf("unknown host: %d", r.code)
	}
	if r := do(t, h, "GET", host, "/x", "", map[string]string{"Upgrade": "websocket", "Connection": "Upgrade"}); r.code != 501 {
		t.Fatalf("upgrade: %d", r.code)
	}

	// The route belongs to this box: a second box with it is refused.
	_, err := e.Run(context.Background(), serveBox(t, map[string][]string{"host": {label}}, nil))
	if !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("conflict: %v", err)
	}

	_ = b.Stop(context.Background(), time.Second)
	if r := do(t, h, "GET", host, "/info", "", nil); r.code != 503 {
		t.Fatalf("stopped box: %d", r.code)
	}
	var counted bool
	for _, c := range e.ServeCounts() {
		counted = counted || (c.Box == b.Spec().Name && c.Code == 201 && c.Count == 1)
	}
	if !counted {
		t.Fatalf("counters %+v", e.ServeCounts())
	}
}

func TestServePathRouteAndLimits(t *testing.T) {
	e, _ := newEngine(t)
	h := e.HTTPHandler(ServeOptions{})
	name := boxFor(t)
	prefix := "/hooks/" + name
	startServe(t, e, serveBox(t, map[string][]string{"path": {prefix}},
		map[string]string{"maxBody": "1Ki", "timeout": "1s", "rate": "1/s", "burst": "3"}))

	r := do(t, h, "POST", "any.host", prefix+"/echo", "hi", nil)
	if r.code != 201 || r.body != "hi" || r.h.Get("Set-Cookie") != "" || r.h.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("path mode: %d %q %v", r.code, r.body, r.h)
	}
	if r := do(t, h, "GET", "any.host", prefix+"x/echo", "", nil); r.code != 404 {
		t.Fatalf("prefix without slash matched: %d", r.code)
	}
	if r := do(t, h, "POST", "any.host", prefix+"/echo", strings.Repeat("a", 2000), nil); r.code != 413 {
		t.Fatalf("large body: %d", r.code)
	}
	if r := do(t, h, "GET", "any.host", prefix+"/slow", "", nil); r.code != 504 {
		t.Fatalf("slow: %d %q", r.code, r.body)
	}
	limited := false
	for i := 0; i < 10 && !limited; i++ {
		limited = do(t, h, "GET", "any.host", prefix+"/info", "", nil).code == 429
	}
	if !limited {
		t.Fatal("no 429 after the burst")
	}
	// Overlapping paths belong to one box only.
	if _, err := e.Run(context.Background(), serveBox(t, map[string][]string{"path": {prefix + "/sub"}}, nil)); !errors.Is(err, ErrRouteConflict) {
		t.Fatalf("overlap: %v", err)
	}
}

func TestServeTokenAndRoundRobin(t *testing.T) {
	e, _ := newEngine(t)
	h := e.HTTPHandler(ServeOptions{Domain: testDomain})
	label := boxFor(t)
	spec := serveBox(t, map[string][]string{"host": {label}}, map[string]string{"token": "env:SERVE_TOKEN"}, "a", "b")
	spec.SDKs[0].Env = map[string]string{"SERVE_TOKEN": "s3cret"}
	startServe(t, e, spec)
	host := label + "." + testDomain
	if r := do(t, h, "GET", host, "/info", "", nil); r.code != 401 || r.h.Get("WWW-Authenticate") == "" {
		t.Fatalf("without token: %d", r.code)
	}
	if r := do(t, h, "GET", host, "/info", "", map[string]string{"Authorization": "Bearer wrong"}); r.code != 401 {
		t.Fatalf("wrong token: %d", r.code)
	}
	seen := map[string]int{}
	for i := 0; i < 4; i++ {
		r := do(t, h, "GET", host, "/info", "", map[string]string{"Authorization": "Bearer s3cret"})
		var info map[string]string
		if r.code != 200 || json.Unmarshal([]byte(r.body), &info) != nil {
			t.Fatalf("with token: %d %q", r.code, r.body)
		}
		seen[info["script"]]++
	}
	if seen["a"] != 2 || seen["b"] != 2 {
		t.Fatalf("round robin: %v", seen)
	}
}

func TestServeGrants(t *testing.T) {
	p := serveProvider{}
	cfg := map[string]string{"timeout": "30s", "maxBody": "512Ki", "rate": "50/s", "burst": "100", "concurrency": "16"}
	for _, bad := range []map[string][]string{
		{},
		{"host": {"a"}, "path": {"/a"}},
		{"host": {"Bad_Label"}},
		{"path": {"relative"}},
		{"path": {"/a/"}},
		{"path": {"/a/../b"}},
	} {
		if err := p.ValidateGrants(bad, cfg); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if err := p.ValidateGrants(map[string][]string{"path": {"/hooks/bot.v2"}}, cfg); err != nil {
		t.Error(err)
	}
	bad := map[string]string{"timeout": "10m", "maxBody": "512Ki", "rate": "50/s", "burst": "100", "concurrency": "16"}
	if err := p.ValidateGrants(map[string][]string{"host": {"a"}}, bad); err == nil {
		t.Error("timeout above 5m accepted")
	}
}

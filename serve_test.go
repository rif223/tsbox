package tsbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// serveBox is an exposed box with testdata/sdk/serve.ts (exposing it activates @tsbox/serve).
func serveBox(t *testing.T, cfg map[string]string, scripts ...string) BoxSpec {
	spec := sdkBox(t, "sdk/serve.ts")
	spec.Expose = true
	if cfg != nil {
		spec.SDKs = []SDKUse{{Name: "serve", Config: cfg}}
	}
	if len(scripts) > 0 {
		spec.Scripts[0].Name = scripts[0]
		for _, name := range scripts[1:] {
			spec.Scripts = append(spec.Scripts, ScriptSpec{Name: name, Entry: spec.Scripts[0].Entry})
		}
	}
	return spec
}

// startServe starts the box and waits until all its scripts serve both endpoints.
func startServe(t *testing.T, e *Engine, spec BoxSpec) *Box {
	t.Helper()
	b := startBox(t, e, spec)
	waitFor(t, "endpoints", func() bool {
		st := b.Status()
		for _, s := range st.Scripts {
			if s.State != ScriptReady {
				return false
			}
		}
		return len(st.Endpoints) == 2
	})
	return b
}

type hit struct {
	code int
	body string
	h    http.Header
}

func do(t *testing.T, method, url, body string, hdr map[string]string) hit {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, r)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := noFollow.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return hit{res.StatusCode, string(b), res.Header}
}

var noFollow = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func TestGateway(t *testing.T) {
	e, _ := newEngine(t)
	b := startServe(t, e, serveBox(t, nil))
	name := b.Spec().Name
	gw := httptest.NewServer(e.GatewayHandler())
	defer gw.Close()
	host := strings.TrimPrefix(gw.URL, "http://")
	base := gw.URL + "/" + name

	if st := b.Status(); !st.Expose || strings.Join(st.Endpoints, ",") != ",admin" {
		t.Fatalf("status %+v %q", st.Expose, st.Endpoints)
	}
	if rs := e.Routes(); len(rs) != 1 || rs[0].Box != name || rs[0].Path != "/"+name+"/" || !rs[0].Running || len(rs[0].Endpoints) != 2 {
		t.Fatalf("routes %+v", rs)
	}

	// The default endpoint gets the path without the prefix; the client address cannot be faked.
	r := do(t, "GET", base+"/info?x=1", "", map[string]string{"X-Forwarded-For": "6.6.6.6", "X-Forwarded-Prefix": "/evil", "X-Forwarded-Host": "evil"})
	var info map[string]any
	if r.code != 200 || json.Unmarshal([]byte(r.body), &info) != nil {
		t.Fatalf("info: %d %q", r.code, r.body)
	}
	if info["url"] != "http://"+host+"/info?x=1" || info["remote"] != "127.0.0.1" || info["fwdFor"] != "127.0.0.1" ||
		info["fwdHost"] != host || info["prefix"] != "/"+name || info["endpoint"] != "" || info["script"] != "main" {
		t.Fatalf("info %+v", info)
	}
	if r.h.Get("Content-Security-Policy") != "sandbox" || r.h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %v", r.h)
	}
	// A named endpoint.
	r = do(t, "GET", base+"/admin/users", "", nil)
	if r.code != 200 || json.Unmarshal([]byte(r.body), &info) != nil || info["endpoint"] != "admin" ||
		info["prefix"] != "/"+name+"/admin" || info["path"] != "/users" {
		t.Fatalf("admin: %d %q", r.code, r.body)
	}
	if r := do(t, "GET", base+"/admin", "", nil); r.code != 301 || r.h.Get("Location") != "/"+name+"/admin/" {
		t.Fatalf("admin without slash: %d %v", r.code, r.h)
	}
	// Shared origin: no cookies, hop-by-hop headers dropped; redirects keep the prefix.
	r = do(t, "POST", base+"/echo", "hello box", map[string]string{"X-In": "42"})
	if r.code != 201 || r.body != "hello box" || r.h.Get("X-Echo") != "42" || r.h.Get("Set-Cookie") != "" || r.h.Get("Connection") != "" {
		t.Fatalf("echo: %d %q %v", r.code, r.body, r.h)
	}
	if r := do(t, "GET", base+"/redir", "", nil); r.code != 302 || r.h.Get("Location") != "/"+name+"/info" {
		t.Fatalf("redirect: %d %v", r.code, r.h)
	}
	if r := do(t, "GET", base, "", nil); r.code != 301 || r.h.Get("Location") != "/"+name+"/" {
		t.Fatalf("box without slash: %d %v", r.code, r.h)
	}
	if r := do(t, "GET", base+"/throw", "", nil); r.code != 500 {
		t.Fatalf("throw: %d", r.code)
	}
	if r := do(t, "GET", base+"/big", "", nil); r.code != 500 || !strings.Contains(r.body, "too large") {
		t.Fatalf("big: %d", r.code)
	}
	if r := do(t, "GET", base+"/x", "", map[string]string{"Upgrade": "websocket", "Connection": "Upgrade"}); r.code != 501 {
		t.Fatalf("upgrade: %d", r.code)
	}
	for _, p := range []string{"/", "/nobox/info", "/Bad_Name/x"} {
		if r := do(t, "GET", gw.URL+p, "", nil); r.code != 404 {
			t.Errorf("%s: %d", p, r.code)
		}
	}

	// A box that is not exposed is not reachable, even with @tsbox/serve.
	hidden := sdkBox(t, "sdk/serve.ts", SDKUse{Name: "serve"})
	hb := startBox(t, e, hidden)
	waitFor(t, "hidden ready", func() bool { return hb.Status().Scripts[0].State == ScriptReady })
	if r := do(t, "GET", gw.URL+"/"+hb.Spec().Name+"/info", "", nil); r.code != 404 {
		t.Fatalf("not exposed: %d", r.code)
	}

	// A stopped box answers 503.
	_ = b.Stop(context.Background(), time.Second)
	if r := do(t, "GET", base+"/info", "", nil); r.code != 503 {
		t.Fatalf("stopped: %d", r.code)
	}
	counted := false
	for _, c := range e.GatewayCounts() {
		counted = counted || (c.Box == name && c.Code == 201)
	}
	if !counted {
		t.Fatalf("counters %+v", e.GatewayCounts())
	}
}

func TestServeLimits(t *testing.T) {
	e, _ := newEngine(t)
	b := startServe(t, e, serveBox(t, map[string]string{"maxBody": "1Ki", "timeout": "1s", "rate": "1/s", "burst": "3"}))
	gw := httptest.NewServer(e.GatewayHandler())
	defer gw.Close()
	base := gw.URL + "/" + b.Spec().Name
	if r := do(t, "POST", base+"/echo", strings.Repeat("a", 2000), nil); r.code != 413 {
		t.Fatalf("large body: %d", r.code)
	}
	if r := do(t, "GET", base+"/slow", "", nil); r.code != 504 {
		t.Fatalf("slow: %d %q", r.code, r.body)
	}
	limited := false
	for i := 0; i < 10 && !limited; i++ {
		limited = do(t, "GET", base+"/info", "", nil).code == 429
	}
	if !limited {
		t.Fatal("no 429 after the burst")
	}
}

func TestServeTokenAndRoundRobin(t *testing.T) {
	e, _ := newEngine(t)
	spec := serveBox(t, map[string]string{"token": "env:SERVE_TOKEN"}, "a", "b")
	spec.SDKs[0].Env = map[string]string{"SERVE_TOKEN": "s3cret"}
	b := startServe(t, e, spec)
	gw := httptest.NewServer(e.GatewayHandler())
	defer gw.Close()
	url := gw.URL + "/" + b.Spec().Name + "/info"
	if r := do(t, "GET", url, "", nil); r.code != 401 || r.h.Get("WWW-Authenticate") == "" {
		t.Fatalf("without token: %d", r.code)
	}
	if r := do(t, "GET", url, "", map[string]string{"Authorization": "Bearer wrong"}); r.code != 401 {
		t.Fatalf("wrong token: %d", r.code)
	}
	seen := map[string]int{}
	for i := 0; i < 4; i++ {
		r := do(t, "GET", url, "", map[string]string{"Authorization": "Bearer s3cret", "Cookie": "session=abc"})
		var info map[string]any
		if r.code != 200 || json.Unmarshal([]byte(r.body), &info) != nil {
			t.Fatalf("with token: %d %q", r.code, r.body)
		}
		// The box must learn neither the gateway token nor the browser's cookies.
		if info["authorization"] != nil || info["cookie"] != nil {
			t.Fatalf("forwarded to the box: authorization=%v cookie=%v", info["authorization"], info["cookie"])
		}
		seen[info["script"].(string)]++
	}
	if seen["a"] != 2 || seen["b"] != 2 {
		t.Fatalf("round robin: %v", seen)
	}
}

func TestExposeActivatesServe(t *testing.T) {
	spec := BoxSpec{Name: "x", Driver: "dev", Expose: true, Scripts: []ScriptSpec{{Name: "main", Entry: "a.ts"}}}
	n, err := normalize(spec)
	if err != nil || len(n.SDKs) != 1 || n.SDKs[0].Name != "serve" {
		t.Fatalf("%+v %v", n.SDKs, err)
	}
}

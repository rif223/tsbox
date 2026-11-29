package tsbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rif223/tsbox/sdk"
)

// freePort returns a TCP port that was free a moment ago.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// serveBox is a box with testdata/sdk/serve.ts that publishes port:serve (the SDK comes with the port).
func serveBox(t *testing.T, port int, cfg map[string]string, scripts ...string) BoxSpec {
	spec := sdkBox(t, "sdk/serve.ts")
	spec.Ports = []PortSpec{{Host: port, SDK: "serve"}}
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
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return hit{res.StatusCode, string(b), res.Header}
}

func TestServePort(t *testing.T) {
	port := freePort(t)
	e, _ := newEngine(t, WithPorts("127.0.0.1", port, port))
	b := startServe(t, e, serveBox(t, port, nil))
	url := fmt.Sprintf("http://127.0.0.1:%d", port)

	if st := b.Status(); len(st.Ports) != 1 || st.Ports[0] != (PortSpec{Host: port, SDK: "serve"}) {
		t.Fatalf("status ports %+v", st.Ports)
	}
	if ps := e.Ports(); len(ps) != 1 || ps[0].Port != port || ps[0].SDK != "serve" || ps[0].Box != b.Spec().Name {
		t.Fatalf("Ports() %+v", ps)
	}

	r := do(t, "GET", url+"/info?x=1", "", map[string]string{"X-Forwarded-For": "6.6.6.6", "X-Forwarded-Host": "evil"})
	var info map[string]string
	if r.code != 200 || json.Unmarshal([]byte(r.body), &info) != nil {
		t.Fatalf("info: %d %q", r.code, r.body)
	}
	host := fmt.Sprintf("127.0.0.1:%d", port)
	if info["method"] != "GET" || info["script"] != "main" || info["url"] != "http://"+host+"/info?x=1" ||
		info["remote"] != "127.0.0.1" || info["fwdFor"] != "127.0.0.1" || info["fwdHost"] != host {
		t.Fatalf("info %+v", info)
	}

	r = do(t, "POST", url+"/echo", "hello box", map[string]string{"X-In": "42"})
	if r.code != 201 || r.body != "hello box" || r.h.Get("X-Echo") != "42" || r.h.Get("Set-Cookie") != "a=1" ||
		r.h.Get("X-Content-Type-Options") != "nosniff" || r.h.Get("Content-Security-Policy") != "" {
		t.Fatalf("echo: %d %q %v", r.code, r.body, r.h)
	}
	if r := do(t, "GET", url+"/throw", "", nil); r.code != 500 {
		t.Fatalf("throw: %d %q", r.code, r.body)
	}
	if r := do(t, "GET", url+"/big", "", nil); r.code != 500 || !strings.Contains(r.body, "too large") {
		t.Fatalf("big: %d", r.code)
	}
	if r := do(t, "GET", url+"/x", "", map[string]string{"Upgrade": "websocket", "Connection": "Upgrade"}); r.code != 501 {
		t.Fatalf("upgrade: %d", r.code)
	}

	// The port belongs to this box.
	if _, err := e.Run(context.Background(), serveBox(t, port, nil)); !errors.Is(err, ErrPortConflict) {
		t.Fatalf("conflict: %v", err)
	}

	// The listener lives as long as the box runs, and comes back with it.
	_ = b.Stop(context.Background(), time.Second)
	waitFor(t, "port closed", func() bool {
		c, err := net.DialTimeout("tcp", host, 200*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err != nil
	})
	if err := b.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "ready again", func() bool { return b.Status().Scripts[0].State == ScriptReady })
	if r := do(t, "GET", url+"/info", "", nil); r.code != 200 {
		t.Fatalf("after restart: %d", r.code)
	}
	var counted bool
	for _, c := range e.ServeCounts() {
		counted = counted || (c.Box == b.Spec().Name && c.Code == 201 && c.Count == 1)
	}
	if !counted {
		t.Fatalf("counters %+v", e.ServeCounts())
	}
}

func TestServeLimits(t *testing.T) {
	port := freePort(t)
	e, _ := newEngine(t, WithPorts("127.0.0.1", port, port))
	startServe(t, e, serveBox(t, port, map[string]string{"maxBody": "1Ki", "timeout": "1s", "rate": "1/s", "burst": "3"}))
	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	if r := do(t, "POST", url+"/echo", strings.Repeat("a", 2000), nil); r.code != 413 {
		t.Fatalf("large body: %d", r.code)
	}
	if r := do(t, "GET", url+"/slow", "", nil); r.code != 504 {
		t.Fatalf("slow: %d %q", r.code, r.body)
	}
	limited := false
	for i := 0; i < 10 && !limited; i++ {
		limited = do(t, "GET", url+"/info", "", nil).code == 429
	}
	if !limited {
		t.Fatal("no 429 after the burst")
	}
}

func TestServeTokenAndRoundRobin(t *testing.T) {
	port := freePort(t)
	e, _ := newEngine(t, WithPorts("127.0.0.1", port, port))
	spec := serveBox(t, port, map[string]string{"token": "env:SERVE_TOKEN"}, "a", "b")
	spec.SDKs[0].Env = map[string]string{"SERVE_TOKEN": "s3cret"}
	startServe(t, e, spec)
	url := fmt.Sprintf("http://127.0.0.1:%d/info", port)
	if r := do(t, "GET", url, "", nil); r.code != 401 || r.h.Get("WWW-Authenticate") == "" {
		t.Fatalf("without token: %d", r.code)
	}
	if r := do(t, "GET", url, "", map[string]string{"Authorization": "Bearer wrong"}); r.code != 401 {
		t.Fatalf("wrong token: %d", r.code)
	}
	seen := map[string]int{}
	for i := 0; i < 4; i++ {
		r := do(t, "GET", url, "", map[string]string{"Authorization": "Bearer s3cret"})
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

func TestPortRules(t *testing.T) {
	ctx := context.Background()
	// Without WithPorts there are no ports.
	off, _ := newEngine(t)
	if _, err := off.Create(ctx, serveBox(t, 20100, nil)); err == nil || !strings.Contains(err.Error(), "--ports") {
		t.Fatalf("ports off: %v", err)
	}
	e, _ := newEngine(t, WithPorts("127.0.0.1", 20100, 20102))
	if _, err := e.Create(ctx, serveBox(t, 20099, nil)); err == nil || !strings.Contains(err.Error(), "allowed are 20100 to 20102") {
		t.Fatalf("out of range: %v", err)
	}
	// An SDK without sdk.PortHandler cannot take a port.
	kv := sdkBox(t, "sdk/serve.ts", SDKUse{Name: "serve"})
	kv.Ports = []PortSpec{{Host: 20100, SDK: "kv"}}
	if _, err := e.Create(ctx, kv); err == nil || !strings.Contains(err.Error(), `SDK "kv" cannot take ports`) {
		t.Fatalf("kv: %v", err)
	}
	// auto takes the next free port of the range, also across boxes; the SDK of a port is activated by it.
	a, err := e.Create(ctx, serveBox(t, 0, nil))
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Create(ctx, serveBox(t, 0, nil))
	if err != nil {
		t.Fatal(err)
	}
	if pa, pb := a.Spec().Ports[0].Host, b.Spec().Ports[0].Host; pa != 20100 || pb != 20101 {
		t.Fatalf("auto: %d, %d", pa, pb)
	}
	if sdks := a.Spec().SDKs; len(sdks) != 1 || sdks[0].Name != "serve" {
		t.Fatalf("SDK of the port not activated: %+v", sdks)
	}
	twice := serveBox(t, 20102, nil)
	twice.Ports = append(twice.Ports, PortSpec{Host: 20102, SDK: "serve"})
	if err := twice.Validate(); err == nil || !strings.Contains(err.Error(), "given twice") {
		t.Fatalf("twice: %v", err)
	}

	for _, c := range []struct {
		in string
		p  PortSpec
		ok bool
	}{{"8101:serve", PortSpec{8101, "serve"}, true}, {"auto:serve", PortSpec{0, "serve"}, true}, {"8101", PortSpec{}, false},
		{"0:serve", PortSpec{}, false}, {"70000:serve", PortSpec{}, false}, {"x:serve", PortSpec{}, false}, {"8101:", PortSpec{}, false}} {
		p, err := ParsePort(c.in)
		if (err == nil) != c.ok || p != c.p {
			t.Errorf("ParsePort(%q) = %+v, %v", c.in, p, err)
		}
	}
	for _, c := range []struct {
		in       string
		min, max int
		ok       bool
	}{{"8100-8199", 8100, 8199, true}, {"8101", 8101, 8101, true}, {"9-1", 0, 0, false}, {"0-5", 0, 0, false}, {"a-b", 0, 0, false}, {"1-70000", 0, 0, false}} {
		lo, hi, err := ParsePortRange(c.in)
		if (err == nil) != c.ok || (c.ok && (lo != c.min || hi != c.max)) {
			t.Errorf("ParsePortRange(%q) = %d, %d, %v", c.in, lo, hi, err)
		}
	}
}

// greeter is a provider of another SDK that takes ports: it speaks plain TCP (one line per connection),
// to show that ports are not tied to serve.
type greeter struct{}

func (greeter) Open(context.Context, sdk.Session) (sdk.Handler, error) {
	return sdk.NewRouter(nil), nil
}

func (greeter) ServePort(ctx context.Context, p sdk.Port) error {
	for {
		c, err := p.Listener().Accept()
		if err != nil {
			return nil // closed with the box
		}
		go func() {
			defer c.Close()
			name, _ := bufio.NewReader(c).ReadString('\n')
			fmt.Fprintf(c, "hello %s from box %s on port %d\n", strings.TrimSpace(name), p.Box().Name, p.Number())
		}()
	}
}

func TestPortOtherSDK(t *testing.T) {
	port := freePort(t)
	e, _ := newEngine(t, WithPorts("127.0.0.1", port, port), WithProvider("log", greeter{}))
	spec := one(t, "scripts/service.ts", func(s *BoxSpec) { s.Ports = []PortSpec{{Host: port, SDK: "log"}} })
	b := startBox(t, e, spec)
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintln(c, "tsbox")
	line, _ := bufio.NewReader(c).ReadString('\n')
	if want := fmt.Sprintf("hello tsbox from box %s on port %d\n", b.Spec().Name, port); line != want {
		t.Fatalf("got %q, want %q", line, want)
	}
}

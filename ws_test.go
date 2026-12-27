package tsbox

import (
	"net/http"
	"strings"
	"testing"
)

func TestWSHandshakeCheck(t *testing.T) {
	mk := func(mod func(r *http.Request)) *http.Request {
		r, _ := http.NewRequest(http.MethodGet, "http://a.test/x", nil)
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Connection", "keep-alive, Upgrade")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		if mod != nil {
			mod(r)
		}
		return r
	}
	if _, ok := isWebSocketRequest(mk(nil)); !ok {
		t.Fatal("valid handshake refused")
	}
	for name, mod := range map[string]func(*http.Request){
		"post":       func(r *http.Request) { r.Method = http.MethodPost },
		"no key":     func(r *http.Request) { r.Header.Del("Sec-WebSocket-Key") },
		"short key":  func(r *http.Request) { r.Header.Set("Sec-WebSocket-Key", "YWJj") },
		"version 8":  func(r *http.Request) { r.Header.Set("Sec-WebSocket-Version", "8") },
		"no upgrade": func(r *http.Request) { r.Header.Set("Connection", "keep-alive") },
		"h2c":        func(r *http.Request) { r.Header.Set("Upgrade", "h2c") },
	} {
		if _, ok := isWebSocketRequest(mk(mod)); ok {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestWSOrigin(t *testing.T) {
	r, _ := http.NewRequest(http.MethodGet, "http://ws.a.test/", nil)
	r.Host = "ws.a.test"
	cases := []struct {
		origin  string
		allowed []string
		ok      bool
	}{
		{"", nil, true}, // not a browser
		{"http://ws.a.test", nil, true},
		{"https://ws.a.test", nil, true},
		{"https://evil.example", nil, false},
		{"null", nil, false},
		{"https://ws.a.test.evil.example", nil, false},
		{"https://app.example", []string{"https://app.example"}, true},
		{"https://app.example.evil", []string{"https://app.example"}, false},
		{"https://x.example", []string{"*"}, true},
	}
	for _, c := range cases {
		r.Header.Set("Origin", c.origin)
		if got := originAllowed(r, c.allowed); got != c.ok {
			t.Errorf("origin %q allowed %v: got %v", c.origin, c.allowed, got)
		}
	}
}

func TestWSLimitsValidation(t *testing.T) {
	ok := []WebSocketSpec{{}, {MaxConns: 10000, MaxMessage: "512Ki", Rate: "1/s", IdleTimeout: "5s", Origins: []string{"https://a.example", "*"}}}
	bad := []WebSocketSpec{{MaxConns: -1}, {MaxConns: 10001}, {MaxMessage: "513Ki"}, {MaxMessage: "0"}, {Rate: "0/s"},
		{IdleTimeout: "1s"}, {IdleTimeout: "48h"}, {Origins: []string{"a.example"}}, {Origins: []string{"https://a.example/path"}}}
	for _, w := range ok {
		h := &HTTPSpec{WebSocket: &w}
		if _, err := h.wsLimits(); err != nil {
			t.Errorf("%+v refused: %v", w, err)
		}
	}
	for _, w := range bad {
		h := &HTTPSpec{WebSocket: &w}
		if _, err := h.wsLimits(); err == nil {
			t.Errorf("%+v accepted", w)
		}
	}
	h := &HTTPSpec{WebSocket: &WebSocketSpec{}}
	l, _ := h.wsLimits()
	if l.maxConns != 100 || l.maxMsg != 64<<10 || l.rate != 50 || l.burst != 100 {
		t.Errorf("defaults %+v", l)
	}
}

func TestWSReserve(t *testing.T) {
	e := &Engine{}
	e.cfg.wsPerIP = 2
	e.cfg.wsPerTenant = map[string]int{"a": 1, "*": 3}
	e.cfg.rt.tenantLabel = "tenant"
	box := func(name, tenant string) *Box {
		return &Box{spec: BoxSpec{Name: name, Labels: map[string]string{"tenant": tenant}}}
	}
	l := wsLimits{maxConns: 2}
	b1, b2, b3 := box("b1", "x"), box("b2", "x"), box("b3", "a")
	if _, err := e.wsReserve(b1, "1.1.1.1", l); err != nil {
		t.Fatal(err)
	}
	if _, err := e.wsReserve(b1, "1.1.1.2", l); err != nil {
		t.Fatal(err)
	}
	if _, err := e.wsReserve(b1, "1.1.1.3", l); err == nil || !strings.Contains(err.Error(), "box") {
		t.Fatalf("box limit: %v", err)
	}
	if _, err := e.wsReserve(b2, "1.1.1.1", l); err != nil { // tenant x: default plan 3, now 3
		t.Fatal(err)
	}
	if _, err := e.wsReserve(b2, "1.1.1.1", l); err == nil || !strings.Contains(err.Error(), "address") {
		t.Fatalf("address limit: %v", err)
	}
	if _, err := e.wsReserve(b2, "1.1.1.9", l); err == nil || !strings.Contains(err.Error(), "tenant") {
		t.Fatalf("tenant default plan: %v", err)
	}
	if _, err := e.wsReserve(b3, "2.2.2.2", l); err != nil {
		t.Fatal(err)
	}
	if _, err := e.wsReserve(b3, "2.2.2.3", l); err == nil || !strings.Contains(err.Error(), "tenant") {
		t.Fatalf("tenant plan a=1: %v", err)
	}
	e.wsRelease("b3", "a", "2.2.2.2")
	if _, err := e.wsReserve(b3, "2.2.2.3", l); err != nil {
		t.Fatalf("after release: %v", err)
	}
	if e.WebSocketCount("b1") != 2 || e.WebSocketCount("b3") != 1 {
		t.Fatalf("counts %v", e.ws.byBox)
	}
}

func TestWSFrame(t *testing.T) {
	for _, n := range []int{0, 125, 126, 65535, 65536} {
		f := wsFrame(0x2, make([]byte, n))
		hl := map[bool]int{true: 2}[n < 126]
		if n >= 126 && n < 65536 {
			hl = 4
		} else if n >= 65536 {
			hl = 10
		}
		if len(f) != hl+n || f[0] != 0x82 {
			t.Errorf("n=%d: len %d head %x", n, len(f), f[:2])
		}
	}
	if p := wsClosePayload(1000, strings.Repeat("r", 200)); len(p) != 125 {
		t.Errorf("close payload %d", len(p))
	}
}

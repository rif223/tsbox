package tsbox

// WebSockets through the gateway (rtbench prototype): a fetch handler answers an upgrade request with
// Response(null, {status: 101, webSocket: client}); the gateway then speaks RFC 6455 with the client and
// passes every message as the event "ws" of @tsbox/serve to the script, which sends with the methods
// wsSend/wsClose. The box keeps no network. Limits: connections per box, tenant and client address,
// message size, message rate, idle timeout with ping/pong, bounded send queue (slow readers).

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/rif223/tsbox/internal/proto"
	"github.com/rif223/tsbox/manifest"
	"github.com/rif223/tsbox/sdk"
)

// WebSocketSpec enables WebSockets for a box with http (tsbox.json "http": {"webSocket": {...}}).
type WebSocketSpec struct {
	MaxConns    int      `json:"maxConns,omitempty"`    // open connections of the box (default 100, at most 10000)
	MaxMessage  string   `json:"maxMessage,omitempty"`  // largest message in either direction (default 64Ki, at most 512Ki)
	Rate        string   `json:"rate,omitempty"`        // incoming messages per connection (default 50/s, burst 2 s worth)
	IdleTimeout string   `json:"idleTimeout,omitempty"` // close without any frame for this long (default 5m)
	Origins     []string `json:"origins,omitempty"`     // allowed Origin values besides the request's own host; "*" = any
}

const (
	wsGUID          = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsPingEvery     = 30 * time.Second
	wsWriteTimeout  = 10 * time.Second
	wsQueueMsgs     = 64        // queued outgoing messages per connection; more = slow reader, closed
	wsQueueBytes    = 1 << 20   // queued outgoing bytes per connection
	wsMaxMessageCap = 512 << 10 // a message travels base64 in one frame (proto.MaxFrame)
)

type wsLimits struct {
	maxConns int
	maxMsg   int64
	rate     float64
	burst    int
	idle     time.Duration
	origins  []string
}

func (h *HTTPSpec) wsLimits() (wsLimits, error) {
	l := wsLimits{maxConns: 100, maxMsg: 64 << 10, rate: 50, idle: 5 * time.Minute}
	w := h.WebSocket
	if w == nil {
		return l, errors.New("off")
	}
	if w.MaxConns != 0 {
		l.maxConns = w.MaxConns
	}
	if l.maxConns < 1 || l.maxConns > 10000 {
		return l, fmt.Errorf("http webSocket maxConns outside [1, 10000]")
	}
	if w.MaxMessage != "" {
		n, err := manifest.ParseBytes(w.MaxMessage)
		if err != nil || n < 1 || n > wsMaxMessageCap {
			return l, fmt.Errorf("http webSocket maxMessage %q outside [1, 512Ki]", w.MaxMessage)
		}
		l.maxMsg = n
	}
	if w.Rate != "" {
		r, err := manifest.ParseRate(w.Rate)
		if err != nil || r <= 0 || r > 10000 {
			return l, fmt.Errorf("http webSocket rate %q: e.g. 50/s", w.Rate)
		}
		l.rate = r
	}
	l.burst = max(1, int(2*l.rate))
	d, err := parseDur(w.IdleTimeout, l.idle, 5*time.Second, 24*time.Hour, "http webSocket idleTimeout")
	if err != nil {
		return l, err
	}
	if d > 0 {
		l.idle = d
	}
	for _, o := range w.Origins {
		if o != "*" {
			u, err := url.Parse(o)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" {
				return l, fmt.Errorf("http webSocket origin %q: e.g. https://app.example", o)
			}
		}
	}
	l.origins = w.Origins
	return l, nil
}

// WithWebSocketLimits caps WebSocket connections per client address and per tenant (perTenant["*"] = the
// default plan; 0 = unlimited).
func WithWebSocketLimits(perIP int, perTenant map[string]int) Option {
	return func(c *config) { c.wsPerIP, c.wsPerTenant = perIP, perTenant }
}

type wsConn struct {
	id        uint64
	box       string
	script    string
	tenant    string
	ip        string
	conn      net.Conn
	out       chan []byte // ready frames
	outBytes  atomic.Int64
	closing   atomic.Bool // no more messages from the script
	sentClose atomic.Bool
	closed    chan struct{}
	once      sync.Once
}

// wsState belongs to the engine.
type wsState struct {
	mu       sync.Mutex
	conns    map[uint64]*wsConn
	byIP     map[string]int
	byTenant map[string]int
	byBox    map[string]int
}

func (st *wsState) init() {
	if st.conns == nil {
		st.conns, st.byIP, st.byTenant, st.byBox = map[uint64]*wsConn{}, map[string]int{}, map[string]int{}, map[string]int{}
	}
}

// WebSocketCount returns the open WebSocket connections of a box.
func (e *Engine) WebSocketCount(box string) int {
	e.ws.mu.Lock()
	defer e.ws.mu.Unlock()
	return e.ws.byBox[box]
}

// isWebSocketRequest: GET with Upgrade: websocket, Connection: upgrade, version 13 and a valid key.
func isWebSocketRequest(r *http.Request) (string, bool) {
	if r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return "", false
	}
	if !headerHasToken(r.Header, "Connection", "upgrade") || r.Header.Get("Sec-WebSocket-Version") != "13" {
		return "", false
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if b, err := base64.StdEncoding.DecodeString(key); err != nil || len(b) != 16 {
		return "", false
	}
	return key, true
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// originAllowed: no Origin (not a browser), the request's own host, or one of the configured origins.
// Browsers always send Origin, so this stops cross-site WebSocket hijacking.
func originAllowed(r *http.Request, origins []string) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	for _, a := range origins {
		if a == "*" || strings.EqualFold(a, o) {
			return true
		}
	}
	u, err := url.Parse(o)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

// wsReserve takes a connection slot of the box, the tenant and the client address.
func (e *Engine) wsReserve(b *Box, ip string, l wsLimits) (string, error) {
	tenant := e.tenantOf(b.spec)
	st := &e.ws
	st.mu.Lock()
	defer st.mu.Unlock()
	st.init()
	if st.byBox[b.spec.Name] >= l.maxConns {
		return "", fmt.Errorf("the box has %d WebSocket connections already", l.maxConns)
	}
	if n := e.cfg.wsPerIP; n > 0 && st.byIP[ip] >= n {
		return "", fmt.Errorf("this address has %d WebSocket connections already", n)
	}
	if tenant != "" && e.cfg.wsPerTenant != nil {
		n, ok := e.cfg.wsPerTenant[tenant]
		if !ok {
			n = e.cfg.wsPerTenant["*"]
		}
		if n > 0 && st.byTenant[tenant] >= n {
			return "", fmt.Errorf("the tenant has %d WebSocket connections already (its plan)", n)
		}
	}
	st.byBox[b.spec.Name]++
	st.byIP[ip]++
	if tenant != "" {
		st.byTenant[tenant]++
	}
	return tenant, nil
}

func (e *Engine) wsRelease(box, tenant, ip string) {
	st := &e.ws
	st.mu.Lock()
	defer st.mu.Unlock()
	dec := func(m map[string]int, k string) {
		if m[k]--; m[k] <= 0 {
			delete(m, k)
		}
	}
	dec(st.byBox, box)
	dec(st.byIP, ip)
	if tenant != "" {
		dec(st.byTenant, tenant)
	}
}

// wsFrame builds an unmasked server frame.
func wsFrame(op byte, payload []byte) []byte {
	n := len(payload)
	var h []byte
	switch {
	case n < 126:
		h = []byte{0x80 | op, byte(n)}
	case n < 1<<16:
		h = []byte{0x80 | op, 126, byte(n >> 8), byte(n)}
	default:
		h = make([]byte, 10)
		h[0], h[1] = 0x80|op, 127
		binary.BigEndian.PutUint64(h[2:], uint64(n))
	}
	return append(h, payload...)
}

func wsClosePayload(code int, reason string) []byte {
	if len(reason) > 123 {
		reason = reason[:123]
	}
	p := make([]byte, 2, 2+len(reason))
	binary.BigEndian.PutUint16(p, uint16(code))
	return append(p, reason...)
}

// enqueue queues a frame; a full queue means a slow reader: the connection is closed (1008).
func (c *wsConn) enqueue(f []byte) bool {
	if c.closing.Load() {
		return false
	}
	if c.outBytes.Add(int64(len(f))) > wsQueueBytes {
		c.fail(1008, "slow reader")
		return false
	}
	select {
	case c.out <- f:
		return true
	default:
		c.fail(1008, "slow reader")
		return false
	}
}

// fail closes with a close frame written directly (best effort) and ends the connection.
func (c *wsConn) fail(code int, reason string) {
	c.once.Do(func() {
		c.closing.Store(true)
		if !c.sentClose.Swap(true) && code != 1006 {
			_ = c.conn.SetWriteDeadline(time.Now().Add(time.Second))
			_, _ = c.conn.Write(wsFrame(0x8, wsClosePayload(code, reason)))
		}
		_ = c.conn.Close()
		close(c.closed)
	})
}

// runWebSocket takes over the connection after the script accepted the upgrade.
func (e *Engine) runWebSocket(w http.ResponseWriter, key string, b *Box, script string, runDone <-chan struct{}, id uint64, tenant, ip string, l wsLimits, extra http.Header) bool {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return false
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return false
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	var hs strings.Builder
	hs.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ")
	hs.WriteString(base64.StdEncoding.EncodeToString(sum[:]))
	hs.WriteString("\r\n")
	if p := extra.Get("Sec-WebSocket-Protocol"); p != "" && !strings.ContainsAny(p, "\r\n") {
		hs.WriteString("Sec-WebSocket-Protocol: " + p + "\r\n")
	}
	hs.WriteString("\r\n")
	_ = conn.SetDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	if _, err := conn.Write([]byte(hs.String())); err != nil {
		_ = conn.Close()
		return true
	}
	c := &wsConn{id: id, box: b.spec.Name, script: script, tenant: tenant, ip: ip, conn: conn,
		out: make(chan []byte, wsQueueMsgs), closed: make(chan struct{})}
	e.ws.mu.Lock()
	e.ws.init()
	e.ws.conns[id] = c
	e.ws.mu.Unlock()
	t := b.trigState()
	t.inflight.Add(1) // an open WebSocket keeps the box from the idle stop (maxConns and the plan bound them)
	t.touch()
	toBox := func(p map[string]any) bool {
		p["id"] = id
		raw, _ := json.Marshal(p)
		b.mu.Lock()
		sent := b.sendEventLocked(&proto.Frame{T: proto.TEvent, SIDs: []string{script}, SDK: serveSDK, Name: "ws", P: raw})
		b.mu.Unlock()
		return sent
	}
	go func() { // writer, pings, end of the script run
		ping := time.NewTicker(wsPingEvery)
		defer ping.Stop()
		for {
			select {
			case f := <-c.out:
				c.outBytes.Add(-int64(len(f)))
				_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
				if _, err := conn.Write(f); err != nil {
					c.fail(1006, "")
					return
				}
				if f[0]&0x0f == 0x8 { // the script's close frame went out: end after a short wait for the answer
					c.sentClose.Store(true)
					time.AfterFunc(2*time.Second, func() { c.fail(1006, "") })
				}
			case <-ping.C:
				_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
				if _, err := conn.Write(wsFrame(0x9, nil)); err != nil {
					c.fail(1006, "")
					return
				}
			case <-runDone:
				c.fail(1001, "box stopped") // box stopped or restarted, script ended or killed (watchdog)
				return
			case <-c.closed:
				return
			}
		}
	}()
	go func() { // reader
		defer func() {
			c.fail(1000, "")
			e.ws.mu.Lock()
			delete(e.ws.conns, id)
			e.ws.mu.Unlock()
			e.wsRelease(c.box, tenant, ip)
			t.inflight.Add(-1)
			t.touch()
		}()
		br := rw.Reader
		if br == nil {
			br = bufio.NewReader(conn)
		}
		var bk bucket
		var msg []byte
		var msgOp byte
		closeCode, closeReason := 1006, ""
		defer func() { toBox(map[string]any{"type": "close", "code": closeCode, "reason": closeReason}) }()
		for {
			_ = conn.SetReadDeadline(time.Now().Add(l.idle))
			var h [2]byte
			if _, err := io.ReadFull(br, h[:]); err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					closeCode, closeReason = 1001, "idle timeout"
					c.fail(1001, "idle timeout")
				}
				return
			}
			fin, rsv, op, masked := h[0]&0x80 != 0, h[0]&0x70, h[0]&0x0f, h[1]&0x80 != 0
			n := int64(h[1] & 0x7f)
			if rsv != 0 || !masked {
				closeCode = 1002
				c.fail(1002, "protocol error")
				return
			}
			switch n {
			case 126:
				var x [2]byte
				if _, err := io.ReadFull(br, x[:]); err != nil {
					return
				}
				n = int64(binary.BigEndian.Uint16(x[:]))
			case 127:
				var x [8]byte
				if _, err := io.ReadFull(br, x[:]); err != nil {
					return
				}
				n = int64(binary.BigEndian.Uint64(x[:]) & (1<<63 - 1))
			}
			control := op&0x8 != 0
			if control && (n > 125 || !fin) {
				closeCode = 1002
				c.fail(1002, "protocol error")
				return
			}
			if !control && int64(len(msg))+n > l.maxMsg {
				closeCode, closeReason = 1009, "message too big"
				c.fail(1009, "message too big")
				return
			}
			var mask [4]byte
			if _, err := io.ReadFull(br, mask[:]); err != nil {
				return
			}
			p := make([]byte, n)
			if _, err := io.ReadFull(br, p); err != nil {
				return
			}
			for i := range p {
				p[i] ^= mask[i&3]
			}
			switch op {
			case 0x8: // close
				code, reason := 1005, ""
				if len(p) >= 2 {
					code, reason = int(binary.BigEndian.Uint16(p)), string(p[2:])
				}
				closeCode, closeReason = code, reason
				if code == 1005 {
					code = 1000
				}
				c.fail(code, "") // echoes the code unless the script closed first
				return
			case 0x9:
				c.enqueue(wsFrame(0xA, p))
				continue
			case 0xA:
				continue
			case 0x0:
				if msgOp == 0 {
					closeCode = 1002
					c.fail(1002, "protocol error")
					return
				}
				msg = append(msg, p...)
			case 0x1, 0x2:
				if msgOp != 0 {
					closeCode = 1002
					c.fail(1002, "protocol error")
					return
				}
				msgOp, msg = op, p
			default:
				closeCode = 1002
				c.fail(1002, "protocol error")
				return
			}
			if !fin {
				continue
			}
			if !bk.take(l.rate, l.burst) {
				closeCode, closeReason = 1008, "message rate"
				c.fail(1008, "message rate")
				return
			}
			t.touch()
			ev := map[string]any{"type": "message"}
			if msgOp == 0x1 {
				if !utf8.Valid(msg) {
					closeCode = 1007
					c.fail(1007, "invalid UTF-8")
					return
				}
				ev["data"] = string(msg)
			} else {
				ev["b64"] = base64.StdEncoding.EncodeToString(msg)
			}
			msg, msgOp = nil, 0
			if !toBox(ev) {
				closeCode, closeReason = 1013, "box busy"
				c.fail(1013, "box busy")
				return
			}
		}
	}()
	return true
}

// wsCloseAll closes every WebSocket (engine closes).
func (e *Engine) wsCloseAll() {
	e.ws.mu.Lock()
	list := make([]*wsConn, 0, len(e.ws.conns))
	for _, c := range e.ws.conns {
		list = append(list, c)
	}
	e.ws.mu.Unlock()
	for _, c := range list {
		c.fail(1001, "server shutdown")
	}
}

type wsItem struct {
	ID    uint64  `json:"id"`
	Data  *string `json:"data,omitempty"`
	B64   string  `json:"b64,omitempty"`
	Close *struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	} `json:"close,omitempty"`
}

// wsMethods adds the method "ws" to the router of @tsbox/serve: a batch of messages and closes, in order
// (the script sends one batch at a time, so the order holds across connections too). Connections that are
// closed or not the script's come back in "closed".
func (p serveProvider) wsMethods(r *sdk.Router) {
	sdk.Method(r, "ws", func(_ context.Context, s sdk.Session, q struct {
		Items []wsItem `json:"items"`
	}) (any, error) {
		if len(q.Items) > 1024 {
			return nil, sdk.Errorf(sdk.InvalidArgument, "at most 1024 items per call")
		}
		var maxMsg int64 = wsMaxMessageCap
		if b, ok := p.e.Box(s.Box().Name); ok && b.spec.HTTP != nil {
			if l, err := b.spec.HTTP.wsLimits(); err == nil {
				maxMsg = l.maxMsg
			}
		}
		closed := []uint64{}
		for _, it := range q.Items {
			p.e.ws.mu.Lock()
			c := p.e.ws.conns[it.ID]
			p.e.ws.mu.Unlock()
			if c == nil || c.box != s.Box().Name || c.script != s.Script().Name {
				closed = append(closed, it.ID)
				continue
			}
			var f []byte
			switch {
			case it.Close != nil:
				code := it.Close.Code
				if code == 0 {
					code = 1000
				}
				if code != 1000 && (code < 3000 || code > 4999) {
					return nil, sdk.Errorf(sdk.InvalidArgument, "close code %d: 1000 or 3000-4999", code)
				}
				if len(it.Close.Reason) > 123 || !utf8.ValidString(it.Close.Reason) {
					return nil, sdk.Errorf(sdk.InvalidArgument, "close reason: at most 123 bytes of UTF-8")
				}
				if !c.enqueue(wsFrame(0x8, wsClosePayload(code, it.Close.Reason))) {
					closed = append(closed, it.ID)
				}
				c.closing.Store(true)
				continue
			case it.Data != nil:
				if int64(len(*it.Data)) > maxMsg {
					c.fail(1009, "message too big")
					closed = append(closed, it.ID)
					continue
				}
				f = wsFrame(0x1, []byte(*it.Data))
			default:
				raw, err := base64.StdEncoding.DecodeString(it.B64)
				if err != nil {
					return nil, sdk.Errorf(sdk.InvalidArgument, "b64")
				}
				if int64(len(raw)) > maxMsg {
					c.fail(1009, "message too big")
					closed = append(closed, it.ID)
					continue
				}
				f = wsFrame(0x2, raw)
			}
			if !c.enqueue(f) {
				closed = append(closed, it.ID)
			}
		}
		return map[string]any{"closed": closed}, nil
	})
}

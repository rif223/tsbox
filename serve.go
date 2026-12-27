package tsbox

// @tsbox/serve: HTTP for boxes without network. A box that is exposed (BoxSpec.Expose, tsbox run --expose)
// is reachable through the gateway of tsboxd at /<box>/ (gateway.go); its scripts register endpoints with
// serve(handler) (the default endpoint, /<box>/) or serve("admin", handler) (/<box>/admin/). A request
// becomes the event "request" of one script that serves the endpoint, which answers with the method
// "respond". No port is opened for a box: the gateway hands the request over inside tsboxd.

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rif223/tsbox/internal/proto"
	"github.com/rif223/tsbox/manifest"
	"github.com/rif223/tsbox/sdk"
)

const (
	serveSDK        = "serve"
	serveMaxBody    = 512 << 10 // request and response body
	serveMaxHeaders = 64
	serveMaxConc    = 256 // per box
	serveMaxTimeout = 5 * time.Minute
	maxEndpoints    = 16 // per script
)

// endpointName is the name of an endpoint other than the default one: a single path segment.
var endpointName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// forwardHeader reports whether a request header (canonical name) may reach the box. Cookie never does:
// cookies are not bound to a port, so the browser also sends those of other applications on the gateway's
// host name, and all boxes share the gateway's origin anyway (responses lose Set-Cookie). Authorization does
// not when the gateway checked a token with it: the box must not learn the token.
func forwardHeader(ck, token string) bool {
	switch ck {
	case "Cookie":
		return false
	case "Authorization":
		return token == ""
	}
	return true
}

// gatewayLocation translates a Location header of a box: absolute paths keep the box prefix, relative ones
// stay, absolute URLs only to the gateway's own host. Every other target is dropped (ok false): otherwise
// any exposed box could use the gateway as an open redirector. Browsers read a backslash like a slash
// ("\\evil.example" is protocol-relative), so it counts as one here too.
func gatewayLocation(v, prefix, host string) (string, bool) {
	norm := strings.ReplaceAll(v, `\`, "/")
	if strings.ContainsAny(v, "\r\n\t") {
		return "", false
	}
	if strings.HasPrefix(norm, "/") && !strings.HasPrefix(norm, "//") {
		return strings.TrimSuffix(prefix, "/") + v, true
	}
	u, err := url.Parse(norm)
	if err != nil {
		return "", false
	}
	if u.Scheme == "" && u.Host == "" && !strings.HasPrefix(norm, "//") {
		return v, true // relative to the current path: same origin
	}
	if (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "") && u.Host != "" && strings.EqualFold(u.Host, host) {
		return v, true
	}
	return "", false
}

// hopHeaders are never forwarded in either direction (RFC 9110 §7.6.1), nor are the ones tsboxd sets itself.
var hopHeaders = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authenticate": true,
	"Proxy-Authorization": true, "Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
	"Content-Length": true,
}

type serveResponse struct {
	WS      bool        `json:"ws"` // the script accepted the WebSocket upgrade (status 101)
	Status  int         `json:"status"`
	Headers [][2]string `json:"headers"`
	Body    []byte      `json:"body"` // base64 in JSON
}

type servePending struct {
	box, script string
	ws          bool // a WebSocket upgrade request
	ch          chan serveResponse
}

type serveLimit struct {
	bucket   bucket
	inflight int
	next     map[string]int // round robin over the scripts of an endpoint
}

// serveState belongs to the engine.
type serveState struct {
	mu      sync.Mutex
	seq     uint64
	pending map[uint64]*servePending
	limits  map[string]*serveLimit
}

// serveProvider is the provider of @tsbox/serve: endpoint registers what a script serves, respond hands the
// answer to the waiting request.
type serveProvider struct{ e *Engine }

func (p serveProvider) ValidateGrants(_ sdk.Grants, c sdk.Config) error {
	_, err := serveLimitsOf(c)
	return err
}

type serveCfg struct {
	token       string
	timeout     time.Duration
	maxBody     int64
	rate        float64
	burst       int
	concurrency int
}

func serveLimitsOf(c sdk.Config) (serveCfg, error) {
	sc := serveCfg{token: c.String("token"), timeout: c.Duration("timeout"), maxBody: c.Bytes("maxBody"),
		burst: int(c.Int("burst")), concurrency: int(c.Int("concurrency"))}
	rate, err := manifest.ParseRate(c.String("rate"))
	if err != nil {
		return sc, fmt.Errorf("serve rate: %v", err)
	}
	sc.rate = rate
	switch {
	case sc.timeout <= 0 || sc.timeout > serveMaxTimeout:
		return sc, fmt.Errorf("serve timeout %s outside (0, %s]", sc.timeout, serveMaxTimeout)
	case sc.maxBody < 0 || sc.maxBody > serveMaxBody:
		return sc, fmt.Errorf("serve maxBody outside [0, %s]", manifest.FormatBytes(serveMaxBody))
	case sc.rate <= 0 || sc.burst < 1:
		return sc, errors.New("serve rate and burst must be positive")
	case sc.concurrency < 1 || sc.concurrency > serveMaxConc:
		return sc, fmt.Errorf("serve concurrency outside [1, %d]", serveMaxConc)
	}
	return sc, nil
}

func (p serveProvider) Open(_ context.Context, s sdk.Session) (sdk.Handler, error) {
	r := sdk.NewRouter(s)
	sdk.Method(r, "endpoint", func(_ context.Context, s sdk.Session, q struct {
		Name   string `json:"name"`
		Remove bool   `json:"remove"`
	}) (any, error) {
		if q.Name != "" && !endpointName.MatchString(q.Name) {
			return nil, sdk.Errorf(sdk.InvalidArgument, "endpoint %q: a-z, 0-9, _ and -, at most 32 characters", q.Name)
		}
		b, ok := p.e.Box(s.Box().Name)
		if !ok {
			return nil, sdk.Errorf(sdk.Unavailable, "box is gone")
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		sc := b.scripts[s.Script().Name]
		if sc == nil || sc.run == nil {
			return nil, sdk.Errorf(sdk.Unavailable, "script ended")
		}
		if q.Remove {
			delete(sc.run.endpoints, q.Name)
		} else {
			if !sc.run.endpoints[q.Name] && len(sc.run.endpoints) >= maxEndpoints {
				return nil, sdk.Errorf(sdk.QuotaExceeded, "at most %d endpoints per script", maxEndpoints)
			}
			sc.run.endpoints[q.Name] = true
		}
		return map[string]any{}, nil
	})
	sdk.Method(r, "respond", func(_ context.Context, s sdk.Session, q struct {
		ID      uint64      `json:"id"`
		Status  int         `json:"status"`
		Headers [][2]string `json:"headers"`
		Body    []byte      `json:"body"`
		WS      bool        `json:"ws"`
	}) (any, error) {
		if q.WS != (q.Status == 101) {
			return nil, sdk.Errorf(sdk.InvalidArgument, "status 101 only with a webSocket, and the other way round")
		}
		if (q.Status < 200 || q.Status > 599) && !q.WS {
			return nil, sdk.Errorf(sdk.InvalidArgument, "status %d outside 200-599", q.Status)
		}
		if len(q.Body) > serveMaxBody {
			return nil, sdk.Errorf(sdk.TooLarge, "body larger than %s", manifest.FormatBytes(serveMaxBody))
		}
		if len(q.Headers) > serveMaxHeaders {
			return nil, sdk.Errorf(sdk.InvalidArgument, "more than %d headers", serveMaxHeaders)
		}
		st := &p.e.serve
		st.mu.Lock()
		pr := st.pending[q.ID]
		if pr == nil || pr.box != s.Box().Name || pr.script != s.Script().Name {
			st.mu.Unlock()
			return nil, sdk.Errorf(sdk.NotFound, "no open request %d (answered already or timed out)", q.ID)
		}
		if q.WS && !pr.ws {
			st.mu.Unlock()
			return nil, sdk.Errorf(sdk.InvalidArgument, "request %d is no WebSocket upgrade", q.ID)
		}
		delete(st.pending, q.ID)
		st.mu.Unlock()
		pr.ch <- serveResponse{WS: q.WS, Status: q.Status, Headers: q.Headers, Body: q.Body} // buffered (1)
		return map[string]any{}, nil
	})
	p.wsMethods(r)
	return r, nil
}

// endpointsLocked returns the endpoints the running scripts of the box serve, sorted ("" first). Under b.mu.
func (b *Box) endpointsLocked() []string {
	set := map[string]bool{}
	if b.state == BoxRunning {
		for _, s := range b.scripts {
			if s.run == nil || !s.run.subs[serveSDK+":request"] || (s.state != ScriptRunning && s.state != ScriptReady) {
				continue
			}
			for name := range s.run.endpoints {
				set[name] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Route is a box that is reachable through the gateway (see Engine.Routes).
type Route struct {
	Box string `json:"box"`
	// Path of the default endpoint at the gateway: /<box>/.
	Path string `json:"path"`
	// Endpoints the running scripts serve: "" is the default endpoint (/<box>/), others are /<box>/<name>/.
	Endpoints []string `json:"endpoints"`
	Running   bool     `json:"running"`
}

// Routes lists the exposed boxes (BoxSpec.Expose), sorted by box.
func (e *Engine) Routes() []Route {
	e.mu.Lock()
	list := make([]*Box, 0, len(e.boxes))
	for _, b := range e.boxes {
		if b.spec.Expose {
			list = append(list, b)
		}
	}
	e.mu.Unlock()
	out := make([]Route, 0, len(list))
	for _, b := range list {
		b.mu.Lock()
		out = append(out, Route{Box: b.spec.Name, Path: "/" + b.spec.Name + "/", Endpoints: b.endpointsLocked(), Running: b.state == BoxRunning})
		b.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Box < out[j].Box })
	return out
}

func serveError(w http.ResponseWriter, code int, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	if code == http.StatusServiceUnavailable || code == http.StatusTooManyRequests {
		h.Set("Retry-After", "1")
	}
	w.WriteHeader(code)
	_, _ = io.WriteString(w, msg+"\n")
}

// serveRequest hands r to one script of b that serves the endpoint and writes its answer. path is the
// request path without the prefix, prefix what the gateway removed. Returns the status code.
func (e *Engine) serveRequest(w http.ResponseWriter, r *http.Request, b *Box, endpoint, prefix, path string) int {
	box := b.spec.Name
	b.mu.Lock()
	a := b.sdks[serveSDK]
	b.mu.Unlock()
	if a == nil {
		serveError(w, http.StatusNotFound, "box "+box+" does not use @tsbox/serve")
		return http.StatusNotFound
	}
	reply := func(code int, msg string) int {
		serveError(w, code, msg)
		return code
	}
	markUpgraded := func() {}
	cfg, err := serveLimitsOf(a.config)
	if err != nil {
		return reply(http.StatusInternalServerError, "invalid serve configuration")
	}
	// WebSocket: only for boxes with http.webSocket; the Origin check stops cross-site WebSocket hijacking,
	// the slot of box, tenant and address is taken before the script sees the request.
	var wsKey, wsTenant, wsIP string
	var wsLim wsLimits
	if r.Header.Get("Upgrade") != "" {
		key, ok := isWebSocketRequest(r)
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			return reply(http.StatusNotImplemented, "only WebSocket upgrades are supported")
		}
		if b.spec.HTTP == nil || b.spec.HTTP.WebSocket == nil {
			return reply(http.StatusNotImplemented, "this box does not accept WebSockets (tsbox.json http.webSocket)")
		}
		if !ok || r.ContentLength != 0 {
			w.Header().Set("Sec-WebSocket-Version", "13")
			w.Header().Set("Connection", "close") // do not wait for a body that may never come
			return reply(http.StatusBadRequest, "invalid WebSocket handshake (GET, Connection: Upgrade, version 13, key)")
		}
		lim, err := b.spec.HTTP.wsLimits()
		if err != nil {
			return reply(http.StatusInternalServerError, "invalid webSocket configuration")
		}
		if !originAllowed(r, lim.origins) {
			return reply(http.StatusForbidden, "WebSocket origin not allowed")
		}
		wsIP = r.RemoteAddr
		if h, _, err := net.SplitHostPort(wsIP); err == nil {
			wsIP = h
		}
		tenant, err := e.wsReserve(b, wsIP, lim)
		if err != nil {
			return reply(http.StatusTooManyRequests, err.Error())
		}
		wsKey, wsTenant, wsLim = key, tenant, lim
		upgraded := false
		defer func() {
			if !upgraded {
				e.wsRelease(b.spec.Name, wsTenant, wsIP)
			}
		}()
		markUpgraded = func() { upgraded = true }
	}
	if cfg.token != "" {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(cfg.token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="tsbox"`)
			return reply(http.StatusUnauthorized, "missing or wrong token")
		}
	}
	nHeaders := 0
	for _, v := range r.Header {
		nHeaders += len(v)
	}
	if nHeaders > serveMaxHeaders {
		return reply(http.StatusRequestHeaderFieldsTooLarge, fmt.Sprintf("more than %d headers", serveMaxHeaders))
	}
	if r.ContentLength > cfg.maxBody {
		return reply(http.StatusRequestEntityTooLarge, "body larger than "+manifest.FormatBytes(cfg.maxBody))
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cfg.maxBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return reply(http.StatusRequestEntityTooLarge, "body larger than "+manifest.FormatBytes(cfg.maxBody))
		}
		return reply(http.StatusBadRequest, "reading the body failed")
	}

	// Rate and concurrency of the box, then the request ID.
	st := &e.serve
	st.mu.Lock()
	if st.limits == nil {
		st.limits = map[string]*serveLimit{}
		st.pending = map[uint64]*servePending{}
	}
	lim := st.limits[box]
	if lim == nil {
		lim = &serveLimit{next: map[string]int{}}
		st.limits[box] = lim
	}
	if !lim.bucket.take(cfg.rate, cfg.burst) {
		st.mu.Unlock()
		return reply(http.StatusTooManyRequests, "rate limit of the box")
	}
	if lim.inflight >= cfg.concurrency {
		st.mu.Unlock()
		return reply(http.StatusServiceUnavailable, "too many requests of the box in progress")
	}
	lim.inflight++
	st.seq++
	id := st.seq
	rr := lim.next[endpoint]
	lim.next[endpoint]++
	ch := make(chan serveResponse, 1)
	pend := &servePending{box: box, ws: wsKey != "", ch: ch}
	st.pending[id] = pend
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		lim.inflight--
		delete(st.pending, id)
		st.mu.Unlock()
	}()

	// The gateway is the only way in, so its view of the client is the truth; whatever the client sent as
	// X-Forwarded-* is dropped.
	remote := r.RemoteAddr
	if h, _, err := net.SplitHostPort(remote); err == nil {
		remote = h
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	headers := make([][2]string, 0, nHeaders+4)
	for k, vs := range r.Header {
		ck := http.CanonicalHeaderKey(k)
		if hopHeaders[ck] || strings.HasPrefix(ck, "X-Forwarded-") || ck == "Forwarded" || !forwardHeader(ck, cfg.token) ||
			ck == "Sec-Websocket-Key" || ck == "Sec-Websocket-Extensions" {
			continue
		}
		for _, v := range vs {
			headers = append(headers, [2]string{ck, v})
		}
	}
	if wsKey != "" {
		headers = append(headers, [2]string{"Upgrade", "websocket"})
	}
	headers = append(headers, [2]string{"X-Forwarded-For", remote}, [2]string{"X-Forwarded-Proto", scheme},
		[2]string{"X-Forwarded-Host", r.Host}, [2]string{"X-Forwarded-Prefix", prefix})
	uri := path
	if r.URL.RawQuery != "" {
		uri += "?" + r.URL.RawQuery
	}
	payload, _ := json.Marshal(struct {
		ID       uint64      `json:"id"`
		Endpoint string      `json:"endpoint"`
		Method   string      `json:"method"`
		URL      string      `json:"url"`
		Headers  [][2]string `json:"headers"`
		Body     string      `json:"body,omitempty"`
		Remote   string      `json:"remote"`
		WS       bool        `json:"webSocket,omitempty"`
	}{id, endpoint, r.Method, scheme + "://" + r.Host + uri, headers, base64.StdEncoding.EncodeToString(body), remote, wsKey != ""})

	// One script that serves the endpoint (in turn); it is recorded before the event goes out, so even an
	// immediate answer finds it.
	b.mu.Lock()
	var cands []*script
	if b.state == BoxRunning {
		for _, name := range b.order {
			s := b.scripts[name]
			if s.run != nil && s.run.subs[serveSDK+":request"] && s.run.endpoints[endpoint] && (s.state == ScriptRunning || s.state == ScriptReady) {
				cands = append(cands, s)
			}
		}
	}
	if len(cands) == 0 {
		b.mu.Unlock()
		return reply(http.StatusServiceUnavailable, "the box does not serve this endpoint right now")
	}
	s := cands[rr%len(cands)]
	runDone := s.run.ctx.Done()
	st.mu.Lock()
	pend.script = s.spec.Name
	st.mu.Unlock()
	sent := b.sendEventLocked(&proto.Frame{T: proto.TEvent, SIDs: []string{s.spec.Name}, SDK: serveSDK, Name: "request", P: payload})
	b.mu.Unlock()
	if !sent {
		return reply(http.StatusServiceUnavailable, "the box is busy (event queue full)")
	}

	timer := time.NewTimer(cfg.timeout)
	defer timer.Stop()
	var res serveResponse
	select {
	case res = <-ch:
	case <-timer.C:
		return reply(http.StatusGatewayTimeout, "the script did not answer within "+shortDuration(cfg.timeout))
	case <-runDone:
		return reply(http.StatusBadGateway, "the script ended before it answered")
	case <-r.Context().Done():
		return 499 // the client went away
	}

	if res.WS {
		extra := http.Header{}
		for _, kv := range res.Headers {
			if http.CanonicalHeaderKey(kv[0]) == "Sec-WebSocket-Protocol" && headerHasToken(r.Header, "Sec-WebSocket-Protocol", kv[1]) {
				extra.Set("Sec-WebSocket-Protocol", kv[1])
			}
		}
		if !e.runWebSocket(w, wsKey, b, s.spec.Name, runDone, id, wsTenant, wsIP, wsLim, extra) {
			return reply(http.StatusInternalServerError, "the connection cannot be upgraded")
		}
		markUpgraded()
		return http.StatusSwitchingProtocols
	}
	if wsKey != "" && res.Status >= 200 && res.Status < 300 {
		return reply(http.StatusBadGateway, "the script answered the WebSocket upgrade without a webSocket")
	}

	// All boxes share the gateway's origin: no cookies, no scripts for the others; redirects keep the prefix.
	h := w.Header()
	for _, kv := range res.Headers {
		ck := http.CanonicalHeaderKey(kv[0])
		if hopHeaders[ck] || ck == "" || ck == "Set-Cookie" {
			continue
		}
		v := kv[1]
		if ck == "Location" {
			var ok bool
			if v, ok = gatewayLocation(v, prefix, r.Host); !ok {
				continue
			}
		}
		h.Add(ck, v)
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	w.WriteHeader(res.Status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(res.Body)
	}
	return res.Status
}

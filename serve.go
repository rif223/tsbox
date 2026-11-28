package tsbox

// Incoming HTTP for @tsbox/serve: the host listens, a request becomes the event "request" of one script,
// the script answers with the method "respond". The box itself never gets a network.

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
)

// ErrRouteConflict: another box already has the serve route.
var ErrRouteConflict = errors.New("serve route already used")

var (
	serveLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	servePath  = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)
)

// hopHeaders are never forwarded in either direction (RFC 9110 §7.6.1), nor are the ones tsboxd sets itself.
var hopHeaders = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authenticate": true,
	"Proxy-Authorization": true, "Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
	"Content-Length": true,
}

// ServeOptions configure Engine.HTTPHandler.
type ServeOptions struct {
	// Domain of the host routes: a box with --grant serve:host=bot answers at bot.<Domain>. Empty: only
	// path routes.
	Domain string
	// MaxConcurrent limits the requests of all boxes at the same time (default 256).
	MaxConcurrent int
}

// ServeRoute is the route of a box (BoxStatus does not carry it; see Engine.ServeRoutes).
type ServeRoute struct {
	Box  string `json:"box"`
	Host string `json:"host,omitempty"` // DNS label
	Path string `json:"path,omitempty"`
}

// ServeCount counts answered requests per box and status code (since the engine started).
type ServeCount struct {
	Box   string `json:"box"`
	Code  int    `json:"code"`
	Count uint64 `json:"count"`
}

type serveResponse struct {
	Status  int         `json:"status"`
	Headers [][2]string `json:"headers"`
	Body    []byte      `json:"body"` // base64 in JSON
}

type servePending struct {
	box, script string
	ch          chan serveResponse
}

type serveLimit struct {
	bucket   bucket
	inflight int
	next     int // round robin over the scripts
}

// serveState belongs to the engine.
type serveState struct {
	mu      sync.Mutex
	seq     uint64
	pending map[uint64]*servePending
	limits  map[string]*serveLimit
	counts  map[serveCountKey]uint64
}

type serveCountKey struct {
	box  string
	code int
}

func (st *serveState) count(box string, code int) {
	st.mu.Lock()
	if st.counts == nil {
		st.counts = map[serveCountKey]uint64{}
	}
	st.counts[serveCountKey{box, code}]++
	st.mu.Unlock()
}

// ServeCounts returns the request counters of @tsbox/serve, sorted by box and code.
func (e *Engine) ServeCounts() []ServeCount {
	e.serve.mu.Lock()
	out := make([]ServeCount, 0, len(e.serve.counts))
	for k, n := range e.serve.counts {
		out = append(out, ServeCount{Box: k.box, Code: k.code, Count: n})
	}
	e.serve.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Box != out[j].Box {
			return out[i].Box < out[j].Box
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// serveProvider is the provider of @tsbox/serve: respond hands the answer to the waiting request.
type serveProvider struct{ e *Engine }

func (p serveProvider) ValidateGrants(g sdk.Grants, c sdk.Config) error {
	host, path := g.Value("host"), g.Value("path")
	switch {
	case host == "" && path == "":
		return errors.New("no route: grant serve:host=<label> or serve:path=/<path>")
	case host != "" && path != "":
		return errors.New("grant either serve:host or serve:path, not both")
	case host != "" && !serveLabel.MatchString(host):
		return fmt.Errorf("serve:host %q: a DNS label (a-z, 0-9, -, at most 63 characters)", host)
	case path != "" && (!servePath.MatchString(path) || strings.Contains(path, "/../") || strings.HasSuffix(path, "/..") ||
		strings.Contains(path, "/./") || len(path) > 128):
		return fmt.Errorf("serve:path %q: an absolute path like /hooks/bot (letters, digits, . _ ~ -; no trailing slash)", path)
	case len(g.Values("host")) > 1 || len(g.Values("path")) > 1:
		return errors.New("one serve route per box")
	}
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
	sdk.Method(r, "respond", func(_ context.Context, s sdk.Session, q struct {
		ID      uint64      `json:"id"`
		Status  int         `json:"status"`
		Headers [][2]string `json:"headers"`
		Body    []byte      `json:"body"`
	}) (any, error) {
		if q.Status < 200 || q.Status > 599 {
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
		delete(st.pending, q.ID)
		st.mu.Unlock()
		pr.ch <- serveResponse{Status: q.Status, Headers: q.Headers, Body: q.Body} // buffered (1)
		return map[string]any{}, nil
	})
	return r, nil
}

// routeOf returns the serve route of a specification ("", "" without @tsbox/serve).
func routeOf(spec BoxSpec) (host, path string) {
	for _, u := range spec.SDKs {
		if u.Name == serveSDK {
			if v := u.Grants["host"]; len(v) > 0 {
				host = v[0]
			}
			if v := u.Grants["path"]; len(v) > 0 {
				path = v[0]
			}
		}
	}
	return host, path
}

func pathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// routeConflictLocked reports whether another box (any state) already has the route of spec. Under e.mu.
func (e *Engine) routeConflictLocked(spec BoxSpec) error {
	host, path := routeOf(spec)
	if host == "" && path == "" {
		return nil
	}
	for name, b := range e.boxes {
		if name == spec.Name {
			continue
		}
		oh, op := routeOf(b.spec)
		if host != "" && host == oh {
			return fmt.Errorf("%w: serve:host=%s belongs to box %q", ErrRouteConflict, host, name)
		}
		if path != "" && op != "" && pathsOverlap(path, op) {
			return fmt.Errorf("%w: serve:path=%s overlaps %s of box %q", ErrRouteConflict, path, op, name)
		}
	}
	return nil
}

// ServeRoutes lists the routes of all boxes with @tsbox/serve, sorted by box.
func (e *Engine) ServeRoutes() []ServeRoute {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []ServeRoute
	for name, b := range e.boxes {
		if h, p := routeOf(b.spec); h != "" || p != "" {
			out = append(out, ServeRoute{Box: name, Host: h, Path: p})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Box < out[j].Box })
	return out
}

// findRoute finds the box for a request: host routes by <label>.<domain>, otherwise the longest path route.
func (e *Engine) findRoute(domain, reqHost, reqPath string) (b *Box, pathMode bool) {
	host := strings.ToLower(reqHost)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	label := ""
	if d := strings.ToLower(strings.Trim(domain, ".")); d != "" && strings.HasSuffix(host, "."+d) {
		label = strings.TrimSuffix(host, "."+d)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	best := ""
	for _, cand := range e.boxes {
		h, p := routeOf(cand.spec)
		switch {
		case h != "" && h == label:
			return cand, false
		case p != "" && label == "" && (reqPath == p || strings.HasPrefix(reqPath, p+"/")) && len(p) > len(best):
			b, best = cand, p
		}
	}
	return b, b != nil
}

// HTTPHandler answers requests for the boxes with @tsbox/serve. tsboxd serves it on --serve-addr; an
// embedding application mounts it on a listener of its own. It must never share a listener (or an origin)
// with the tsboxd API or a web UI: the scripts decide what the responses contain.
func (e *Engine) HTTPHandler(o ServeOptions) http.Handler {
	if o.MaxConcurrent <= 0 {
		o.MaxConcurrent = 256
	}
	sem := make(chan struct{}, o.MaxConcurrent)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			serveError(w, http.StatusServiceUnavailable, "too many requests in progress")
			return
		}
		e.serveRequest(w, r, o)
	})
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

func (e *Engine) serveRequest(w http.ResponseWriter, r *http.Request, o ServeOptions) {
	b, pathMode := e.findRoute(o.Domain, r.Host, r.URL.Path)
	if b == nil {
		serveError(w, http.StatusNotFound, "no box for this route")
		return
	}
	box := b.spec.Name
	reply := func(code int, msg string) {
		e.serve.count(box, code)
		serveError(w, code, msg)
	}
	b.mu.Lock()
	a := b.sdks[serveSDK]
	b.mu.Unlock()
	if a == nil {
		reply(http.StatusNotFound, "no box for this route")
		return
	}
	cfg, err := serveLimitsOf(a.config)
	if err != nil {
		reply(http.StatusInternalServerError, "invalid serve configuration")
		return
	}
	if r.Header.Get("Upgrade") != "" {
		reply(http.StatusNotImplemented, "upgrades (WebSocket) are not supported")
		return
	}
	if cfg.token != "" {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(cfg.token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="tsbox"`)
			reply(http.StatusUnauthorized, "missing or wrong token")
			return
		}
	}
	nHeaders := 0
	for _, v := range r.Header {
		nHeaders += len(v)
	}
	if nHeaders > serveMaxHeaders {
		reply(http.StatusRequestHeaderFieldsTooLarge, fmt.Sprintf("more than %d headers", serveMaxHeaders))
		return
	}
	if r.ContentLength > cfg.maxBody {
		reply(http.StatusRequestEntityTooLarge, "body larger than "+manifest.FormatBytes(cfg.maxBody))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cfg.maxBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			reply(http.StatusRequestEntityTooLarge, "body larger than "+manifest.FormatBytes(cfg.maxBody))
		} else {
			reply(http.StatusBadRequest, "reading the body failed")
		}
		return
	}

	// Rate and concurrency of the box, then a script and the request ID.
	st := &e.serve
	st.mu.Lock()
	if st.limits == nil {
		st.limits = map[string]*serveLimit{}
		st.pending = map[uint64]*servePending{}
	}
	lim := st.limits[box]
	if lim == nil {
		lim = &serveLimit{}
		st.limits[box] = lim
	}
	if !lim.bucket.take(cfg.rate, cfg.burst) {
		st.mu.Unlock()
		reply(http.StatusTooManyRequests, "rate limit of the box")
		return
	}
	if lim.inflight >= cfg.concurrency {
		st.mu.Unlock()
		reply(http.StatusServiceUnavailable, "too many requests of the box in progress")
		return
	}
	lim.inflight++
	st.seq++
	id := st.seq
	rr := lim.next
	lim.next++
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		lim.inflight--
		delete(st.pending, id)
		st.mu.Unlock()
	}()

	remote := r.RemoteAddr
	if h, _, err := net.SplitHostPort(remote); err == nil {
		remote = h
	}
	headers := make([][2]string, 0, nHeaders+3)
	for k, vs := range r.Header {
		ck := http.CanonicalHeaderKey(k)
		if hopHeaders[ck] || strings.HasPrefix(ck, "X-Forwarded-") || ck == "Forwarded" {
			continue
		}
		for _, v := range vs {
			headers = append(headers, [2]string{ck, v})
		}
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	headers = append(headers, [2]string{"X-Forwarded-For", remote}, [2]string{"X-Forwarded-Proto", scheme},
		[2]string{"X-Forwarded-Host", r.Host})
	payload, _ := json.Marshal(struct {
		ID      uint64      `json:"id"`
		Method  string      `json:"method"`
		URL     string      `json:"url"`
		Headers [][2]string `json:"headers"`
		Body    string      `json:"body,omitempty"`
		Remote  string      `json:"remote"`
	}{id, r.Method, scheme + "://" + r.Host + r.URL.RequestURI(), headers, base64.StdEncoding.EncodeToString(body), remote})

	ch := make(chan serveResponse, 1)
	b.mu.Lock()
	var cands []*script
	if b.state == BoxRunning {
		for _, name := range b.order {
			s := b.scripts[name]
			if s.run != nil && s.run.subs[serveSDK+":request"] && (s.state == ScriptRunning || s.state == ScriptReady) {
				cands = append(cands, s)
			}
		}
	}
	if len(cands) == 0 {
		b.mu.Unlock()
		reply(http.StatusServiceUnavailable, "the box does not serve right now (not running or no serve() call)")
		return
	}
	s := cands[rr%len(cands)]
	runDone := s.run.ctx.Done()
	st.mu.Lock()
	st.pending[id] = &servePending{box: box, script: s.spec.Name, ch: ch}
	st.mu.Unlock()
	sent := b.sendEventLocked(&proto.Frame{T: proto.TEvent, SIDs: []string{s.spec.Name}, SDK: serveSDK, Name: "request", P: payload})
	b.mu.Unlock()
	if !sent {
		reply(http.StatusServiceUnavailable, "the box is busy (event queue full)")
		return
	}

	timer := time.NewTimer(cfg.timeout)
	defer timer.Stop()
	var res serveResponse
	select {
	case res = <-ch:
	case <-timer.C:
		reply(http.StatusGatewayTimeout, "the script did not answer within "+shortDuration(cfg.timeout))
		return
	case <-runDone:
		reply(http.StatusBadGateway, "the script ended before it answered")
		return
	case <-r.Context().Done():
		e.serve.count(box, 499) // client went away
		return
	}

	h := w.Header()
	for _, kv := range res.Headers {
		ck := http.CanonicalHeaderKey(kv[0])
		if hopHeaders[ck] || ck == "" || (pathMode && ck == "Set-Cookie") {
			continue
		}
		h.Add(ck, kv[1])
	}
	h.Set("X-Content-Type-Options", "nosniff")
	if pathMode {
		// All path routes share one origin: a box must not set cookies or run scripts for the others.
		h.Set("Content-Security-Policy", "sandbox")
	}
	e.serve.count(box, res.Status)
	w.WriteHeader(res.Status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(res.Body)
	}
}

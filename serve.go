package tsbox

// @tsbox/serve: HTTP on the ports of a box (BoxSpec.Ports, tsbox run -p 8101:serve). The engine listens on
// the port while the box runs (ports.go); serve speaks HTTP on its connections, a request becomes the
// event "request" of one script, which answers with the method "respond". The box never gets a network;
// host names, paths and TLS are the business of a reverse proxy in front.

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
	"sort"
	"strings"
	"sync"
	"time"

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

// hopHeaders are never forwarded in either direction (RFC 9110 §7.6.1), nor are the ones tsboxd sets itself.
var hopHeaders = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authenticate": true,
	"Proxy-Authorization": true, "Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
	"Content-Length": true,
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

// serveProvider is the provider of @tsbox/serve: ServePort speaks HTTP on a port of the box, respond hands
// the answer to the waiting request.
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

// ServePort speaks HTTP on the port until the box ends (sdk.PortHandler).
func (p serveProvider) ServePort(ctx context.Context, port sdk.Port) error {
	srv := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p.e.serveRequest(w, r, port) }),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: serveMaxTimeout + time.Minute,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	err := srv.Serve(port.Listener())
	if errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return nil
	}
	return err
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

func (e *Engine) serveRequest(w http.ResponseWriter, r *http.Request, port sdk.Port) {
	box := port.Box().Name
	reply := func(code int, msg string) {
		e.serve.count(box, code)
		serveError(w, code, msg)
	}
	cfg, err := serveLimitsOf(port.Config())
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

	// Rate and concurrency of the box, then the request ID.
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
	ch := make(chan serveResponse, 1)
	pend := &servePending{box: box, ch: ch}
	st.pending[id] = pend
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

	d, err := e.emitServe(port, pend, payload)
	switch {
	case errors.Is(err, sdk.ErrNoScript):
		reply(http.StatusServiceUnavailable, "the box does not serve right now (not running or no serve() call)")
		return
	case err != nil:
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
	case <-d.Done:
		reply(http.StatusBadGateway, "the script ended before it answered")
		return
	case <-r.Context().Done():
		e.serve.count(box, 499) // client went away
		return
	}

	h := w.Header()
	for _, kv := range res.Headers {
		ck := http.CanonicalHeaderKey(kv[0])
		if hopHeaders[ck] || ck == "" {
			continue
		}
		h.Add(ck, kv[1])
	}
	h.Set("X-Content-Type-Options", "nosniff")
	e.serve.count(box, res.Status)
	w.WriteHeader(res.Status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(res.Body)
	}
}

// emitServe delivers the request event and records which script may answer it. The script is recorded
// before the frame is queued, so even an immediate answer finds it.
func (e *Engine) emitServe(port sdk.Port, pend *servePending, payload []byte) (sdk.Delivery, error) {
	if bp, ok := port.(*boxPort); ok {
		return bp.emitWith("request", payload, func(script string) {
			e.serve.mu.Lock()
			pend.script = script
			e.serve.mu.Unlock()
		})
	}
	d, err := port.Emit("request", payload)
	if err == nil {
		e.serve.mu.Lock()
		pend.script = d.Script
		e.serve.mu.Unlock()
	}
	return d, err
}

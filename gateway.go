package tsbox

// The gateway: the one HTTP address of tsboxd for incoming requests. /<box>/… goes to the default endpoint of
// an exposed box, /<box>/<name>/… to its endpoint <name> (serve("name", handler) in the script). The request
// is handed to the box inside tsboxd; boxes keep no network and no ports.

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// GatewayCount counts requests of the gateway per box and status code (since the engine started).
type GatewayCount struct {
	Box   string `json:"box"`
	Code  int    `json:"code"`
	Count uint64 `json:"count"`
}

type gatewayKey struct {
	box  string
	code int
}

type gatewayState struct {
	mu     sync.Mutex
	counts map[gatewayKey]uint64
}

func (g *gatewayState) count(box string, code int) {
	g.mu.Lock()
	if g.counts == nil {
		g.counts = map[gatewayKey]uint64{}
	}
	g.counts[gatewayKey{box, code}]++
	g.mu.Unlock()
}

// GatewayCounts returns the request counters of the gateway, sorted by box and code.
func (e *Engine) GatewayCounts() []GatewayCount {
	g := &e.gateway
	g.mu.Lock()
	out := make([]GatewayCount, 0, len(g.counts))
	for k, n := range g.counts {
		out = append(out, GatewayCount{Box: k.box, Code: k.code, Count: n})
	}
	g.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Box != out[j].Box {
			return out[i].Box < out[j].Box
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// GatewayHandler is the gateway. tsboxd serves it on --gateway; an embedding application mounts it on a
// listener of its own. Unknown or not exposed boxes answer 404, stopped ones 503. All boxes share the
// gateway's origin, so responses lose Set-Cookie and get Content-Security-Policy: sandbox.
func (e *Engine) GatewayHandler() http.Handler {
	sem := make(chan struct{}, 256)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			serveError(w, http.StatusServiceUnavailable, "too many requests in progress")
			return
		}
		// Smuggling: bodies are buffered anyway, so only Content-Length is accepted. A request with
		// Transfer-Encoding (also together with Content-Length, which Go would drop silently) is refused and the
		// connection closed, so nothing pipelined behind it is read with a different framing.
		if len(r.TransferEncoding) > 0 {
			w.Header().Set("Connection", "close")
			serveError(w, http.StatusLengthRequired, "Transfer-Encoding is not accepted, send Content-Length")
			return
		}
		// Go's MaxHeaderBytes allows 4 KiB of slack: count exactly here.
		if n := headerBytes(r); n > GatewayMaxHeaderBytes {
			w.Header().Set("Connection", "close")
			serveError(w, http.StatusRequestHeaderFieldsTooLarge, "request headers larger than 16 KiB")
			return
		}
		// Routes by host and path prefix (tsbox.json "http"); a host claimed by a box never falls back to /<box>/.
		if b, claimed, bad := e.routeFor(normHost(r.Host), r); bad != "" {
			serveError(w, http.StatusBadRequest, bad)
			return
		} else if claimed {
			if b == nil {
				serveError(w, http.StatusNotFound, "no route for this host and path")
				return
			}
			e.gateway.count(b.spec.Name, e.serveTrigger(w, r, b))
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 3)
		name := parts[0]
		if name == "" || !boxName.MatchString(name) {
			serveError(w, http.StatusNotFound, "no box here: use /<box>/")
			return
		}
		b, ok := e.Box(name)
		if !ok || !b.Spec().Expose {
			serveError(w, http.StatusNotFound, "no exposed box "+name)
			return
		}
		// /<box> without the slash: relative links of the box need the directory form.
		if len(parts) == 1 {
			http.Redirect(w, r, "/"+name+"/", http.StatusMovedPermanently)
			return
		}
		b.mu.Lock()
		running := b.state == BoxRunning
		eps := b.endpointsLocked()
		b.mu.Unlock()
		if !running {
			e.gateway.count(name, http.StatusServiceUnavailable)
			serveError(w, http.StatusServiceUnavailable, "box "+name+" does not run")
			return
		}
		// /<box>/<endpoint>/… if a script serves that endpoint, else the default endpoint gets the whole path.
		endpoint, prefix, path := "", "/"+name, "/"+strings.Join(parts[1:], "/")
		if len(parts) > 1 && parts[1] != "" {
			for _, ep := range eps {
				if ep != "" && ep == parts[1] {
					if len(parts) == 2 {
						http.Redirect(w, r, "/"+name+"/"+ep+"/", http.StatusMovedPermanently)
						return
					}
					endpoint, prefix, path = ep, "/"+name+"/"+ep, "/"+parts[2]
				}
			}
		}
		e.gateway.count(name, e.serveRequest(w, r, b, endpoint, prefix, path))
	})
}

// routeMatch reports whether path lies under route (route "/api" covers /api and /api/…, "/api/" /api/…).
func routeMatch(route, path string) bool {
	if route == "/" || path == route {
		return true
	}
	if strings.HasSuffix(route, "/") {
		return strings.HasPrefix(path, route)
	}
	return strings.HasPrefix(path, route+"/")
}

// routeFor finds the box for host and path among boxes with http. claimed: some box claims the host, or a
// host-less route matches (then b is the box or nil). bad: a path the gateway refuses (dot segments,
// empty segments, encoded slashes), so that no two parsers can disagree about the route.
func (e *Engine) routeFor(host string, r *http.Request) (b *Box, claimed bool, bad string) {
	path := r.URL.Path
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.ContainsAny(path, "\\\x00") {
		return nil, false, "invalid path"
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "." || seg == ".." {
			return nil, false, "dot segments are not allowed in the path"
		}
	}
	if rp := strings.ToLower(r.URL.RawPath); strings.Contains(rp, "%2f") || strings.Contains(rp, "%5c") {
		return nil, false, "encoded slashes are not allowed in the path"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	best, bestScore := (*Box)(nil), -1
	hostClaimed := false
	for _, x := range e.boxes {
		h := x.spec.HTTP
		if h == nil {
			continue
		}
		hostScore := 0
		if len(h.Hosts) > 0 {
			hostScore = -1
			for _, p := range h.Hosts {
				if p == host {
					hostScore = 2
				} else if hostMatches(p, host) && hostScore < 1 {
					hostScore = 1
				}
			}
			if hostScore < 0 {
				continue
			}
			hostClaimed = true
		}
		for _, rt := range h.Routes {
			if !routeMatch(rt, path) {
				continue
			}
			if score := hostScore*1000 + len(rt); score > bestScore {
				best, bestScore = x, score
			}
		}
	}
	if hostClaimed && best != nil && len(best.spec.HTTP.Hosts) == 0 {
		best = nil // the host belongs to a box: host-less routes do not apply to it
	}
	return best, hostClaimed || best != nil, ""
}

// serveTrigger hands a routed request to the box's fetch handler, starting the box if it sleeps.
func (e *Engine) serveTrigger(w http.ResponseWriter, r *http.Request, b *Box) int {
	if rl, tenant := e.cfg.httpRules, e.tenantOf(b.spec); rl.tenantRate > 0 && tenant != "" {
		key := tenant
		e.trigMu.Lock()
		if e.tenants == nil {
			e.tenants = map[string]*bucket{}
		}
		bk := e.tenants[key]
		if bk == nil {
			bk = &bucket{}
			e.tenants[key] = bk
		}
		ok := bk.take(rl.tenantRate, max(1, rl.tenantBurs))
		e.trigMu.Unlock()
		if !ok {
			serveError(w, http.StatusTooManyRequests, "rate limit of the tenant")
			return http.StatusTooManyRequests
		}
	}
	t := b.trigState()
	t.inflight.Add(1)
	defer t.inflight.Add(-1)
	t.touch()
	b.mu.Lock()
	running := b.state == BoxRunning
	b.mu.Unlock()
	if !running {
		ctx, cancel := context.WithTimeout(r.Context(), wakeTimeout)
		err := e.wake(ctx, b)
		cancel()
		if err != nil {
			serveError(w, http.StatusServiceUnavailable, "box "+b.spec.Name+" could not be started")
			return http.StatusServiceUnavailable
		}
	}
	if _, ok := b.waitSubscribed(r.Context(), serveSDK, "request", wakeTimeout); !ok {
		serveError(w, http.StatusServiceUnavailable, "box "+b.spec.Name+" does not serve fetch")
		return http.StatusServiceUnavailable
	}
	defer t.touch()
	return e.serveRequest(w, r, b, "", "", r.URL.Path)
}

// GatewayMaxHeaderBytes bounds request line and headers of a gateway request.
const GatewayMaxHeaderBytes = 16 << 10

func headerBytes(r *http.Request) int {
	n := len(r.Method) + len(r.RequestURI) + len(r.Host) + 16
	for k, vs := range r.Header {
		for _, v := range vs {
			n += len(k) + len(v) + 4
		}
	}
	return n
}

package tsbox

// The gateway: the one HTTP address of tsboxd for incoming requests. /<box>/… goes to the default endpoint of
// an exposed box, /<box>/<name>/… to its endpoint <name> (serve("name", handler) in the script). The request
// is handed to the box inside tsboxd; boxes keep no network and no ports.

import (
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

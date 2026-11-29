package tsbox

// Ports of boxes, like docker run -p: the engine listens on a port of the host while the box runs and
// hands the connections to an SDK of the box that implements sdk.PortHandler (serve: HTTP). The box
// itself never gets a network.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/rif223/tsbox/internal/proto"
	"github.com/rif223/tsbox/sdk"
)

// PortSpec publishes a port of the host for a box: Host is the port (0 = the next free one of the
// allowed range, chosen when the box is created), SDK the target that takes its connections.
type PortSpec struct {
	Host int    `json:"host"`
	SDK  string `json:"sdk"`
}

func (p PortSpec) String() string {
	h := "auto"
	if p.Host != 0 {
		h = strconv.Itoa(p.Host)
	}
	return h + ":" + p.SDK
}

// ParsePort reads "8101:serve" or "auto:serve" (tsbox run -p, "ports" in tsbox.json).
func ParsePort(s string) (PortSpec, error) {
	h, target, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || target == "" {
		return PortSpec{}, fmt.Errorf("port %q: expected <port>:<sdk>, e.g. 8101:serve or auto:serve", s)
	}
	p := PortSpec{SDK: target}
	if h != "auto" {
		n, err := strconv.Atoi(h)
		if err != nil || n < 1 || n > 65535 {
			return PortSpec{}, fmt.Errorf("port %q: %q is no port (1 to 65535, or auto)", s, h)
		}
		p.Host = n
	}
	return p, nil
}

// ParsePortRange reads "8100-8199" or a single port "8101".
func ParsePortRange(s string) (min, max int, err error) {
	lo, hi, ok := strings.Cut(strings.TrimSpace(s), "-")
	if !ok {
		hi = lo
	}
	if min, err = strconv.Atoi(strings.TrimSpace(lo)); err == nil {
		max, err = strconv.Atoi(strings.TrimSpace(hi))
	}
	if err != nil || min < 1 || max > 65535 || min > max {
		return 0, 0, fmt.Errorf("port range %q: expected e.g. 8100-8199 (1 to 65535)", s)
	}
	return min, max, nil
}

// ErrPortConflict: another box already has the port.
var ErrPortConflict = errors.New("port already used")

// portRange is where boxes may get ports (WithPorts).
type portRange struct {
	bind     string
	min, max int
}

// maxConnsPerPort limits the connections of one port open at the same time.
const maxConnsPerPort = 256

// WithPorts turns on ports for boxes (BoxSpec.Ports, tsbox run -p): only ports in [min, max] are allowed,
// bound to bind (e.g. 127.0.0.1; 0.0.0.0 = every interface). Without it boxes with ports are refused.
func WithPorts(bind string, min, max int) Option {
	return func(c *config) { c.ports = portRange{bind: bind, min: min, max: max} }
}

// PortRoute is a port of a box (see Engine.Ports).
type PortRoute struct {
	Box  string `json:"box"`
	Port int    `json:"port"`
	SDK  string `json:"sdk"`
}

// Ports lists the ports of all boxes, sorted by port.
func (e *Engine) Ports() []PortRoute {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []PortRoute
	for name, b := range e.boxes {
		for _, p := range b.spec.Ports {
			out = append(out, PortRoute{Box: name, Port: p.Host, SDK: p.SDK})
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Port < out[j-1].Port; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// checkPortsLocked validates the ports of spec against the allowed range and the other boxes, and chooses
// auto ports. Under e.mu (Create, Update). It changes spec.Ports.
func (e *Engine) checkPortsLocked(spec *BoxSpec, active map[string]*activeSDK) error {
	if len(spec.Ports) == 0 {
		return nil
	}
	pr := e.cfg.ports
	if pr.max == 0 {
		return errors.New("ports are off (tsbox daemon --ports 8100-8199)")
	}
	taken := map[int]string{}
	for name, b := range e.boxes {
		if name == spec.Name {
			continue
		}
		for _, p := range b.spec.Ports {
			taken[p.Host] = name
		}
	}
	own := map[int]bool{}
	for i := range spec.Ports {
		p := &spec.Ports[i]
		a := active[p.SDK]
		if a == nil {
			return fmt.Errorf("port %s: SDK %q is not active in the box", p, p.SDK)
		}
		if _, ok := a.provider.(sdk.PortHandler); !ok {
			return fmt.Errorf("port %s: SDK %q cannot take ports", p, p.SDK)
		}
		if p.Host == 0 {
			continue
		}
		if p.Host < pr.min || p.Host > pr.max {
			return fmt.Errorf("port %d: allowed are %d to %d", p.Host, pr.min, pr.max)
		}
		if other, ok := taken[p.Host]; ok {
			return fmt.Errorf("%w: port %d belongs to box %q", ErrPortConflict, p.Host, other)
		}
		own[p.Host] = true
	}
	for i := range spec.Ports {
		p := &spec.Ports[i]
		if p.Host != 0 {
			continue
		}
		for n := pr.min; n <= pr.max; n++ {
			if _, used := taken[n]; !used && !own[n] {
				p.Host, own[n] = n, true
				break
			}
		}
		if p.Host == 0 {
			return fmt.Errorf("port auto:%s: no free port left in %d to %d", p.SDK, pr.min, pr.max)
		}
	}
	return nil
}

// boxPorts are the open ports of a box (one run).
type boxPorts struct {
	cancel context.CancelFunc
	lns    []net.Listener
	wg     sync.WaitGroup
}

// openPorts listens on the ports of a box and starts the SDKs' ServePort; no-op without ports or if they
// are open already. opened reports whether this call opened them.
func (e *Engine) openPorts(b *Box) (opened bool, err error) {
	if len(b.spec.Ports) == 0 {
		return false, nil
	}
	pr := e.cfg.ports
	e.portsMu.Lock()
	defer e.portsMu.Unlock()
	if e.open == nil {
		e.open = map[string]*boxPorts{}
	}
	if e.open[b.spec.Name] != nil {
		return false, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	bp := &boxPorts{cancel: cancel}
	for _, ps := range b.spec.Ports {
		if pr.max == 0 || ps.Host < pr.min || ps.Host > pr.max {
			bp.close()
			return false, fmt.Errorf("port %d: not in the allowed range (tsbox daemon --ports)", ps.Host)
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(pr.bind, strconv.Itoa(ps.Host)))
		if err != nil {
			bp.close()
			return false, fmt.Errorf("port %d: %w", ps.Host, err)
		}
		bp.lns = append(bp.lns, ln)
		b.mu.Lock()
		a := b.sdks[ps.SDK]
		b.mu.Unlock()
		h, _ := a.provider.(sdk.PortHandler)
		port := &boxPort{b: b, a: a, num: ps.Host, ln: limitListener(ln, maxConnsPerPort)}
		bp.wg.Add(1)
		go func() {
			defer bp.wg.Done()
			if err := h.ServePort(ctx, port); err != nil && ctx.Err() == nil {
				e.cfg.logger.Warn("port handler ended", "box", b.spec.Name, "port", port.num, "sdk", a.m.Name, "err", err)
			}
		}()
	}
	e.open[b.spec.Name] = bp
	return true, nil
}

// closePorts closes the ports of a box (no-op without open ones) and waits for the SDKs' ServePort.
func (e *Engine) closePorts(name string) {
	e.portsMu.Lock()
	bp := e.open[name]
	delete(e.open, name)
	e.portsMu.Unlock()
	if bp != nil {
		bp.close()
	}
}

func (bp *boxPorts) close() {
	bp.cancel()
	for _, ln := range bp.lns {
		_ = ln.Close()
	}
	bp.wg.Wait()
}

// closeAllPorts closes every open port (Engine.Close).
func (e *Engine) closeAllPorts() {
	e.portsMu.Lock()
	names := make([]string, 0, len(e.open))
	for n := range e.open {
		names = append(names, n)
	}
	e.portsMu.Unlock()
	for _, n := range names {
		e.closePorts(n)
	}
}

// boxPort implements sdk.Port.
type boxPort struct {
	b   *Box
	a   *activeSDK
	num int
	ln  net.Listener

	mu   sync.Mutex
	next int // round robin over the scripts
}

func (p *boxPort) Box() sdk.BoxRef {
	return sdk.BoxRef{Name: p.b.spec.Name, Storage: p.b.spec.Storage, Labels: p.b.spec.Labels}
}
func (p *boxPort) Number() int            { return p.num }
func (p *boxPort) Config() sdk.Config     { return p.a.config }
func (p *boxPort) Listener() net.Listener { return p.ln }
func (p *boxPort) Logger() *slog.Logger {
	return p.b.e.cfg.logger.With("sdk", p.a.m.Name, "box", p.b.spec.Name, "port", p.num)
}

func (p *boxPort) Emit(event string, payload any) (sdk.Delivery, error) {
	return p.emitWith(event, payload, nil)
}

// emitWith is Emit; before (if set) learns the chosen script before the event is queued.
func (p *boxPort) emitWith(event string, payload any, before func(script string)) (sdk.Delivery, error) {
	if _, ok := p.a.m.Events[event]; !ok {
		return sdk.Delivery{}, sdk.ErrUnknownEvent
	}
	raw, ok := payload.([]byte)
	if !ok {
		var err error
		if raw, err = json.Marshal(payload); err != nil {
			return sdk.Delivery{}, err
		}
	}
	b := p.b
	key := p.a.m.Name + ":" + event
	b.mu.Lock()
	defer b.mu.Unlock()
	var cands []*script
	if b.state == BoxRunning {
		for _, name := range b.order {
			s := b.scripts[name]
			if s.run != nil && s.run.subs[key] && (s.state == ScriptRunning || s.state == ScriptReady) {
				cands = append(cands, s)
			}
		}
	}
	if len(cands) == 0 {
		return sdk.Delivery{}, sdk.ErrNoScript
	}
	p.mu.Lock()
	s := cands[p.next%len(cands)]
	p.next++
	p.mu.Unlock()
	if before != nil {
		before(s.spec.Name)
	}
	if !b.sendEventLocked(&proto.Frame{T: proto.TEvent, SIDs: []string{s.spec.Name}, SDK: p.a.m.Name, Name: event, P: raw}) {
		return sdk.Delivery{}, sdk.ErrQueueFull
	}
	return sdk.Delivery{Script: s.spec.Name, Done: s.run.ctx.Done()}, nil
}

// limitListener allows at most n connections open at the same time; Accept waits for a free slot.
func limitListener(ln net.Listener, n int) net.Listener {
	return &limitedListener{Listener: ln, sem: make(chan struct{}, n)}
}

type limitedListener struct {
	net.Listener
	sem chan struct{}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	l.sem <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &limitedConn{Conn: c, release: func() { <-l.sem }}, nil
}

type limitedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// normalizePorts checks the ports of a specification and activates their SDKs, like -p does for the user:
// a box with -p 8101:serve needs no --sdk serve of its own.
func normalizePorts(s *BoxSpec) error {
	if len(s.Ports) == 0 {
		return nil
	}
	s.Ports = append([]PortSpec(nil), s.Ports...)
	seen := map[int]bool{}
	for _, p := range s.Ports {
		switch {
		case p.SDK == "":
			return fmt.Errorf("port %s: SDK missing (e.g. %d:serve)", p, p.Host)
		case p.Host < 0 || p.Host > 65535:
			return fmt.Errorf("port %d: outside 1 to 65535", p.Host)
		case p.Host != 0 && seen[p.Host]:
			return fmt.Errorf("port %d given twice", p.Host)
		}
		seen[p.Host] = true
		has := false
		for _, u := range s.SDKs {
			has = has || u.Name == p.SDK
		}
		if !has {
			s.SDKs = append(append([]SDKUse(nil), s.SDKs...), SDKUse{Name: p.SDK})
		}
	}
	return nil
}

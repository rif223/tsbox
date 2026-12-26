package daemon

import (
	"net"
	"sync"
)

// limitListener caps the open connections of the gateway in total and per client address, so that slow
// clients (Slowloris) cannot use up the daemon's file descriptors. Connections over a limit are closed at
// once. 0 = no limit.
func limitListener(ln net.Listener, total, perIP int) net.Listener {
	if total <= 0 && perIP <= 0 {
		return ln
	}
	return &limitedListener{Listener: ln, total: total, perIP: perIP, byIP: map[string]int{}}
}

type limitedListener struct {
	net.Listener
	total, perIP int
	mu           sync.Mutex
	n            int
	byIP         map[string]int
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		l.mu.Lock()
		if (l.total > 0 && l.n >= l.total) || (l.perIP > 0 && l.byIP[ip] >= l.perIP) {
			l.mu.Unlock()
			_ = c.Close()
			continue
		}
		l.n++
		l.byIP[ip]++
		l.mu.Unlock()
		return &limitedConn{Conn: c, l: l, ip: ip}, nil
	}
}

type limitedConn struct {
	net.Conn
	l    *limitedListener
	ip   string
	once sync.Once
}

func (c *limitedConn) Close() error {
	c.once.Do(func() {
		c.l.mu.Lock()
		c.l.n--
		if c.l.byIP[c.ip]--; c.l.byIP[c.ip] <= 0 {
			delete(c.l.byIP, c.ip)
		}
		c.l.mu.Unlock()
	})
	return c.Conn.Close()
}

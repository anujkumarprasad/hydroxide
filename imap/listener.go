package imap

import (
	"net"
	"sync"

	"github.com/emersion/go-imap"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/metrics"
)

// Listener lets the IMAP backend close the transport for a specific login.
// go-imap only gives backend.Login the addresses, not the connection itself.
// Wrap this listener in TLS (not the reverse) so TLS remains visible to go-imap.
type Listener struct {
	net.Listener
	mu         sync.Mutex
	conns      map[[2]string]*trackedConn
	restricted bool
}

type trackedConn struct {
	net.Conn
	listener *Listener
	key      [2]string
	done     chan struct{}
	once     sync.Once
	gate     *auth.Gate
}

func NewListener(l net.Listener) *Listener {
	return &Listener{Listener: l, conns: make(map[[2]string]*trackedConn)}
}

func NewRestrictedListener(l net.Listener) *Listener {
	tracked := NewListener(l)
	tracked.restricted = true
	return tracked
}

type routedConn struct {
	net.Conn
	gate *auth.Gate
}

type routedListener struct {
	net.Listener
	gate *auth.Gate
}

// Route tags accepted connections with the originating listener's policy.
func Route(l net.Listener, gate *auth.Gate) net.Listener {
	return &routedListener{Listener: l, gate: gate}
}

func (l *routedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &routedConn{Conn: c, gate: l.gate}, nil
}

func addrKey(local, remote net.Addr) [2]string {
	return [2]string{local.String(), remote.String()}
}

func (l *Listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	t := &trackedConn{Conn: c, listener: l, key: addrKey(c.LocalAddr(), c.RemoteAddr()), done: make(chan struct{})}
	if r, ok := c.(*routedConn); ok {
		t.gate = r.gate
	}
	l.mu.Lock()
	l.conns[t.key] = t
	l.mu.Unlock()
	return t, nil
}

func (l *Listener) allows(info *imap.ConnInfo, username string) bool {
	if !l.restricted {
		return true
	}
	if info == nil {
		return false
	}
	l.mu.Lock()
	c := l.conns[addrKey(info.LocalAddr, info.RemoteAddr)]
	l.mu.Unlock()
	return c != nil && c.gate != nil && c.gate.Allows(username)
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		l := c.listener
		l.mu.Lock()
		if l.conns[c.key] == c {
			delete(l.conns, c.key)
		}
		l.mu.Unlock()
		close(c.done)
	})
	return c.Conn.Close()
}

func (l *Listener) watch(info *imap.ConnInfo, username string, revoked <-chan struct{}) bool {
	if info == nil {
		return false
	}
	l.mu.Lock()
	c := l.conns[addrKey(info.LocalAddr, info.RemoteAddr)]
	l.mu.Unlock()
	if c == nil || (l.restricted && c.gate == nil) {
		return false
	}
	stop, allowed := c.gate.Watch(username, func() { _ = c.Close() })
	if !allowed {
		return false
	}
	metrics.IMAPSessions.Add(1)
	go func() {
		defer stop()
		defer metrics.IMAPSessions.Add(-1)
		select {
		case <-revoked:
			_ = c.Close()
		case <-c.done:
		}
	}()
	return true
}

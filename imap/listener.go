package imap

import (
	"net"
	"sync"

	"github.com/emersion/go-imap"
)

// Listener lets the IMAP backend close the transport for a specific login.
// go-imap only gives backend.Login the addresses, not the connection itself.
// Wrap this listener in TLS (not the reverse) so TLS remains visible to go-imap.
type Listener struct {
	net.Listener
	mu    sync.Mutex
	conns map[[2]string]*trackedConn
}

type trackedConn struct {
	net.Conn
	listener *Listener
	key      [2]string
	done     chan struct{}
	once     sync.Once
}

func NewListener(l net.Listener) *Listener {
	return &Listener{Listener: l, conns: make(map[[2]string]*trackedConn)}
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
	l.mu.Lock()
	l.conns[t.key] = t
	l.mu.Unlock()
	return t, nil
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

func (l *Listener) watch(info *imap.ConnInfo, revoked <-chan struct{}) {
	l.mu.Lock()
	c := l.conns[addrKey(info.LocalAddr, info.RemoteAddr)]
	l.mu.Unlock()
	if c != nil {
		go func() {
			select {
			case <-revoked:
				_ = c.Close()
			case <-c.done:
			}
		}()
	}
}

package main

import (
	"net"
	"sync"
)

type accepted struct {
	conn net.Conn
	err  error
}

// combineListeners lets one IMAP server own all connections and mailbox
// updates, including when the same account is allowed on multiple endpoints.
func combineListeners(listeners []net.Listener) net.Listener {
	l := &combinedListener{listeners: listeners, incoming: make(chan accepted), done: make(chan struct{})}
	for _, listener := range listeners {
		go l.accept(listener)
	}
	return l
}

type combinedListener struct {
	listeners []net.Listener
	incoming  chan accepted
	done      chan struct{}
	once      sync.Once
}

func (l *combinedListener) accept(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		select {
		case l.incoming <- accepted{conn, err}:
		case <-l.done:
			if conn != nil {
				conn.Close()
			}
			return
		}
		if err != nil {
			return
		}
	}
}

func (l *combinedListener) Accept() (net.Conn, error) {
	select {
	case next := <-l.incoming:
		return next.conn, next.err
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *combinedListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		for _, listener := range l.listeners {
			listener.Close()
		}
	})
	return nil
}

func (l *combinedListener) Addr() net.Addr { return l.listeners[0].Addr() }

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"slices"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/config"
	"github.com/emersion/hydroxide/events"
	imapbackend "github.com/emersion/hydroxide/imap"
)

type boundEndpoint struct {
	name string
	config.Endpoint
	net.Listener
}

func bindEndpoints(a *config.Access, disabled map[string]bool) ([]boundEndpoint, error) {
	var endpoints []boundEndpoint
	for _, name := range slices.Sorted(maps.Keys(a.Endpoints)) {
		e := a.Endpoints[name]
		if disabled[e.Protocol] {
			continue
		}
		l, err := net.Listen("tcp", e.Address)
		if err != nil {
			for _, bound := range endpoints {
				bound.Close()
			}
			return nil, fmt.Errorf("bind endpoint %q: %w", name, err)
		}
		endpoints = append(endpoints, boundEndpoint{name: name, Endpoint: e, Listener: l})
	}
	if len(endpoints) == 0 {
		return nil, errors.New("no enabled group-only endpoints; add an endpoint or explicitly restore default listeners")
	}
	return endpoints, nil
}

func serveManaged(ctx context.Context, a *config.Access, disabled map[string]bool, healthAddr string, debug bool, m *auth.Manager, tlsConfig *tls.Config) error {
	endpoints, err := bindEndpoints(a, disabled)
	if err != nil {
		return err
	}
	defer func() {
		for _, bound := range endpoints {
			bound.Close()
		}
	}()
	return serveBoundEndpoints(ctx, a, endpoints, healthAddr, debug, m, tlsConfig)
}

func serveBoundEndpoints(ctx context.Context, a *config.Access, endpoints []boundEndpoint, healthAddr string, debug bool, m *auth.Manager, tlsConfig *tls.Config) error {
	done := make(chan error, len(endpoints)+1)
	ev := events.NewManager()
	var imapListeners []net.Listener
	for _, e := range endpoints {
		allow := func(username string) bool { return a.Allows(e.Group, username) }
		log.Printf("%s endpoint %q listening on %s (group %q)", e.Protocol, e.name, e.Addr(), e.Group)
		switch e.Protocol {
		case "imap":
			imapListeners = append(imapListeners, imapbackend.Route(e.Listener, allow))
		case "smtp":
			s := newSMTPServer(debug, auth.Restrict(m, allow), tlsConfig)
			l := e.Listener
			if tlsConfig != nil {
				l = tls.NewListener(l, tlsConfig)
			}
			go func() { done <- s.Serve(l) }()
		case "carddav":
			s := newCardDAVServer(auth.Restrict(m, allow), ev, tlsConfig)
			go func() {
				if tlsConfig != nil {
					done <- s.ServeTLS(e.Listener, "", "")
				} else {
					done <- s.Serve(e.Listener)
				}
			}()
		}
	}
	if len(imapListeners) != 0 {
		l := combineListeners(imapListeners)
		defer l.Close()
		tracked := imapbackend.NewRestrictedListener(l)
		go func() { done <- serveIMAP(tracked, debug, m, ev, tlsConfig) }()
	}
	if healthAddr != "" {
		go func() { done <- listenAndServeHealth(healthAddr) }()
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		return err
	}
}

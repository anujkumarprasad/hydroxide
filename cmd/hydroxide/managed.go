package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/config"
	"github.com/emersion/hydroxide/events"
	imapbackend "github.com/emersion/hydroxide/imap"
	smtpbackend "github.com/emersion/hydroxide/smtp"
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
	if len(endpoints) == 0 && a.Managed {
		return nil, errors.New("no enabled group-only endpoints; add an endpoint or explicitly restore default listeners")
	}
	return endpoints, nil
}

func serveConfigured(ctx context.Context, a *config.Access, disabled map[string]bool, healthAddr string, m *auth.Manager, tlsConfig *tls.Config, requireEncryption bool) error {
	endpoints, err := bindEndpoints(a, disabled)
	if err != nil {
		return err
	}
	defer func() {
		for _, bound := range endpoints {
			bound.Close()
		}
	}()
	var health net.Listener
	if healthAddr != "" {
		health, err = net.Listen("tcp", healthAddr)
		if err != nil {
			return fmt.Errorf("bind health endpoint: %w", err)
		}
		defer health.Close()
	}
	if len(endpoints) == 0 && health == nil {
		return errors.New("no enabled listeners")
	}
	return serveBoundEndpoints(ctx, a, endpoints, health, m, tlsConfig, requireEncryption)
}

type endpointGate struct {
	endpoint boundEndpoint
	gate     *auth.Gate
}

func watchEndpointPolicy(ctx context.Context, gates []endpointGate) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a, err := config.LoadAccess()
			if err != nil {
				log.Printf("Cannot reload group policy; keeping last applied policy: %v", err)
				continue
			}
			for _, route := range gates {
				e := route.endpoint
				current, ok := a.Endpoints[e.name]
				active := a.Managed && ok && current.Protocol == e.Protocol && current.Address == e.Address
				group := ""
				if active {
					group = current.Group
				}
				route.gate.SetMembers(a.Groups[group])
				updateRuntimeEndpoint(ctx, e, group, active)
			}
		}
	}
}

func serveBoundEndpoints(ctx context.Context, a *config.Access, endpoints []boundEndpoint, health net.Listener, m *auth.Manager, tlsConfig *tls.Config, requireEncryption bool) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, len(endpoints)+1)
	ev := events.NewManager()
	var imapListeners []net.Listener
	var gates []endpointGate
	for _, e := range endpoints {
		var gate *auth.Gate
		if a.Managed {
			gate = auth.NewGate(a.Groups[e.Group])
			gates = append(gates, endpointGate{e, gate})
		}
		updateRuntimeEndpoint(ctx, e, e.Group, true)
		log.Printf("%s endpoint %q listening on %s (group %q)", e.Protocol, e.name, e.Addr(), e.Group)
		switch e.Protocol {
		case "imap":
			l := e.Listener
			if gate != nil {
				l = imapbackend.Route(l, gate)
			}
			imapListeners = append(imapListeners, l)
		case "smtp":
			s := newSMTPServer(m, tlsConfig, smtpbackend.Options{Gate: gate, RequireEncryption: requireEncryption})
			l := e.Listener
			if tlsConfig != nil {
				l = tls.NewListener(l, tlsConfig)
			}
			go func() { done <- s.Serve(l) }()
		case "carddav":
			s := newCardDAVServer(auth.Restrict(m, gate.Allows), ev, tlsConfig)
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
		tracked := imapbackend.NewListener(l)
		if a.Managed {
			tracked = imapbackend.NewRestrictedListener(l)
		}
		go func() { done <- serveIMAP(tracked, m, ev, tlsConfig) }()
	}
	if health != nil {
		s := &http.Server{Handler: healthHandler(ctx), ReadHeaderTimeout: 5 * time.Second}
		defer s.Close()
		go func() { done <- s.Serve(health) }()
	}
	setRuntimeReady(ctx)
	if len(gates) != 0 {
		go watchEndpointPolicy(ctx, gates)
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		return err
	}
}

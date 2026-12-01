package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/config"
	"github.com/emersion/hydroxide/metrics"
)

func TestAccessCommands(t *testing.T) {
	isolatedTestConfig(t)
	addTestAccount(t, "alice")
	addTestAccount(t, "bob")
	cli := func(args ...string) string {
		t.Helper()
		return requireTestCLI(t, args...)
	}
	reject := func(want string, args ...string) {
		t.Helper()
		if out, err := testCLI(args...); err == nil || !strings.Contains(out, want) {
			t.Fatalf("%v: expected %q, got %q (%v)", args, want, out, err)
		}
	}
	cli("group", "create", "team")
	cli("group", "create", "private")
	reject("no saved account", "group", "add", "team", "alice", "missing")
	if out := cli("group", "show", "team"); !strings.Contains(out, "0 member(s)") {
		t.Fatal(out)
	}
	cli("group", "add", "team", "alice", "bob", "alice")
	cli("group", "add", "private", "alice")
	cli("endpoint", "add", "team-imap", "imap", "127.0.0.1:2143", "team")
	reject("same address", "endpoint", "add", "duplicate", "smtp", "127.0.0.1:2143", "private")
	reject("unknown group", "endpoint", "set-group", "team-imap", "missing")
	reject("used by endpoint", "group", "delete", "team")
	reject("run hydroxide serve", "imap")
	reject("run hydroxide serve", "smtp")
	reject("run hydroxide serve", "carddav")
	if out := cli("account", "show", "bob"); !strings.Contains(out, "team-imap") {
		t.Fatal(out)
	}
	cli("endpoint", "set-group", "team-imap", "private")
	if out := cli("account", "show", "bob"); strings.Contains(out, "team-imap") {
		t.Fatal(out)
	}
	cli("group", "remove", "team", "bob")
	if out := cli("group", "show", "team"); !strings.Contains(out, "1 member(s)") || strings.Contains(out, "bob") {
		t.Fatal(out)
	}
	cli("account", "remove", "bob")
	if out := cli("account", "list"); strings.Contains(out, "bob") {
		t.Fatal(out)
	}
	cli("endpoint", "remove", "team-imap")
	if out := cli("endpoint", "list"); !strings.Contains(out, "default listeners are disabled") {
		t.Fatal(out)
	}
	reject("no enabled group-only endpoints", "serve")
	cli("endpoint", "use-defaults")
	if out := cli("endpoint", "list"); !strings.Contains(out, "Default listeners enabled") {
		t.Fatal(out)
	}
	cli("group", "delete", "team")
}

func TestGroupOnlyNetworkListeners(t *testing.T) {
	t.Run("plain", func(t *testing.T) { testGroupOnlyNetworkListeners(t, nil, nil) })
	t.Run("TLS", func(t *testing.T) {
		fixture := httptest.NewTLSServer(http.NotFoundHandler())
		defer fixture.Close()
		roots := x509.NewCertPool()
		roots.AddCert(fixture.Certificate())
		testGroupOnlyNetworkListeners(t, fixture.TLS.Clone(), &tls.Config{RootCAs: roots})
	})
}

func testGroupOnlyNetworkListeners(t *testing.T, serverTLS, clientTLS *tls.Config) {
	t.Helper()
	isolatedTestConfig(t)
	alice := addTestAccount(t, "alice")
	bob := addTestAccount(t, "bob")
	a := &config.Access{
		Managed:   true,
		Endpoints: make(map[string]config.Endpoint),
		Groups: map[string][]string{
			"only-alice": {"alice"},
			"only-bob":   {"bob"},
			"shared":     {"alice", "bob"},
		},
	}
	var endpoints []boundEndpoint
	bind := func(protocol, group string) string {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		addr := l.Addr().String()
		name := group + "-" + protocol
		e := config.Endpoint{Protocol: protocol, Address: addr, Group: group}
		a.Endpoints[name] = e
		endpoints = append(endpoints, boundEndpoint{name, e, l})
		return addr
	}
	ai, bi, shared := bind("imap", "only-alice"), bind("imap", "only-bob"), bind("imap", "shared")
	as, bs := bind("smtp", "only-alice"), bind("smtp", "only-bob")
	card := bind("carddav", "only-bob")
	if err := config.UpdateAccess(func(next *config.Access) error { *next = *a; return nil }); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	m := auth.NewManager(newTestAPI(t))
	go m.Watch(ctx)
	rt := &runtimeState{endpoints: make(map[string]liveEndpoint)}
	ctx = context.WithValue(ctx, runtimeKey{}, rt)
	status, err := statusListener("serve", m, rt)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer status.Close()
	done := make(chan error, 1)
	go func() { done <- serveBoundEndpoints(ctx, a, endpoints, nil, m, serverTLS, false) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("managed server did not stop")
		}
	}()
	dial := func(addr string) *testMailConn {
		t.Helper()
		dialer := &net.Dialer{Timeout: 15 * time.Second}
		var c net.Conn
		var err error
		if clientTLS != nil {
			c, err = tls.DialWithDialer(dialer, "tcp", addr, clientTLS)
		} else {
			c, err = dialer.Dial("tcp", addr)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return &testMailConn{t, c, bufio.NewReader(c)}
	}
	loginIMAP := func(addr, user, pass, want string) *testMailConn {
		t.Helper()
		c := dial(addr)
		c.expect("* OK")
		c.send("a LOGIN %s %s", user, pass)
		for {
			if line := c.expect(""); strings.HasPrefix(line, "a ") {
				if !strings.HasPrefix(line, want) {
					t.Fatalf("IMAP %s as %s: got %q, want %q", addr, user, line, want)
				}
				break
			}
		}
		return c
	}
	loginSMTP := func(addr, user, pass, want string) *testMailConn {
		t.Helper()
		c := dial(addr)
		c.expect("220 ")
		c.send("EHLO localhost")
		for !strings.HasPrefix(c.expect("250"), "250 ") {
		}
		c.send("AUTH PLAIN %s", base64.StdEncoding.EncodeToString([]byte("\x00"+user+"\x00"+pass)))
		c.expect(want)
		return c
	}
	loginCardDAV := func(user, pass string, want int) {
		t.Helper()
		scheme := "http://"
		if clientTLS != nil {
			scheme = "https://"
		}
		r, err := http.NewRequest("OPTIONS", scheme+card+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.SetBasicAuth(user, pass)
		client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: clientTLS, DisableKeepAlives: true}}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("CardDAV as %s: got %d, want %d", user, resp.StatusCode, want)
		}
	}
	aliceConn := loginIMAP(ai, "alice", alice, "a OK")
	defer aliceConn.c.Close()
	bobConn := loginIMAP(bi, "bob", bob, "a OK")
	defer bobConn.c.Close()
	loginIMAP(ai, "bob", bob, "a NO").c.Close()
	loginIMAP(bi, "alice", alice, "a NO").c.Close()
	// A user allowed on two ports can use both simultaneously.
	sharedAlice := loginIMAP(shared, "alice", alice, "a OK")
	defer sharedAlice.c.Close()
	sharedBob := loginIMAP(shared, "bob", bob, "a OK")
	defer sharedBob.c.Close()
	aliceSMTP := loginSMTP(as, "alice", alice, "235 ")
	defer aliceSMTP.c.Close()
	loginSMTP(as, "bob", bob, "535 ").c.Close()
	bobSMTP := loginSMTP(bs, "bob", bob, "235 ")
	defer bobSMTP.c.Close()
	loginSMTP(bs, "alice", alice, "535 ").c.Close()
	loginCardDAV("alice", alice, http.StatusUnauthorized)
	loginCardDAV("bob", bob, http.StatusNoContent)
	sharedAlice.send("z EXAMINE INBOX")
	for !strings.HasPrefix(sharedAlice.expect(""), "z OK") {
	}
	if out := requireTestCLI(t, "doctor"); !strings.Contains(out, "(serve): ready") || !strings.Contains(out, "group \"shared\") — active") {
		t.Fatal(out)
	}
	if out := requireTestCLI(t, "metrics"); !strings.Contains(out, `"inbox_open"`) || strings.Contains(out, alice) || strings.Contains(out, "only-alice") {
		t.Fatal("unexpected private metrics output")
	}
	if clientTLS == nil {
		t.Setenv("HYDROXIDE_BRIDGE_PASS", alice)
		if out := requireTestCLI(t, "bench", "-addr", shared, "-n", "2", "-concurrency", "1", "alice"); !strings.Contains(out, "Completed 2/2") {
			t.Fatal(out)
		}
	}

	requireTestCLI(t, "group", "remove", "only-alice", "alice")
	aliceConn.expectDisconnect()
	aliceSMTP.expectDisconnect()
	loginIMAP(ai, "alice", alice, "a NO").c.Close()
	loginSMTP(as, "alice", alice, "535 ").c.Close()
	sharedAlice.send("b NOOP")
	sharedAlice.expect("b OK")
	bobConn.send("b NOOP")
	bobConn.expect("b OK")
	bobSMTP.send("NOOP")
	bobSMTP.expect("250 ")
}

func TestSlowIMAPLoginDoesNotBlockOtherAccount(t *testing.T) {
	isolatedTestConfig(t)
	alice, bob := addTestAccount(t, "alice"), addTestAccount(t, "bob")
	started, release := make(chan struct{}), make(chan struct{})
	m := auth.NewManager(newTestAPIWithHook(t, func(r *http.Request) {
		if r.URL.Path == "/labels" && r.Header.Get("Authorization") == "Bearer alice" {
			close(started)
			<-release
		}
	}))
	defer close(release)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Watch(ctx)
	go serveBoundEndpoints(ctx, &config.Access{}, []boundEndpoint{{"imap", config.Endpoint{Protocol: "imap"}, l}}, nil, m, nil, false)
	login := func(user, pass string) *testMailConn {
		t.Helper()
		c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		conn := &testMailConn{t, c, bufio.NewReader(c)}
		conn.expect("* OK")
		conn.send("a LOGIN %s %s", user, pass)
		return conn
	}
	login("alice", alice)
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("Alice never reached the slow API call")
	}
	c := login("bob", bob)
	for {
		if line := c.expect(""); strings.HasPrefix(line, "a ") {
			if !strings.HasPrefix(line, "a OK") {
				t.Fatalf("Bob login failed: %q", line)
			}
			break
		}
	}
	if metrics.IMAPSessions.Load() < 1 {
		t.Fatal("active login not reflected in metrics")
	}
}

func TestDoctorReportsBindConflict(t *testing.T) {
	isolatedTestConfig(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	requireTestCLI(t, "group", "create", "private")
	requireTestCLI(t, "endpoint", "add", "private-imap", "imap", l.Addr().String(), "private")
	out, err := testCLI("doctor")
	if err == nil || !strings.Contains(out, fmt.Sprintf("%s (group \"private\") — cannot bind", l.Addr())) {
		t.Fatalf("expected bind conflict, got %v: %s", err, out)
	}
}

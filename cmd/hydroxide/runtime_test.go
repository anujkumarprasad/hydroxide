package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	imapserver "github.com/emersion/go-imap/server"
	smtpserver "github.com/emersion/go-smtp"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/events"
	imapbackend "github.com/emersion/hydroxide/imap"
	"github.com/emersion/hydroxide/protonmail"
	smtpbackend "github.com/emersion/hydroxide/smtp"
)

func TestAccountCLIHelper(t *testing.T) {
	if os.Getenv("HYDROXIDE_TEST_CLI") == "" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append(os.Args[:1], os.Args[i+1:]...)
			main()
			os.Exit(0)
		}
	}
	t.Fatal("missing command")
}

func isolatedTestConfig(t *testing.T) {
	t.Helper()
	// Keep the path short for Unix sockets.
	dir, err := os.MkdirTemp("", "hydroxide-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_CONFIG_HOME", dir)
}

func testCLI(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestAccountCLIHelper$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "HYDROXIDE_TEST_CLI=1", "GORACE=atexit_sleep_ms=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func requireTestCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := testCLI(args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func newTestAPI(t *testing.T) func() *protonmail.Client {
	t.Helper()
	return newTestAPIWithHook(t, nil)
}

func newTestAPIWithHook(t *testing.T, hook func(*http.Request)) func() *protonmail.Client {
	t.Helper()
	var keyBuf strings.Builder
	entity, err := openpgp.NewEntity("Fixture", "", "fixture@example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := armor.Encode(&keyBuf, openpgp.PrivateKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := entity.SerializePrivate(writer, nil); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	keys := []*protonmail.PrivateKey{{ID: "key", Active: 1, PrivateKey: keyBuf.String()}}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook != nil {
			hook(r)
		}
		resp := map[string]any{"Code": 1000}
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/auth/refresh":
			user = r.Header.Get("X-Pm-Uid")
			resp["UID"], resp["AccessToken"], resp["RefreshToken"] = user, user, "refresh-"+user
		case "/users":
			resp["User"] = protonmail.User{Name: user, Keys: keys}
		case "/addresses":
			resp["Addresses"] = []protonmail.Address{{Email: user + "@example.test", Keys: keys}}
		case "/labels", "/messages/count":
		case "/events/latest", "/events/current":
			resp["EventID"] = "current"
		default:
			t.Errorf("unexpected API request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			resp["Code"] = 404
		}
		json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(api.Close)
	return func() *protonmail.Client { return &protonmail.Client{RootURL: api.URL, HTTPClient: api.Client()} }
}

func addTestAccount(t *testing.T, name string) string {
	t.Helper()
	key, pass, err := auth.GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.EncryptAndSave(&auth.CachedAuth{Auth: protonmail.Auth{UID: name, RefreshToken: "refresh-" + name}}, name, key); err != nil {
		t.Fatal(err)
	}
	return pass
}

func TestLiveMultiAccountLogout(t *testing.T) {
	isolatedTestConfig(t)
	alicePass := addTestAccount(t, "alice")
	if out := requireTestCLI(t, "status"); !strings.Contains(out, "alice — saved (no server status available)") {
		t.Fatalf("unexpected offline status: %s", out)
	}
	newClient := newTestAPI(t)
	manager := auth.NewManager(newClient)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go manager.Watch(ctx)
	sl, err := statusListener("serve", manager, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sl.Close()

	listen := func() net.Listener {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	il := imapbackend.NewListener(listen())
	is := imapserver.New(imapbackend.New(manager, events.NewManager(), il))
	is.AllowInsecureAuth = true
	go is.Serve(il)
	sml := listen()
	ss := smtpserver.NewServer(smtpbackend.New(manager))
	ss.Domain = "localhost"
	ss.AllowInsecureAuth = true
	go ss.Serve(sml)

	connect := func(l net.Listener) *testMailConn {
		t.Helper()
		c, err := net.DialTimeout("tcp", l.Addr().String(), 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return &testMailConn{t, c, bufio.NewReader(c)}
	}
	loginIMAP := func(user, pass string) *testMailConn {
		t.Helper()
		c := connect(il)
		c.expect("* OK")
		c.send("a LOGIN %s %s", user, pass)
		for !strings.HasPrefix(c.expect(""), "a OK") {
			// The server may send an untagged CAPABILITY response first.
		}
		return c
	}
	loginSMTP := func(user, pass string) *testMailConn {
		t.Helper()
		c := connect(sml)
		c.expect("220 ")
		c.send("EHLO localhost")
		for !strings.HasPrefix(c.expect("250"), "250 ") {
		}
		c.send("AUTH PLAIN %s", base64.StdEncoding.EncodeToString([]byte("\x00"+user+"\x00"+pass)))
		c.expect("235 ")
		return c
	}
	aliceIMAP, aliceSMTP := loginIMAP("alice", alicePass), loginSMTP("alice", alicePass)
	bobPass := addTestAccount(t, "bob") // Both servers are already running.
	if out := requireTestCLI(t, "status"); !strings.Contains(out, "alice — serve: connected") || !strings.Contains(out, "bob — serve: saved") {
		t.Fatalf("unexpected live status: %s", out)
	}
	bobIMAP, bobSMTP := loginIMAP("bob", bobPass), loginSMTP("bob", bobPass)
	aliceIMAP.send("b IDLE")
	aliceIMAP.expect("+")
	requireTestCLI(t, "logout", "alice")
	aliceIMAP.expectDisconnect()
	aliceSMTP.expectDisconnect()

	bobIMAP.send("b NOOP")
	bobIMAP.expect("b OK")
	bobSMTP.send("NOOP")
	bobSMTP.expect("250 ")
	if out := requireTestCLI(t, "status"); strings.Contains(out, "alice") || !strings.Contains(out, "bob — serve: connected") {
		t.Fatalf("unexpected status after logout: %s", out)
	}
	if _, _, err := auth.NewManager(newClient).Auth("alice", alicePass); err != auth.ErrUnauthorized {
		t.Fatalf("Alice login after restart returned %v", err)
	}
}

type testMailConn struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func (c *testMailConn) send(format string, args ...any) {
	c.t.Helper()
	c.c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := fmt.Fprintf(c.c, format+"\r\n", args...); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testMailConn) expect(prefix string) string {
	c.t.Helper()
	c.c.SetReadDeadline(time.Now().Add(15 * time.Second))
	line, err := c.r.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, prefix) {
		c.t.Fatalf("wanted %q, got %q, %v", prefix, line, err)
	}
	return line
}

func (c *testMailConn) expectDisconnect() {
	c.t.Helper()
	c.c.SetReadDeadline(time.Now().Add(4 * time.Second))
	if line, err := c.r.ReadString('\n'); err == nil || os.IsTimeout(err) {
		c.t.Fatalf("expected disconnect, got %q, %v", line, err)
	}
}

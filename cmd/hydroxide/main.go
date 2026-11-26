package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	imapserver "github.com/emersion/go-imap/server"
	"github.com/emersion/go-mbox"
	"github.com/emersion/go-smtp"
	"golang.org/x/term"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/carddav"
	"github.com/emersion/hydroxide/config"
	"github.com/emersion/hydroxide/events"
	"github.com/emersion/hydroxide/exports"
	imapbackend "github.com/emersion/hydroxide/imap"
	"github.com/emersion/hydroxide/imports"
	"github.com/emersion/hydroxide/protonmail"
	smtpbackend "github.com/emersion/hydroxide/smtp"
)

const (
	defaultAPIEndpoint = "https://mail.proton.me/api"
	defaultAppVersion  = "Other"
)

var (
	debug       bool
	apiEndpoint string
	appVersion  string
)

func newClient() *protonmail.Client {
	return &protonmail.Client{
		RootURL:    apiEndpoint,
		AppVersion: appVersion,
		Debug:      debug,
	}
}

func askPass(prompt string) ([]byte, error) {
	f := os.Stdin
	if !term.IsTerminal(int(f.Fd())) {
		// This can happen if stdin is used for piping data
		// TODO: the following assumes Unix
		var err error
		if f, err = os.Open("/dev/tty"); err != nil {
			return nil, err
		}
		defer f.Close()
	}
	fmt.Fprintf(os.Stderr, "%v: ", prompt)
	b, err := term.ReadPassword(int(f.Fd()))
	if err == nil {
		fmt.Fprintf(os.Stderr, "\n")
	}
	return b, err
}

func askBridgePass() (string, error) {
	if v := os.Getenv("HYDROXIDE_BRIDGE_PASS"); v != "" {
		return v, nil
	}
	b, err := askPass("Bridge password")
	return string(b), err
}

func newSMTPServer(debug bool, authManager auth.Authenticator, tlsConfig *tls.Config) *smtp.Server {
	be := smtpbackend.New(authManager)
	s := smtp.NewServer(be)
	s.Domain = "localhost" // TODO: make this configurable
	s.AllowInsecureAuth = tlsConfig == nil
	s.TLSConfig = tlsConfig
	if debug {
		s.Debug = os.Stdout
	}
	return s
}

func listenAndServeSMTP(addr string, debug bool, authManager *auth.Manager, tlsConfig *tls.Config) error {
	s := newSMTPServer(debug, authManager, tlsConfig)
	s.Addr = addr
	if s.TLSConfig != nil {
		log.Println("SMTP server listening with TLS on", s.Addr)
		return s.ListenAndServeTLS()
	}

	log.Println("SMTP server listening on", s.Addr)
	return s.ListenAndServe()
}

func listenAndServeIMAP(addr string, debug bool, authManager *auth.Manager, eventsManager *events.Manager, tlsConfig *tls.Config) error {
	tcp, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Println("IMAP server listening on", tcp.Addr())
	return serveIMAP(imapbackend.NewListener(tcp), debug, authManager, eventsManager, tlsConfig)
}

func serveIMAP(tracked *imapbackend.Listener, debug bool, authManager *auth.Manager, eventsManager *events.Manager, tlsConfig *tls.Config) error {
	var listener net.Listener = tracked
	be := imapbackend.New(authManager, eventsManager, tracked)
	s := imapserver.New(be)
	s.AllowInsecureAuth = tlsConfig == nil
	s.TLSConfig = tlsConfig
	if debug {
		s.Debug = os.Stdout
	}

	if s.TLSConfig != nil {
		listener = tls.NewListener(tracked, tlsConfig)
	}
	return s.Serve(listener)
}

func newCardDAVServer(authManager auth.Authenticator, eventsManager *events.Manager, tlsConfig *tls.Config) *http.Server {
	var handlersMu sync.Mutex
	handlers := make(map[*protonmail.Client]http.Handler)

	return &http.Server{
		TLSConfig: tlsConfig,
		Handler: http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			resp.Header().Set("WWW-Authenticate", "Basic")

			username, password, ok := req.BasicAuth()
			if !ok {
				resp.WriteHeader(http.StatusUnauthorized)
				io.WriteString(resp, "Credentials are required")
				return
			}

			c, privateKeys, err := authManager.Auth(username, password)
			if err != nil {
				if err == auth.ErrUnauthorized {
					resp.WriteHeader(http.StatusUnauthorized)
				} else {
					resp.WriteHeader(http.StatusInternalServerError)
				}
				io.WriteString(resp, err.Error())
				return
			}

			handlersMu.Lock()
			h, ok := handlers[c]
			if !ok {
				ch := make(chan *protonmail.Event)
				eventsManager.Register(c, ch, c.Context.Done())
				h = carddav.NewHandler(c, privateKeys, ch)

				handlers[c] = h
				context.AfterFunc(c.Context, func() {
					handlersMu.Lock()
					delete(handlers, c)
					handlersMu.Unlock()
				})
			}
			handlersMu.Unlock()

			h.ServeHTTP(resp, req)
		}),
	}
}

func listenAndServeCardDAV(addr string, authManager *auth.Manager, eventsManager *events.Manager, tlsConfig *tls.Config) error {
	s := newCardDAVServer(authManager, eventsManager, tlsConfig)
	s.Addr = addr
	if s.TLSConfig != nil {
		log.Println("CardDAV server listening with TLS on", s.Addr)
		return s.ListenAndServeTLS("", "")
	}

	log.Println("CardDAV server listening on", s.Addr)
	return s.ListenAndServe()
}

func listenAndServeHealth(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK\n"))
	})
	log.Println("Health server listening on", addr)
	return http.ListenAndServe(addr, mux)
}

func isMbox(br *bufio.Reader) (bool, error) {
	prefix := []byte("From ")
	b, err := br.Peek(len(prefix))
	if err != nil {
		return false, err
	}
	return bytes.Equal(b, prefix), nil
}

const usage = `usage: hydroxide [options...] <command>
Commands:
	auth <username>		Login to ProtonMail via hydroxide
	account <action>	List, show, add, or remove accounts
	carddav			Run hydroxide as a CardDAV server
	endpoint <action>	Manage group-only listeners
	export-secret-keys <username> Export secret keys
	imap			Run hydroxide as an IMAP server
	import-messages <username> [file]	Import messages
	export-messages [options...] <username>	Export messages
	group <action>		Manage account groups
	logout <username>	Remove a saved login and disconnect its sessions
	sendmail <username> -- <args...>	sendmail(1) interface
	serve			Run all servers
	smtp			Run hydroxide as an SMTP server
	status			View hydroxide status

Global options:
	-debug
		Enable debug logs
	-api-endpoint <url>
		ProtonMail API endpoint
	-app-version <version>
		ProtonMail application version
	-smtp-host example.com
		Allowed SMTP email hostname on which hydroxide listens, defaults to 127.0.0.1
	-imap-host example.com
		Allowed IMAP email hostname on which hydroxide listens, defaults to 127.0.0.1
	-carddav-host example.com
		Allowed SMTP email hostname on which hydroxide listens, defaults to 127.0.0.1
	-smtp-port example.com
		SMTP port on which hydroxide listens, defaults to 1025
	-imap-port example.com
		IMAP port on which hydroxide listens, defaults to 1143
	-carddav-port example.com
		CardDAV port on which hydroxide listens, defaults to 8080
	-disable-imap
		Disable IMAP for hydroxide serve
	-disable-smtp
		Disable SMTP for hydroxide serve
	-disable-carddav
		Disable CardDAV for hydroxide serve
	-tls-cert /path/to/cert.pem
		Path to the certificate to use for incoming connections (Optional)
	-tls-key /path/to/key.pem
		Path to the certificate key to use for incoming connections (Optional)
	-tls-client-ca /path/to/ca.pem
		If set, clients must provide a certificate signed by the given CA (Optional)
	-health-host 127.0.0.1
		Host for HTTP healthcheck probe, defaults to 127.0.0.1
	-health-port 8081
		Port for HTTP healthcheck probe (disabled if empty)

Environment variables:
	HYDROXIDE_BRIDGE_PASS	Don't prompt for the bridge password, use this variable instead
`

func main() {
	flag.BoolVar(&debug, "debug", false, "Enable debug logs")
	flag.StringVar(&apiEndpoint, "api-endpoint", defaultAPIEndpoint, "ProtonMail API endpoint")
	flag.StringVar(&appVersion, "app-version", defaultAppVersion, "ProtonMail app version")

	smtpHost := flag.String("smtp-host", "127.0.0.1", "Allowed SMTP email hostname on which hydroxide listens, defaults to 127.0.0.1")
	smtpPort := flag.String("smtp-port", "1025", "SMTP port on which hydroxide listens, defaults to 1025")
	disableSMTP := flag.Bool("disable-smtp", false, "Disable SMTP for hydroxide serve")

	imapHost := flag.String("imap-host", "127.0.0.1", "Allowed IMAP email hostname on which hydroxide listens, defaults to 127.0.0.1")
	imapPort := flag.String("imap-port", "1143", "IMAP port on which hydroxide listens, defaults to 1143")
	disableIMAP := flag.Bool("disable-imap", false, "Disable IMAP for hydroxide serve")

	carddavHost := flag.String("carddav-host", "127.0.0.1", "Allowed CardDAV email hostname on which hydroxide listens, defaults to 127.0.0.1")
	carddavPort := flag.String("carddav-port", "8080", "CardDAV port on which hydroxide listens, defaults to 8080")
	disableCardDAV := flag.Bool("disable-carddav", false, "Disable CardDAV for hydroxide serve")

	healthHost := flag.String("health-host", "127.0.0.1", "Host for HTTP healthcheck probe, defaults to 127.0.0.1")
	healthPort := flag.String("health-port", "", "Port for HTTP healthcheck probe (disabled if empty)")

	tlsCert := flag.String("tls-cert", "", "Path to the certificate to use for incoming connections")
	tlsCertKey := flag.String("tls-key", "", "Path to the certificate key to use for incoming connections")
	tlsClientCA := flag.String("tls-client-ca", "", "If set, clients must provide a certificate signed by the given CA")

	authCmd := flag.NewFlagSet("auth", flag.ExitOnError)
	exportSecretKeysCmd := flag.NewFlagSet("export-secret-keys", flag.ExitOnError)
	importMessagesCmd := flag.NewFlagSet("import-messages", flag.ExitOnError)
	exportMessagesCmd := flag.NewFlagSet("export-messages", flag.ExitOnError)
	sendmailCmd := flag.NewFlagSet("sendmail", flag.ExitOnError)

	flag.Usage = func() {
		fmt.Print(usage)
	}

	flag.Parse()

	tlsConfig, err := config.TLS(*tlsCert, *tlsCertKey, *tlsClientCA)
	if err != nil {
		log.Fatal(err)
	}

	cmd := flag.Arg(0)
	args := flag.Args()[min(1, flag.NArg()):]
	if cmd == "account" {
		switch {
		case len(args) == 1 && args[0] == "list":
			cmd, args = "status", nil
		case len(args) == 2 && args[0] == "show":
			if err := showAccount(args[1]); err != nil {
				log.Fatal(err)
			}
			return
		case len(args) == 2 && args[0] == "add":
			cmd, args = "auth", args[1:]
		case len(args) == 2 && args[0] == "remove":
			cmd, args = "logout", args[1:]
		default:
			log.Fatal(accountUsage)
		}
	}
	var access *config.Access
	switch cmd {
	case "serve", "smtp", "imap", "carddav":
		access, err = config.LoadAccess()
		if err != nil {
			log.Fatal(err)
		}
		if access.Managed && cmd != "serve" {
			log.Fatal("group-only listeners are configured; run hydroxide serve")
		}
	}
	switch cmd {
	case "group":
		err = runGroup(args)
	case "endpoint":
		err = runEndpoint(args)
	case "auth":
		authCmd.Parse(args)
		username := authCmd.Arg(0)
		if username == "" {
			log.Fatal("usage: hydroxide auth <username>")
		}

		c := newClient()

		var a *protonmail.Auth
		/*if cachedAuth, ok := auths[username]; ok {
			var err error
			a, err = c.AuthRefresh(a)
			if err != nil {
				// TODO: handle expired token error
				log.Fatal(err)
			}
		}*/

		var loginPassword string
		if a == nil {
			if pass, err := askPass("Password"); err != nil {
				log.Fatal(err)
			} else {
				loginPassword = string(pass)
			}

			authInfo, err := c.AuthInfo(username)
			if err != nil {
				log.Fatal(err)
			}

			a, err = c.Auth(username, loginPassword, authInfo)
			if err != nil {
				if apiErr, ok := err.(*protonmail.APIError); ok && apiErr.Code == 9001 {
					fmt.Fprintln(os.Stderr, "\n=================================================================")
					fmt.Fprintln(os.Stderr, "⚠️  ProtonMail Security Verification Required (CAPTCHA / Anti-Bot)")
					fmt.Fprintln(os.Stderr, "=================================================================")
					token, _ := apiErr.Details["HumanVerificationToken"].(string)
					methodsStr := "captcha"
					if rawMethods, ok := apiErr.Details["HumanVerificationMethods"].([]interface{}); ok && len(rawMethods) > 0 {
						var mList []string
						for _, m := range rawMethods {
							if s, ok := m.(string); ok {
								mList = append(mList, s)
							}
						}
						if len(mList) > 0 {
							methodsStr = strings.Join(mList, ",")
						}
					}
					if token != "" {
						fmt.Fprintf(os.Stderr, "Please complete the verification in your browser:\n👉 https://verify.proton.me/?methods=%s&token=%s\n\n", methodsStr, token)
						fmt.Fprintln(os.Stderr, "1. Open the URL above in your browser.")
						fmt.Fprintln(os.Stderr, "2. Complete the CAPTCHA until you see 'Verification completed'.")
						fmt.Fprint(os.Stderr, "3. Press [ENTER] here once completed to continue...")
						bufio.NewReader(os.Stdin).ReadString('\n')

						fmt.Fprintln(os.Stderr, "\nVerifying and completing login...")
						a, err = c.AuthWithVerification(username, loginPassword, authInfo, token, "captcha")
						if err != nil {
							log.Fatal(err)
						}
					} else {
						fmt.Fprintf(os.Stderr, "Please log into Proton Mail in your web browser from this network to clear the challenge:\n👉 https://mail.proton.me\n\n")
						log.Fatal(err)
					}
				} else {
					log.Fatal(err)
				}
			}

			if a.TwoFactor.Enabled != 0 {
				if a.TwoFactor.TOTP != 1 {
					log.Fatal("Only TOTP is supported as a 2FA method")
				}

				scanner := bufio.NewScanner(os.Stdin)
				fmt.Printf("2FA TOTP code: ")
				scanner.Scan()
				code := scanner.Text()

				scope, err := c.AuthTOTP(code)
				if err != nil {
					log.Fatal(err)
				}
				a.Scope = scope
			}
		}

		var mailboxPassword string
		if a.PasswordMode == protonmail.PasswordSingle {
			mailboxPassword = loginPassword
		}
		if mailboxPassword == "" {
			prompt := "Password"
			if a.PasswordMode == protonmail.PasswordTwo {
				prompt = "Mailbox password"
			}
			if pass, err := askPass(prompt); err != nil {
				log.Fatal(err)
			} else {
				mailboxPassword = string(pass)
			}
		}

		keySalts, err := c.ListKeySalts()
		if err != nil {
			log.Fatal(err)
		}

		_, err = c.Unlock(a, keySalts, mailboxPassword)
		if err != nil {
			log.Fatal(err)
		}

		secretKey, bridgePassword, err := auth.GeneratePassword()
		if err != nil {
			log.Fatal(err)
		}

		err = auth.EncryptAndSave(&auth.CachedAuth{
			Auth:            *a,
			LoginPassword:   loginPassword,
			MailboxPassword: mailboxPassword,
			KeySalts:        keySalts,
		}, username, secretKey)
		if err != nil {
			log.Fatal(err)
		}

		fmt.Println("Bridge password:", bridgePassword)
	case "logout":
		if len(args) != 1 || args[0] == "" {
			log.Fatal("usage: hydroxide logout <username>")
		}
		username := args[0]
		if err := auth.RemoveUser(username); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Removed saved login for %q. Running Hydroxide servers will disconnect its sessions automatically.\n", username)
	case "status":
		if err := printStatus(); err != nil {
			log.Fatal(err)
		}
	case "export-secret-keys":
		exportSecretKeysCmd.Parse(flag.Args()[1:])
		username := exportSecretKeysCmd.Arg(0)
		if username == "" {
			log.Fatal("usage: hydroxide export-secret-keys <username>")
		}

		bridgePassword, err := askBridgePass()
		if err != nil {
			log.Fatal(err)
		}

		_, privateKeys, err := auth.NewManager(newClient).Auth(username, bridgePassword)
		if err != nil {
			log.Fatal(err)
		}

		wc, err := armor.Encode(os.Stdout, openpgp.PrivateKeyType, nil)
		if err != nil {
			log.Fatal(err)
		}

		for _, key := range privateKeys {
			if err := key.SerializePrivate(wc, nil); err != nil {
				log.Fatal(err)
			}
		}

		if err := wc.Close(); err != nil {
			log.Fatal(err)
		}
	case "import-messages":
		importMessagesCmd.Parse(flag.Args()[1:])
		username := importMessagesCmd.Arg(0)
		archivePath := importMessagesCmd.Arg(1)
		if username == "" {
			log.Fatal("usage: hydroxide import-messages <username> [file]")
		}

		f := os.Stdin
		if archivePath != "" {
			f, err = os.Open(archivePath)
			if err != nil {
				log.Fatal(err)
			}
			defer f.Close()
		}

		bridgePassword, err := askBridgePass()
		if err != nil {
			log.Fatal(err)
		}

		c, _, err := auth.NewManager(newClient).Auth(username, bridgePassword)
		if err != nil {
			log.Fatal(err)
		}

		br := bufio.NewReader(f)
		if ok, err := isMbox(br); err != nil {
			log.Fatal(err)
		} else if ok {
			mr := mbox.NewReader(br)
			for {
				r, err := mr.NextMessage()
				if err == io.EOF {
					break
				} else if err != nil {
					log.Fatal(err)
				}
				if err := imports.ImportMessage(c, r); err != nil {
					log.Fatal(err)
				}
			}
		} else {
			if err := imports.ImportMessage(c, br); err != nil {
				log.Fatal(err)
			}
		}
	case "export-messages":
		// TODO: allow specifying multiple IDs
		var convID, msgID string
		exportMessagesCmd.StringVar(&convID, "conversation-id", "", "conversation ID")
		exportMessagesCmd.StringVar(&msgID, "message-id", "", "message ID")
		exportMessagesCmd.Parse(flag.Args()[1:])
		username := exportMessagesCmd.Arg(0)
		if (convID == "" && msgID == "") || username == "" {
			log.Fatal("usage: hydroxide export-messages [-conversation-id <id>] [-message-id <id>] <username>")
		}

		bridgePassword, err := askBridgePass()
		if err != nil {
			log.Fatal(err)
		}

		c, privateKeys, err := auth.NewManager(newClient).Auth(username, bridgePassword)
		if err != nil {
			log.Fatal(err)
		}

		mboxWriter := mbox.NewWriter(os.Stdout)

		if convID != "" {
			if err := exports.ExportConversationMbox(c, privateKeys, mboxWriter, convID); err != nil {
				log.Fatal(err)
			}
		}
		if msgID != "" {
			if err := exports.ExportMessageMbox(c, privateKeys, mboxWriter, msgID); err != nil {
				log.Fatal(err)
			}
		}

		if err := mboxWriter.Close(); err != nil {
			log.Fatal(err)
		}
	case "smtp":
		addr := *smtpHost + ":" + *smtpPort
		err = runServer(cmd, func(_ context.Context, m *auth.Manager) error {
			return listenAndServeSMTP(addr, debug, m, tlsConfig)
		})
	case "imap":
		addr := *imapHost + ":" + *imapPort
		err = runServer(cmd, func(_ context.Context, m *auth.Manager) error {
			return listenAndServeIMAP(addr, debug, m, events.NewManager(), tlsConfig)
		})
	case "carddav":
		addr := *carddavHost + ":" + *carddavPort
		err = runServer(cmd, func(_ context.Context, m *auth.Manager) error {
			return listenAndServeCardDAV(addr, m, events.NewManager(), tlsConfig)
		})
	case "serve":
		if access.Managed {
			disabled := map[string]bool{"imap": *disableIMAP, "smtp": *disableSMTP, "carddav": *disableCardDAV}
			healthAddr := ""
			if *healthPort != "" {
				healthAddr = net.JoinHostPort(*healthHost, *healthPort)
			}
			err = runServer(cmd, func(ctx context.Context, m *auth.Manager) error {
				return serveManaged(ctx, access, disabled, healthAddr, debug, m, tlsConfig)
			})
			break
		}
		smtpAddr := *smtpHost + ":" + *smtpPort
		imapAddr := *imapHost + ":" + *imapPort
		carddavAddr := *carddavHost + ":" + *carddavPort

		err = runServer(cmd, func(_ context.Context, m *auth.Manager) error {
			eventsManager := events.NewManager()
			done := make(chan error, 4)
			if !*disableSMTP {
				go func() { done <- listenAndServeSMTP(smtpAddr, debug, m, tlsConfig) }()
			}
			if !*disableIMAP {
				go func() { done <- listenAndServeIMAP(imapAddr, debug, m, eventsManager, tlsConfig) }()
			}
			if !*disableCardDAV {
				go func() { done <- listenAndServeCardDAV(carddavAddr, m, eventsManager, tlsConfig) }()
			}
			if *healthPort != "" {
				healthAddr := *healthHost + ":" + *healthPort
				go func() { done <- listenAndServeHealth(healthAddr) }()
			}
			return <-done
		})
	case "sendmail":
		username := flag.Arg(1)
		if username == "" || flag.Arg(2) != "--" {
			log.Fatal("usage: hydroxide sendmail <username> -- <args...>")
		}

		// TODO: other sendmail flags
		var dotEOF bool
		sendmailCmd.BoolVar(&dotEOF, "i", false, "don't treat a line with only a . character as the end of input")
		sendmailCmd.Parse(flag.Args()[3:])
		rcpt := sendmailCmd.Args()

		bridgePassword, err := askBridgePass()
		if err != nil {
			log.Fatal(err)
		}

		c, privateKeys, err := auth.NewManager(newClient).Auth(username, bridgePassword)
		if err != nil {
			log.Fatal(err)
		}

		u, err := c.GetCurrentUser()
		if err != nil {
			log.Fatal(err)
		}

		addrs, err := c.ListAddresses()
		if err != nil {
			log.Fatal(err)
		}

		err = smtpbackend.SendMail(c, u, privateKeys, addrs, rcpt, os.Stdin)
		if err != nil {
			log.Fatal(err)
		}
	default:
		fmt.Print(usage)
		if cmd != "help" {
			log.Fatal("Unrecognized command")
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}

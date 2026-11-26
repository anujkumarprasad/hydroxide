package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/nacl/secretbox"

	"github.com/emersion/hydroxide/config"
	"github.com/emersion/hydroxide/protonmail"
)

func authFilePath() (string, error) {
	return config.Path("auth.json")
}

type CachedAuth struct {
	protonmail.Auth
	LoginPassword   string
	MailboxPassword string
	KeySalts        map[string][]byte
	LoginID         string `json:",omitempty"`
	// TODO: add padding
}

func readCachedAuths() (map[string]string, error) {
	p, err := authFilePath()
	if err != nil {
		return nil, fmt.Errorf("failed to get auth file path: %v", err)
	}

	f, err := os.Open(p)
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("failed to open cached auth file: %v", err)
	}
	defer f.Close()

	auths := make(map[string]string)
	if err := json.NewDecoder(f).Decode(&auths); err != nil {
		return nil, fmt.Errorf("failed to read cached auth file: %v", err)
	}

	return auths, nil
}

func saveAuths(auths map[string]string) error {
	p, err := authFilePath()
	if err != nil {
		return fmt.Errorf("failed to get auth file path: %v", err)
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".auth-*.json")
	if err != nil {
		return fmt.Errorf("failed to create cached auth file: %v", err)
	}
	defer os.Remove(f.Name())
	defer f.Close()

	if err := json.NewEncoder(f).Encode(auths); err != nil {
		return fmt.Errorf("failed to write cached auth file: %v", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("failed to sync cached auth file: %v", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("failed to close cached auth file: %v", err)
	}
	if err := os.Rename(f.Name(), p); err != nil {
		return fmt.Errorf("failed to replace cached auth file: %v", err)
	}
	return nil
}

func encrypt(msg []byte, secretKey *[32]byte) (string, error) {
	var nonce [24]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		return "", fmt.Errorf("failed to generate nonce: %v", err)
	}

	encrypted := secretbox.Seal(nonce[:], msg, &nonce, secretKey)
	return base64.StdEncoding.EncodeToString(encrypted), nil
}

func decrypt(encryptedString string, secretKey *[32]byte) ([]byte, error) {
	encrypted, err := base64.StdEncoding.DecodeString(encryptedString)
	if err != nil || len(encrypted) < 24+secretbox.Overhead {
		return nil, errors.New("invalid encrypted string")
	}

	var nonce [24]byte
	copy(nonce[:], encrypted[:24])
	decrypted, ok := secretbox.Open(nil, encrypted[24:], &nonce, secretKey)
	if !ok {
		return nil, errors.New("decryption error")
	}
	return decrypted, nil
}

// withLock uses bbolt's cross-platform file lock. The lock files must remain
// separate from auth.json, which can be atomically replaced while locked.
func withLock(name string, fn func() error) error {
	p, err := config.Path(name)
	if err != nil {
		return err
	}
	lock, err := bbolt.Open(p, 0600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("acquire Hydroxide auth lock: %w", err)
	}
	defer lock.Close()
	return fn()
}

func updateAuths(fn func(map[string]string) error) error {
	return withLock("auth.lock", func() error {
		auths, err := readCachedAuths()
		if err != nil {
			return err
		}
		if auths == nil {
			auths = make(map[string]string)
		}
		if err := fn(auths); err != nil {
			return err
		}
		return saveAuths(auths)
	})
}

func decodeAuth(entry string, key *[32]byte) (CachedAuth, error) {
	var cached CachedAuth
	decrypted, err := decrypt(entry, key)
	if err != nil {
		return cached, ErrUnauthorized
	}
	if err := json.Unmarshal(decrypted, &cached); err != nil {
		return cached, err
	}
	if cached.LoginID == "" {
		// Upgrade a legacy record on the next refresh without changing its identity.
		cached.LoginID = fmt.Sprintf("%x", sha256.Sum256([]byte(entry)))
	}
	return cached, nil
}

func encodeAuth(auth *CachedAuth, secretKey *[32]byte) (string, error) {
	cleartext, err := json.Marshal(auth)
	if err != nil {
		return "", fmt.Errorf("failed to format cached auth: %v", err)
	}
	return encrypt(cleartext, secretKey)
}

func EncryptAndSave(auth *CachedAuth, username string, secretKey *[32]byte) error {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	saved := *auth
	// Store the generation inside the ciphertext so old binaries still read the file.
	saved.LoginID = base64.StdEncoding.EncodeToString(nonce[:])
	encrypted, err := encodeAuth(&saved, secretKey)
	if err != nil {
		return err
	}
	return updateAuths(func(auths map[string]string) error {
		auths[username] = encrypted
		return nil
	})
}

func replaceRefreshedAuth(username, previous, encrypted string) error {
	return updateAuths(func(auths map[string]string) error {
		if previous == "" || auths[username] != previous {
			return ErrUnauthorized
		}
		auths[username] = encrypted
		return nil
	})
}

var errNeedsSignIn = errors.New("Proton sign-in required; run hydroxide auth again")

func authenticate(c *protonmail.Client, cachedAuth *CachedAuth, username string) (openpgp.EntityList, error) {
	auth, err := c.AuthRefresh(&cachedAuth.Auth)
	if apiErr, ok := err.(*protonmail.APIError); ok && apiErr.Code == 10013 {
		// Invalid refresh token, re-authenticate
		authInfo, err := c.AuthInfo(username)
		if err != nil {
			return nil, fmt.Errorf("cannot re-authenticate: failed to get auth info: %v", err)
		}

		auth, err = c.Auth(username, cachedAuth.LoginPassword, authInfo)
		if err != nil {
			var apiErr *protonmail.APIError
			if errors.As(err, &apiErr) {
				return nil, fmt.Errorf("%w: %v", errNeedsSignIn, err)
			}
			return nil, fmt.Errorf("cannot re-authenticate: %w", err)
		}

		if auth.TwoFactor.Enabled != 0 {
			return nil, errNeedsSignIn
		}
	} else if err != nil {
		return nil, err
	}
	cachedAuth.Auth = *auth

	return c.Unlock(auth, cachedAuth.KeySalts, cachedAuth.MailboxPassword)
}

func ListUsernames() ([]string, error) {
	auths, err := readCachedAuths()
	if err != nil {
		return nil, err
	}

	l := make([]string, 0, len(auths))
	for username := range auths {
		l = append(l, username)
	}
	sort.Strings(l)
	return l, nil
}

// RemoveUser deletes a saved login, which running servers detect and invalidate.
func RemoveUser(username string) error {
	return updateAuths(func(auths map[string]string) error {
		if _, ok := auths[username]; !ok {
			return fmt.Errorf("no saved login for %q", username)
		}
		delete(auths, username)
		return nil
	})
}

func GeneratePassword() (secretKey *[32]byte, password string, err error) {
	var key [32]byte
	if _, err = io.ReadFull(rand.Reader, key[:]); err != nil {
		return nil, "", fmt.Errorf("failed to generate key: %v", err)
	}
	password = base64.StdEncoding.EncodeToString(key[:])
	return &key, password, nil
}

type session struct {
	id              string
	entry           string
	key             [32]byte
	cancel          context.CancelFunc
	hashedSecretKey []byte
	c               *protonmail.Client
	privateKeys     openpgp.EntityList
	ready           bool
}

var ErrUnauthorized = errors.New("Invalid username or password")

type Authenticator interface {
	Auth(username, password string) (*protonmail.Client, openpgp.EntityList, error)
}

type restrictedAuth struct {
	Authenticator
	allow func(string) bool
}

func (r restrictedAuth) Auth(username, password string) (*protonmail.Client, openpgp.EntityList, error) {
	if !r.allow(username) {
		return nil, nil, ErrUnauthorized
	}
	c, keys, err := r.Authenticator.Auth(username, password)
	if err == nil && !r.allow(username) {
		return nil, nil, ErrUnauthorized
	}
	return c, keys, err
}

func Restrict(a Authenticator, allow func(string) bool) Authenticator {
	return restrictedAuth{Authenticator: a, allow: allow}
}

type Manager struct {
	newClient    func() *protonmail.Client
	authenticate func(*protonmail.Client, *CachedAuth, string) (openpgp.EntityList, error)
	loginMu      sync.Mutex
	loginLocks   map[string]*loginLock
	mu           sync.Mutex
	sessions     map[string]*session
	needsSignIn  map[string]string
}

type loginLock struct {
	sync.Mutex
	users int
}

func (m *Manager) lockLogin(username string) func() {
	m.loginMu.Lock()
	l := m.loginLocks[username]
	if l == nil {
		l = new(loginLock)
		m.loginLocks[username] = l
	}
	l.users++
	m.loginMu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		m.loginMu.Lock()
		l.users--
		if l.users == 0 {
			delete(m.loginLocks, username)
		}
		m.loginMu.Unlock()
	}
}

// refresh serializes Proton token rotation across processes for this account,
// but does not block changes to auth.json while the network request is in flight.
func (m *Manager) refresh(c *protonmail.Client, username string, s *session) (openpgp.EntityList, error) {
	var keys openpgp.EntityList
	err := withLock(fmt.Sprintf("refresh-%x.lock", sha256.Sum256([]byte(username))), func() error {
		if err := c.Context.Err(); err != nil {
			return err
		}
		auths, err := readCachedAuths()
		if err != nil {
			return err
		}
		previous := auths[username]
		cached, err := decodeAuth(previous, &s.key)
		if err != nil {
			return err
		}
		if cached.LoginID != s.id {
			return ErrUnauthorized
		}
		keys, err = m.authenticate(c, &cached, username)
		if errors.Is(err, errNeedsSignIn) {
			m.mu.Lock()
			if m.sessions[username] == s {
				m.needsSignIn[username] = previous
				s.cancel()
				delete(m.sessions, username)
			}
			m.mu.Unlock()
		}
		if err != nil {
			return err
		}
		encrypted, err := encodeAuth(&cached, &s.key)
		if err != nil {
			return err
		}
		return replaceRefreshedAuth(username, previous, encrypted)
	})
	return keys, err
}

func (m *Manager) Auth(username, password string) (*protonmail.Client, openpgp.EntityList, error) {
	var secretKey [32]byte
	passwordBytes, err := base64.StdEncoding.DecodeString(password)
	if err != nil || len(passwordBytes) != len(secretKey) {
		return nil, nil, ErrUnauthorized
	}
	copy(secretKey[:], passwordBytes)

	unlock := m.lockLogin(username)
	defer unlock()

	m.mu.Lock()
	auths, err := readCachedAuths()
	if err != nil {
		m.mu.Unlock()
		return nil, nil, err
	}
	entry := auths[username]
	m.reconcile(auths)
	s := m.sessions[username]
	m.mu.Unlock()
	if entry == "" {
		return nil, nil, ErrUnauthorized
	}
	if s != nil {
		err := bcrypt.CompareHashAndPassword(s.hashedSecretKey, secretKey[:])
		if err != nil || s.c.Context.Err() != nil {
			return nil, nil, ErrUnauthorized
		}
		return s.c, s.privateKeys, nil
	}

	cached, err := decodeAuth(entry, &secretKey)
	if err != nil {
		return nil, nil, err
	}
	hashed, err := bcrypt.GenerateFromPassword(secretKey[:], bcrypt.DefaultCost)
	if err != nil {
		return nil, nil, err
	}

	c := m.newClient()
	ctx, cancel := context.WithCancel(context.Background())
	c.Context = ctx
	s = &session{id: cached.LoginID, entry: entry, key: secretKey, cancel: cancel, c: c, hashedSecretKey: hashed}
	m.mu.Lock()
	// Publish the context now so logout can cancel even an in-flight login.
	m.sessions[username] = s
	m.mu.Unlock()

	keys, err := m.refresh(c, username, s)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil || ctx.Err() != nil {
		cancel()
		if m.sessions[username] == s {
			delete(m.sessions, username)
		}
		if err == nil {
			err = ErrUnauthorized
		}
		return nil, nil, err
	}
	s.privateKeys = keys
	s.ready = true
	delete(m.needsSignIn, username)
	c.ReAuth = func() error {
		fresh := m.newClient()
		fresh.Context = ctx
		if _, err := m.refresh(fresh, username, s); err != nil {
			return err
		}
		c.CopyAuthorization(fresh)
		return nil
	}
	return c, keys, nil
}

// reconcile must be called with m.mu held.
func (m *Manager) reconcile(auths map[string]string) {
	for username, s := range m.sessions {
		entry := auths[username]
		if entry == s.entry {
			continue
		}
		cached, err := decodeAuth(entry, &s.key)
		if err != nil || cached.LoginID != s.id {
			s.cancel()
			delete(m.sessions, username)
		} else {
			s.entry = entry
		}
	}
	for username, failedEntry := range m.needsSignIn {
		if auths[username] != failedEntry {
			delete(m.needsSignIn, username)
		}
	}
}

// State reports server-side authentication, not the number of open connections.
type State string

const (
	Saved       State = "saved"
	Connected   State = "connected"
	NeedsSignIn State = "needs sign-in"
)

func (m *Manager) Status() (map[string]State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	auths, err := readCachedAuths()
	if err != nil {
		return nil, err
	}
	m.reconcile(auths)
	states := make(map[string]State, len(auths))
	for username := range auths {
		switch {
		case m.needsSignIn[username] != "":
			states[username] = NeedsSignIn
		case m.sessions[username] != nil && m.sessions[username].ready:
			states[username] = Connected
		default:
			states[username] = Saved
		}
	}
	return states, nil
}

// Watch invalidates active sessions when another process replaces or deletes a login.
func (m *Manager) Watch(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			m.mu.Lock()
			if auths, err := readCachedAuths(); err == nil {
				m.reconcile(auths)
			}
			m.mu.Unlock()
		case <-ctx.Done():
			m.mu.Lock()
			for username, s := range m.sessions {
				s.cancel()
				delete(m.sessions, username)
			}
			m.mu.Unlock()
			return
		}
	}
}

func NewManager(newClient func() *protonmail.Client) *Manager {
	return &Manager{
		newClient:    newClient,
		authenticate: authenticate,
		loginLocks:   make(map[string]*loginLock),
		sessions:     make(map[string]*session),
		needsSignIn:  make(map[string]string),
	}
}

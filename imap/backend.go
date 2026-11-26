package imap

import (
	"errors"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	imapbackend "github.com/emersion/go-imap/backend"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/events"
	"github.com/emersion/hydroxide/metrics"
)

var errNotYetImplemented = errors.New("not yet implemented")

type backend struct {
	sessions      *auth.Manager
	eventsManager *events.Manager
	updates       chan imapbackend.Update
	listener      *Listener

	sync.Mutex // protects everything below

	users     map[string]*user
	userLocks sync.Map // username -> *sync.Mutex; only authenticated users reach this map
}

func (be *backend) lockUser(username string) func() {
	lock, _ := be.userLocks.LoadOrStore(username, new(sync.Mutex))
	mu := lock.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (be *backend) Login(info *imap.ConnInfo, username, password string) (_ imapbackend.User, err error) {
	start := time.Now()
	defer func() { metrics.IMAPLogin.Observe(start, err != nil) }()
	if be.listener != nil && !be.listener.allows(info, username) {
		return nil, auth.ErrUnauthorized
	}
	c, privateKeys, err := be.sessions.Auth(username, password)
	if err != nil {
		return nil, err
	}

	u, err := getUser(be, username, c, privateKeys)
	if err != nil {
		return nil, err
	}
	if be.listener != nil {
		if !be.listener.watch(info, username, c.Context.Done()) {
			_ = u.Logout()
			return nil, auth.ErrUnauthorized
		}
	}
	return u, nil
}

func (be *backend) Updates() <-chan imapbackend.Update {
	return be.updates
}

func New(sessions *auth.Manager, eventsManager *events.Manager, listener ...*Listener) imapbackend.Backend {
	var l *Listener
	if len(listener) != 0 {
		l = listener[0]
	}
	return &backend{
		sessions:      sessions,
		eventsManager: eventsManager,
		updates:       make(chan imapbackend.Update, 50),
		users:         make(map[string]*user),
		listener:      l,
	}
}

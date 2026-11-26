package auth

import "sync"

// Gate authorizes one listener independently of the shared Proton session.
type Gate struct {
	mu       sync.Mutex
	members  map[string]bool
	watchers map[*gateWatch]struct{}
}

type gateWatch struct {
	username string
	revoke   func()
}

func NewGate(members []string) *Gate {
	g := &Gate{watchers: make(map[*gateWatch]struct{})}
	g.SetMembers(members)
	return g
}

func (g *Gate) Allows(username string) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.members[username]
}

// Watch checks membership and attaches the revocation callback atomically.
func (g *Gate) Watch(username string, revoke func()) (stop func(), allowed bool) {
	if g == nil {
		return func() {}, true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.members[username] {
		return nil, false
	}
	w := &gateWatch{username: username, revoke: revoke}
	g.watchers[w] = struct{}{}
	return func() {
		g.mu.Lock()
		delete(g.watchers, w)
		g.mu.Unlock()
	}, true
}

func (g *Gate) SetMembers(members []string) {
	next := make(map[string]bool, len(members))
	for _, username := range members {
		next[username] = true
	}
	g.mu.Lock()
	g.members = next
	var revoked []func()
	for w := range g.watchers {
		if !next[w.username] {
			delete(g.watchers, w)
			revoked = append(revoked, w.revoke)
		}
	}
	g.mu.Unlock()
	for _, revoke := range revoked {
		revoke()
	}
}

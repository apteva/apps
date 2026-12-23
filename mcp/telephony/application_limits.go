package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

// ─── Event streams ─────────────────────────────────────────────────────────

// callUserStreamLimit is one user's share of a project's event streams.
const callUserStreamLimit = callProjectStreamLimit / 8

// userStreamLimit counts the event streams each application user holds open.
type userStreamLimit struct {
	mu   sync.Mutex
	open map[string]int
}

func (l *userStreamLimit) enter(project string, user phoneIdentity) (leave func(), ok bool) {
	key := project + "\x00" + user.key()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[key] >= callUserStreamLimit {
		return nil, false
	}
	if l.open == nil {
		l.open = map[string]int{}
	}
	l.open[key]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.open[key]--; l.open[key] <= 0 {
			delete(l.open, key)
		}
	}, true
}

// ─── Session checks with the identity provider ─────────────────────────────

const (
	// Lookups at once for sessions the provider has not confirmed lately, in
	// total and from one address, and how many more from that address wait. A
	// whole office signs in again from one address after a restart.
	sessionLookupLimit   = 64
	sessionLookupClient  = 16
	sessionLookupWaiting = 512
	// A rejected session is not looked up again for this long.
	sessionRejectedFor = 5 * time.Second
	// A session the provider accepted this recently is never held back.
	sessionKnownFor     = time.Hour
	sessionRememberedAt = 8192 // entries kept of each kind
)

var errSessionLookupsBusy = errors.New("too many sign-in checks at once; try again in a moment")

type sessionKey [sha256.Size]byte

// sessionLookups bounds the requests that made-up sessions cause at the
// identity provider. Every request is still checked online: nothing here lets
// a session in. A session seen before does not queue behind unknown ones, and
// one address cannot take the places of others.
type sessionLookups struct {
	mu       sync.Mutex
	known    map[sessionKey]time.Time // until when
	rejected map[sessionKey]time.Time
	clients  map[string]*sessionClient
	slots    chan struct{}
}

type sessionClient struct {
	users int // running or waiting
	slots chan struct{}
}

func sessionLookupKey(p *phoneAuthProvider, bearer, origin string) sessionKey {
	return sha256.Sum256([]byte(p.ID + "\x00" + p.URL + "\x00" + origin + "\x00" + bearer))
}

// begin waits for a place to look the session up. rejected is true when the
// provider refused it a moment ago.
func (s *sessionLookups) begin(ctx context.Context, key sessionKey, client string) (done func(), rejected bool, err error) {
	now := time.Now()
	s.mu.Lock()
	if now.Before(s.rejected[key]) {
		s.mu.Unlock()
		return nil, true, nil
	}
	if now.Before(s.known[key]) {
		s.mu.Unlock()
		return func() {}, false, nil
	}
	if s.slots == nil {
		s.slots, s.clients = make(chan struct{}, sessionLookupLimit), map[string]*sessionClient{}
	}
	c := s.clients[client]
	if c == nil {
		places := sessionLookupClient
		if client == "" {
			places = sessionLookupLimit // an older platform names no address
		}
		c = &sessionClient{slots: make(chan struct{}, places)}
		s.clients[client] = c
	}
	if c.users >= sessionLookupClient+sessionLookupWaiting {
		s.mu.Unlock()
		return nil, false, errSessionLookupsBusy
	}
	c.users++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if c.users--; c.users == 0 {
			delete(s.clients, client)
		}
	}
	// The address's own places first, so its queue never fills the shared one.
	for i, slots := range []chan struct{}{c.slots, s.slots} {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			if i == 1 {
				<-c.slots
			}
			leave()
			return nil, false, errSessionLookupsBusy
		}
	}
	return func() {
		<-s.slots
		<-c.slots
		leave()
	}, false, nil
}

func (s *sessionLookups) accepted(key sessionKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rememberSession(&s.known, key, sessionKnownFor)
}

func (s *sessionLookups) refused(key sessionKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.known, key)
	rememberSession(&s.rejected, key, sessionRejectedFor)
}

func rememberSession(entries *map[sessionKey]time.Time, key sessionKey, lifetime time.Duration) {
	now := time.Now()
	if *entries == nil {
		*entries = map[sessionKey]time.Time{}
	}
	if _, exists := (*entries)[key]; !exists && len(*entries) >= sessionRememberedAt {
		for other, until := range *entries {
			if !now.Before(until) {
				delete(*entries, other)
			}
		}
		if len(*entries) >= sessionRememberedAt {
			return // forgetting a session only costs one more lookup
		}
	}
	(*entries)[key] = now.Add(lifetime)
}

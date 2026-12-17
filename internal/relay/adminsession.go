package relay

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

const (
	adminCookie      = "relay_admin"
	sessionIdle      = 2 * time.Hour
	sessionAbsolute  = 12 * time.Hour
	loginTries       = 5
	loginWindow      = 15 * time.Minute
	sessionIDBytes   = 32
	adminCookiePath  = "/admin"
	adminCookieMaxAg = int(sessionAbsolute / time.Second)
)

type adminSession struct {
	user       string
	mustChange bool
	created    time.Time
	last       time.Time
}

// sessionStore keeps admin sessions in memory. A restart logs everyone out.
type sessionStore struct {
	now func() time.Time

	mu sync.Mutex
	m  map[string]*adminSession
}

func newSessionStore(now func() time.Time) *sessionStore {
	return &sessionStore{now: now, m: map[string]*adminSession{}}
}

// create starts a session and returns its random id.
func (s *sessionStore) create(user string, mustChange bool) (string, error) {
	b := make([]byte, sessionIDBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	t := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(t)
	s.m[id] = &adminSession{user: user, mustChange: mustChange, created: t, last: t}
	return id, nil
}

// get returns a copy of a live session and refreshes its idle timer.
func (s *sessionStore) get(id string) (adminSession, bool) {
	if id == "" {
		return adminSession{}, false
	}
	t := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	ss, ok := s.m[id]
	if !ok {
		return adminSession{}, false
	}
	if expired(ss, t) {
		delete(s.m, id)
		return adminSession{}, false
	}
	ss.last = t
	return *ss, true
}

func expired(ss *adminSession, t time.Time) bool {
	return t.Sub(ss.last) >= sessionIdle || t.Sub(ss.created) >= sessionAbsolute
}

func (s *sessionStore) sweepLocked(t time.Time) {
	for id, ss := range s.m {
		if expired(ss, t) {
			delete(s.m, id)
		}
	}
}

func (s *sessionStore) delete(id string) {
	s.mu.Lock()
	delete(s.m, id)
	s.mu.Unlock()
}

// clear drops every session.
func (s *sessionStore) clear() {
	s.mu.Lock()
	s.m = map[string]*adminSession{}
	s.mu.Unlock()
}

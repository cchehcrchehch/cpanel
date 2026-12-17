package core

import (
	"sync"
	"time"

	"cpanel/internal/auth"
)

type Session struct {
	ID         string
	UserName   string
	Role       string
	CSRF       string
	CreatedAt  time.Time
	LastActive time.Time
	ExpiresAt  time.Time
}

type SessionManager struct {
	mu     sync.Mutex
	byID   map[string]*Session
	ttl    time.Duration
	lastGC time.Time
}

func NewSessionManager(ttl time.Duration) *SessionManager {
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	return &SessionManager{byID: map[string]*Session{}, ttl: ttl}
}

func (m *SessionManager) SetTTL(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	m.mu.Lock()
	m.ttl = ttl
	m.mu.Unlock()
}

func (m *SessionManager) Create(userName, role string) Session {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := &Session{
		ID:         auth.RandomToken(24),
		UserName:   userName,
		Role:       role,
		CSRF:       auth.RandomToken(16),
		CreatedAt:  now,
		LastActive: now,
		ExpiresAt:  now.Add(m.ttl),
	}
	m.byID[s.ID] = s
	m.gcLocked(now)
	return *s
}

func (m *SessionManager) Get(id string) (Session, bool) {
	if id == "" {
		return Session{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.byID[id]
	if !ok {
		return Session{}, false
	}
	now := time.Now()
	if now.After(s.ExpiresAt) {
		delete(m.byID, id)
		return Session{}, false
	}
	s.LastActive = now
	s.ExpiresAt = now.Add(m.ttl)
	return *s, true
}

func (m *SessionManager) Delete(id string) {
	m.mu.Lock()
	delete(m.byID, id)
	m.mu.Unlock()
}

func (m *SessionManager) DeleteByUser(userName string) {
	m.mu.Lock()
	for id, s := range m.byID {
		if s.UserName == userName {
			delete(m.byID, id)
		}
	}
	m.mu.Unlock()
}

func (m *SessionManager) RenameUser(oldName, newName string) {
	m.mu.Lock()
	for _, s := range m.byID {
		if s.UserName == oldName {
			s.UserName = newName
		}
	}
	m.mu.Unlock()
}

func (m *SessionManager) gcLocked(now time.Time) {
	if len(m.byID) < 512 || now.Sub(m.lastGC) < time.Minute {
		return
	}
	m.lastGC = now
	for id, s := range m.byID {
		if now.After(s.ExpiresAt) {
			delete(m.byID, id)
		}
	}
}

type ipState struct {
	failures    int
	lockedUntil time.Time
	lastFail    time.Time
}

// IPTracker locks an address for 5 minutes after 5 consecutive failures.
type IPTracker struct {
	mu      sync.Mutex
	entries map[string]*ipState
}

const (
	ipFreeFailures = 5
	ipLockDuration = 5 * time.Minute
	ipMaxEntries   = 4096
)

func NewIPTracker() *IPTracker {
	return &IPTracker{entries: map[string]*ipState{}}
}

func (t *IPTracker) Locked(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.entries[ip]
	if !ok {
		return false
	}
	if time.Now().Before(st.lockedUntil) {
		return true
	}
	if st.failures >= ipFreeFailures {
		delete(t.entries, ip)
	}
	return false
}

func (t *IPTracker) RecordFailure(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	st, ok := t.entries[ip]
	if !ok {
		if len(t.entries) >= ipMaxEntries {
			for k, v := range t.entries {
				if now.Sub(v.lastFail) > 10*time.Minute {
					delete(t.entries, k)
				}
			}
		}
		st = &ipState{}
		t.entries[ip] = st
	}
	st.failures++
	st.lastFail = now
	if st.failures >= ipFreeFailures {
		st.lockedUntil = now.Add(ipLockDuration)
		st.failures = 0
	}
}

func (t *IPTracker) Reset(ip string) {
	t.mu.Lock()
	delete(t.entries, ip)
	t.mu.Unlock()
}

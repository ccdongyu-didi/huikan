// Package workspace opens isolated member databases and the public guest sample.
package workspace

import (
	"database/sql"
	"errors"
	"regexp"
	"sync"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/identity"
)

// A recreated identity database can reuse numeric user IDs. Only the random
// folder from the authenticated session identifies a member's databases.
var validFolder = regexp.MustCompile("^[0-9a-f]{32}$")

func DatabaseName(folder string, demo bool) (string, error) {
	if !validFolder.MatchString(folder) {
		return "", errors.New("invalid workspace")
	}
	if demo {
		return "w_" + folder + "_demo", nil
	}
	return "w_" + folder + "_personal", nil
}

type entry[T any] struct {
	db        *sql.DB
	service   *T
	guestDate string
}

// Store keeps one service (including its ingestion state) per database.
type Store[T any] struct {
	connect   func(string) (*sql.DB, error)
	bind      func(*sql.DB, bool, string) (*T, error)
	mu        sync.Mutex
	lifecycle sync.RWMutex
	opening   sync.Map
	Existing  func(string) (*sql.DB, error)
	opened    map[string]entry[T]
}

func New[T any](connect func(string) (*sql.DB, error), bind func(*sql.DB, bool, string) (*T, error)) *Store[T] {
	return &Store[T]{connect: connect, bind: bind, opened: make(map[string]entry[T])}
}

func (m *Store[T]) Close() {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.opened {
		s.db.Close()
	}
	clear(m.opened)
}

func (m *Store[T]) Open(u identity.Session) (*T, error) {
	name, err := DatabaseName(u.MemberFolder(), u.Demo)
	if err != nil {
		return nil, err
	}
	return m.open(name, u.Demo, u.MemberFolder(), "", false)
}

// OpenGuest uses one dedicated database, disjoint from all member folders.
func (m *Store[T]) OpenGuest() (*T, error) {
	return m.open("guest", true, "", calendar.CompletedSession(time.Now()), false)
}

func (m *Store[T]) OpenScheduled(g identity.Schedule) (*T, error) {
	name, err := DatabaseName(g.Folder(), false)
	if err != nil || g.ID == "" {
		return nil, errors.New("invalid schedule workspace")
	}
	return m.open(name, false, g.Folder(), "", true)
}
func (m *Store[T]) open(name string, demo bool, folder, guestDate string, scheduled bool) (*T, error) {
	m.lifecycle.RLock()
	defer m.lifecycle.RUnlock()
	lock, _ := m.opening.LoadOrStore(name, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	m.mu.Lock()
	cached, ok := m.opened[name]
	m.mu.Unlock()
	if ok {
		s := cached
		if guestDate > s.guestDate {
			if err := seed(s.db, guestDate, true); err != nil {
				return nil, err
			}
			s.guestDate = guestDate
			m.mu.Lock()
			m.opened[name] = s
			m.mu.Unlock()
		}
		return s.service, nil
	}
	connect := m.connect
	if scheduled {
		if m.Existing == nil {
			return nil, errors.New("缺少已有个人空间连接器")
		}
		connect = m.Existing
	}
	db, err := connect(name)
	if err != nil {
		return nil, err
	}
	db.SetConnMaxIdleTime(5 * time.Minute)
	if guestDate != "" {
		err = seed(db, guestDate, true)
	} else if demo {
		err = SeedDemo(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	s, err := m.bind(db, demo, folder)
	if err != nil {
		db.Close()
		return nil, err
	}
	m.mu.Lock()
	m.opened[name] = entry[T]{db, s, guestDate}
	m.mu.Unlock()
	return s, nil
}

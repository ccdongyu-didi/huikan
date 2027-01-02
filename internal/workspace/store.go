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
	connect func(string) (*sql.DB, error)
	bind    func(*sql.DB, bool, string) (*T, error)
	mu      sync.Mutex
	opened  map[string]entry[T]
}

func New[T any](connect func(string) (*sql.DB, error), bind func(*sql.DB, bool, string) (*T, error)) *Store[T] {
	return &Store[T]{connect: connect, bind: bind, opened: make(map[string]entry[T])}
}

func (m *Store[T]) Close() {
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
	return m.open(name, u.Demo, u.MemberFolder(), "")
}

// OpenGuest uses one dedicated database, disjoint from all member folders.
func (m *Store[T]) OpenGuest() (*T, error) {
	return m.open("guest", true, "", calendar.CompletedSession(time.Now()))
}

func (m *Store[T]) open(name string, demo bool, folder, guestDate string) (*T, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.opened[name]; ok {
		if guestDate > s.guestDate {
			if err := seed(s.db, guestDate, true); err != nil {
				return nil, err
			}
			s.guestDate = guestDate
			m.opened[name] = s
		}
		return s.service, nil
	}
	db, err := m.connect(name)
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
	m.opened[name] = entry[T]{db, s, guestDate}
	return s, nil
}

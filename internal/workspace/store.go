// Package workspace opens isolated member databases and initializes demo data.
package workspace

import (
	"database/sql"
	"errors"
	"regexp"
	"sync"
	"time"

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
	db      *sql.DB
	service *T
}

// Store keeps one service (including its ingestion state) per database.
type Store[T any] struct {
	connect func(string) (*sql.DB, error)
	bind    func(*sql.DB, bool) *T
	mu      sync.Mutex
	opened  map[string]entry[T]
}

func New[T any](connect func(string) (*sql.DB, error), bind func(*sql.DB, bool) *T) *Store[T] {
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.opened[name]; ok {
		return s.service, nil
	}
	db, err := m.connect(name)
	if err != nil {
		return nil, err
	}
	db.SetConnMaxIdleTime(5 * time.Minute)
	if u.Demo {
		if err = SeedDemo(db); err != nil {
			db.Close()
			return nil, err
		}
	}
	s := m.bind(db, u.Demo)
	m.opened[name] = entry[T]{db, s}
	return s, nil
}

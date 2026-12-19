// Package cache keeps immutable GitHub responses (the job lists of completed
// runs) in SQLite, so a second report for the same month makes a handful of
// requests instead of one per run.
package cache

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/ghapi"
	_ "modernc.org/sqlite" // database/sql driver "sqlite"
)

// Store is a path -> body table.
type Store struct{ db *sql.DB }

// Open creates (if needed) and opens the cache database at file.
func Open(file string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS responses (
		path TEXT PRIMARY KEY, body BLOB NOT NULL, fetched_at INTEGER NOT NULL)`); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Get returns the cached body, or ok=false.
func (s *Store) Get(path string) ([]byte, bool, error) {
	var b []byte
	err := s.db.QueryRow(`SELECT body FROM responses WHERE path = ?`, path).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// Put stores a body.
func (s *Store) Put(path string, body []byte) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO responses (path, body, fetched_at) VALUES (?, ?, ?)`,
		path, body, time.Now().Unix())
	return err
}

// Client wraps another client. Get always goes to the network; GetImmutable
// answers from the store when it can. A nil Store disables caching.
type Client struct {
	Inner  ghapi.Client
	Store  *Store
	hits   atomic.Int64
	misses atomic.Int64
}

// Get passes through.
func (c *Client) Get(path string) ([]byte, error) { return c.Inner.Get(path) }

// GetImmutable is for responses that can never change (jobs of a finished run).
func (c *Client) GetImmutable(path string) ([]byte, error) {
	if c.Store != nil {
		if b, ok, err := c.Store.Get(path); err == nil && ok {
			c.hits.Add(1)
			return b, nil
		}
	}
	c.misses.Add(1)
	b, err := c.Inner.Get(path)
	if err != nil {
		return nil, err
	}
	if c.Store != nil {
		if err := c.Store.Put(path, b); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Stats returns cache hits and misses for GetImmutable.
func (c *Client) Stats() (hits, misses int64) { return c.hits.Load(), c.misses.Load() }

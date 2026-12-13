// Package registry records configured proxy identities and their latest connections.
package registry

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Proxy struct {
	ID              string `json:"proxyId"`
	Name            string `json:"name"`
	Agent           string `json:"agent"`
	LastConnectedAt int64  `json:"lastConnectedAt,omitempty"`
}

type key struct{ id, agent string }

type registration struct {
	index    int
	digest   [sha256.Size]byte
	tokenEnv string
}

type Registry struct {
	db      *sql.DB
	entries map[key]registration // immutable after startup
	mu      sync.Mutex
	proxies []Proxy
}

// Open reconciles the database with the current configuration. Only configured
// pairs retain their timestamps. A removed pair loses its registration.
func Open(configPath, dbPath, browserToken string, extraBrowserKeys ...string) (*Registry, error) {
	r := &Registry{entries: make(map[key]registration), proxies: []Proxy{}}
	if err := r.configure(configPath, append([]string{browserToken}, extraBrowserKeys...)); err != nil {
		return nil, err
	}
	if dbPath != ":memory:" {
		// Treat -db as a filename only. Avoid implicit SQLite URI options.
		if dbPath == "" || strings.Contains(dbPath, "?") || strings.HasPrefix(dbPath, "file:") {
			return nil, errors.New("expected a registry database file path")
		}
		f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	r.db = db
	if err := r.reconcile(); err != nil {
		db.Close()
		return nil, err
	}
	return r, nil
}

func (r *Registry) reconcile() error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS sessionhub_proxies (
		proxy_id TEXT NOT NULL,
		agent TEXT NOT NULL,
		name TEXT NOT NULL,
		last_connected_at INTEGER NOT NULL,
		PRIMARY KEY (proxy_id, agent)
	)`); err != nil {
		return err
	}
	// The configuration holds at most 64 pairs. Carry over just the live
	// timestamps and replace this small set in a single transaction.
	for i, p := range r.proxies {
		row := tx.QueryRow(`SELECT last_connected_at FROM sessionhub_proxies
			WHERE proxy_id=? AND agent=?`, p.ID, p.Agent)
		err := row.Scan(&r.proxies[i].LastConnectedAt)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM sessionhub_proxies`); err != nil {
		return err
	}
	for _, p := range r.proxies {
		_, err := tx.Exec(`INSERT INTO sessionhub_proxies (proxy_id,agent,name,last_connected_at)
			VALUES (?,?,?,?)`, p.ID, p.Agent, p.Name, p.LastConnectedAt)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *Registry) Close() error { return r.db.Close() }

// TokenEnvNames identifies credentials to remove from child environments.
func (r *Registry) TokenEnvNames() []string {
	names := make([]string, 0, len(r.entries))
	for _, entry := range r.entries {
		names = append(names, entry.tokenEnv)
	}
	return names
}

func (r *Registry) Authorized(id, agent, authorization string) bool {
	entry, ok := r.entries[key{id, agent}]
	got := sha256.Sum256([]byte(authorization))
	return subtle.ConstantTimeCompare(entry.digest[:], got[:]) == 1 && ok
}

func (r *Registry) Connected(id, agent string) error {
	entry, ok := r.entries[key{id, agent}]
	if !ok {
		return errors.New("unknown proxy registration")
	}
	now := time.Now().Unix()
	if _, err := r.db.Exec(`UPDATE sessionhub_proxies SET last_connected_at=? WHERE proxy_id=? AND agent=?`, now, id, agent); err != nil {
		return err
	}
	// A registration must not block reads of other agents on disk I/O.
	r.mu.Lock()
	r.proxies[entry.index].LastConnectedAt = now
	r.mu.Unlock()
	return nil
}

func (r *Registry) List() []Proxy {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.proxies)
}

package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// Store owns the SQLite connection and schema migrations. Higher layers should
// use their service abstractions rather than issuing SQL from HTTP handlers.
type Store struct {
	db       *sql.DB
	closeMu  sync.Mutex
	closed   bool
	closeErr error
}

// DB is retained as a compatibility alias for integrations using the initial
// database.DB name.
type DB = Store

// Open opens (or creates) a SQLite database and applies the security schema.
// SQLite is configured for WAL mode, foreign keys, and bounded lock waits.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("database path is required")
	}
	// This entry point accepts file names, not arbitrary SQLite DSNs: an
	// untrusted _pragma parameter could execute additional SQL on connection.
	if strings.HasPrefix(path, "file:") || strings.ContainsRune(path, 0) {
		return nil, errors.New("database path must be a file name, not a SQLite URI")
	}
	dsn := ":memory:"
	if path != ":memory:" {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
		file, err := os.OpenFile(absolute, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, fmt.Errorf("open database file: %w", err)
		}
		// OpenFile's mode does not restrict an existing Unix database. Windows
		// deployments must also provision a private ACL on the database directory.
		if err := file.Chmod(0o600); err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("restrict database file permissions: %w", err)
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
		uriPath := filepath.ToSlash(absolute)
		if !strings.HasPrefix(uriPath, "/") {
			uriPath = "/" + uriPath
		}
		dsn = (&url.URL{Scheme: "file", Path: uriPath}).String()
	}
	query := url.Values{}
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", dsn+"?"+query.Encode())
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Every new handle receives the DSN pragmas; one connection bounds resource
	// usage. IMMEDIATE transactions serialize read-check-write across Stores.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := &Store{db: db}
	if err := store.configure(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) configure() error {
	if s == nil || s.db == nil {
		return errors.New("nil database store")
	}
	for _, pragma := range []string{"PRAGMA journal_mode = WAL", "PRAGMA synchronous = NORMAL"} {
		if _, err := s.db.Exec(pragma); err != nil {
			return fmt.Errorf("configure sqlite: %w", err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 4 {
		return errors.New("database schema is newer than this application")
	}
	for _, statement := range schemaStatements {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("apply sqlite schema: %w", err)
		}
	}
	if version == 1 {
		for _, stmt := range []string{
			`ALTER TABLE users ADD COLUMN display_name TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE users ADD COLUMN avatar TEXT NOT NULL DEFAULT ''`,
		} {
			if _, err := tx.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
				return fmt.Errorf("migrate sqlite schema v2: %w", err)
			}
		}
	}
	if version > 0 && version < 3 {
		for _, stmt := range []string{
			`ALTER TABLE projects ADD COLUMN mc_versions_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(mc_versions_json))`,
			`ALTER TABLE projects ADD COLUMN loaders_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(loaders_json))`,
		} {
			if _, err := tx.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
				return fmt.Errorf("migrate sqlite schema v3: %w", err)
			}
		}
	}
	if _, err := tx.Exec("PRAGMA user_version = 4"); err != nil {
		return err
	}
	return tx.Commit()
}

// DB exposes the connection to trusted service packages. HTTP handlers should
// not call this method; use a domain service instead.
func (s *Store) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// SQL is an explicit compatibility spelling for DB.
func (s *Store) SQL() *sql.DB { return s.DB() }

// BeginTx starts a transaction for trusted repository/service code.
func (s *Store) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nil database store")
	}
	return s.db.BeginTx(ctx, opts)
}

// Close closes the underlying connection. It is safe to call more than once.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	s.closeErr = s.db.Close()
	return s.closeErr
}

var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS users (
		id TEXT PRIMARY KEY NOT NULL,
		username TEXT NOT NULL COLLATE NOCASE UNIQUE CHECK (length(username) BETWEEN 1 AND 64),
		display_name TEXT NOT NULL DEFAULT '',
		avatar TEXT NOT NULL DEFAULT '',
		password_hash TEXT NOT NULL,
		role TEXT NOT NULL CHECK (role IN ('admin', 'user')),
		admin_slot INTEGER UNIQUE CHECK ((role = 'admin' AND admin_slot = 1) OR (role = 'user' AND admin_slot IS NULL)),
		revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0, 1)),
		created_at INTEGER NOT NULL
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS single_admin_idx ON users(role) WHERE role = 'admin'`,
	`CREATE TABLE IF NOT EXISTS sessions (
		id TEXT PRIMARY KEY NOT NULL,
		secret_hash BLOB NOT NULL UNIQUE CHECK (length(secret_hash) = 32),
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL CHECK (expires_at > created_at),
		last_used_at INTEGER NOT NULL,
		revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0, 1)),
		ip TEXT NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS sessions_user_idx ON sessions(user_id)`,
	`CREATE TABLE IF NOT EXISTS api_tokens (
		id TEXT PRIMARY KEY NOT NULL,
		secret_hash BLOB NOT NULL UNIQUE CHECK (length(secret_hash) = 32),
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
		actions_json TEXT NOT NULL CHECK (json_valid(actions_json) AND json_type(actions_json) = 'array'),
		project_ids_json TEXT NOT NULL CHECK (json_valid(project_ids_json) AND json_type(project_ids_json) = 'array'),
		ip_allowlist_json TEXT NOT NULL CHECK (json_valid(ip_allowlist_json) AND json_type(ip_allowlist_json) = 'array'),
		rate_limit INTEGER NOT NULL CHECK (rate_limit BETWEEN 1 AND 1000000),
		expires_at INTEGER NOT NULL CHECK (expires_at > created_at),
		created_at INTEGER NOT NULL,
		last_used_at INTEGER NOT NULL DEFAULT 0,
		revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0, 1))
	)`,
	`CREATE INDEX IF NOT EXISTS api_tokens_user_idx ON api_tokens(user_id)`,
	`CREATE TABLE IF NOT EXISTS rate_buckets (
		token_id TEXT PRIMARY KEY REFERENCES api_tokens(id) ON DELETE CASCADE,
		window_start INTEGER NOT NULL,
		uses INTEGER NOT NULL CHECK (uses >= 0)
	)`,
	`CREATE TABLE IF NOT EXISTS projects (
		id TEXT PRIMARY KEY NOT NULL,
		owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
		slug TEXT NOT NULL COLLATE NOCASE UNIQUE,
		name TEXT NOT NULL,
		summary TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		type TEXT NOT NULL DEFAULT '',
		icon TEXT NOT NULL DEFAULT '',
		tags_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(tags_json)),
		mc_versions_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(mc_versions_json)),
		loaders_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(loaders_json)),
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		downloads INTEGER NOT NULL DEFAULT 0 CHECK (downloads >= 0)
	)`,
	`CREATE TABLE IF NOT EXISTS versions (
		id TEXT PRIMARY KEY NOT NULL,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		version_number TEXT NOT NULL,
		channel TEXT NOT NULL DEFAULT '',
		changelog TEXT NOT NULL DEFAULT '',
		filename TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0 CHECK (size >= 0),
		sha1 TEXT NOT NULL DEFAULT '',
		sha512 TEXT NOT NULL DEFAULT '',
		loaders_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(loaders_json)),
		mc_versions_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(mc_versions_json)),
		metadata_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(metadata_json)),
		storage_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(storage_json)),
		backend TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		downloads INTEGER NOT NULL DEFAULT 0 CHECK (downloads >= 0),
		published INTEGER NOT NULL DEFAULT 0 CHECK (published IN (0, 1)),
		UNIQUE (project_id, version_number),
		UNIQUE (id, project_id)
	)`,
	`CREATE INDEX IF NOT EXISTS versions_project_idx ON versions(project_id, created_at DESC)`,
	`CREATE TABLE IF NOT EXISTS release_reservations (
		id TEXT PRIMARY KEY NOT NULL,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		version_key TEXT NOT NULL,
		filename_key TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		UNIQUE(project_id,version_key),
		UNIQUE(project_id,filename_key)
	)`,
	`CREATE INDEX IF NOT EXISTS reservations_project_idx ON release_reservations(project_id)`,
	`CREATE TABLE IF NOT EXISTS signed_links (
		id TEXT PRIMARY KEY NOT NULL,
		secret_hash BLOB NOT NULL UNIQUE CHECK (length(secret_hash) = 32),
		version_id TEXT NOT NULL,
		project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
		created_by TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		creator_secret_hash BLOB NOT NULL CHECK (length(creator_secret_hash) = 32),
		creator_is_api INTEGER NOT NULL CHECK (creator_is_api IN (0, 1)),
		expires_at INTEGER NOT NULL CHECK (expires_at > created_at),
		max_uses INTEGER NOT NULL CHECK (max_uses BETWEEN 1 AND 1000000),
		uses INTEGER NOT NULL DEFAULT 0 CHECK (uses >= 0 AND uses <= max_uses),
		created_at INTEGER NOT NULL,
		revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0, 1)),
		FOREIGN KEY (version_id, project_id) REFERENCES versions(id, project_id) ON DELETE CASCADE
	)`,
	`CREATE INDEX IF NOT EXISTS signed_links_project_idx ON signed_links(project_id, created_at DESC)`,
	`CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY NOT NULL,
		value BLOB NOT NULL,
		updated_at INTEGER NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS audits (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		actor TEXT NOT NULL,
		action TEXT NOT NULL,
		resource TEXT NOT NULL,
		ip TEXT NOT NULL DEFAULT '',
		status INTEGER NOT NULL,
		created_at INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS audits_created_idx ON audits(created_at DESC)`,
	`CREATE TABLE IF NOT EXISTS curseforge_ids (
		numeric_id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL CHECK (kind IN ('project', 'file')),
		native_id TEXT NOT NULL,
		UNIQUE(kind, native_id)
	)`,
	`CREATE TABLE IF NOT EXISTS upload_tickets (
		id TEXT PRIMARY KEY NOT NULL,
		secret_hash BLOB NOT NULL UNIQUE CHECK (length(secret_hash) = 32),
		purpose TEXT NOT NULL CHECK (purpose IN ('inspect', 'publish')),
		project_id TEXT NOT NULL DEFAULT '',
		filename TEXT NOT NULL,
		sha256 TEXT NOT NULL CHECK (length(sha256) = 64),
		size INTEGER NOT NULL CHECK (size > 0),
		payload_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload_json)),
		created_by TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		creator_secret_hash BLOB NOT NULL CHECK (length(creator_secret_hash) = 32),
		creator_is_api INTEGER NOT NULL CHECK (creator_is_api IN (0, 1)),
		expires_at INTEGER NOT NULL CHECK (expires_at > created_at),
		created_at INTEGER NOT NULL,
		consumed INTEGER NOT NULL DEFAULT 0 CHECK (consumed IN (0, 1))
	)`,
	`CREATE INDEX IF NOT EXISTS upload_tickets_expiry_idx ON upload_tickets(expires_at)`,
}

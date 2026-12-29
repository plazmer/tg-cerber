package store

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

type SQLiteRepository struct {
	db *sql.DB
}

func NewSQLiteRepository(path string) (*SQLiteRepository, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Один писатель: обработчики апдейтов и фоновый janitor ходят в БД параллельно.
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(context.Background(), `PRAGMA busy_timeout = 5000;`); err != nil {
		db.Close()
		return nil, fmt.Errorf("set busy_timeout: %w", err)
	}
	var legacy bool
	if err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name IN ('protection','join_requests','pending_verifications'))").Scan(&legacy); err != nil || legacy {
		db.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("legacy SQLite database: choose a new DB_PATH for multiple groups")
	}
	if _, err := db.ExecContext(context.Background(), `PRAGMA journal_mode = WAL;`); err != nil {
		db.Close()
		return nil, fmt.Errorf("set journal_mode: %w", err)
	}

	repo := &SQLiteRepository{db: db}
	if err := repo.initialize(); err != nil {
		db.Close()
		return nil, err
	}

	return repo, nil
}

func (r *SQLiteRepository) Close() error {
	return r.db.Close()
}

func (r *SQLiteRepository) DB() *sql.DB { return r.db }
func (r *SQLiteRepository) initialize() error {
	_, err := r.db.Exec(`
CREATE TABLE IF NOT EXISTS groups(gid INTEGER PRIMARY KEY,title TEXT NOT NULL,username TEXT NOT NULL DEFAULT '',mode TEXT NOT NULL DEFAULT 'off',welcome INTEGER DEFAULT 300,warning INTEGER DEFAULT 60,approved INTEGER DEFAULT 30);
CREATE TABLE IF NOT EXISTS discoveries(gid INTEGER PRIMARY KEY,title TEXT,username TEXT,mid INTEGER NOT NULL,ignored INTEGER DEFAULT 0);
CREATE TABLE IF NOT EXISTS people(id INTEGER PRIMARY KEY,first_name TEXT DEFAULT '',last_name TEXT DEFAULT '',username TEXT DEFAULT '',name TEXT DEFAULT '',started INTEGER DEFAULT 0,active_gid INTEGER);
CREATE TABLE IF NOT EXISTS members(gid INTEGER,uid INTEGER,state TEXT NOT NULL,card INTEGER DEFAULT 0,rev INTEGER DEFAULT 1,retry INTEGER DEFAULT 0,dirty INTEGER DEFAULT 0,created INTEGER DEFAULT(unixepoch()),PRIMARY KEY(gid,uid));
CREATE TABLE IF NOT EXISTS candidates(gid INTEGER,id INTEGER,nonce INTEGER,PRIMARY KEY(gid,id));
CREATE TABLE IF NOT EXISTS events(gid INTEGER,uid INTEGER,action TEXT,at INTEGER DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS dm_activity(uid INTEGER PRIMARY KEY,last_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS pending_dm(uid INTEGER,mid INTEGER,saved BLOB,PRIMARY KEY(uid,mid));
CREATE TABLE IF NOT EXISTS routes(chat_id INTEGER,mid INTEGER,gid INTEGER,uid INTEGER,PRIMARY KEY(chat_id,mid));
CREATE TABLE IF NOT EXISTS removed(gid INTEGER,mid INTEGER,uid INTEGER,thread INTEGER,saved BLOB,backup INTEGER DEFAULT 0,deleted INTEGER DEFAULT 0,marker INTEGER DEFAULT 0,restored INTEGER DEFAULT 0,retry INTEGER DEFAULT 0,PRIMARY KEY(gid,mid));
CREATE TABLE IF NOT EXISTS timers(gid INTEGER,uid INTEGER,mid INTEGER,ephemeral INTEGER,kind TEXT,due INTEGER);
CREATE TABLE IF NOT EXISTS inbox(id INTEGER PRIMARY KEY,body BLOB,attempts INTEGER DEFAULT 0,due INTEGER DEFAULT 0);
CREATE TABLE IF NOT EXISTS processed_updates(update_id INTEGER PRIMARY KEY,created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX IF NOT EXISTS idx_processed_updates_created ON processed_updates(created_at);
CREATE INDEX IF NOT EXISTS idx_events_uid ON events(gid,uid,at);
CREATE INDEX IF NOT EXISTS idx_removed_uid ON removed(gid,uid,restored);
CREATE TABLE IF NOT EXISTS hook_config(url_hash TEXT);
`)
	return err
}

package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyDBIsNotMigrated(t *testing.T) {
	p := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE protection(gid INTEGER);INSERT INTO protection VALUES(-77)"); err != nil {
		t.Fatal(err)
	}
	if _, err = NewSQLiteRepository(p); err == nil || !strings.Contains(err.Error(), "DB_PATH") {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow("SELECT gid FROM protection").Scan(&n); err != nil || n != -77 {
		t.Fatal("old data changed")
	}
	if err = db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='groups'").Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected migration")
	}
}

package hub

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestPrimaryDatabaseMigrationRetainsWALAndRollback(t *testing.T) {
	path := func() string { return filepath.Join(t.TempDir(), "agenttether.db") }
	original, migrated, upgraded := path(), path(), path()
	db, err := sql.Open("sqlite", original)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL;
		PRAGMA wal_autocheckpoint=0;
		CREATE TABLE hub_cluster_state(id INTEGER PRIMARY KEY, cluster_id TEXT, node TEXT, applying INTEGER);
		INSERT INTO hub_cluster_state VALUES(1,'original','home',0);
		CREATE TABLE messages(text TEXT);
		PRAGMA wal_checkpoint(TRUNCATE);
		INSERT INTO messages VALUES('only in WAL')`); err != nil {
		t.Fatal(err)
	}
	// Hold the fixture open without writes to retain the uncheckpointed WAL.
	// An interrupted Windows service leaves this file behind on disk.
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			t.Fatalf("empty fixture: %v", err)
		}
		return data
	}
	main, wal := read(original), read(original+"-wal")
	copyTo := func(from, to string) {
		t.Helper()
		if id, err := CopyPrimaryDatabase(from, to); err != nil || id != "original" {
			t.Fatalf("pair after copy %q: %v", id, err)
		}
	}
	copyTo(original, migrated)
	if !bytes.Equal(main, read(original)) || !bytes.Equal(wal, read(original+"-wal")) {
		t.Fatal("migration modified the rollback source")
	}
	check := func(path string, count int, add bool) {
		t.Helper()
		db, err := openFilePool(path, 1, "rw")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM messages").Scan(&n); err != nil || n != count {
			t.Fatalf("wanted %d rows, got %d: %v", count, n, err)
		}
		if add {
			if _, err := db.Exec("INSERT INTO messages VALUES('new')"); err != nil {
				t.Fatal(err)
			}
		}
	}
	check(migrated, 1, true)
	copyTo(migrated, upgraded)
	check(upgraded, 2, true)
	check(migrated, 2, false)
	check(original, 1, false)
	if _, err := CopyPrimaryDatabase(original, migrated); err == nil {
		t.Fatal("overwrote an existing database")
	}
	check(migrated, 2, false)
}

func TestPrimaryDatabaseMigrationRejectsInvalidState(t *testing.T) {
	path := func() string { return filepath.Join(t.TempDir(), "agenttether.db") }
	for _, kind := range []string{"missing", "truncated", "corrupt", "standby", "applying", "unpaired"} {
		t.Run(kind, func(t *testing.T) {
			src, dst := path(), path()
			switch kind {
			case "missing":
			case "truncated", "corrupt":
				n := 10
				if kind == "corrupt" {
					n = 4096
				}
				if err := os.WriteFile(src, bytes.Repeat([]byte{'x'}, n), 0600); err != nil {
					t.Fatal(err)
				}
			default:
				db, err := sql.Open("sqlite", src)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				id, node := "pair", "home"
				if kind == "standby" {
					node = "office"
				} else if kind == "unpaired" {
					id = ""
				}
				if _, err := db.Exec("CREATE TABLE hub_cluster_state(id,cluster_id,node,applying)"); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec("INSERT INTO hub_cluster_state VALUES(1,?,?,?)", id, node, kind == "applying"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := CopyPrimaryDatabase(src, dst); err == nil {
				t.Fatal("invalid source accepted")
			}
		})
	}
}

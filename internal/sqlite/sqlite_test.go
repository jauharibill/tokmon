package sqlite

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJSONReadsTypesAndWAL(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	if err := Exec(db, `
PRAGMA journal_mode=WAL;
CREATE TABLE t (id integer, name text, cost real, note text);
INSERT INTO t VALUES (1, 'a', 0.25, NULL);
INSERT INTO t VALUES (2, 'b', 1.5, 'x');
`); err != nil {
		t.Fatal(err)
	}
	tables, err := Tables(db)
	if err != nil || !tables["t"] || tables["nope"] {
		t.Fatalf("tables: %v %v", tables, err)
	}
	// The rows live in the -wal file: the reader must see them.
	var rows []struct {
		ID   int64   `json:"id"`
		Name string  `json:"name"`
		Cost float64 `json:"cost"`
		Note string  `json:"note"`
	}
	if err := JSON(db, "SELECT id, name, cost, note FROM t ORDER BY id", &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != 1 || rows[0].Name != "a" || rows[0].Cost != 0.25 || rows[0].Note != "" {
		t.Fatalf("rows: %+v", rows)
	}
	if rows[1].Cost != 1.5 || rows[1].Note != "x" {
		t.Fatalf("row 2: %+v", rows[1])
	}
}

func TestJSONReadOnly(t *testing.T) {
	db := filepath.Join(t.TempDir(), "ro.db")
	if err := Exec(db, "CREATE TABLE t (x integer); INSERT INTO t VALUES (7);"); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	// A write through the read-only connection is refused by SQLite.
	if err := JSON(db, "INSERT INTO t VALUES (8)", &[]struct{}{}); err == nil {
		t.Fatal("read-only query wrote to the database")
	}
	after, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatal("database file changed during a read")
	}
}

func TestJSONEmpty(t *testing.T) {
	db := filepath.Join(t.TempDir(), "empty.db")
	if err := Exec(db, "CREATE TABLE t (x integer);"); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		X int64 `json:"x"`
	}
	if err := JSON(db, "SELECT x FROM t", &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("want no rows, got %v", rows)
	}
}

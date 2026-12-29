// Package sqlite reads SQLite databases through the pure-Go driver
// modernc.org/sqlite, so tokmon works without the sqlite3 CLI and can be
// built with CGO disabled (including for Windows). Readers open databases
// read-only: they never write to a live tool's database.
package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// Tables lists the table names in the database at path.
func Tables(path string) (map[string]bool, error) {
	var rows []struct {
		Name string `json:"name"`
	}
	if err := JSON(path, "SELECT name FROM sqlite_master WHERE type='table'", &rows); err != nil {
		return nil, err
	}
	t := make(map[string]bool, len(rows))
	for _, r := range rows {
		t[r.Name] = true
	}
	return t, nil
}

// JSON runs query read-only and decodes the rows into out, a pointer to a
// slice of structs: columns become JSON keys by name, like the `sqlite3
// -json` output the CLI used to produce.
func JSON(path, query string, out any) error {
	db, err := open(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(query)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	cols, err := rows.Columns()
	if err != nil {
		rows.Close()
		return err
	}
	objs := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return err
		}
		obj := make(map[string]any, len(cols))
		for i, c := range cols {
			switch v := vals[i].(type) {
			case []byte:
				obj[c] = string(v) // blobs and raw bytes read as text
			case nil:
			default:
				obj[c] = v
			}
		}
		objs = append(objs, obj)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	b, err := json.Marshal(objs)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%s: decode rows: %w", path, err)
	}
	return nil
}

// Exec runs statements that change the database. The demo fixtures and the
// tests use it; the log readers never call it on a live file.
func Exec(path, script string) error {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	db, err := open(path, false)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(script); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// dsn names a database file for the driver. mode=ro keeps live and snapshot
// databases write-free; busy_timeout waits out a concurrent writer.
func dsn(path string, readOnly bool) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed // Windows drive letter or UNC share
	}
	q := url.Values{}
	if readOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
	}
	q.Add("_pragma", "busy_timeout(5000)")
	return (&url.URL{Scheme: "file", Path: slashed, RawQuery: q.Encode()}).String()
}

func open(path string, readOnly bool) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn(path, readOnly))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one reader at a time per database
	return db, nil
}

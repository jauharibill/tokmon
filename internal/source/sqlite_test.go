package source_test

import (
	"testing"

	"github.com/jauharibill/tokmon/internal/sqlite"
)

// execSQL builds a fixture database through the in-process driver, so the
// tests need no sqlite3 binary.
func execSQL(t *testing.T, db, ddl string) {
	t.Helper()
	if err := sqlite.Exec(db, ddl); err != nil {
		t.Fatalf("fixture %s: %v", db, err)
	}
}

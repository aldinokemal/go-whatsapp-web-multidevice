// Package pgtest provides isolated schemas for opt-in PostgreSQL integration tests.
package pgtest

import (
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
)

// Open requires a direct connection to a dedicated test database. Each test
// gets a private search_path, including connections opened with the returned URI.
func Open(t *testing.T) (*sql.DB, string) {
	t.Helper()
	raw := os.Getenv("GOWA_TEST_POSTGRES_URI")
	if raw == "" {
		t.Skip("set GOWA_TEST_POSTGRES_URI to a direct PostgreSQL test database URI")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" {
		t.Fatal("invalid GOWA_TEST_POSTGRES_URI")
	}
	schema := "gowa_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	q := u.Query()
	q.Del("search_path")
	q.Set("options", strings.TrimSpace(q.Get("options")+" -csearch_path="+schema))
	u.RawQuery = q.Encode()
	db, err := sql.Open("postgres", u.String())
	if err != nil {
		t.Fatal("open test database")
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("clean up test schema: %v", err)
		}
	})
	var actual string
	if err := db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&actual); err != nil || actual != schema {
		t.Fatal("test connection does not honor search_path")
	}
	return db, u.String()
}

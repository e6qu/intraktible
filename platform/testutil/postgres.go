// SPDX-License-Identifier: AGPL-3.0-or-later

package testutil

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// PostgresSchema gives a test a Postgres schema of its own: it returns the DSN in
// INTRAKTIBLE_TEST_POSTGRES with its search path set to a schema this call creates
// and the end of the test drops, and skips the test when the variable is not set.
//
// The database is shared with other packages' tests running at the same time. A
// projection runtime keeps read models for its build and retires the ones of builds
// it sees no sign of life from, so a test that shortens that wait on the shared
// schema would delete what another package's test is reading.
func PostgresSchema(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set INTRAKTIBLE_TEST_POSTGRES (a pgx DSN) to run this on Postgres")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("test_%d", time.Now().UnixNano())
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop the test's schema %s: %v", schema, err)
		}
		_ = admin.Close(context.Background())
	})
	scoped, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := scoped.Query()
	query.Set("search_path", schema)
	scoped.RawQuery = query.Encode()
	return scoped.String()
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/audit"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
	"github.com/e6qu/intraktible/server"
)

// A rolling upgrade starts the next release beside this one on the same store.
// The next release builds read models of its own there. This process must go on as
// it was: ready, healthy, and serving the events recorded after the other started,
// until the rollout takes it away.
func TestAProcessGoesOnServingWhileAnotherBuildStartsBesideIt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	path := filepath.Join(t.TempDir(), "projections.db")
	st, err := store.NewSQLite(path)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	log := eventlog.NewMemory()
	srv, err := server.New(ctx, server.Config{Modules: "all", StoreKind: "sqlite"}, log, st)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	// Cancel before Close: the workers stop on cancellation, and Close waits for them.
	defer func() {
		cancel()
		srv.Close()
	}()

	get := func(path string) (int, map[string]any) {
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("GET %s: %v: %s", path, err, w.Body.String())
		}
		return w.Code, body
	}
	if code, body := get("/readyz"); code != http.StatusOK {
		t.Fatalf("before the next release starts: /readyz %d %v", code, body)
	}

	// The next release: the same read models, another build, its own handle.
	nextStore, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nextStore.Close() }()
	next := projection.New(log, nextStore, server.Projectors("all")...).AsBuild("the-next-release")
	if err := next.Start(ctx); err != nil {
		t.Fatal(err)
	}
	// Registered last, so it runs first: the consumer is gone before its store closes.
	defer func() {
		cancel()
		next.Wait()
	}()
	recorded, err := log.Append(ctx, eventlog.Envelope{
		Org: "demo", Workspace: "main", Actor: "t", Stream: "s", Type: "test.after_the_upgrade",
	})
	if err != nil {
		t.Fatal(err)
	}

	tenant := identity.Identity{Org: "demo", Workspace: "main", Actor: "t"}
	holds := func(st store.Store) bool {
		entries, err := audit.Read(ctx, st, tenant, audit.Query{Type: "test.after_the_upgrade"})
		if err != nil {
			t.Fatal(err)
		}
		return len(entries) == 1
	}
	serving, err := srv.Projections.Store()
	if err != nil {
		t.Fatal(err)
	}
	beside, err := next.Store()
	if err != nil {
		t.Fatal(err)
	}
	if !testutil.EventuallyWithin(t, 10*time.Second, func() bool {
		return srv.Projections.Applied() >= recorded.Seq && next.Applied() >= recorded.Seq
	}) {
		t.Fatalf("of %d events this process applied %d and the next release %d (errors: %v, %v)",
			recorded.Seq, srv.Projections.Applied(), next.Applied(), srv.Projections.Err(), next.Err())
	}
	if !holds(serving) {
		t.Fatal("this process does not serve an event recorded after the next release started")
	}
	if !holds(beside) {
		t.Fatal("the next release does not hold the event in its own read models")
	}
	if code, body := get("/readyz"); code != http.StatusOK {
		t.Fatalf("with the next release beside it this process left the pool: /readyz %d %v", code, body)
	}
	if code, body := get("/healthz"); code != http.StatusOK {
		t.Fatalf("with the next release beside it this process reports itself unhealthy: %d %v", code, body)
	}
	if _, capacity := get("/capacity"); capacity["status"] != "ok" {
		t.Fatalf("/capacity = %v", capacity)
	}
}

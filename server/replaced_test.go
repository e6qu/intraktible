// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
	"github.com/e6qu/intraktible/server"
)

// A rolling upgrade starts the next release beside this one on the same store.
// The next release rebuilds the read models and owns them from then on. This
// process must leave the pool, and must not look sick: a supervisor that restarted
// it would have it rebuild the store with the logic being replaced.
func TestAProcessAnotherBuildReplacedLeavesThePoolAndStaysAlive(t *testing.T) {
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
	if _, err := log.Append(ctx, eventlog.Envelope{
		Org: "demo", Workspace: "main", Actor: "t", Stream: "s", Type: "test.after_the_upgrade",
	}); err != nil {
		t.Fatal(err)
	}

	var ready map[string]any
	if !testutil.EventuallyWithin(t, 5*time.Second, func() bool {
		var code int
		code, ready = get("/readyz")
		return code == http.StatusServiceUnavailable
	}) {
		t.Fatalf("the replaced process still reports ready: %v", ready)
	}
	if reason, _ := ready["error"].(string); !strings.Contains(reason, "the-next-release") {
		t.Fatalf("/readyz does not say which build replaced it: %v", ready)
	}
	if code, body := get("/healthz"); code != http.StatusOK {
		t.Fatalf("the replaced process reports itself unhealthy, which invites a restart: %d %v", code, body)
	}
	if _, capacity := get("/capacity"); capacity["status"] != "replaced" {
		t.Fatalf("/capacity = %v", capacity)
	}
	if next.Applied() != log.Head() || next.Err() != nil {
		t.Fatalf("the next release is at %d of %d: %v", next.Applied(), log.Head(), next.Err())
	}
}

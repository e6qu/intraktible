// SPDX-License-Identifier: AGPL-3.0-or-later

package testutil

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
)

// API is a running, in-process copy of the full HTTP stack (auth middleware +
// module routes + live projections), backing the API's HTTP-based e2e tests.
type API struct {
	Server   *httptest.Server
	Key      string
	Identity identity.Identity

	// log + rt let a request wait for the read model to reflect every event
	// appended so far, so HTTP-level read-after-write is deterministic in tests
	// (production reads are eventually consistent — see settle).
	log     eventlog.Log
	rt      *projection.Runtime
	keyring *auth.Keyring
}

// AddKey registers another API key on the server's keyring and returns a view of
// the same server that authenticates with it — for cross-actor or cross-scope
// interactions (four-eyes approvals, environment-scope enforcement).
func (a *API) AddKey(key string, k auth.APIKey) *API {
	a.keyring.Add(key, k)
	c := *a
	c.Key = key
	return &c
}

// NewLogStore opens a per-test WAL (closed on cleanup) and a fresh in-memory
// store — the common backing pair for a module's e2e harness.
func NewLogStore(t *testing.T) (eventlog.Log, store.Store) {
	t.Helper()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatalf("testutil: open WAL: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log, store.NewMemory()
}

// StartAPI assembles the same handler chain as cmd/intraktible (auth-gated /v1,
// recover/request-id/logger middleware) over a real httptest server, with the
// given module routes and projections wired to log/st. It seeds an API key
// resolving to id and tears everything down on test cleanup. The key is scoped to
// all environments; use StartAPIScoped to test environment scoping.
func StartAPI(t *testing.T, log eventlog.Log, st store.Store, key string, id identity.Identity, routes func(*http.ServeMux), projectors ...projection.Projector) *API {
	return StartAPIScoped(t, log, st, key, auth.ScopeAll, id, routes, projectors...)
}

// StartAPIScoped is StartAPI with an explicit API-key scope, for exercising the
// environment-scope enforcement on the decide endpoints.
func StartAPIScoped(t *testing.T, log eventlog.Log, st store.Store, key string, scope auth.Scope, id identity.Identity, routes func(*http.ServeMux), projectors ...projection.Projector) *API {
	t.Helper()

	keyring := auth.NewKeyring()
	keyring.Add(key, auth.APIKey{ID: "test", Identity: id, Scope: scope, Role: auth.RoleAdmin})
	sessions := auth.NewSessions()

	api := http.NewServeMux()
	routes(api)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rt := projection.New(log, st, projectors...)
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("testutil: projection start: %v", err)
	}

	root := http.NewServeMux()
	root.Handle("/v1/", httpx.Chain(api, httpx.Authenticate(keyring, sessions), httpx.Authorize))
	handler := httpx.Chain(root, httpx.Recover, httpx.RequestID, httpx.Logger)

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &API{Server: srv, Key: key, Identity: id, log: log, rt: rt, keyring: keyring}
}

// Settle waits until the read model reflects every event appended so far, so
// a test that calls a handler directly after a write reads what it wrote. It
// fails the test when the projection does not catch up.
// Append writes an event straight to the server's log, for a test that needs
// history no command writes any more.
func (a *API) Append(t *testing.T, e eventlog.Envelope) {
	t.Helper()
	if _, err := a.log.Append(context.Background(), e); err != nil {
		t.Fatalf("append %s: %v", e.Type, err)
	}
}

func (a *API) Settle(t *testing.T) {
	t.Helper()
	if a.rt == nil || a.log == nil {
		return
	}
	deadline := time.Now().Add(5 * time.Second)
	for a.rt.Applied() < a.log.Head() {
		if time.Now().After(deadline) {
			t.Fatalf("testutil: the projection stopped at seq %d of %d", a.rt.Applied(), a.log.Head())
		}
		time.Sleep(time.Millisecond)
	}
}

// Request issues an authenticated request to the test server, asserts the
// response status, and decodes the JSON body into out (pass nil to skip
// decoding). A non-nil body is JSON encoded. The response body is always closed.
func (a *API) Request(t *testing.T, method, path string, body any, wantStatus int, out any) {
	a.RequestWithHeaders(t, method, path, body, nil, wantStatus, out)
}

// RequestWithHeaders is Request plus explicit request headers for contracts
// such as required idempotency keys and conditional writes.
func (a *API) RequestWithHeaders(
	t *testing.T,
	method, path string,
	body any,
	headers map[string]string,
	wantStatus int,
	out any,
) {
	t.Helper()
	a.Settle(t) // read-after-write: the read model reflects every prior write
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("testutil: marshal request body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, a.Server.URL+path, rdr)
	if err != nil {
		t.Fatalf("testutil: build request: %v", err)
	}
	req.Header.Set("X-Api-Key", a.Key)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.Server.Client().Do(req)
	if err != nil {
		t.Fatalf("testutil: %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != wantStatus {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s -> %d, want %d (body: %s)", method, path, resp.StatusCode, wantStatus, b)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("testutil: decode response: %v", err)
		}
	}
}

// RequestStatus issues an authenticated request and returns the status code
// without asserting it — for polling an eventually-consistent read (e.g. a
// decision record that the projection has not applied yet, which 404s until it
// catches up). On a 2xx with a non-nil out it best-effort decodes the body.
// Transport/build errors still fail the test.
func (a *API) RequestStatus(t *testing.T, method, path string, body, out any) int {
	t.Helper()
	a.Settle(t)
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("testutil: marshal request body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, a.Server.URL+path, rdr)
	if err != nil {
		t.Fatalf("testutil: build request: %v", err)
	}
	req.Header.Set("X-Api-Key", a.Key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.Server.Client().Do(req)
	if err != nil {
		t.Fatalf("testutil: %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if out != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("testutil: decode response: %v", err)
		}
	}
	return resp.StatusCode
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package httpx_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
)

// admitted is the tenancy decision for tests about something else: every
// caller is admitted with the role its credential carries.
func admitted(_ context.Context, _ identity.Identity, p httpx.Principal, _ bool) (auth.Role, error) {
	return p.Role, nil
}

// entitled lets a key be issued to any actor, for tests about the key
// lifecycle rather than about who may hold one.
func entitled(context.Context, httpx.KeyIssuer, identity.Identity, auth.Role) error { return nil }

// refusal is a tenancy refusal as the control plane reports one.
type refusal struct{ code string }

func (r refusal) Error() string       { return "tenancy: " + r.code }
func (r refusal) RefusalCode() string { return r.code }

type gateCall struct {
	id             identity.Identity
	principal      httpx.Principal
	administration bool
}

// gated serves a mux behind Authenticate, TenantGate, and the role check, the
// order the server wires them in, and records what the gate was asked.
func gated(t *testing.T, decide httpx.TenantAccess) (*httptest.Server, *[]gateCall) {
	t.Helper()
	keyring := auth.NewKeyring()
	keyring.Add("member-key", auth.APIKey{
		ID: "member", Role: auth.RoleAdmin, Scope: auth.ScopeAll,
		Identity: identity.Identity{Org: "acme", Workspace: "main", Actor: "alice"},
	})
	keyring.Add("operator-key", auth.APIKey{
		ID: "operator", Role: auth.RoleAdmin, Scope: auth.ScopeAll, Platform: true,
		Identity: identity.Identity{Org: "default", Workspace: "main", Actor: "bootstrap"},
	})
	api := http.NewServeMux()
	echo := func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"role": string(httpx.RoleOf(r.Context()))})
	}
	api.HandleFunc("GET /v1/flows", echo)
	api.HandleFunc("POST /v1/flows", echo)
	api.HandleFunc("POST /v1/platform/orgs/{org}/resume", echo)
	api.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/resume", echo)

	var calls []gateCall
	access := func(ctx context.Context, id identity.Identity, p httpx.Principal, administration bool) (auth.Role, error) {
		calls = append(calls, gateCall{id, p, administration})
		return decide(ctx, id, p, administration)
	}
	root := http.NewServeMux()
	root.Handle("/v1/", httpx.Chain(api,
		httpx.Authenticate(keyring, auth.NewSessions()),
		httpx.TenantGate(access, api),
		httpx.AuthorizeRoutes(api),
	))
	srv := httptest.NewServer(root)
	t.Cleanup(srv.Close)
	return srv, &calls
}

func call(t *testing.T, srv *httptest.Server, method, path, key string) (int, map[string]string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", key)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := map[string]string{}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("%s %s: decode: %v", method, path, err)
	}
	return resp.StatusCode, body
}

func TestTheTenantGateRefusesWithTheControlPlanesCode(t *testing.T) {
	t.Parallel()
	srv, _ := gated(t, func(context.Context, identity.Identity, httpx.Principal, bool) (auth.Role, error) {
		return "", refusal{"workspace_suspended"}
	})
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/v1/flows"},
		{http.MethodPost, "/v1/flows"},
		{http.MethodPost, "/v1/orgs/acme/workspaces/main/resume"},
	} {
		status, body := call(t, srv, route.method, route.path, "member-key")
		if status != http.StatusForbidden || body["code"] != "workspace_suspended" {
			t.Fatalf("%s %s = %d %v, want 403 with code workspace_suspended", route.method, route.path, status, body)
		}
	}
}

func TestTheTenantGateNarrowsTheCredentialsRoleBeforeTheRoleCheck(t *testing.T) {
	t.Parallel()
	srv, _ := gated(t, func(context.Context, identity.Identity, httpx.Principal, bool) (auth.Role, error) {
		return auth.RoleViewer, nil
	})
	// The key is an admin key; the control plane grants its holder viewer.
	if status, body := call(t, srv, http.MethodGet, "/v1/flows", "member-key"); status != http.StatusOK || body["role"] != "viewer" {
		t.Fatalf("read = %d %v, want 200 as viewer", status, body)
	}
	if status, body := call(t, srv, http.MethodPost, "/v1/flows", "member-key"); status != http.StatusForbidden {
		t.Fatalf("write = %d %v, want 403: the granted role is below the route's", status, body)
	}
}

func TestTheTenantGateTellsTheControlPlaneWhichRequestsAdministerIt(t *testing.T) {
	t.Parallel()
	srv, calls := gated(t, admitted)
	call(t, srv, http.MethodGet, "/v1/flows", "operator-key")
	call(t, srv, http.MethodPost, "/v1/platform/orgs/acme/resume", "operator-key")
	call(t, srv, http.MethodPost, "/v1/orgs/acme/workspaces/main/resume", "member-key")
	want := []gateCall{
		{identity.Identity{Org: "default", Workspace: "main", Actor: "bootstrap"},
			httpx.Principal{Role: auth.RoleAdmin, Scope: auth.ScopeAll, Platform: true}, false},
		{identity.Identity{Org: "default", Workspace: "main", Actor: "bootstrap"},
			httpx.Principal{Role: auth.RoleAdmin, Scope: auth.ScopeAll, Platform: true}, true},
		{identity.Identity{Org: "acme", Workspace: "main", Actor: "alice"},
			httpx.Principal{Role: auth.RoleAdmin, Scope: auth.ScopeAll}, true},
	}
	if len(*calls) != len(want) {
		t.Fatalf("gate asked %d times, want %d: %+v", len(*calls), len(want), *calls)
	}
	for i, got := range *calls {
		if got != want[i] {
			t.Fatalf("call %d = %+v, want %+v", i, got, want[i])
		}
	}
}

func TestTheTenantGateFailsClosedWhenTheControlPlaneCannotAnswer(t *testing.T) {
	t.Parallel()
	srv, _ := gated(t, func(context.Context, identity.Identity, httpx.Principal, bool) (auth.Role, error) {
		return "", errors.New("store: connection refused")
	})
	status, body := call(t, srv, http.MethodGet, "/v1/flows", "member-key")
	if status != http.StatusInternalServerError || body["code"] != "" {
		t.Fatalf("got %d %v, want a 500 that is not presented as a refusal", status, body)
	}
	if strings.Contains(body["error"], "connection refused") {
		t.Fatalf("a server fault leaked its cause: %v", body)
	}
}

func TestLoginRefusesAKeyTheControlPlaneRefuses(t *testing.T) {
	t.Parallel()
	keyring := auth.NewKeyring()
	keyring.Add("k", auth.APIKey{
		ID: "k", Role: auth.RoleAdmin, Scope: auth.ScopeAll,
		Identity: identity.Identity{Org: "acme", Workspace: "main", Actor: "alice"},
	})
	sessions := auth.NewSessions()
	login := httpx.LoginHandler(keyring, sessions, func(context.Context, identity.Identity, httpx.Principal, bool) (auth.Role, error) {
		return "", refusal{"membership_revoked"}
	})
	rec := httptest.NewRecorder()
	login(rec, httptest.NewRequest(http.MethodPost, "/v1/login", strings.NewReader(`{"api_key":"k"}`)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"membership_revoked"`) {
		t.Fatalf("login = %d %s, want 403 membership_revoked", rec.Code, rec.Body.String())
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("a refused login set a cookie: %v", cookies)
	}
}

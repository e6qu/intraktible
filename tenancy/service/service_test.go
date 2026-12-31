// SPDX-License-Identifier: AGPL-3.0-or-later

package service_test

import (
	"context"
	"testing"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
	"github.com/e6qu/intraktible/tenancy/command"
	"github.com/e6qu/intraktible/tenancy/projection"
	"github.com/e6qu/intraktible/tenancy/service"
)

// startTenancy assembles the tenancy routes over the HTTP harness, with the
// seeded key as the deployment's operator and "google" as its one configured
// sign-on provider. The harness has no tenant gate: what a tenant's state does
// to a request is tested where the gate is wired, in the server package.
func startTenancy(t *testing.T) *testutil.API {
	t.Helper()
	log, st := testutil.NewLogStore(t)
	operator := identity.Identity{Org: "default", Workspace: "main", Actor: "bootstrap"}
	var api *testutil.API
	settle := func(context.Context, uint64) error {
		api.Settle(t)
		return nil
	}
	svc := service.New(command.NewHandler(log), st, auth.NewStoreAPIKeys(st), []string{"google"}, settle)
	api = testutil.StartAPI(t, log, st, "member-key", operator, svc.Routes, projection.Projector{})
	return api.AddKey("operator-key", auth.APIKey{
		ID: "bootstrap", Identity: operator, Scope: auth.ScopeAll, Role: auth.RoleAdmin, Platform: true,
	})
}

func TestOrganizationsOverHTTP(t *testing.T) {
	api := startTenancy(t)

	var created struct {
		OrgKey         string `json:"org_key"`
		AdminKeySecret string `json:"admin_key_secret"`
	}
	api.Request(t, "POST", "/v1/platform/orgs", map[string]any{
		"key": "acme", "display": "Acme Corp", "admin_actor": "alice",
		"config": map[string]any{"max_workspaces": 5, "max_decisions_per_month": 1000},
	}, 201, &created)
	if created.OrgKey != "acme" || created.AdminKeySecret == "" {
		t.Fatalf("create org = %+v, want the key and the administrator's secret", created)
	}
	api.Request(t, "POST", "/v1/platform/orgs", map[string]any{
		"key": "acme", "display": "Again", "admin_actor": "bob",
	}, 409, nil)

	// The fields that never did anything are no longer accepted.
	for _, removed := range []string{"plan", "residency_region"} {
		api.Request(t, "POST", "/v1/platform/orgs", map[string]any{
			"key": "beta", "display": "Beta", "admin_actor": "bob",
			"config": map[string]any{removed: "x"},
		}, 400, nil)
	}
	for _, removed := range []string{"retention_days", "feature_flags", "max_spend_usd_per_month"} {
		api.Request(t, "POST", "/v1/orgs/acme/workspaces", map[string]any{
			"key": "west", "display": "West", "config": map[string]any{removed: 1},
		}, 400, nil)
	}

	// The read model shows the main workspace and the administrator the one
	// creation event carried.
	var spaces struct {
		Workspaces []projection.WorkspaceView `json:"workspaces"`
	}
	api.Request(t, "GET", "/v1/orgs/acme/workspaces", nil, 200, &spaces)
	if len(spaces.Workspaces) != 1 || spaces.Workspaces[0].Key != "main" {
		t.Fatalf("workspaces = %+v, want main", spaces.Workspaces)
	}
	var members struct {
		Memberships []projection.MembershipView `json:"memberships"`
	}
	api.Request(t, "GET", "/v1/orgs/acme/workspaces/main/memberships", nil, 200, &members)
	if len(members.Memberships) != 1 || members.Memberships[0].Actor != "alice" ||
		members.Memberships[0].Role != "admin" || members.Memberships[0].Source != "manual" {
		t.Fatalf("memberships = %+v, want alice as admin", members.Memberships)
	}

	// A suspension shows its reason until it is lifted.
	api.Request(t, "POST", "/v1/platform/orgs/acme/suspend", map[string]any{"reason": "audit"}, 202, nil)
	var org projection.OrganizationView
	api.Request(t, "GET", "/v1/platform/orgs/acme", nil, 200, &org)
	if org.Status != "suspended" || org.Reason != "audit" || org.Config.MaxDecisions != 1000 {
		t.Fatalf("suspended org = %+v", org)
	}
	api.Request(t, "POST", "/v1/platform/orgs/acme/resume", nil, 200, nil)
	var resumed projection.OrganizationView
	api.Request(t, "GET", "/v1/platform/orgs/acme", nil, 200, &resumed)
	if resumed.Status != "active" || resumed.Reason != "" {
		t.Fatalf("resumed org = %+v", resumed)
	}

	// The membership lifecycle is reachable, and an actor that needs escaping
	// in a path is addressed whole.
	api.Request(t, "POST", "/v1/orgs/acme/workspaces/main/memberships", map[string]any{
		"actor": "team/bot@acme.test", "role": "operator",
	}, 202, nil)
	path := "/v1/orgs/acme/workspaces/main/memberships/team%2Fbot@acme.test"
	api.Request(t, "POST", path+"/role", map[string]any{"role": "editor"}, 202, nil)
	api.Request(t, "POST", path+"/suspend", map[string]any{"reason": "leave"}, 202, nil)
	api.Request(t, "GET", "/v1/orgs/acme/workspaces/main/memberships", nil, 200, &members)
	var bot projection.MembershipView
	for _, m := range members.Memberships {
		if m.Actor == "team/bot@acme.test" {
			bot = m
		}
	}
	if bot.Role != "editor" || bot.Status != "suspended" || bot.Reason != "leave" {
		t.Fatalf("membership = %+v, want a suspended editor", bot)
	}
	api.Request(t, "POST", path+"/resume", nil, 200, nil)
	api.Request(t, "POST", path+"/revoke", map[string]any{"reason": "retired"}, 202, nil)
	api.Request(t, "POST", path+"/resume", nil, 400, nil)
}

func TestSSOBindingsOverHTTP(t *testing.T) {
	api := startTenancy(t)
	api.Request(t, "POST", "/v1/platform/orgs", map[string]any{
		"key": "acme", "display": "Acme", "admin_actor": "alice",
	}, 201, nil)

	binding := map[string]any{
		"provider": "google", "domain": "acme.test", "org_key": "acme", "workspace": "main",
		"default_role": "viewer",
	}
	// A binding names a provider this deployment configured.
	unknown := map[string]any{}
	for k, v := range binding {
		unknown[k] = v
	}
	unknown["provider"] = "okta"
	api.Request(t, "POST", "/v1/platform/sso-bindings", unknown, 400, nil)

	api.Request(t, "POST", "/v1/platform/sso-bindings", binding, 202, nil)
	var listed struct {
		Bindings []projection.SSOBindingView `json:"sso_bindings"`
	}
	api.Request(t, "GET", "/v1/platform/sso-bindings", nil, 200, &listed)
	if len(listed.Bindings) != 1 || listed.Bindings[0].Domain != "acme.test" ||
		listed.Bindings[0].OrgKey != "acme" || listed.Bindings[0].CreatedBy != "bootstrap" {
		t.Fatalf("bindings = %+v", listed.Bindings)
	}

	// Deciding which sign-on users belong to which organization is the
	// operator's alone: an organization's administrator cannot claim a domain.
	orgAdmin := api.AddKey("org-admin", auth.APIKey{
		ID: "org-admin", Identity: identity.Identity{Org: "acme", Workspace: "main", Actor: "alice"},
		Scope: auth.ScopeAll, Role: auth.RoleAdmin,
	})
	orgAdmin.Request(t, "GET", "/v1/platform/sso-bindings", nil, 403, nil)
	orgAdmin.Request(t, "POST", "/v1/platform/sso-bindings", map[string]any{
		"provider": "google", "domain": "rival.test", "org_key": "acme", "workspace": "main",
		"default_role": "admin",
	}, 403, nil)

	api.Request(t, "POST", "/v1/platform/sso-bindings/remove", map[string]any{
		"provider": "google", "domain": "acme.test", "reason": "moved",
	}, 202, nil)
	api.Request(t, "GET", "/v1/platform/sso-bindings", nil, 200, &listed)
	if len(listed.Bindings) != 0 {
		t.Fatalf("bindings after removal = %+v", listed.Bindings)
	}
}

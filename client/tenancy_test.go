// SPDX-License-Identifier: AGPL-3.0-or-later

package client_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/client"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/server"
	"github.com/e6qu/intraktible/tenancy/domain"
)

const operatorKey = "dev-sandbox-key" // #nosec G101 -- the well-known public dev key, not a secret

// backend is the assembled platform behind a real listener, so the SDK is
// exercised against the routes and the access rules it will meet.
type backend struct {
	t   *testing.T
	url string
	srv *server.Server
	log eventlog.Log
}

func startBackend(t *testing.T) *backend {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	log := eventlog.NewMemory()
	srv, err := server.New(ctx, server.Config{Modules: "all", DevAPIKey: operatorKey, StoreKind: "memory"},
		log, store.NewMemory())
	if err != nil {
		cancel()
		t.Fatalf("assemble: %v", err)
	}
	listener := httptest.NewServer(srv.Handler)
	t.Cleanup(func() {
		listener.Close()
		cancel()
		srv.Close()
	})
	return &backend{t: t, url: listener.URL, srv: srv, log: log}
}

// settled waits until the read models reflect every recorded event, as a
// caller that reads its own write must.
func (b *backend) settled() {
	b.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for b.srv.Projections.Applied() < b.log.Head() {
		if time.Now().After(deadline) {
			b.t.Fatalf("read models stopped at %d of %d", b.srv.Projections.Applied(), b.log.Head())
		}
		time.Sleep(time.Millisecond)
	}
}

func (b *backend) as(key string) *client.Client { return client.New(b.url, key) }

func accepted(t *testing.T, what string) func(client.CommandResult, error) {
	t.Helper()
	return func(_ client.CommandResult, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
}

func TestGoSDKAdministersTenancyAgainstTheRealBackend(t *testing.T) {
	ctx := context.Background()
	b := startBackend(t)
	operator := b.as(operatorKey)

	created, err := operator.CreateOrganization(ctx, client.TenancyOrgCreateRequest{
		Key: "acme", Display: "Acme", AdminActor: "alice",
		Config: domain.OrganizationConfig{MaxWorkspaces: 3},
	})
	if err != nil || created.AdminKeySecret == "" {
		t.Fatalf("create organization: %+v err=%v", created, err)
	}
	admin := b.as(created.AdminKeySecret)

	orgs, err := operator.ListOrganizations(ctx)
	if err != nil || !hasOrg(orgs, "acme") {
		t.Fatalf("list organizations: %+v err=%v", orgs, err)
	}
	accepted(t, "configure organization")(operator.ConfigureOrganization(ctx, "acme",
		domain.OrganizationConfig{MaxWorkspaces: 2, MaxDecisions: 100}))
	b.settled()
	org, err := operator.GetOrganization(ctx, "acme")
	if err != nil || org.Config.MaxWorkspaces != 2 || org.Config.MaxDecisions != 100 {
		t.Fatalf("organization after configure: %+v err=%v", org, err)
	}

	// Workspaces, as the organization's administrator.
	accepted(t, "create workspace")(admin.CreateWorkspace(ctx, "acme", "west", "West", domain.WorkspaceConfig{}))
	accepted(t, "configure workspace")(admin.ConfigureWorkspace(ctx, "acme", "west",
		domain.WorkspaceConfig{MaxDecisions: 10}))
	b.settled()
	west, err := admin.GetWorkspace(ctx, "acme", "west")
	if err != nil || west.Status != domain.WorkspaceActive || west.Config.MaxDecisions != 10 {
		t.Fatalf("workspace: %+v err=%v", west, err)
	}
	workspaces, err := admin.ListWorkspaces(ctx, "acme")
	if err != nil || len(workspaces) != 2 {
		t.Fatalf("workspaces: %+v err=%v", workspaces, err)
	}
	// The organization's quota of two workspaces is a real limit.
	if _, err := admin.CreateWorkspace(ctx, "acme", "east", "East", domain.WorkspaceConfig{}); err == nil {
		t.Fatal("a third workspace was created past a quota of two")
	}

	// Memberships: grant, narrow, suspend, resume, revoke.
	accepted(t, "grant")(admin.GrantMembership(ctx, "acme", "west", "carol", domain.MembershipEditor))
	accepted(t, "change role")(admin.ChangeMembershipRole(ctx, "acme", "west", "carol", domain.MembershipViewer))
	accepted(t, "suspend membership")(admin.SuspendMembership(ctx, "acme", "west", "carol", "leave"))
	b.settled()
	if carol := membership(t, admin, "carol"); carol.Status != domain.MembershipSuspended ||
		carol.Role != domain.MembershipViewer || carol.Reason != "leave" {
		t.Fatalf("carol after suspend: %+v", carol)
	}
	accepted(t, "resume membership")(admin.ResumeMembership(ctx, "acme", "west", "carol"))
	accepted(t, "revoke membership")(admin.RevokeMembership(ctx, "acme", "west", "carol", "offboard"))
	b.settled()
	if carol := membership(t, admin, "carol"); carol.Status != domain.MembershipRemoved {
		t.Fatalf("carol after revoke: %+v", carol)
	}

	// Usage reports the quotas beside what is used.
	report, err := admin.OrganizationUsage(ctx, "acme")
	if err != nil || report.Organization.Decisions.Limit != 100 || report.Organization.Workspaces == nil ||
		report.Organization.Workspaces.Used != 2 || report.Organization.Workspaces.Limit != 2 ||
		len(report.Workspaces) != 2 {
		t.Fatalf("organization usage: %+v err=%v", report, err)
	}
	westUsage, err := admin.WorkspaceUsage(ctx, "acme", "west")
	if err != nil || westUsage.Workspace.Decisions.Limit != 10 || westUsage.Workspace.Decisions.Used != 0 ||
		westUsage.Period == "" {
		t.Fatalf("workspace usage: %+v err=%v", westUsage, err)
	}

	// Workspace and organization lifecycle. A suspended organization refuses
	// its own administrator, with the reason.
	accepted(t, "suspend workspace")(admin.SuspendWorkspace(ctx, "acme", "west", "audit"))
	accepted(t, "resume workspace")(admin.ResumeWorkspace(ctx, "acme", "west"))
	accepted(t, "delete workspace")(admin.DeleteWorkspace(ctx, "acme", "west", "closed"))
	accepted(t, "suspend organization")(operator.SuspendOrganization(ctx, "acme", "audit"))
	b.settled()
	if _, err := admin.ListWorkspaces(ctx, "acme"); err == nil || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("a suspended organization's administrator listed workspaces: %v", err)
	}
	accepted(t, "resume organization")(operator.ResumeOrganization(ctx, "acme"))
	accepted(t, "delete main")(admin.DeleteWorkspace(ctx, "acme", "main", "closing"))
	accepted(t, "delete organization")(operator.DeleteOrganization(ctx, "acme", "closed"))
	b.settled()
	if gone, err := operator.GetOrganization(ctx, "acme"); err != nil || gone.Status != domain.OrganizationDeleted {
		t.Fatalf("organization after delete: %+v err=%v", gone, err)
	}

	// Sign-on bindings name a provider this deployment configured; it has none.
	if bindings, err := operator.ListSSOBindings(ctx); err != nil || len(bindings) != 0 {
		t.Fatalf("bindings: %+v err=%v", bindings, err)
	}
	if _, err := operator.CreateSSOBinding(ctx, domain.SSOBinding{
		Provider: "okta", Domain: "example.com", OrgKey: "demo", Workspace: "main",
		DefaultRole: domain.MembershipViewer,
	}); err == nil || !strings.Contains(err.Error(), "okta") {
		t.Fatalf("a binding to an unconfigured provider: %v", err)
	}
	if _, err := operator.RemoveSSOBinding(ctx, "okta", "example.com", "never existed"); err == nil {
		t.Fatal("removed a binding that does not exist")
	}
	// Only the operator administers organizations and bindings.
	if _, err := admin.ListSSOBindings(ctx); err == nil {
		t.Fatal("a tenant administrator listed the deployment's sign-on bindings")
	}
}

func hasOrg(orgs []client.TenancyOrganization, key string) bool {
	for _, org := range orgs {
		if org.Key == key {
			return true
		}
	}
	return false
}

func membership(t *testing.T, admin *client.Client, actor string) client.TenancyMembership {
	t.Helper()
	members, err := admin.ListMemberships(context.Background(), "acme", "west")
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range members {
		if member.Actor == actor {
			return member
		}
	}
	t.Fatalf("no membership for %s in %+v", actor, members)
	return client.TenancyMembership{}
}

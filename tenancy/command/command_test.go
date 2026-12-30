// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
)

func setup(t *testing.T) (*Handler, eventlog.Log, identity.Identity) {
	t.Helper()
	log := eventlog.NewMemory()
	h := NewHandler(log).WithNow(func() time.Time {
		return time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC)
	})
	return h, log, identity.Identity{Org: "default", Workspace: "main", Actor: "bootstrap"}
}

// refuses fails unless err mentions want.
func refuses(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want a refusal mentioning %q", err, want)
	}
}

// must returns a check that a command succeeded.
func must(t *testing.T) func(eventlog.Envelope, error) {
	t.Helper()
	return func(_ eventlog.Envelope, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
}

// tenant folds the log the way a command does and reports the access state.
func tenant(t *testing.T, h *Handler, org, workspace string) domain.TenantState {
	t.Helper()
	s, err := h.fold(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s.tenant(org, workspace)
}

func member(t *testing.T, h *Handler, org, workspace, actor string) memberState {
	t.Helper()
	s, err := h.fold(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := s.members[memberKey{org, workspace, actor}]; ok {
		return *m
	}
	return memberState{}
}

func TestAnOrganizationIsCreatedWithItsMainWorkspaceAndAdministratorInOneEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, log, id := setup(t)
	must(t)(h.CreateOrganization(ctx, id, "acme", "Acme Corp", domain.OrganizationConfig{}, "alice"))

	if head := log.Head(); head != 1 {
		t.Fatalf("creation recorded %d events, want 1: an organization must never exist without its workspace and administrator", head)
	}
	if got := tenant(t, h, "acme", domain.MainWorkspace); got.Runnable("acme", "main") != nil {
		t.Fatalf("the new tenant is not runnable: %+v", got)
	}
	if m := member(t, h, "acme", "main", "alice"); m.status != domain.MembershipActive || m.role != domain.MembershipAdmin {
		t.Fatalf("administrator = %+v", m)
	}
	_, err := h.CreateOrganization(ctx, id, "acme", "Acme again", domain.OrganizationConfig{}, "bob")
	if !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate organization = %v, want ErrExists", err)
	}
	_, err = h.CreateOrganization(ctx, id, "beta", "Beta", domain.OrganizationConfig{MaxDecisions: -1}, "bob")
	refuses(t, err, "cannot be negative")
	_, err = h.CreateOrganization(ctx, id, "beta", "Beta", domain.OrganizationConfig{}, "")
	refuses(t, err, "administrator")
}

func TestALogRecordedBeforeOrganizationsCarriedTheirAdministratorStillFolds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, log, id := setup(t)
	// The three events an organization's creation used to record.
	for _, e := range []struct {
		typ     string
		payload any
	}{
		{events.TypeOrganizationCreated, events.OrganizationCreated{OrgKey: "old", Display: "Old", CreatedBy: "bootstrap"}},
		{events.TypeWorkspaceCreated, events.WorkspaceCreated{OrgKey: "old", Key: "main", Display: "Main workspace", CreatedBy: "bootstrap"}},
		{events.TypeMembershipGranted, events.MembershipGranted{OrgKey: "old", Workspace: "main", Actor: "olga", Role: domain.MembershipAdmin, GrantedBy: "bootstrap"}},
	} {
		if _, err := eventlog.AppendJSON(ctx, log, id.Org, id.Workspace, id.Actor, events.StreamTenancy, e.typ, h.now(), e.payload); err != nil {
			t.Fatal(err)
		}
	}
	if m := member(t, h, "old", "main", "olga"); m.status != domain.MembershipActive || m.source != domain.SourceManual {
		t.Fatalf("membership from the old shape = %+v", m)
	}
	// And commands continue from that state.
	must(t)(h.GrantMembership(ctx, id, "old", "main", "oscar", domain.MembershipViewer))
	must(t)(h.SuspendWorkspace(ctx, id, "old", "main", "audit"))
}

func TestOrganizationAndWorkspaceLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, id := setup(t)
	must(t)(h.CreateOrganization(ctx, id, "acme", "Acme", domain.OrganizationConfig{MaxWorkspaces: 2}, "alice"))
	must(t)(h.CreateWorkspace(ctx, id, "acme", "west", "West", domain.WorkspaceConfig{}))

	// The quota counts workspaces that are not deleted.
	_, err := h.CreateWorkspace(ctx, id, "acme", "east", "East", domain.WorkspaceConfig{})
	refuses(t, err, "quota")
	must(t)(h.DeleteWorkspace(ctx, id, "acme", "west", "closed"))
	must(t)(h.CreateWorkspace(ctx, id, "acme", "east", "East", domain.WorkspaceConfig{}))
	// A deleted workspace's key is not reused: its history is still in the log.
	_, err = h.CreateWorkspace(ctx, id, "acme", "west", "West again", domain.WorkspaceConfig{})
	if !errors.Is(err, ErrExists) {
		t.Fatalf("reusing a deleted workspace key = %v, want ErrExists", err)
	}

	// Suspend and resume repeat.
	for range 2 {
		must(t)(h.SuspendWorkspace(ctx, id, "acme", "east", "audit"))
		if got := tenant(t, h, "acme", "east").Runnable("acme", "east"); got == nil || got.Code != domain.RefusalWorkspaceSuspended {
			t.Fatalf("suspended workspace = %v", got)
		}
		_, err = h.SuspendWorkspace(ctx, id, "acme", "east", "again")
		refuses(t, err, "already suspended")
		must(t)(h.ResumeWorkspace(ctx, id, "acme", "east"))
		_, err = h.ResumeWorkspace(ctx, id, "acme", "east")
		refuses(t, err, "not suspended")
	}

	// A suspended organization refuses every workspace and creates none.
	must(t)(h.SuspendOrganization(ctx, id, "acme", "non-payment"))
	if got := tenant(t, h, "acme", "east").Runnable("acme", "east"); got == nil || got.Code != domain.RefusalOrganizationSuspended {
		t.Fatalf("workspace of a suspended organization = %v", got)
	}
	_, err = h.CreateWorkspace(ctx, id, "acme", "north", "North", domain.WorkspaceConfig{})
	refuses(t, err, "suspended")
	must(t)(h.ResumeOrganization(ctx, id, "acme"))

	// The main workspace seats the organization's administrators: it goes last.
	_, err = h.DeleteWorkspace(ctx, id, "acme", "main", "closed")
	refuses(t, err, "seats the administrators")
	_, err = h.DeleteOrganization(ctx, id, "acme", "closed")
	refuses(t, err, "not deleted")
	must(t)(h.DeleteWorkspace(ctx, id, "acme", "east", "closed"))
	must(t)(h.DeleteWorkspace(ctx, id, "acme", "main", "closed"))
	must(t)(h.DeleteOrganization(ctx, id, "acme", "closed"))
	if got := tenant(t, h, "acme", "main").Runnable("acme", "main"); got == nil || got.Code != domain.RefusalOrganizationDeleted {
		t.Fatalf("deleted organization = %v", got)
	}
	_, err = h.ConfigureOrganization(ctx, id, "acme", domain.OrganizationConfig{})
	refuses(t, err, "deleted")
	_, err = h.SuspendOrganization(ctx, id, "nobody", "x")
	refuses(t, err, "not registered")
}

func TestMembershipLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, id := setup(t)
	must(t)(h.CreateOrganization(ctx, id, "beta", "Beta", domain.OrganizationConfig{}, "alice"))
	must(t)(h.GrantMembership(ctx, id, "beta", "main", "carol", domain.MembershipEditor))
	_, err := h.GrantMembership(ctx, id, "beta", "main", "carol", domain.MembershipViewer)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("second grant = %v, want ErrExists", err)
	}
	_, err = h.GrantMembership(ctx, id, "beta", "main", "dan", "owner")
	refuses(t, err, "invalid membership role")
	_, err = h.GrantMembership(ctx, id, "beta", "nowhere", "dan", domain.MembershipViewer)
	refuses(t, err, "not registered")

	// Suspend, resume, change role, revoke, and grant again: every transition
	// can be repeated after the one that undoes it.
	for range 2 {
		must(t)(h.SuspendMembership(ctx, id, "beta", "main", "carol", "leave"))
		if m := member(t, h, "beta", "main", "carol"); m.status != domain.MembershipSuspended {
			t.Fatalf("suspended = %+v", m)
		}
		_, err = h.SuspendMembership(ctx, id, "beta", "main", "carol", "again")
		refuses(t, err, "already suspended")
		must(t)(h.ResumeMembership(ctx, id, "beta", "main", "carol"))
		must(t)(h.ChangeMembershipRole(ctx, id, "beta", "main", "carol", domain.MembershipApprover))
		_, err = h.ChangeMembershipRole(ctx, id, "beta", "main", "carol", domain.MembershipApprover)
		refuses(t, err, "already has")
		must(t)(h.RevokeMembership(ctx, id, "beta", "main", "carol", "offboard"))
		if m := member(t, h, "beta", "main", "carol"); m.status != domain.MembershipRemoved {
			t.Fatalf("revoked = %+v", m)
		}
		_, err = h.ResumeMembership(ctx, id, "beta", "main", "carol")
		refuses(t, err, "no membership")
		must(t)(h.GrantMembership(ctx, id, "beta", "main", "carol", domain.MembershipEditor))
	}
}

func TestAWorkspaceKeepsAnActiveAdministrator(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, id := setup(t)
	must(t)(h.CreateOrganization(ctx, id, "beta", "Beta", domain.OrganizationConfig{}, "alice"))

	_, err := h.RevokeMembership(ctx, id, "beta", "main", "alice", "offboard")
	refuses(t, err, "last active admin")
	_, err = h.SuspendMembership(ctx, id, "beta", "main", "alice", "leave")
	refuses(t, err, "last active admin")
	_, err = h.ChangeMembershipRole(ctx, id, "beta", "main", "alice", domain.MembershipViewer)
	refuses(t, err, "last active admin")

	// A suspended second administrator does not count.
	must(t)(h.GrantMembership(ctx, id, "beta", "main", "bob", domain.MembershipAdmin))
	must(t)(h.SuspendMembership(ctx, id, "beta", "main", "bob", "leave"))
	_, err = h.RevokeMembership(ctx, id, "beta", "main", "alice", "offboard")
	refuses(t, err, "last active admin")
	must(t)(h.ResumeMembership(ctx, id, "beta", "main", "bob"))
	must(t)(h.RevokeMembership(ctx, id, "beta", "main", "alice", "offboard"))
}

func TestSignOnAdmission(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, log, id := setup(t)
	must(t)(h.CreateOrganization(ctx, id, "acme", "Acme", domain.OrganizationConfig{}, "alice"))
	admit := func(provider, actor string, role domain.MembershipRole) (uint64, error) {
		return h.AdmitSignOn(ctx, provider, "acme", "main", actor, role)
	}

	// A first sign-in is granted a membership, recorded as the provider's.
	seq, err := admit("google", "eve@acme.test", domain.MembershipOperator)
	if err != nil || seq == 0 {
		t.Fatalf("first sign-in = %d, %v", seq, err)
	}
	if m := member(t, h, "acme", "main", "eve@acme.test"); m.role != domain.MembershipOperator || m.source != "sso:google" {
		t.Fatalf("granted = %+v", m)
	}
	// The same sign-in again records nothing.
	head := log.Head()
	if seq, err := admit("google", "eve@acme.test", domain.MembershipOperator); err != nil || seq != 0 || log.Head() != head {
		t.Fatalf("repeat sign-in recorded something: seq %d, err %v", seq, err)
	}
	// A provider-granted membership follows the role the provider asserts.
	if _, err := admit("google", "eve@acme.test", domain.MembershipEditor); err != nil {
		t.Fatal(err)
	}
	if m := member(t, h, "acme", "main", "eve@acme.test"); m.role != domain.MembershipEditor {
		t.Fatalf("role after the provider raised it = %+v", m)
	}
	// Another provider does not change it.
	if _, err := admit("okta", "eve@acme.test", domain.MembershipAdmin); err != nil {
		t.Fatal(err)
	}
	if m := member(t, h, "acme", "main", "eve@acme.test"); m.role != domain.MembershipEditor {
		t.Fatalf("another provider changed the role: %+v", m)
	}
	// An administrator's grant is left as the administrator set it.
	if _, err := admit("google", "alice", domain.MembershipViewer); err != nil {
		t.Fatal(err)
	}
	if m := member(t, h, "acme", "main", "alice"); m.role != domain.MembershipAdmin {
		t.Fatalf("a sign-on demoted an administrator's grant: %+v", m)
	}

	// A revoked member is refused, and signing in again does not grant anew.
	must(t)(h.RevokeMembership(ctx, id, "acme", "main", "eve@acme.test", "offboarded"))
	_, err = admit("google", "eve@acme.test", domain.MembershipEditor)
	var refusal *domain.Refusal
	if !errors.As(err, &refusal) || refusal.Code != domain.RefusalMembershipRevoked {
		t.Fatalf("revoked member signing in = %v, want membership_revoked", err)
	}
	if m := member(t, h, "acme", "main", "eve@acme.test"); m.status != domain.MembershipRemoved {
		t.Fatalf("a sign-in undid a revocation: %+v", m)
	}

	// A suspended workspace admits no one, and grants nothing.
	must(t)(h.SuspendWorkspace(ctx, id, "acme", "main", "audit"))
	_, err = admit("google", "new@acme.test", domain.MembershipViewer)
	if !errors.As(err, &refusal) || refusal.Code != domain.RefusalWorkspaceSuspended {
		t.Fatalf("sign-in to a suspended workspace = %v", err)
	}
	if m := member(t, h, "acme", "main", "new@acme.test"); m.transitions != 0 {
		t.Fatalf("a refused sign-in recorded a membership: %+v", m)
	}
}

func TestSSOBindings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, id := setup(t)
	must(t)(h.CreateOrganization(ctx, id, "acme", "Acme", domain.OrganizationConfig{}, "alice"))
	must(t)(h.CreateOrganization(ctx, id, "globex", "Globex", domain.OrganizationConfig{}, "gina"))
	binding := domain.SSOBinding{
		Provider: "google", Domain: "acme.test", OrgKey: "acme", Workspace: "main",
		DefaultRole: domain.MembershipViewer,
	}
	must(t)(h.CreateSSOBinding(ctx, id, binding))

	// One provider and domain has one binding: a second organization cannot
	// claim a domain that is already bound.
	claim := binding
	claim.OrgKey = "globex"
	_, err := h.CreateSSOBinding(ctx, id, claim)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("second binding for the domain = %v, want ErrExists", err)
	}
	for _, bad := range []domain.SSOBinding{
		{Provider: "", Domain: "x.test", OrgKey: "acme", Workspace: "main", DefaultRole: domain.MembershipViewer},
		{Provider: "google", Domain: "ACME.test", OrgKey: "acme", Workspace: "main", DefaultRole: domain.MembershipViewer},
		{Provider: "google", Domain: "localhost", OrgKey: "acme", Workspace: "main", DefaultRole: domain.MembershipViewer},
		{Provider: "google", Domain: "x.test", OrgKey: "acme", Workspace: "main", DefaultRole: "owner"},
		{Provider: "google", Domain: "x.test", OrgKey: "nobody", Workspace: "main", DefaultRole: domain.MembershipViewer},
		{Provider: "google", Domain: "x.test", OrgKey: "acme", Workspace: "nowhere", DefaultRole: domain.MembershipViewer},
	} {
		if _, err := h.CreateSSOBinding(ctx, id, bad); err == nil {
			t.Fatalf("binding %+v was accepted", bad)
		}
	}

	// Removed, the domain can be bound again, here to the other organization.
	_, err = h.RemoveSSOBinding(ctx, id, "google", "acme.test", "")
	refuses(t, err, "reason")
	must(t)(h.RemoveSSOBinding(ctx, id, "google", "acme.test", "moved"))
	_, err = h.RemoveSSOBinding(ctx, id, "google", "acme.test", "again")
	refuses(t, err, "no sign-on binding")
	must(t)(h.CreateSSOBinding(ctx, id, claim))
}

func TestAdoptionCreatesOnlyWhatWasNeverRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, log, id := setup(t)

	adopted, err := h.Adopt(ctx, id, "demo", "main", "dev", domain.MembershipAdmin)
	if err != nil || len(adopted) != 1 {
		t.Fatalf("first adoption = %v, %v; want the organization alone, which carries the rest", adopted, err)
	}
	if m := member(t, h, "demo", "main", "dev"); m.role != domain.MembershipAdmin {
		t.Fatalf("adopted administrator = %+v", m)
	}
	head := log.Head()
	if adopted, err := h.Adopt(ctx, id, "demo", "main", "dev", domain.MembershipAdmin); err != nil || len(adopted) != 0 || log.Head() != head {
		t.Fatalf("second adoption recorded %v, %v", adopted, err)
	}

	// A key in another workspace adopts the workspace and the membership.
	adopted, err = h.Adopt(ctx, id, "demo", "west", "svc", domain.MembershipOperator)
	if err != nil || len(adopted) != 2 {
		t.Fatalf("adoption into a new workspace = %v, %v", adopted, err)
	}

	// What an administrator ended stays ended.
	must(t)(h.RevokeMembership(ctx, id, "demo", "west", "svc", "rotated out"))
	must(t)(h.SuspendWorkspace(ctx, id, "demo", "west", "audit"))
	if adopted, err := h.Adopt(ctx, id, "demo", "west", "svc", domain.MembershipOperator); err != nil || len(adopted) != 0 {
		t.Fatalf("adoption undid an administrator's decision: %v, %v", adopted, err)
	}
	if m := member(t, h, "demo", "west", "svc"); m.status != domain.MembershipRemoved {
		t.Fatalf("revoked membership after adoption = %+v", m)
	}
	if got := tenant(t, h, "demo", "west"); got.Workspace != domain.WorkspaceSuspended {
		t.Fatalf("suspended workspace after adoption = %+v", got)
	}
}

func TestConcurrentCommandsFromTheSameStateCollide(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log := eventlog.NewMemory()
	now := func() time.Time { return time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC) }
	// Two replicas: each has its own handler, so nothing but the log fences them.
	// Their operators belong to different organizations, as a platform's can.
	first, second := NewHandler(log).WithNow(now), NewHandler(log).WithNow(now)
	a := identity.Identity{Org: "default", Workspace: "main", Actor: "ops-a"}
	b := identity.Identity{Org: "other", Workspace: "main", Actor: "ops-b"}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, attempt := range []struct {
		h  *Handler
		by identity.Identity
	}{{first, a}, {second, b}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = attempt.h.CreateOrganization(ctx, attempt.by, "acme", "Acme", domain.OrganizationConfig{}, "alice")
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, eventlog.ErrConflict), errors.Is(err, ErrExists):
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if won != 1 || log.Head() != 1 {
		t.Fatalf("%d creations won and the log holds %d events; want exactly one of each", won, log.Head())
	}
}

func TestTheIdentityProvidersFeedSuspendsResumesAndRevokesAPersonsMemberships(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, log, id := setup(t)
	must(t)(h.CreateOrganization(ctx, id, "acme", "Acme", domain.OrganizationConfig{}, "alice"))
	must(t)(h.CreateWorkspace(ctx, id, "acme", "west", "West", domain.WorkspaceConfig{}))
	must(t)(h.CreateOrganization(ctx, id, "globex", "Globex", domain.OrganizationConfig{}, "alice"))
	must(t)(h.GrantMembership(ctx, id, "acme", "main", "bob", domain.MembershipEditor))
	must(t)(h.GrantMembership(ctx, id, "acme", "west", "bob", domain.MembershipViewer))
	must(t)(h.GrantMembership(ctx, id, "globex", "main", "bob", domain.MembershipViewer))
	status := func(org, workspace, actor string) domain.MembershipStatus {
		t.Helper()
		return member(t, h, org, workspace, actor).status
	}

	// A person with no membership is nothing to act on.
	if seq, err := h.DeactivateActor(ctx, "acme", "nobody", "left"); err != nil || seq != 0 {
		t.Fatalf("deactivate a stranger = %d, %v", seq, err)
	}

	// An administrator had already suspended bob in west.
	must(t)(h.SuspendMembership(ctx, id, "acme", "west", "bob", "audit"))
	seq, err := h.DeactivateActor(ctx, "acme", "bob", "left")
	if err != nil || seq == 0 {
		t.Fatalf("deactivate = %d, %v", seq, err)
	}
	if status("acme", "main", "bob") != domain.MembershipSuspended ||
		member(t, h, "acme", "main", "bob").suspendedBy != domain.DirectoryActor {
		t.Fatalf("bob in main = %+v", member(t, h, "acme", "main", "bob"))
	}
	// Another organization's membership of the same person is not this feed's.
	if status("globex", "main", "bob") != domain.MembershipActive {
		t.Fatal("deactivation in one organization suspended a membership in another")
	}
	// Deactivating again records nothing.
	head := log.Head()
	if seq, err := h.DeactivateActor(ctx, "acme", "bob", "left"); err != nil || seq != 0 || log.Head() != head {
		t.Fatalf("repeat deactivation recorded something: %d, %v", seq, err)
	}

	// Reactivation gives back what the feed took, and not what the
	// administrator suspended.
	if _, err := h.ReactivateActor(ctx, "acme", "bob"); err != nil {
		t.Fatal(err)
	}
	if status("acme", "main", "bob") != domain.MembershipActive ||
		status("acme", "west", "bob") != domain.MembershipSuspended {
		t.Fatalf("after reactivation: main %s, west %s", status("acme", "main", "bob"), status("acme", "west", "bob"))
	}

	// The feed is not held to the last-administrator rule: a person the
	// identity provider deactivated loses access even as the only admin.
	_, err = h.SuspendMembership(ctx, id, "acme", "main", "alice", "leave")
	refuses(t, err, "last active admin")
	if _, err := h.DeactivateActor(ctx, "acme", "alice", "left"); err != nil {
		t.Fatal(err)
	}
	if status("acme", "main", "alice") != domain.MembershipSuspended {
		t.Fatal("the last administrator kept access after the identity provider deactivated them")
	}

	// Removal revokes every membership that is left, suspended or not.
	if _, err := h.RemoveActor(ctx, "acme", "bob", "deleted"); err != nil {
		t.Fatal(err)
	}
	if status("acme", "main", "bob") != domain.MembershipRemoved ||
		status("acme", "west", "bob") != domain.MembershipRemoved ||
		status("globex", "main", "bob") != domain.MembershipActive {
		t.Fatal("removal did not revoke exactly the organization's memberships")
	}
	// A revoked membership is not resumed.
	if seq, err := h.ReactivateActor(ctx, "acme", "bob"); err != nil || seq != 0 {
		t.Fatalf("reactivating a removed person = %d, %v", seq, err)
	}
	for _, refused := range []func() (uint64, error){
		func() (uint64, error) { return h.DeactivateActor(ctx, "acme", "bob", "") },
		func() (uint64, error) { return h.RemoveActor(ctx, "acme", "bob", "") },
		func() (uint64, error) { return h.ReactivateActor(ctx, "", "bob") },
	} {
		if _, err := refused(); err == nil {
			t.Fatal("an incomplete provisioning command was accepted")
		}
	}
}

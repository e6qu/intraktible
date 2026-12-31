// SPDX-License-Identifier: AGPL-3.0-or-later

// Package access answers who may act where, from the tenancy read model. It is
// what the request chain, sign-on, and background workers consult, so the
// tenancy control plane is the one authority for access.
package access

import (
	"context"
	"fmt"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/projection"
)

// Directory reads tenancy state from the projection store.
type Directory struct {
	store store.Store
}

// NewDirectory builds a Directory over the store the tenancy projector writes.
func NewDirectory(st store.Store) *Directory { return &Directory{store: st} }

// Tenant reads the lifecycle state of an organization and one of its
// workspaces.
func (d *Directory) Tenant(ctx context.Context, org, workspace string) (domain.TenantState, error) {
	var state domain.TenantState
	orgView, found, err := store.GetDoc[projection.OrganizationView](
		ctx, d.store, projection.CollectionOrgs, projection.OrgKey(org),
	)
	if err != nil {
		return state, err
	}
	if found {
		state.Organization = orgView.Status
	}
	wsView, found, err := store.GetDoc[projection.WorkspaceView](
		ctx, d.store, projection.CollectionWorkspaces, projection.WorkspaceKey(org, workspace),
	)
	if err != nil {
		return state, err
	}
	if found {
		state.Workspace = wsView.Status
	}
	return state, nil
}

// Runnable reports whether work may run for a tenant: nil when it may, a
// *domain.Refusal when the tenant's state refuses it.
func (d *Directory) Runnable(ctx context.Context, org, workspace string) error {
	state, err := d.Tenant(ctx, org, workspace)
	if err != nil {
		return err
	}
	if refusal := state.Runnable(org, workspace); refusal != nil {
		return refusal
	}
	return nil
}

// Member reads an actor's membership in a workspace.
func (d *Directory) Member(ctx context.Context, org, workspace, actor string) (domain.MemberState, error) {
	view, found, err := store.GetDoc[projection.MembershipView](
		ctx, d.store, projection.CollectionMemberships, projection.MembershipKey(org, workspace, actor),
	)
	if err != nil || !found {
		return domain.MemberState{}, err
	}
	return domain.MemberState{Status: view.Status, Role: view.Role}, nil
}

// Caller is an authenticated caller as the request chain knows it.
type Caller struct {
	Identity identity.Identity
	// Role is the ceiling the credential carries: a key's role, or the role a
	// sign-on asserted.
	Role auth.Role
	// Platform marks the deployment's operator, whose authority comes from
	// deployment configuration rather than from a membership.
	Platform bool
	// Administration marks a request to the tenancy control plane itself.
	Administration bool
}

// Admit decides whether the tenancy control plane admits a caller, and with
// which role. A member acts with the lower of the credential's role and the
// membership's, so a key never outranks the member it was issued to and a
// demotion reaches every credential at once.
//
// The operator is not a member of the tenants it administers. Its home tenant
// must still be runnable for ordinary work, but the control plane stays
// reachable to it regardless: that is how a suspended tenant is resumed.
func (d *Directory) Admit(ctx context.Context, caller Caller) (auth.Role, error) {
	id := caller.Identity
	if caller.Platform && caller.Administration {
		return caller.Role, nil
	}
	if err := d.Runnable(ctx, id.Org, id.Workspace); err != nil {
		return "", err
	}
	if caller.Platform {
		return caller.Role, nil
	}
	member, err := d.Member(ctx, id.Org, id.Workspace, id.Actor)
	if err != nil {
		return "", err
	}
	granted, refusal := member.Admits(id.Org, id.Workspace, id.Actor)
	if refusal != nil {
		return "", refusal
	}
	role := auth.Role(granted)
	if caller.Role.Rank() < role.Rank() {
		role = caller.Role
	}
	return role, nil
}

// Binding finds the workspace a sign-on provider's users in an email domain
// belong to.
func (d *Directory) Binding(ctx context.Context, provider, emailDomain string) (domain.SSOBinding, bool, error) {
	view, found, err := store.GetDoc[projection.SSOBindingView](
		ctx, d.store, projection.CollectionSSOBindings, projection.SSOBindingKey(provider, emailDomain),
	)
	if err != nil || !found {
		return domain.SSOBinding{}, false, err
	}
	return view.SSOBinding, true, nil
}

// EntitleKey decides whether an issuer may give holder an API key with a
// role. The issuer must administer the holder's workspace: its own, or any
// workspace of its organization when it administers the organization. The
// holder must be a member there whose membership grants at least the role, so
// a key is never a way to hold access the membership record does not show.
func (d *Directory) EntitleKey(
	ctx context.Context, issuer httpx.KeyIssuer, holder identity.Identity, role auth.Role,
) error {
	if holder.Workspace != issuer.Identity.Workspace &&
		!issuer.Platform && issuer.Identity.Workspace != domain.MainWorkspace {
		return fmt.Errorf(
			"tenancy: issuing a key for workspace %q requires an administrator of it or of the organization's %q workspace",
			holder.Workspace, domain.MainWorkspace,
		)
	}
	if err := d.Runnable(ctx, holder.Org, holder.Workspace); err != nil {
		return err
	}
	member, err := d.Member(ctx, holder.Org, holder.Workspace, holder.Actor)
	if err != nil {
		return err
	}
	granted, refusal := member.Admits(holder.Org, holder.Workspace, holder.Actor)
	if refusal != nil {
		return fmt.Errorf("%w; grant the membership before issuing its key", refusal)
	}
	if auth.Role(granted).Rank() < role.Rank() {
		return fmt.Errorf(
			"tenancy: the membership of %q grants %q, which a %q key would exceed", holder.Actor, granted, role,
		)
	}
	return nil
}

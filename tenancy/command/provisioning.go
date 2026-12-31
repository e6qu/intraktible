// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"errors"
	"sort"

	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
)

// The three commands below carry out what an organization's identity provider
// says about a person through its provisioning feed. They act on every
// workspace of the organization the person is a member of, and they are not
// held to the rule that a workspace keeps an active administrator: a person
// the identity provider has deactivated must lose access, and the
// organization's or the deployment's administrators can name a successor.
//
// Each returns the sequence of the last event it recorded, and zero when the
// person had no membership to act on.

// DeactivateActor suspends every active membership the actor holds in the
// organization.
func (h *Handler) DeactivateActor(ctx context.Context, orgKey, actor, reason string) (uint64, error) {
	if reason == "" {
		return 0, errors.New("tenancy: deactivation reason is required")
	}
	return h.provision(ctx, orgKey, actor, func(workspace string, m *memberState) (string, any) {
		if m.status != domain.MembershipActive {
			return "", nil
		}
		return events.TypeMembershipSuspended, events.MembershipSuspended{
			OrgKey: orgKey, Workspace: workspace, Actor: actor,
			SuspendedBy: domain.DirectoryActor, Reason: reason,
		}
	})
}

// ReactivateActor resumes the memberships DeactivateActor suspended. A
// membership an administrator suspended stays suspended.
func (h *Handler) ReactivateActor(ctx context.Context, orgKey, actor string) (uint64, error) {
	return h.provision(ctx, orgKey, actor, func(workspace string, m *memberState) (string, any) {
		if m.status != domain.MembershipSuspended || m.suspendedBy != domain.DirectoryActor {
			return "", nil
		}
		return events.TypeMembershipResumed, events.MembershipResumed{
			OrgKey: orgKey, Workspace: workspace, Actor: actor, ResumedBy: domain.DirectoryActor,
		}
	})
}

// RemoveActor revokes every membership the actor holds in the organization.
func (h *Handler) RemoveActor(ctx context.Context, orgKey, actor, reason string) (uint64, error) {
	if reason == "" {
		return 0, errors.New("tenancy: removal reason is required")
	}
	return h.provision(ctx, orgKey, actor, func(workspace string, _ *memberState) (string, any) {
		return events.TypeMembershipRevoked, events.MembershipRevoked{
			OrgKey: orgKey, Workspace: workspace, Actor: actor,
			RevokedBy: domain.DirectoryActor, Reason: reason,
		}
	})
}

// provision applies one transition to each membership of the actor in the
// organization that is not revoked, in workspace order. decide returns an
// empty type for a membership the transition does not apply to.
func (h *Handler) provision(
	ctx context.Context,
	orgKey, actor string,
	decide func(workspace string, m *memberState) (string, any),
) (uint64, error) {
	if orgKey == "" || actor == "" {
		return 0, errors.New("tenancy: organization and actor are required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return 0, err
	}
	var workspaces []string
	for key, m := range s.members {
		if key.org == orgKey && key.actor == actor && m.status != domain.MembershipRemoved {
			workspaces = append(workspaces, key.workspace)
		}
	}
	sort.Strings(workspaces)
	var last uint64
	for _, workspace := range workspaces {
		m := s.members[memberKey{orgKey, workspace, actor}]
		typ, payload := decide(workspace, m)
		if typ == "" {
			continue
		}
		by := identity.Identity{Org: orgKey, Workspace: workspace, Actor: domain.DirectoryActor}
		envelope, err := h.append(ctx, by, typ, payload, memberClaim(orgKey, workspace, actor, m.transitions))
		if err != nil {
			return last, err
		}
		last = envelope.Seq
	}
	return last, nil
}

// SPDX-License-Identifier: AGPL-3.0-or-later

// Package projection contains replayable tenancy read models.
package projection

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
)

const (
	// CollectionOrgs stores organization read models.
	CollectionOrgs = "tenancy_orgs"
	// CollectionWorkspaces stores workspace read models.
	CollectionWorkspaces = "tenancy_workspaces"
	// CollectionMemberships stores membership read models.
	CollectionMemberships = "tenancy_memberships"
	// CollectionSSOBindings stores sign-on binding read models.
	CollectionSSOBindings = "tenancy_sso_bindings"
)

// OrganizationView is one organization's read model.
type OrganizationView struct {
	Key       string                    `json:"key"`
	Display   string                    `json:"display"`
	Status    domain.OrganizationStatus `json:"status"`
	Reason    string                    `json:"reason,omitempty"`
	Config    domain.OrganizationConfig `json:"config"`
	CreatedAt string                    `json:"created_at"`
	UpdatedAt string                    `json:"updated_at"`
	DeletedAt string                    `json:"deleted_at,omitempty"`
}

// WorkspaceView is one workspace's read model.
type WorkspaceView struct {
	OrgKey    string                 `json:"org_key"`
	Key       string                 `json:"key"`
	Display   string                 `json:"display"`
	Status    domain.WorkspaceStatus `json:"status"`
	Reason    string                 `json:"reason,omitempty"`
	Config    domain.WorkspaceConfig `json:"config"`
	CreatedAt string                 `json:"created_at"`
	UpdatedAt string                 `json:"updated_at"`
	DeletedAt string                 `json:"deleted_at,omitempty"`
}

// MembershipView is one membership's read model.
type MembershipView struct {
	OrgKey    string                  `json:"org_key"`
	Workspace string                  `json:"workspace"`
	Actor     string                  `json:"actor"`
	Role      domain.MembershipRole   `json:"role"`
	Status    domain.MembershipStatus `json:"status"`
	Source    string                  `json:"source"`
	Reason    string                  `json:"reason,omitempty"`
	GrantedBy string                  `json:"granted_by"`
	GrantedAt string                  `json:"granted_at"`
	UpdatedAt string                  `json:"updated_at"`
	RevokedAt string                  `json:"revoked_at,omitempty"`
}

// SSOBindingView is one sign-on binding's read model.
type SSOBindingView struct {
	domain.SSOBinding
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
}

// Projector folds tenancy lifecycle events into read models.
type Projector struct{}

// Name identifies the projector.
func (Projector) Name() string { return "tenancy" }

// Collections lists the store collections this projector owns (reset on rebuild).
func (Projector) Collections() []string {
	return []string{CollectionOrgs, CollectionWorkspaces, CollectionMemberships, CollectionSSOBindings}
}

// Apply folds one tenancy event into the read models.
func (Projector) Apply(ctx context.Context, envelope eventlog.Envelope, st store.Store) error {
	switch envelope.Type {
	case events.TypeOrganizationCreated:
		return applyOrganizationCreated(ctx, envelope, st)
	case events.TypeOrganizationConfigured:
		var p events.OrganizationConfigured
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateOrg(ctx, st, p.OrgKey, envelope, func(v *OrganizationView) { v.Config = p.Config })
	case events.TypeOrganizationSuspended:
		var p events.OrganizationSuspended
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateOrg(ctx, st, p.OrgKey, envelope, func(v *OrganizationView) {
			v.Status, v.Reason = domain.OrganizationSuspended, p.Reason
		})
	case events.TypeOrganizationResumed:
		var p events.OrganizationResumed
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateOrg(ctx, st, p.OrgKey, envelope, func(v *OrganizationView) {
			v.Status, v.Reason = domain.OrganizationActive, ""
		})
	case events.TypeOrganizationDeleted:
		var p events.OrganizationDeleted
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateOrg(ctx, st, p.OrgKey, envelope, func(v *OrganizationView) {
			v.Status, v.Reason, v.DeletedAt = domain.OrganizationDeleted, p.Reason, ts(envelope)
		})
	case events.TypeWorkspaceCreated:
		var p events.WorkspaceCreated
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return putWorkspace(ctx, st, envelope, p.OrgKey, p.Key, p.Display, p.Config)
	case events.TypeWorkspaceConfigured:
		var p events.WorkspaceConfigured
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateWorkspace(ctx, st, p.OrgKey, p.Key, envelope, func(v *WorkspaceView) { v.Config = p.Config })
	case events.TypeWorkspaceSuspended:
		var p events.WorkspaceSuspended
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateWorkspace(ctx, st, p.OrgKey, p.Key, envelope, func(v *WorkspaceView) {
			v.Status, v.Reason = domain.WorkspaceSuspended, p.Reason
		})
	case events.TypeWorkspaceResumed:
		var p events.WorkspaceResumed
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateWorkspace(ctx, st, p.OrgKey, p.Key, envelope, func(v *WorkspaceView) {
			v.Status, v.Reason = domain.WorkspaceActive, ""
		})
	case events.TypeWorkspaceDeleted:
		var p events.WorkspaceDeleted
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateWorkspace(ctx, st, p.OrgKey, p.Key, envelope, func(v *WorkspaceView) {
			v.Status, v.Reason, v.DeletedAt = domain.WorkspaceDeleted, p.Reason, ts(envelope)
		})
	case events.TypeMembershipGranted:
		var p events.MembershipGranted
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return putMembership(ctx, st, envelope, p.OrgKey, p.Workspace, p.Actor, p.Role, p.Source, p.GrantedBy)
	case events.TypeMembershipRevoked:
		var p events.MembershipRevoked
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateMembership(ctx, st, p.OrgKey, p.Workspace, p.Actor, envelope, func(v *MembershipView) {
			v.Status, v.Reason, v.RevokedAt = domain.MembershipRemoved, p.Reason, ts(envelope)
		})
	case events.TypeMembershipSuspended:
		var p events.MembershipSuspended
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateMembership(ctx, st, p.OrgKey, p.Workspace, p.Actor, envelope, func(v *MembershipView) {
			v.Status, v.Reason = domain.MembershipSuspended, p.Reason
		})
	case events.TypeMembershipResumed:
		var p events.MembershipResumed
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateMembership(ctx, st, p.OrgKey, p.Workspace, p.Actor, envelope, func(v *MembershipView) {
			v.Status, v.Reason = domain.MembershipActive, ""
		})
	case events.TypeMembershipRoleChanged:
		var p events.MembershipRoleChanged
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutateMembership(ctx, st, p.OrgKey, p.Workspace, p.Actor, envelope, func(v *MembershipView) {
			v.Role = p.Role
		})
	case events.TypeSSOBindingCreated:
		var p events.SSOBindingCreated
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return store.PutDoc(ctx, st, CollectionSSOBindings, SSOBindingKey(p.Binding.Provider, p.Binding.Domain),
			SSOBindingView{SSOBinding: p.Binding, CreatedBy: p.CreatedBy, CreatedAt: ts(envelope)})
	case events.TypeSSOBindingRemoved:
		var p events.SSOBindingRemoved
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return st.Delete(ctx, CollectionSSOBindings, SSOBindingKey(p.Provider, p.Domain))
	default:
		return nil
	}
}

func applyOrganizationCreated(ctx context.Context, envelope eventlog.Envelope, st store.Store) error {
	var p events.OrganizationCreated
	if err := decode(envelope, &p); err != nil {
		return err
	}
	if err := store.PutDoc(ctx, st, CollectionOrgs, OrgKey(p.OrgKey), OrganizationView{
		Key: p.OrgKey, Display: p.Display, Status: domain.OrganizationActive,
		Config: p.Config, CreatedAt: ts(envelope), UpdatedAt: ts(envelope),
	}); err != nil {
		return err
	}
	if p.AdminActor == "" {
		return nil
	}
	if err := putWorkspace(
		ctx, st, envelope, p.OrgKey, domain.MainWorkspace, "Main workspace", domain.WorkspaceConfig{},
	); err != nil {
		return err
	}
	return putMembership(
		ctx, st, envelope, p.OrgKey, domain.MainWorkspace, p.AdminActor,
		domain.MembershipAdmin, domain.SourceManual, p.CreatedBy,
	)
}

func putWorkspace(
	ctx context.Context, st store.Store, envelope eventlog.Envelope,
	orgKey, key, display string, config domain.WorkspaceConfig,
) error {
	return store.PutDoc(ctx, st, CollectionWorkspaces, WorkspaceKey(orgKey, key), WorkspaceView{
		OrgKey: orgKey, Key: key, Display: display, Status: domain.WorkspaceActive,
		Config: config, CreatedAt: ts(envelope), UpdatedAt: ts(envelope),
	})
}

func putMembership(
	ctx context.Context, st store.Store, envelope eventlog.Envelope,
	orgKey, workspace, actor string, role domain.MembershipRole, source, grantedBy string,
) error {
	if source == "" {
		source = domain.SourceManual
	}
	return store.PutDoc(ctx, st, CollectionMemberships, MembershipKey(orgKey, workspace, actor), MembershipView{
		OrgKey: orgKey, Workspace: workspace, Actor: actor, Role: role,
		Status: domain.MembershipActive, Source: source,
		GrantedBy: grantedBy, GrantedAt: ts(envelope), UpdatedAt: ts(envelope),
	})
}

func mutateOrg(
	ctx context.Context, st store.Store, key string, envelope eventlog.Envelope,
	mutate func(*OrganizationView),
) error {
	view, found, err := store.GetDoc[OrganizationView](ctx, st, CollectionOrgs, OrgKey(key))
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("tenancy projection: organization %q is missing at seq %d", key, envelope.Seq)
	}
	mutate(&view)
	view.UpdatedAt = ts(envelope)
	return store.PutDoc(ctx, st, CollectionOrgs, OrgKey(key), view)
}

func mutateWorkspace(
	ctx context.Context, st store.Store, org, key string, envelope eventlog.Envelope,
	mutate func(*WorkspaceView),
) error {
	k := WorkspaceKey(org, key)
	view, found, err := store.GetDoc[WorkspaceView](ctx, st, CollectionWorkspaces, k)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf(
			"tenancy projection: workspace %q/%q is missing at seq %d", org, key, envelope.Seq,
		)
	}
	mutate(&view)
	view.UpdatedAt = ts(envelope)
	return store.PutDoc(ctx, st, CollectionWorkspaces, k, view)
}

func mutateMembership(
	ctx context.Context, st store.Store, org, ws, actor string, envelope eventlog.Envelope,
	mutate func(*MembershipView),
) error {
	k := MembershipKey(org, ws, actor)
	view, found, err := store.GetDoc[MembershipView](ctx, st, CollectionMemberships, k)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf(
			"tenancy projection: membership %q in %q/%q is missing at seq %d", actor, org, ws, envelope.Seq,
		)
	}
	mutate(&view)
	view.UpdatedAt = ts(envelope)
	return store.PutDoc(ctx, st, CollectionMemberships, k, view)
}

// The tenancy read models describe every tenant, so their keys carry an empty
// org/workspace envelope and '/' separators inside the id segment (never NUL
// bytes: Postgres text columns cannot store 0x00). Organization, workspace,
// and provider keys cannot contain '/', and a domain cannot either, so each
// key decodes one way even when the actor that ends it contains '/'.

// OrgKey is the store key of an organization.
func OrgKey(key string) string { return store.Key("", "", "org/"+key) }

// OrgPrefix lists every organization.
func OrgPrefix() string { return store.Key("", "", "org/") }

// WorkspaceKey is the store key of a workspace.
func WorkspaceKey(org, key string) string { return store.Key("", "", "ws/"+org+"/"+key) }

// WorkspacePrefix lists an organization's workspaces.
func WorkspacePrefix(org string) string { return store.Key("", "", "ws/"+org+"/") }

// MembershipKey is the store key of a membership.
func MembershipKey(org, ws, actor string) string {
	return store.Key("", "", "member/"+org+"/"+ws+"/"+actor)
}

// MembershipPrefix lists a workspace's memberships.
func MembershipPrefix(org, ws string) string { return store.Key("", "", "member/"+org+"/"+ws+"/") }

// SSOBindingKey is the store key of a sign-on binding.
func SSOBindingKey(provider, emailDomain string) string {
	return store.Key("", "", "sso/"+provider+"/"+emailDomain)
}

// SSOBindingPrefix lists every sign-on binding.
func SSOBindingPrefix() string { return store.Key("", "", "sso/") }

func ts(envelope eventlog.Envelope) string {
	return envelope.Time.Format("2006-01-02T15:04:05.999999999Z07:00")
}

func decode(envelope eventlog.Envelope, payload any) error {
	if err := json.Unmarshal(envelope.Payload, payload); err != nil {
		return fmt.Errorf("tenancy projection: decode %s seq %d: %w", envelope.Type, envelope.Seq, err)
	}
	return nil
}

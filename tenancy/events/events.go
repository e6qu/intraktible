// SPDX-License-Identifier: AGPL-3.0-or-later

// Package events defines immutable tenancy lifecycle event payloads.
package events

import (
	"github.com/e6qu/intraktible/tenancy/domain"
)

// StreamTenancy is the tenant organization/workspace/membership lifecycle stream.
const StreamTenancy = "tenancy"

const (
	TypeOrganizationCreated    = "tenancy.organization.created"
	TypeOrganizationConfigured = "tenancy.organization.configured"
	TypeOrganizationSuspended  = "tenancy.organization.suspended"
	TypeOrganizationResumed    = "tenancy.organization.resumed"
	TypeOrganizationDeleted    = "tenancy.organization.deleted"
)

const (
	TypeWorkspaceCreated    = "tenancy.workspace.created"
	TypeWorkspaceConfigured = "tenancy.workspace.configured"
	TypeWorkspaceSuspended  = "tenancy.workspace.suspended"
	TypeWorkspaceResumed    = "tenancy.workspace.resumed"
	TypeWorkspaceDeleted    = "tenancy.workspace.deleted"
)

const (
	TypeMembershipGranted     = "tenancy.membership.granted"
	TypeMembershipRevoked     = "tenancy.membership.revoked"
	TypeMembershipSuspended   = "tenancy.membership.suspended"
	TypeMembershipResumed     = "tenancy.membership.resumed"
	TypeMembershipRoleChanged = "tenancy.membership.role_changed"
)

const (
	TypeSSOBindingCreated = "tenancy.sso_binding.created"
	TypeSSOBindingRemoved = "tenancy.sso_binding.removed"
)

// TypeQuotaExhausted records the first refusal of a quota in a period.
const TypeQuotaExhausted = "tenancy.quota.exhausted"

// OrganizationCreated records the creation of a new organization. When
// AdminActor is set the event also creates the organization's main workspace
// and that actor's administrator membership in it, so an organization never
// exists without them. Events recorded before the field existed are followed
// by separate workspace and membership events instead.
type OrganizationCreated struct {
	OrgKey     string                    `json:"org_key"`
	Display    string                    `json:"display"`
	Config     domain.OrganizationConfig `json:"config"`
	CreatedBy  string                    `json:"created_by"`
	AdminActor string                    `json:"admin_actor,omitempty"`
}

// OrganizationConfigured records a configuration change to an organization.
type OrganizationConfigured struct {
	OrgKey    string                    `json:"org_key"`
	Config    domain.OrganizationConfig `json:"config"`
	ChangedBy string                    `json:"changed_by"`
}

// OrganizationSuspended records an organization suspension.
type OrganizationSuspended struct {
	OrgKey      string `json:"org_key"`
	Reason      string `json:"reason"`
	SuspendedBy string `json:"suspended_by"`
}

// OrganizationResumed records an organization resumption.
type OrganizationResumed struct {
	OrgKey    string `json:"org_key"`
	ResumedBy string `json:"resumed_by"`
}

// OrganizationDeleted records an organization deletion.
type OrganizationDeleted struct {
	OrgKey    string `json:"org_key"`
	Reason    string `json:"reason"`
	DeletedBy string `json:"deleted_by"`
}

// WorkspaceCreated records the creation of a workspace.
type WorkspaceCreated struct {
	OrgKey    string                 `json:"org_key"`
	Key       string                 `json:"key"`
	Display   string                 `json:"display"`
	Config    domain.WorkspaceConfig `json:"config"`
	CreatedBy string                 `json:"created_by"`
}

// WorkspaceConfigured records a workspace configuration change.
type WorkspaceConfigured struct {
	OrgKey    string                 `json:"org_key"`
	Key       string                 `json:"key"`
	Config    domain.WorkspaceConfig `json:"config"`
	ChangedBy string                 `json:"changed_by"`
}

// WorkspaceSuspended records a workspace suspension.
type WorkspaceSuspended struct {
	OrgKey      string `json:"org_key"`
	Key         string `json:"key"`
	Reason      string `json:"reason"`
	SuspendedBy string `json:"suspended_by"`
}

// WorkspaceResumed records a workspace resumption.
type WorkspaceResumed struct {
	OrgKey    string `json:"org_key"`
	Key       string `json:"key"`
	ResumedBy string `json:"resumed_by"`
}

// WorkspaceDeleted records a workspace deletion.
type WorkspaceDeleted struct {
	OrgKey    string `json:"org_key"`
	Key       string `json:"key"`
	Reason    string `json:"reason"`
	DeletedBy string `json:"deleted_by"`
}

// MembershipGranted records a membership grant. Source is domain.SourceManual
// for an administrator's grant (and for every grant recorded before sources
// existed), or the sign-on provider that granted it at first sign-in.
type MembershipGranted struct {
	OrgKey    string                `json:"org_key"`
	Workspace string                `json:"workspace"`
	Actor     string                `json:"actor"`
	Role      domain.MembershipRole `json:"role"`
	GrantedBy string                `json:"granted_by"`
	Source    string                `json:"source,omitempty"`
}

// MembershipRoleChanged records a change of a membership's role.
type MembershipRoleChanged struct {
	OrgKey    string                `json:"org_key"`
	Workspace string                `json:"workspace"`
	Actor     string                `json:"actor"`
	Role      domain.MembershipRole `json:"role"`
	ChangedBy string                `json:"changed_by"`
}

// SSOBindingCreated records that a sign-on provider's users in one email
// domain belong to a workspace.
type SSOBindingCreated struct {
	Binding   domain.SSOBinding `json:"binding"`
	CreatedBy string            `json:"created_by"`
}

// SSOBindingRemoved records the removal of a sign-on binding.
type SSOBindingRemoved struct {
	Provider  string `json:"provider"`
	Domain    string `json:"domain"`
	Reason    string `json:"reason"`
	RemovedBy string `json:"removed_by"`
}

// QuotaExhausted records that a quota refused work for the first time at a
// limit in a period. Period is the UTC month ("2006-01") of the refusal; a
// monthly quota's Used is that month's count, a standing quota's is the count
// at the refusal.
type QuotaExhausted struct {
	OrgKey    string            `json:"org_key"`
	Workspace string            `json:"workspace,omitempty"`
	Scope     domain.QuotaScope `json:"scope"`
	Quota     domain.Quota      `json:"quota"`
	Period    string            `json:"period"`
	Limit     int64             `json:"limit"`
	Used      int64             `json:"used"`
}

// MembershipRevoked records a membership revocation.
type MembershipRevoked struct {
	OrgKey    string `json:"org_key"`
	Workspace string `json:"workspace"`
	Actor     string `json:"actor"`
	RevokedBy string `json:"revoked_by"`
	Reason    string `json:"reason"`
}

// MembershipSuspended records a membership suspension.
type MembershipSuspended struct {
	OrgKey      string `json:"org_key"`
	Workspace   string `json:"workspace"`
	Actor       string `json:"actor"`
	SuspendedBy string `json:"suspended_by"`
	Reason      string `json:"reason"`
}

// MembershipResumed records a membership resumption.
type MembershipResumed struct {
	OrgKey    string `json:"org_key"`
	Workspace string `json:"workspace"`
	Actor     string `json:"actor"`
	ResumedBy string `json:"resumed_by"`
}

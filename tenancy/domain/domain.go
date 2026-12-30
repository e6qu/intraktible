// SPDX-License-Identifier: AGPL-3.0-or-later

// Package domain holds the pure tenancy model: organizations, workspaces,
// memberships, sign-on bindings, and the rule that turns their state into an
// access decision.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// MainWorkspace is the workspace every organization is created with. Its
// administrators administer the organization.
const MainWorkspace = "main"

// OrganizationStatus is the lifecycle state of an organization.
type OrganizationStatus string

const (
	OrganizationActive    OrganizationStatus = "active"
	OrganizationSuspended OrganizationStatus = "suspended"
	OrganizationDeleted   OrganizationStatus = "deleted"
)

// OrganizationConfig holds an organization's quotas. Zero means no limit.
type OrganizationConfig struct {
	MaxWorkspaces int   `json:"max_workspaces"`
	MaxDecisions  int64 `json:"max_decisions_per_month"`
	MaxArtifacts  int64 `json:"max_artifacts"`
}

// Validate refuses a negative quota.
func (c OrganizationConfig) Validate() error {
	if c.MaxWorkspaces < 0 || c.MaxDecisions < 0 || c.MaxArtifacts < 0 {
		return errors.New("tenancy: a quota cannot be negative; use 0 for no limit")
	}
	return nil
}

// Quota names a metered limit.
type Quota string

const (
	// QuotaDecisions limits the decisions started in one UTC calendar month.
	QuotaDecisions Quota = "decisions_per_month"
	// QuotaArtifacts limits the model artifacts that exist and are not archived.
	QuotaArtifacts Quota = "artifacts"
)

// QuotaScope says whose quota a limit is.
type QuotaScope string

const (
	ScopeOrganization QuotaScope = "organization"
	ScopeWorkspace    QuotaScope = "workspace"
)

// Period is the UTC calendar month an instant falls in. Usage is counted by
// the period of each event's recorded time, so replaying the log counts the
// same way it was counted live.
func Period(at time.Time) string { return at.UTC().Format("2006-01") }

// Exhausted reports whether a quota admits no more work. A limit of zero is
// no limit.
func Exhausted(limit, used int64) bool { return limit > 0 && used >= limit }

// WorkspaceStatus is the lifecycle state of a workspace within an organization.
type WorkspaceStatus string

const (
	WorkspaceActive    WorkspaceStatus = "active"
	WorkspaceSuspended WorkspaceStatus = "suspended"
	WorkspaceDeleted   WorkspaceStatus = "deleted"
)

// WorkspaceConfig holds a workspace's quotas. Zero means no limit.
type WorkspaceConfig struct {
	MaxDecisions int64 `json:"max_decisions_per_month"`
	MaxArtifacts int64 `json:"max_artifacts"`
}

// Validate refuses a negative quota.
func (c WorkspaceConfig) Validate() error {
	if c.MaxDecisions < 0 || c.MaxArtifacts < 0 {
		return errors.New("tenancy: a quota cannot be negative; use 0 for no limit")
	}
	return nil
}

// MembershipRole is the role of a member within a workspace.
type MembershipRole string

const (
	MembershipViewer   MembershipRole = "viewer"
	MembershipOperator MembershipRole = "operator"
	MembershipEditor   MembershipRole = "editor"
	MembershipApprover MembershipRole = "approver"
	MembershipAdmin    MembershipRole = "admin"
)

// Valid reports whether the membership role is a known value.
func (r MembershipRole) Valid() bool {
	switch r {
	case MembershipViewer, MembershipOperator, MembershipEditor, MembershipApprover, MembershipAdmin:
		return true
	}
	return false
}

// MembershipStatus is the status of a membership grant.
type MembershipStatus string

const (
	MembershipActive    MembershipStatus = "active"
	MembershipSuspended MembershipStatus = "suspended"
	MembershipRemoved   MembershipStatus = "removed"
)

// SourceManual marks a membership an administrator granted. A membership an
// identity provider granted carries SSOSource(provider) instead.
const SourceManual = "manual"

// SSOSource names the membership source for one sign-on provider.
func SSOSource(provider string) string { return "sso:" + provider }

// DirectoryActor is the actor recorded when the identity provider's
// provisioning feed, not a person, suspends, resumes or revokes a membership.
const DirectoryActor = "scim"

// ValidateOrganization checks a new organization's key and display name.
func ValidateOrganization(key, display string, cfg OrganizationConfig) error {
	if !isValidKey(key) {
		return errors.New("tenancy: organization key must be lowercase alphanumeric with dashes, 3-64 chars")
	}
	if display == "" {
		return errors.New("tenancy: organization display name is required")
	}
	return cfg.Validate()
}

// ValidateWorkspace checks a new workspace's key and display name.
func ValidateWorkspace(orgKey, key, display string, cfg WorkspaceConfig) error {
	if orgKey == "" {
		return errors.New("tenancy: organization key is required for workspace")
	}
	if !isValidKey(key) {
		return errors.New("tenancy: workspace key must be lowercase alphanumeric with dashes, 3-64 chars")
	}
	if display == "" {
		return errors.New("tenancy: workspace display name is required")
	}
	return cfg.Validate()
}

// ValidateMembership checks the parts of a membership grant.
func ValidateMembership(orgKey, workspace, actor string, role MembershipRole) error {
	if orgKey == "" || workspace == "" {
		return errors.New("tenancy: membership requires an organization and a workspace")
	}
	if err := ValidateActor(actor); err != nil {
		return err
	}
	if !role.Valid() {
		return fmt.Errorf("tenancy: invalid membership role %q", role)
	}
	return nil
}

// ValidateActor refuses an actor name that could not be told apart from
// another once stored or shown.
func ValidateActor(actor string) error {
	if actor == "" {
		return errors.New("tenancy: an actor is required")
	}
	if len(actor) > 254 {
		return errors.New("tenancy: an actor is at most 254 characters")
	}
	if strings.TrimSpace(actor) != actor {
		return errors.New("tenancy: an actor cannot start or end with whitespace")
	}
	for _, r := range actor {
		if r < 0x20 || r == 0x7f {
			return errors.New("tenancy: an actor cannot contain control characters")
		}
	}
	return nil
}

// SSOBinding routes the users of one sign-on provider whose verified email is
// in Domain to a workspace, with the role a first sign-in is granted.
type SSOBinding struct {
	Provider    string         `json:"provider"`
	Domain      string         `json:"domain"`
	OrgKey      string         `json:"org_key"`
	Workspace   string         `json:"workspace"`
	DefaultRole MembershipRole `json:"default_role"`
}

// Validate checks a binding's parts.
func (b SSOBinding) Validate() error {
	if b.Provider == "" {
		return errors.New("tenancy: a sign-on binding names a provider")
	}
	if err := ValidateDomain(b.Domain); err != nil {
		return err
	}
	if b.OrgKey == "" || b.Workspace == "" {
		return errors.New("tenancy: a sign-on binding names an organization and a workspace")
	}
	if !b.DefaultRole.Valid() {
		return fmt.Errorf("tenancy: invalid default role %q", b.DefaultRole)
	}
	return nil
}

// ValidateDomain accepts a lowercase DNS name with at least two labels.
func ValidateDomain(domain string) error {
	if len(domain) < 3 || len(domain) > 253 {
		return errors.New("tenancy: an email domain is 3-253 characters")
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return errors.New("tenancy: an email domain has at least two labels")
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("tenancy: %q is not an email domain", domain)
		}
		for _, r := range label {
			if r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
				return fmt.Errorf("tenancy: %q is not a lowercase email domain", domain)
			}
		}
	}
	return nil
}

// EmailDomain returns the lowercase domain of an email address.
func EmailDomain(email string) (string, bool) {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return "", false
	}
	return strings.ToLower(email[at+1:]), true
}

func isValidKey(key string) bool {
	if len(key) < 3 || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// RefusalCode names why a tenant's state refuses access. It is part of the
// HTTP contract: a refused request carries it as the response's code.
type RefusalCode string

const (
	RefusalOrganizationUnknown   RefusalCode = "organization_unknown"
	RefusalOrganizationSuspended RefusalCode = "organization_suspended"
	RefusalOrganizationDeleted   RefusalCode = "organization_deleted"
	RefusalWorkspaceUnknown      RefusalCode = "workspace_unknown"
	RefusalWorkspaceSuspended    RefusalCode = "workspace_suspended"
	RefusalWorkspaceDeleted      RefusalCode = "workspace_deleted"
	RefusalMembershipMissing     RefusalCode = "membership_missing"
	RefusalMembershipSuspended   RefusalCode = "membership_suspended"
	RefusalMembershipRevoked     RefusalCode = "membership_revoked"
)

// Refusal is an access decision against the caller.
type Refusal struct {
	Code      RefusalCode
	OrgKey    string
	Workspace string
	Actor     string
}

// RefusalCode returns the code a refused request carries.
func (r *Refusal) RefusalCode() string { return string(r.Code) }

func (r *Refusal) Error() string {
	switch r.Code {
	case RefusalOrganizationUnknown:
		return fmt.Sprintf("tenancy: organization %q is not registered", r.OrgKey)
	case RefusalOrganizationSuspended:
		return fmt.Sprintf("tenancy: organization %q is suspended", r.OrgKey)
	case RefusalOrganizationDeleted:
		return fmt.Sprintf("tenancy: organization %q is deleted", r.OrgKey)
	case RefusalWorkspaceUnknown:
		return fmt.Sprintf("tenancy: workspace %q is not registered in %q", r.Workspace, r.OrgKey)
	case RefusalWorkspaceSuspended:
		return fmt.Sprintf("tenancy: workspace %q in %q is suspended", r.Workspace, r.OrgKey)
	case RefusalWorkspaceDeleted:
		return fmt.Sprintf("tenancy: workspace %q in %q is deleted", r.Workspace, r.OrgKey)
	case RefusalMembershipMissing:
		return fmt.Sprintf("tenancy: %q has no membership in %q/%q", r.Actor, r.OrgKey, r.Workspace)
	case RefusalMembershipSuspended:
		return fmt.Sprintf("tenancy: the membership of %q in %q/%q is suspended", r.Actor, r.OrgKey, r.Workspace)
	case RefusalMembershipRevoked:
		return fmt.Sprintf("tenancy: the membership of %q in %q/%q is revoked", r.Actor, r.OrgKey, r.Workspace)
	}
	return "tenancy: access refused"
}

// TenantState is what an access decision reads about the tenant a caller
// belongs to. A zero status means the record does not exist.
type TenantState struct {
	Organization OrganizationStatus
	Workspace    WorkspaceStatus
}

// Runnable decides whether work may run for a tenant. It is the rule both
// requests and background workers apply.
func (s TenantState) Runnable(orgKey, workspace string) *Refusal {
	refuse := func(code RefusalCode) *Refusal {
		return &Refusal{Code: code, OrgKey: orgKey, Workspace: workspace}
	}
	switch s.Organization {
	case OrganizationActive:
	case OrganizationSuspended:
		return refuse(RefusalOrganizationSuspended)
	case OrganizationDeleted:
		return refuse(RefusalOrganizationDeleted)
	default:
		return refuse(RefusalOrganizationUnknown)
	}
	switch s.Workspace {
	case WorkspaceActive:
		return nil
	case WorkspaceSuspended:
		return refuse(RefusalWorkspaceSuspended)
	case WorkspaceDeleted:
		return refuse(RefusalWorkspaceDeleted)
	default:
		return refuse(RefusalWorkspaceUnknown)
	}
}

// MemberState is what an access decision reads about a membership. A zero
// status means the actor never held one.
type MemberState struct {
	Status MembershipStatus
	Role   MembershipRole
}

// Admits decides whether a membership grants access, and with which role.
func (m MemberState) Admits(orgKey, workspace, actor string) (MembershipRole, *Refusal) {
	refuse := func(code RefusalCode) *Refusal {
		return &Refusal{Code: code, OrgKey: orgKey, Workspace: workspace, Actor: actor}
	}
	switch m.Status {
	case MembershipActive:
		return m.Role, nil
	case MembershipSuspended:
		return "", refuse(RefusalMembershipSuspended)
	case MembershipRemoved:
		return "", refuse(RefusalMembershipRevoked)
	default:
		return "", refuse(RefusalMembershipMissing)
	}
}

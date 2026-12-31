// SPDX-License-Identifier: AGPL-3.0-or-later

package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/projection"
	"github.com/e6qu/intraktible/tenancy/usage"
)

// The platform's public tenancy read models.
type (
	TenancyOrganization = projection.OrganizationView
	TenancyWorkspace    = projection.WorkspaceView
	TenancyMembership   = projection.MembershipView
	TenancySSOBinding   = projection.SSOBindingView
)

// TenancyOrgCreateRequest is the platform-principal organization creation body.
type TenancyOrgCreateRequest struct {
	Key        string                    `json:"key"`
	Display    string                    `json:"display"`
	Config     domain.OrganizationConfig `json:"config"`
	AdminActor string                    `json:"admin_actor"`
	AdminName  string                    `json:"admin_name,omitempty"`
}

// TenancyOrgCreated is the organization creation result with the one-time
// org-admin credential.
type TenancyOrgCreated struct {
	EventID        string `json:"event_id"`
	Seq            uint64 `json:"seq"`
	OrgKey         string `json:"org_key"`
	AdminKeyID     string `json:"admin_key_id"`
	AdminKeySecret string `json:"admin_key_secret"`
}

// CreateOrganization creates an organization and returns its first admin key.
func (c *Client) CreateOrganization(
	ctx context.Context,
	request TenancyOrgCreateRequest,
) (TenancyOrgCreated, error) {
	return do[TenancyOrgCreated](ctx, c, http.MethodPost, "/v1/platform/orgs", request)
}

// ListOrganizations lists every organization (platform principal only).
func (c *Client) ListOrganizations(ctx context.Context) ([]TenancyOrganization, error) {
	out, err := do[struct {
		Orgs []TenancyOrganization `json:"orgs"`
	}](ctx, c, http.MethodGet, "/v1/platform/orgs", nil)
	return out.Orgs, err
}

// GetOrganization reads one organization.
func (c *Client) GetOrganization(ctx context.Context, org string) (TenancyOrganization, error) {
	return do[TenancyOrganization](ctx, c, http.MethodGet,
		"/v1/platform/orgs/"+url.PathEscape(org), nil)
}

// ConfigureOrganization replaces an organization's quotas.
func (c *Client) ConfigureOrganization(
	ctx context.Context,
	org string,
	config domain.OrganizationConfig,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/platform/orgs/"+url.PathEscape(org)+"/configure",
		map[string]any{"config": config})
}

// SuspendOrganization suspends an organization.
func (c *Client) SuspendOrganization(ctx context.Context, org, reason string) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/platform/orgs/"+url.PathEscape(org)+"/suspend",
		map[string]string{"reason": reason})
}

// ResumeOrganization resumes a suspended organization.
func (c *Client) ResumeOrganization(ctx context.Context, org string) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/platform/orgs/"+url.PathEscape(org)+"/resume", nil)
}

// DeleteOrganization deletes an organization.
func (c *Client) DeleteOrganization(ctx context.Context, org, reason string) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/platform/orgs/"+url.PathEscape(org)+"/delete",
		map[string]string{"reason": reason})
}

// CreateWorkspace creates a workspace within the caller's organization.
func (c *Client) CreateWorkspace(
	ctx context.Context,
	org, key, display string,
	config domain.WorkspaceConfig,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces",
		map[string]any{"key": key, "display": display, "config": config})
}

// ListWorkspaces lists the caller's organization workspaces.
func (c *Client) ListWorkspaces(ctx context.Context, org string) ([]TenancyWorkspace, error) {
	out, err := do[struct {
		Workspaces []TenancyWorkspace `json:"workspaces"`
	}](ctx, c, http.MethodGet, "/v1/orgs/"+url.PathEscape(org)+"/workspaces", nil)
	return out.Workspaces, err
}

// GetWorkspace reads one workspace.
func (c *Client) GetWorkspace(ctx context.Context, org, workspace string) (TenancyWorkspace, error) {
	return do[TenancyWorkspace](ctx, c, http.MethodGet,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace), nil)
}

// ConfigureWorkspace replaces a workspace's quotas.
func (c *Client) ConfigureWorkspace(
	ctx context.Context,
	org, workspace string,
	config domain.WorkspaceConfig,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace)+"/configure",
		map[string]any{"config": config})
}

// SuspendWorkspace suspends a workspace.
func (c *Client) SuspendWorkspace(
	ctx context.Context,
	org, workspace, reason string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace)+"/suspend",
		map[string]string{"reason": reason})
}

// ResumeWorkspace resumes a suspended workspace.
func (c *Client) ResumeWorkspace(ctx context.Context, org, workspace string) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace)+"/resume", nil)
}

// DeleteWorkspace deletes a workspace.
func (c *Client) DeleteWorkspace(
	ctx context.Context,
	org, workspace, reason string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace)+"/delete",
		map[string]string{"reason": reason})
}

// ListMemberships lists a workspace's memberships.
func (c *Client) ListMemberships(ctx context.Context, org, workspace string) ([]TenancyMembership, error) {
	out, err := do[struct {
		Memberships []TenancyMembership `json:"memberships"`
	}](ctx, c, http.MethodGet,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace)+"/memberships", nil)
	return out.Memberships, err
}

// GrantMembership grants an actor a role in a workspace.
func (c *Client) GrantMembership(
	ctx context.Context,
	org, workspace, actor string,
	role domain.MembershipRole,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace)+"/memberships",
		map[string]any{"actor": actor, "role": role})
}

// RevokeMembership removes an actor's membership from a workspace.
func (c *Client) RevokeMembership(
	ctx context.Context,
	org, workspace, actor, reason string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		membershipPath(org, workspace, actor)+"/revoke", map[string]string{"reason": reason})
}

// SuspendMembership suspends an actor's membership until it is resumed.
func (c *Client) SuspendMembership(
	ctx context.Context,
	org, workspace, actor, reason string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		membershipPath(org, workspace, actor)+"/suspend", map[string]string{"reason": reason})
}

// ResumeMembership resumes a suspended membership.
func (c *Client) ResumeMembership(ctx context.Context, org, workspace, actor string) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, membershipPath(org, workspace, actor)+"/resume", nil)
}

// ChangeMembershipRole changes the role a membership grants.
func (c *Client) ChangeMembershipRole(
	ctx context.Context,
	org, workspace, actor string,
	role domain.MembershipRole,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		membershipPath(org, workspace, actor)+"/role", map[string]any{"role": role})
}

func membershipPath(org, workspace, actor string) string {
	return "/v1/orgs/" + url.PathEscape(org) + "/workspaces/" + url.PathEscape(workspace) +
		"/memberships/" + url.PathEscape(actor)
}

// OrganizationUsage reads an organization's usage against its quotas, and
// each of its workspaces' (the organization's administrators and the platform
// principal).
func (c *Client) OrganizationUsage(ctx context.Context, org string) (usage.OrganizationReport, error) {
	return do[usage.OrganizationReport](ctx, c, http.MethodGet,
		"/v1/orgs/"+url.PathEscape(org)+"/usage", nil)
}

// WorkspaceUsage reads one workspace's usage against its quotas.
func (c *Client) WorkspaceUsage(ctx context.Context, org, workspace string) (usage.WorkspaceReport, error) {
	return do[usage.WorkspaceReport](ctx, c, http.MethodGet,
		"/v1/orgs/"+url.PathEscape(org)+"/workspaces/"+url.PathEscape(workspace)+"/usage", nil)
}

// ListSSOBindings lists every sign-on binding (platform principal only).
func (c *Client) ListSSOBindings(ctx context.Context) ([]TenancySSOBinding, error) {
	out, err := do[struct {
		Bindings []TenancySSOBinding `json:"sso_bindings"`
	}](ctx, c, http.MethodGet, "/v1/platform/sso-bindings", nil)
	return out.Bindings, err
}

// CreateSSOBinding routes a sign-on provider's users in an email domain to a
// workspace (platform principal only).
func (c *Client) CreateSSOBinding(ctx context.Context, binding domain.SSOBinding) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, "/v1/platform/sso-bindings", binding)
}

// RemoveSSOBinding removes a sign-on binding (platform principal only).
func (c *Client) RemoveSSOBinding(ctx context.Context, provider, emailDomain, reason string) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, "/v1/platform/sso-bindings/remove",
		map[string]string{"provider": provider, "domain": emailDomain, "reason": reason})
}

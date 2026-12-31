// SPDX-License-Identifier: AGPL-3.0-or-later

// Package service exposes tenancy administration over HTTP: platform-level
// organization lifecycle and org-level workspace/membership administration.
package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/tenancy/command"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/projection"
)

// Service is the tenancy HTTP shell.
type Service struct {
	cmd       *command.Handler
	store     store.Store
	apiKeys   *auth.StoreAPIKeys
	providers map[string]bool
	settle    func(ctx context.Context, seq uint64) error
	now       func() time.Time
}

// New constructs a tenancy Service. ssoProviders names the sign-on providers
// this deployment configured, which are the only ones a binding can name.
// settle waits until the read model reflects the event at seq.
func New(
	cmd *command.Handler,
	st store.Store,
	apiKeys *auth.StoreAPIKeys,
	ssoProviders []string,
	settle func(ctx context.Context, seq uint64) error,
) *Service {
	providers := make(map[string]bool, len(ssoProviders))
	for _, name := range ssoProviders {
		providers[name] = true
	}
	return &Service{
		cmd: cmd, store: st, apiKeys: apiKeys, providers: providers, settle: settle,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// Routes registers the tenancy administration endpoints.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/platform/orgs", s.createOrg)
	mux.HandleFunc("GET /v1/platform/orgs", s.listOrgs)
	mux.HandleFunc("GET /v1/platform/orgs/{org}", s.getOrg)
	mux.HandleFunc("POST /v1/platform/orgs/{org}/suspend", s.suspendOrg)
	mux.HandleFunc("POST /v1/platform/orgs/{org}/resume", s.resumeOrg)
	mux.HandleFunc("POST /v1/platform/orgs/{org}/delete", s.deleteOrg)
	mux.HandleFunc("POST /v1/platform/orgs/{org}/configure", s.configureOrg)
	mux.HandleFunc("GET /v1/platform/sso-bindings", s.listSSOBindings)
	mux.HandleFunc("POST /v1/platform/sso-bindings", s.createSSOBinding)
	mux.HandleFunc("POST /v1/platform/sso-bindings/remove", s.removeSSOBinding)

	mux.HandleFunc("GET /v1/orgs/{org}/workspaces", s.listWorkspaces)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces", s.createWorkspace)
	mux.HandleFunc("GET /v1/orgs/{org}/workspaces/{workspace}", s.getWorkspace)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/configure", s.configureWorkspace)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/suspend", s.suspendWorkspace)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/resume", s.resumeWorkspace)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/delete", s.deleteWorkspace)
	mux.HandleFunc("GET /v1/orgs/{org}/usage", s.getOrgUsage)
	mux.HandleFunc("GET /v1/orgs/{org}/workspaces/{workspace}/usage", s.getWorkspaceUsage)

	mux.HandleFunc("GET /v1/orgs/{org}/workspaces/{workspace}/memberships", s.listMemberships)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/memberships", s.grantMembership)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/memberships/{actor}/revoke", s.revokeMembership)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/memberships/{actor}/suspend", s.suspendMembership)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/memberships/{actor}/resume", s.resumeMembership)
	mux.HandleFunc("POST /v1/orgs/{org}/workspaces/{workspace}/memberships/{actor}/role", s.changeMembershipRole)
}

// Every route here requires the admin role (the route table enforces it). The
// three checks below decide which administrator: the deployment's operator, an
// organization's administrators, or one workspace's.

// platformCaller admits the deployment's operator: the authority that creates,
// suspends, and deletes organizations and decides which sign-on users belong
// to which. No tenant's own administrator holds it.
func (s *Service) platformCaller(w http.ResponseWriter, r *http.Request) bool {
	p, ok := httpx.PrincipalOf(r.Context())
	if !ok || !p.Platform {
		httpx.Error(w, http.StatusForbidden, errors.New(
			"tenancy: platform administration requires a platform principal",
		))
		return false
	}
	return true
}

// inOrg admits the operator and any administrator in the organization, for
// reads that name its workspaces.
func (s *Service) inOrg(w http.ResponseWriter, r *http.Request) bool {
	if p, ok := httpx.PrincipalOf(r.Context()); ok && p.Platform {
		return true
	}
	id, ok := identity.From(r.Context())
	if !ok || id.Org != r.PathValue("org") {
		httpx.Error(w, http.StatusForbidden, errors.New(
			"tenancy: administration is scoped to the caller's organization",
		))
		return false
	}
	return true
}

// orgAdmin admits the operator and the organization's administrators: the
// administrators of its main workspace. An administrator of another workspace
// cannot create, suspend, delete, or re-quota workspaces, including their own.
func (s *Service) orgAdmin(w http.ResponseWriter, r *http.Request) bool {
	if p, ok := httpx.PrincipalOf(r.Context()); ok && p.Platform {
		return true
	}
	id, ok := identity.From(r.Context())
	if !ok || id.Org != r.PathValue("org") || id.Workspace != domain.MainWorkspace {
		httpx.Error(w, http.StatusForbidden, fmt.Errorf(
			"tenancy: this requires an administrator of the organization's %q workspace", domain.MainWorkspace,
		))
		return false
	}
	return true
}

// workspaceAdmin admits the operator, the organization's administrators, and
// the administrators of the workspace the request names.
func (s *Service) workspaceAdmin(w http.ResponseWriter, r *http.Request) bool {
	if p, ok := httpx.PrincipalOf(r.Context()); ok && p.Platform {
		return true
	}
	id, ok := identity.From(r.Context())
	if !ok || id.Org != r.PathValue("org") ||
		(id.Workspace != domain.MainWorkspace && id.Workspace != r.PathValue("workspace")) {
		httpx.Error(w, http.StatusForbidden, fmt.Errorf(
			"tenancy: this requires an administrator of the workspace or of the organization's %q workspace",
			domain.MainWorkspace,
		))
		return false
	}
	return true
}

type createOrgRequest struct {
	Key        string                    `json:"key"`
	Display    string                    `json:"display"`
	Config     domain.OrganizationConfig `json:"config"`
	AdminActor string                    `json:"admin_actor"`
	AdminName  string                    `json:"admin_name"`
}

// createOrg creates an organization with its main workspace and an admin
// membership, then mints that administrator's first API key, returned once.
func (s *Service) createOrg(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var request createOrgRequest
	if err := httpx.DecodeJSON(r, &request); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if request.AdminName == "" {
		request.AdminName = request.AdminActor
	}
	envelope, err := s.cmd.CreateOrganization(
		r.Context(), id, request.Key, request.Display, request.Config, request.AdminActor,
	)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, command.ErrExists) {
			status = http.StatusConflict
		}
		httpx.Error(w, status, err)
		return
	}
	// The key works because the administrator's membership exists: the event
	// above granted it, and the key is refused again the moment it is revoked.
	// The response carries the key, so it waits for the read model to hold the
	// membership the key's first request is checked against.
	if err := s.settle(r.Context(), envelope.Seq); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	key, secret, err := s.apiKeys.Create(r.Context(), auth.ManagedAPIKey{
		Name: request.AdminName + " org-admin bootstrap",
		Identity: identity.Identity{
			Org: request.Key, Workspace: domain.MainWorkspace, Actor: request.AdminActor,
		},
		Scope: auth.ScopeAll, Role: auth.RoleAdmin,
	})
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"event_id": envelope.ID, "seq": envelope.Seq,
		"org_key": request.Key, "admin_key_id": key.ID, "admin_key_secret": secret,
	})
}

type reasonRequest struct {
	Reason string `json:"reason"`
}

func (s *Service) suspendOrg(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	var request reasonRequest
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.SuspendOrganization(r.Context(), id, r.PathValue("org"), request.Reason)
	})
}

func (s *Service) resumeOrg(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	httpx.Act(w, r, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.ResumeOrganization(r.Context(), id, r.PathValue("org"))
	})
}

func (s *Service) deleteOrg(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	var request reasonRequest
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.DeleteOrganization(r.Context(), id, r.PathValue("org"), request.Reason)
	})
}

func (s *Service) configureOrg(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	var request struct {
		Config domain.OrganizationConfig `json:"config"`
	}
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.ConfigureOrganization(r.Context(), id, r.PathValue("org"), request.Config)
	})
}

func (s *Service) listOrgs(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	items, err := listOrgs(r.Context(), s.store)
	httpx.WriteList(w, "orgs", items, err)
}

func (s *Service) getOrg(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	view, found, err := readOrg(r.Context(), s.store, r.PathValue("org"))
	httpx.WriteOne(w, view, found, err, "tenancy: organization not found")
}

func (s *Service) listSSOBindings(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	items, err := store.QueryDocs(r.Context(), s.store, projection.CollectionSSOBindings,
		projection.SSOBindingPrefix(), nil,
		func(a, b projection.SSOBindingView) bool {
			if a.Provider != b.Provider {
				return a.Provider < b.Provider
			}
			return a.Domain < b.Domain
		})
	httpx.WriteList(w, "sso_bindings", items, err)
}

func (s *Service) createSSOBinding(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	var request domain.SSOBinding
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		if !s.providers[request.Provider] {
			return eventlog.Envelope{}, fmt.Errorf(
				"tenancy: this deployment has no sign-on provider named %q", request.Provider,
			)
		}
		return s.cmd.CreateSSOBinding(r.Context(), id, request)
	})
}

func (s *Service) removeSSOBinding(w http.ResponseWriter, r *http.Request) {
	if !s.platformCaller(w, r) {
		return
	}
	var request struct {
		Provider string `json:"provider"`
		Domain   string `json:"domain"`
		Reason   string `json:"reason"`
	}
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.RemoveSSOBinding(r.Context(), id, request.Provider, request.Domain, request.Reason)
	})
}

func (s *Service) createWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.orgAdmin(w, r) {
		return
	}
	var request struct {
		Key     string                 `json:"key"`
		Display string                 `json:"display"`
		Config  domain.WorkspaceConfig `json:"config"`
	}
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.CreateWorkspace(
			r.Context(), id, r.PathValue("org"), request.Key, request.Display, request.Config,
		)
	})
}

func (s *Service) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	if !s.inOrg(w, r) {
		return
	}
	items, err := listWorkspaces(r.Context(), s.store, r.PathValue("org"))
	httpx.WriteList(w, "workspaces", items, err)
}

func (s *Service) getWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.inOrg(w, r) {
		return
	}
	view, found, err := readWorkspace(r.Context(), s.store, r.PathValue("org"), r.PathValue("workspace"))
	httpx.WriteOne(w, view, found, err, "tenancy: workspace not found")
}

func (s *Service) configureWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.orgAdmin(w, r) {
		return
	}
	var request struct {
		Config domain.WorkspaceConfig `json:"config"`
	}
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.ConfigureWorkspace(
			r.Context(), id, r.PathValue("org"), r.PathValue("workspace"), request.Config,
		)
	})
}

func (s *Service) suspendWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.orgAdmin(w, r) {
		return
	}
	var request reasonRequest
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.SuspendWorkspace(
			r.Context(), id, r.PathValue("org"), r.PathValue("workspace"), request.Reason,
		)
	})
}

func (s *Service) resumeWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.orgAdmin(w, r) {
		return
	}
	httpx.Act(w, r, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.ResumeWorkspace(r.Context(), id, r.PathValue("org"), r.PathValue("workspace"))
	})
}

func (s *Service) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	if !s.orgAdmin(w, r) {
		return
	}
	var request reasonRequest
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.DeleteWorkspace(
			r.Context(), id, r.PathValue("org"), r.PathValue("workspace"), request.Reason,
		)
	})
}

func (s *Service) listMemberships(w http.ResponseWriter, r *http.Request) {
	if !s.workspaceAdmin(w, r) {
		return
	}
	items, err := listMemberships(r.Context(), s.store, r.PathValue("org"), r.PathValue("workspace"))
	httpx.WriteList(w, "memberships", items, err)
}

func (s *Service) grantMembership(w http.ResponseWriter, r *http.Request) {
	if !s.workspaceAdmin(w, r) {
		return
	}
	var request struct {
		Actor string                `json:"actor"`
		Role  domain.MembershipRole `json:"role"`
	}
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.GrantMembership(
			r.Context(), id, r.PathValue("org"), r.PathValue("workspace"), request.Actor, request.Role,
		)
	})
}

func (s *Service) revokeMembership(w http.ResponseWriter, r *http.Request) {
	s.endMembership(w, r, s.cmd.RevokeMembership)
}

func (s *Service) suspendMembership(w http.ResponseWriter, r *http.Request) {
	s.endMembership(w, r, s.cmd.SuspendMembership)
}

// endMembership runs a membership transition that takes a reason.
func (s *Service) endMembership(
	w http.ResponseWriter,
	r *http.Request,
	transition func(ctx context.Context, id identity.Identity, org, workspace, actor, reason string) (eventlog.Envelope, error),
) {
	if !s.workspaceAdmin(w, r) {
		return
	}
	var request reasonRequest
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return transition(
			r.Context(), id, r.PathValue("org"), r.PathValue("workspace"), r.PathValue("actor"), request.Reason,
		)
	})
}

func (s *Service) resumeMembership(w http.ResponseWriter, r *http.Request) {
	if !s.workspaceAdmin(w, r) {
		return
	}
	httpx.Act(w, r, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.ResumeMembership(
			r.Context(), id, r.PathValue("org"), r.PathValue("workspace"), r.PathValue("actor"),
		)
	})
}

func (s *Service) changeMembershipRole(w http.ResponseWriter, r *http.Request) {
	if !s.workspaceAdmin(w, r) {
		return
	}
	var request struct {
		Role domain.MembershipRole `json:"role"`
	}
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.ChangeMembershipRole(
			r.Context(), id, r.PathValue("org"), r.PathValue("workspace"), r.PathValue("actor"), request.Role,
		)
	})
}

// Read helpers over the tenancy projection collections. Tenancy read models are
// keyed by a dedicated org-less prefix (they are cross-tenant metadata), so these
// helpers query the projection's org/workspace prefix directly.

func readOrg(
	ctx context.Context,
	st store.Store,
	key string,
) (projection.OrganizationView, bool, error) {
	return store.GetDoc[projection.OrganizationView](
		ctx, st, projection.CollectionOrgs, projection.OrgKey(key),
	)
}

func listOrgs(ctx context.Context, st store.Store) ([]projection.OrganizationView, error) {
	return store.QueryDocs(ctx, st, projection.CollectionOrgs, projection.OrgPrefix(),
		nil,
		func(a, b projection.OrganizationView) bool { return a.Key < b.Key })
}

func readWorkspace(
	ctx context.Context,
	st store.Store,
	org, key string,
) (projection.WorkspaceView, bool, error) {
	return store.GetDoc[projection.WorkspaceView](
		ctx, st, projection.CollectionWorkspaces, projection.WorkspaceKey(org, key),
	)
}

func listWorkspaces(
	ctx context.Context,
	st store.Store,
	org string,
) ([]projection.WorkspaceView, error) {
	return store.QueryDocs(ctx, st, projection.CollectionWorkspaces,
		projection.WorkspacePrefix(org),
		nil,
		func(a, b projection.WorkspaceView) bool { return a.Key < b.Key })
}

func listMemberships(
	ctx context.Context,
	st store.Store,
	org, workspace string,
) ([]projection.MembershipView, error) {
	return store.QueryDocs(ctx, st, projection.CollectionMemberships,
		projection.MembershipPrefix(org, workspace),
		nil,
		func(a, b projection.MembershipView) bool { return a.Actor < b.Actor })
}

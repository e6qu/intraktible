// SPDX-License-Identifier: AGPL-3.0-or-later

// Package command validates tenancy lifecycle commands and emits their events.
package command

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
)

// ErrExists reports that the thing a command would create is already there.
var ErrExists = errors.New("tenancy: already exists")

// Handler validates and emits tenancy lifecycle events.
type Handler struct {
	log eventlog.Log
	now func() time.Time
	mu  sync.Mutex
}

// NewHandler constructs a Handler with the system clock.
func NewHandler(log eventlog.Log) *Handler {
	return &Handler{log: log, now: func() time.Time { return time.Now().UTC() }}
}

// WithNow overrides the command clock for deterministic tests and seed builds.
func (h *Handler) WithNow(now func() time.Time) *Handler {
	h.now = now
	return h
}

// CreateOrganization creates an organization with its main workspace and the
// named actor as that workspace's administrator.
func (h *Handler) CreateOrganization(
	ctx context.Context,
	by identity.Identity,
	key, display string,
	config domain.OrganizationConfig,
	adminActor string,
) (eventlog.Envelope, error) {
	if err := domain.ValidateOrganization(key, display, config); err != nil {
		return eventlog.Envelope{}, err
	}
	if err := domain.ValidateActor(adminActor); err != nil {
		return eventlog.Envelope{}, fmt.Errorf("tenancy: the initial administrator: %w", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if _, exists := s.orgs[key]; exists {
		// A key is never reused: the log still holds everything recorded under it.
		return eventlog.Envelope{}, fmt.Errorf("organization %q: %w", key, ErrExists)
	}
	return h.append(ctx, by, events.TypeOrganizationCreated, events.OrganizationCreated{
		OrgKey: key, Display: display, Config: config, CreatedBy: by.Actor, AdminActor: adminActor,
	}, orgClaim(key, 0))
}

// ConfigureOrganization replaces an organization's quotas.
func (h *Handler) ConfigureOrganization(
	ctx context.Context,
	by identity.Identity,
	key string,
	config domain.OrganizationConfig,
) (eventlog.Envelope, error) {
	if err := config.Validate(); err != nil {
		return eventlog.Envelope{}, err
	}
	return h.organization(ctx, key, func(o *orgState) (string, any, error) {
		return events.TypeOrganizationConfigured, events.OrganizationConfigured{
			OrgKey: key, Config: config, ChangedBy: by.Actor,
		}, nil
	}, by)
}

// SuspendOrganization suspends an organization: every request and every
// background job for its workspaces is refused until it is resumed.
func (h *Handler) SuspendOrganization(
	ctx context.Context,
	by identity.Identity,
	key, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("tenancy: suspension reason is required")
	}
	return h.organization(ctx, key, func(o *orgState) (string, any, error) {
		if o.status == domain.OrganizationSuspended {
			return "", nil, fmt.Errorf("tenancy: organization %q is already suspended", key)
		}
		return events.TypeOrganizationSuspended, events.OrganizationSuspended{
			OrgKey: key, Reason: reason, SuspendedBy: by.Actor,
		}, nil
	}, by)
}

// ResumeOrganization resumes a suspended organization.
func (h *Handler) ResumeOrganization(
	ctx context.Context,
	by identity.Identity,
	key string,
) (eventlog.Envelope, error) {
	return h.organization(ctx, key, func(o *orgState) (string, any, error) {
		if o.status != domain.OrganizationSuspended {
			return "", nil, fmt.Errorf("tenancy: organization %q is not suspended", key)
		}
		return events.TypeOrganizationResumed, events.OrganizationResumed{
			OrgKey: key, ResumedBy: by.Actor,
		}, nil
	}, by)
}

// DeleteOrganization deletes an organization whose workspaces are all deleted.
// Deletion ends access for good; it does not erase what the log recorded.
func (h *Handler) DeleteOrganization(
	ctx context.Context,
	by identity.Identity,
	key, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("tenancy: deletion reason is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	o, err := liveOrg(s, key)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if s.liveWorkspaces(key) > 0 {
		return eventlog.Envelope{}, fmt.Errorf(
			"tenancy: organization %q still has a workspace that is not deleted; delete its workspaces first", key,
		)
	}
	return h.append(ctx, by, events.TypeOrganizationDeleted, events.OrganizationDeleted{
		OrgKey: key, Reason: reason, DeletedBy: by.Actor,
	}, orgClaim(key, o.transitions))
}

// organization runs one transition against an organization that is not deleted.
func (h *Handler) organization(
	ctx context.Context,
	key string,
	decide func(*orgState) (string, any, error),
	by identity.Identity,
) (eventlog.Envelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	o, err := liveOrg(s, key)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	typ, payload, err := decide(o)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	return h.append(ctx, by, typ, payload, orgClaim(key, o.transitions))
}

// CreateWorkspace creates a workspace in an active organization.
func (h *Handler) CreateWorkspace(
	ctx context.Context,
	by identity.Identity,
	orgKey, key, display string,
	config domain.WorkspaceConfig,
) (eventlog.Envelope, error) {
	if err := domain.ValidateWorkspace(orgKey, key, display, config); err != nil {
		return eventlog.Envelope{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	o, err := liveOrg(s, orgKey)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if o.status == domain.OrganizationSuspended {
		return eventlog.Envelope{}, fmt.Errorf("tenancy: organization %q is suspended", orgKey)
	}
	if _, exists := s.workspaces[workspaceKey{orgKey, key}]; exists {
		// A key is never reused: the log still holds everything recorded under it.
		return eventlog.Envelope{}, fmt.Errorf("workspace %q in %q: %w", key, orgKey, ErrExists)
	}
	if o.config.MaxWorkspaces > 0 && s.liveWorkspaces(orgKey) >= o.config.MaxWorkspaces {
		return eventlog.Envelope{}, fmt.Errorf(
			"tenancy: organization %q workspace quota (%d) is exhausted", orgKey, o.config.MaxWorkspaces,
		)
	}
	return h.append(ctx, by, events.TypeWorkspaceCreated, events.WorkspaceCreated{
		OrgKey: orgKey, Key: key, Display: display, Config: config, CreatedBy: by.Actor,
	}, workspaceClaim(orgKey, key, 0))
}

// ConfigureWorkspace replaces a workspace's quotas.
func (h *Handler) ConfigureWorkspace(
	ctx context.Context,
	by identity.Identity,
	orgKey, key string,
	config domain.WorkspaceConfig,
) (eventlog.Envelope, error) {
	if err := config.Validate(); err != nil {
		return eventlog.Envelope{}, err
	}
	return h.workspace(ctx, orgKey, key, func(*state, *workspaceState) (string, any, error) {
		return events.TypeWorkspaceConfigured, events.WorkspaceConfigured{
			OrgKey: orgKey, Key: key, Config: config, ChangedBy: by.Actor,
		}, nil
	}, by)
}

// SuspendWorkspace suspends a workspace: every request and every background
// job for it is refused until it is resumed.
func (h *Handler) SuspendWorkspace(
	ctx context.Context,
	by identity.Identity,
	orgKey, key, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("tenancy: suspension reason is required")
	}
	return h.workspace(ctx, orgKey, key, func(_ *state, w *workspaceState) (string, any, error) {
		if w.status == domain.WorkspaceSuspended {
			return "", nil, fmt.Errorf("tenancy: workspace %q is already suspended", key)
		}
		return events.TypeWorkspaceSuspended, events.WorkspaceSuspended{
			OrgKey: orgKey, Key: key, Reason: reason, SuspendedBy: by.Actor,
		}, nil
	}, by)
}

// ResumeWorkspace resumes a suspended workspace.
func (h *Handler) ResumeWorkspace(
	ctx context.Context,
	by identity.Identity,
	orgKey, key string,
) (eventlog.Envelope, error) {
	return h.workspace(ctx, orgKey, key, func(_ *state, w *workspaceState) (string, any, error) {
		if w.status != domain.WorkspaceSuspended {
			return "", nil, fmt.Errorf("tenancy: workspace %q is not suspended", key)
		}
		return events.TypeWorkspaceResumed, events.WorkspaceResumed{
			OrgKey: orgKey, Key: key, ResumedBy: by.Actor,
		}, nil
	}, by)
}

// DeleteWorkspace deletes a workspace. The main workspace seats the
// organization's administrators, so it is the last one to go.
func (h *Handler) DeleteWorkspace(
	ctx context.Context,
	by identity.Identity,
	orgKey, key, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("tenancy: deletion reason is required")
	}
	return h.workspace(ctx, orgKey, key, func(s *state, _ *workspaceState) (string, any, error) {
		if key == domain.MainWorkspace && s.liveWorkspaces(orgKey) > 1 {
			return "", nil, fmt.Errorf(
				"tenancy: %q seats the administrators of %q; delete its other workspaces first",
				domain.MainWorkspace, orgKey,
			)
		}
		return events.TypeWorkspaceDeleted, events.WorkspaceDeleted{
			OrgKey: orgKey, Key: key, Reason: reason, DeletedBy: by.Actor,
		}, nil
	}, by)
}

// workspace runs one transition against a workspace that is not deleted, in
// an organization that is not deleted.
func (h *Handler) workspace(
	ctx context.Context,
	orgKey, key string,
	decide func(*state, *workspaceState) (string, any, error),
	by identity.Identity,
) (eventlog.Envelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	w, err := liveWorkspace(s, orgKey, key)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	typ, payload, err := decide(s, w)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	return h.append(ctx, by, typ, payload, workspaceClaim(orgKey, key, w.transitions))
}

// GrantMembership gives an actor a role in a workspace. It is how access is
// given: a credential for an actor without an active membership is refused.
func (h *Handler) GrantMembership(
	ctx context.Context,
	by identity.Identity,
	orgKey, workspace, actor string,
	role domain.MembershipRole,
) (eventlog.Envelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	return h.grant(ctx, s, by, orgKey, workspace, actor, role, domain.SourceManual)
}

func (h *Handler) grant(
	ctx context.Context,
	s *state,
	by identity.Identity,
	orgKey, workspace, actor string,
	role domain.MembershipRole,
	source string,
) (eventlog.Envelope, error) {
	if err := domain.ValidateMembership(orgKey, workspace, actor, role); err != nil {
		return eventlog.Envelope{}, err
	}
	if _, err := liveWorkspace(s, orgKey, workspace); err != nil {
		return eventlog.Envelope{}, err
	}
	transitions := 0
	if m, ok := s.members[memberKey{orgKey, workspace, actor}]; ok {
		if m.status != domain.MembershipRemoved {
			return eventlog.Envelope{}, fmt.Errorf(
				"membership of %q in %q/%q: %w", actor, orgKey, workspace, ErrExists,
			)
		}
		transitions = m.transitions
	}
	return h.append(ctx, by, events.TypeMembershipGranted, events.MembershipGranted{
		OrgKey: orgKey, Workspace: workspace, Actor: actor, Role: role,
		GrantedBy: by.Actor, Source: source,
	}, memberClaim(orgKey, workspace, actor, transitions))
}

// RevokeMembership ends an actor's membership. Every credential issued to the
// actor in that workspace stops working; a later grant restores access.
func (h *Handler) RevokeMembership(
	ctx context.Context,
	by identity.Identity,
	orgKey, workspace, actor, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("tenancy: revocation reason is required")
	}
	return h.membership(ctx, orgKey, workspace, actor, func(s *state, m *memberState) (string, any, error) {
		if err := keepsAnAdmin(s, m, orgKey, workspace, actor); err != nil {
			return "", nil, err
		}
		return events.TypeMembershipRevoked, events.MembershipRevoked{
			OrgKey: orgKey, Workspace: workspace, Actor: actor, RevokedBy: by.Actor, Reason: reason,
		}, nil
	}, by)
}

// SuspendMembership suspends an actor's membership until it is resumed.
func (h *Handler) SuspendMembership(
	ctx context.Context,
	by identity.Identity,
	orgKey, workspace, actor, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("tenancy: suspension reason is required")
	}
	return h.membership(ctx, orgKey, workspace, actor, func(s *state, m *memberState) (string, any, error) {
		if m.status == domain.MembershipSuspended {
			return "", nil, fmt.Errorf("tenancy: the membership of %q is already suspended", actor)
		}
		if err := keepsAnAdmin(s, m, orgKey, workspace, actor); err != nil {
			return "", nil, err
		}
		return events.TypeMembershipSuspended, events.MembershipSuspended{
			OrgKey: orgKey, Workspace: workspace, Actor: actor, SuspendedBy: by.Actor, Reason: reason,
		}, nil
	}, by)
}

// ResumeMembership resumes a suspended membership.
func (h *Handler) ResumeMembership(
	ctx context.Context,
	by identity.Identity,
	orgKey, workspace, actor string,
) (eventlog.Envelope, error) {
	return h.membership(ctx, orgKey, workspace, actor, func(_ *state, m *memberState) (string, any, error) {
		if m.status != domain.MembershipSuspended {
			return "", nil, fmt.Errorf("tenancy: the membership of %q is not suspended", actor)
		}
		return events.TypeMembershipResumed, events.MembershipResumed{
			OrgKey: orgKey, Workspace: workspace, Actor: actor, ResumedBy: by.Actor,
		}, nil
	}, by)
}

// ChangeMembershipRole changes the role of a membership that is not revoked.
func (h *Handler) ChangeMembershipRole(
	ctx context.Context,
	by identity.Identity,
	orgKey, workspace, actor string,
	role domain.MembershipRole,
) (eventlog.Envelope, error) {
	if !role.Valid() {
		return eventlog.Envelope{}, fmt.Errorf("tenancy: invalid membership role %q", role)
	}
	return h.membership(ctx, orgKey, workspace, actor, func(s *state, m *memberState) (string, any, error) {
		if m.role == role {
			return "", nil, fmt.Errorf("tenancy: %q already has the %q role", actor, role)
		}
		if role != domain.MembershipAdmin {
			if err := keepsAnAdmin(s, m, orgKey, workspace, actor); err != nil {
				return "", nil, err
			}
		}
		return events.TypeMembershipRoleChanged, events.MembershipRoleChanged{
			OrgKey: orgKey, Workspace: workspace, Actor: actor, Role: role, ChangedBy: by.Actor,
		}, nil
	}, by)
}

// membership runs one transition against a membership that is not revoked.
func (h *Handler) membership(
	ctx context.Context,
	orgKey, workspace, actor string,
	decide func(*state, *memberState) (string, any, error),
	by identity.Identity,
) (eventlog.Envelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	m, ok := s.members[memberKey{orgKey, workspace, actor}]
	if !ok || m.status == domain.MembershipRemoved {
		return eventlog.Envelope{}, fmt.Errorf(
			"tenancy: %q has no membership in %q/%q", actor, orgKey, workspace,
		)
	}
	typ, payload, err := decide(s, m)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	return h.append(ctx, by, typ, payload, memberClaim(orgKey, workspace, actor, m.transitions))
}

// keepsAnAdmin refuses a transition that would leave a workspace that is not
// deleted without an active administrator.
func keepsAnAdmin(s *state, m *memberState, orgKey, workspace, actor string) error {
	if m.role != domain.MembershipAdmin || m.status != domain.MembershipActive {
		return nil
	}
	if s.otherActiveAdmins(orgKey, workspace, actor) > 0 {
		return nil
	}
	return fmt.Errorf(
		"tenancy: %q is the last active admin of %q/%q; grant another admin first",
		actor, orgKey, workspace,
	)
}

// AdmitSignOn records what a verified sign-on through a provider grants, and
// refuses one the tenant's state does not admit. A first sign-in is granted a
// membership with the asserted role. A membership the same provider granted
// follows the role the provider asserts now. A membership an administrator
// granted, suspended, or revoked is left as the administrator set it. It
// returns the sequence of the event it recorded, and zero when it recorded
// none.
func (h *Handler) AdmitSignOn(
	ctx context.Context,
	provider, orgKey, workspace, actor string,
	role domain.MembershipRole,
) (seq uint64, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return 0, err
	}
	if refusal := s.tenant(orgKey, workspace).Runnable(orgKey, workspace); refusal != nil {
		return 0, refusal
	}
	by := identity.Identity{Org: orgKey, Workspace: workspace, Actor: domain.SSOSource(provider)}
	m, ok := s.members[memberKey{orgKey, workspace, actor}]
	if !ok {
		envelope, err := h.grant(ctx, s, by, orgKey, workspace, actor, role, domain.SSOSource(provider))
		return envelope.Seq, err
	}
	if _, refusal := (domain.MemberState{Status: m.status, Role: m.role}).Admits(orgKey, workspace, actor); refusal != nil {
		return 0, refusal
	}
	if m.source != domain.SSOSource(provider) || m.role == role {
		return 0, nil
	}
	if role != domain.MembershipAdmin {
		if err := keepsAnAdmin(s, m, orgKey, workspace, actor); err != nil {
			return 0, err
		}
	}
	envelope, err := h.append(ctx, by, events.TypeMembershipRoleChanged, events.MembershipRoleChanged{
		OrgKey: orgKey, Workspace: workspace, Actor: actor, Role: role, ChangedBy: by.Actor,
	}, memberClaim(orgKey, workspace, actor, m.transitions))
	return envelope.Seq, err
}

// CreateSSOBinding routes one sign-on provider's users in an email domain to
// a workspace. A provider and domain pair has one binding.
func (h *Handler) CreateSSOBinding(
	ctx context.Context,
	by identity.Identity,
	binding domain.SSOBinding,
) (eventlog.Envelope, error) {
	if err := binding.Validate(); err != nil {
		return eventlog.Envelope{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if _, err := liveWorkspace(s, binding.OrgKey, binding.Workspace); err != nil {
		return eventlog.Envelope{}, err
	}
	transitions := 0
	if b, ok := s.bindings[bindingKey{binding.Provider, binding.Domain}]; ok {
		if b.live {
			return eventlog.Envelope{}, fmt.Errorf(
				"sign-on binding of %q for %q (to %q/%q): %w",
				binding.Provider, binding.Domain, b.binding.OrgKey, b.binding.Workspace, ErrExists,
			)
		}
		transitions = b.transitions
	}
	return h.append(ctx, by, events.TypeSSOBindingCreated, events.SSOBindingCreated{
		Binding: binding, CreatedBy: by.Actor,
	}, bindingClaim(binding.Provider, binding.Domain, transitions))
}

// RemoveSSOBinding removes a sign-on binding. Memberships it granted stay
// until an administrator revokes them.
func (h *Handler) RemoveSSOBinding(
	ctx context.Context,
	by identity.Identity,
	provider, emailDomain, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("tenancy: removal reason is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.fold(ctx)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	b, ok := s.bindings[bindingKey{provider, emailDomain}]
	if !ok || !b.live {
		return eventlog.Envelope{}, fmt.Errorf(
			"tenancy: %q has no sign-on binding for %q", provider, emailDomain,
		)
	}
	return h.append(ctx, by, events.TypeSSOBindingRemoved, events.SSOBindingRemoved{
		Provider: provider, Domain: emailDomain, Reason: reason, RemovedBy: by.Actor,
	}, bindingClaim(provider, emailDomain, b.transitions))
}

// Adopt registers a tenant and a membership that deployment configuration or
// an existing credential already names, where the log does not yet hold them.
// It creates only what was never recorded: an organization, workspace, or
// membership that was suspended, deleted, or revoked is left as it is.
//
// Replicas adopt the same configuration at boot, so a claim lost to another
// replica is expected: the adoption is read again and finds the record there.
func (h *Handler) Adopt(
	ctx context.Context,
	by identity.Identity,
	orgKey, workspace, actor string,
	role domain.MembershipRole,
) (adopted []string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for attempt := 0; ; attempt++ {
		adopted, err = h.adopt(ctx, by, orgKey, workspace, actor, role)
		if !errors.Is(err, eventlog.ErrConflict) || attempt == adoptAttempts {
			return adopted, err
		}
	}
}

// adoptAttempts bounds how often an adoption is read again after losing a
// claim. Each loss means another replica recorded one of at most three
// records, so more losses than that is not a race.
const adoptAttempts = 3

func (h *Handler) adopt(
	ctx context.Context,
	by identity.Identity,
	orgKey, workspace, actor string,
	role domain.MembershipRole,
) (adopted []string, err error) {
	s, err := h.fold(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := s.orgs[orgKey]; !ok {
		if err := domain.ValidateOrganization(orgKey, orgKey, domain.OrganizationConfig{}); err != nil {
			return nil, err
		}
		// The organization's main workspace needs an administrator. The adopted
		// actor is one only when it is being adopted into that workspace as one.
		admin := by.Actor
		if workspace == domain.MainWorkspace && role == domain.MembershipAdmin && actor != "" {
			admin = actor
		}
		if _, err := h.append(ctx, by, events.TypeOrganizationCreated, events.OrganizationCreated{
			OrgKey: orgKey, Display: orgKey, CreatedBy: by.Actor, AdminActor: admin,
		}, orgClaim(orgKey, 0)); err != nil {
			return nil, err
		}
		adopted = append(adopted, "organization "+orgKey)
		if s, err = h.fold(ctx); err != nil {
			return nil, err
		}
	}
	if _, ok := s.workspaces[workspaceKey{orgKey, workspace}]; !ok {
		if err := domain.ValidateWorkspace(orgKey, workspace, workspace, domain.WorkspaceConfig{}); err != nil {
			return nil, err
		}
		if _, err := h.append(ctx, by, events.TypeWorkspaceCreated, events.WorkspaceCreated{
			OrgKey: orgKey, Key: workspace, Display: workspace, CreatedBy: by.Actor,
		}, workspaceClaim(orgKey, workspace, 0)); err != nil {
			return nil, err
		}
		adopted = append(adopted, "workspace "+orgKey+"/"+workspace)
	}
	if actor == "" {
		return adopted, nil
	}
	if _, ok := s.members[memberKey{orgKey, workspace, actor}]; ok {
		return adopted, nil
	}
	if err := domain.ValidateMembership(orgKey, workspace, actor, role); err != nil {
		return nil, err
	}
	if _, err := h.append(ctx, by, events.TypeMembershipGranted, events.MembershipGranted{
		OrgKey: orgKey, Workspace: workspace, Actor: actor, Role: role,
		GrantedBy: by.Actor, Source: domain.SourceManual,
	}, memberClaim(orgKey, workspace, actor, 0)); err != nil {
		return nil, err
	}
	return append(adopted, "membership of "+actor+" in "+orgKey+"/"+workspace), nil
}

func liveOrg(s *state, key string) (*orgState, error) {
	o, ok := s.orgs[key]
	if !ok {
		return nil, fmt.Errorf("tenancy: organization %q is not registered", key)
	}
	if o.status == domain.OrganizationDeleted {
		return nil, fmt.Errorf("tenancy: organization %q is deleted", key)
	}
	return o, nil
}

func liveWorkspace(s *state, orgKey, key string) (*workspaceState, error) {
	if _, err := liveOrg(s, orgKey); err != nil {
		return nil, err
	}
	w, ok := s.workspaces[workspaceKey{orgKey, key}]
	if !ok {
		return nil, fmt.Errorf("tenancy: workspace %q is not registered in %q", key, orgKey)
	}
	if w.status == domain.WorkspaceDeleted {
		return nil, fmt.Errorf("tenancy: workspace %q in %q is deleted", key, orgKey)
	}
	return w, nil
}

// The claims below are global rather than scoped to the caller's tenant: the
// tenancy stream describes every tenant, and two operators in different
// organizations must still collide when they act on the same record.

func orgClaim(key string, transitions int) string {
	return "tenancy\x00org\x00" + key + "\x00" + strconv.Itoa(transitions)
}

func workspaceClaim(org, key string, transitions int) string {
	return "tenancy\x00workspace\x00" + org + "\x00" + key + "\x00" + strconv.Itoa(transitions)
}

func memberClaim(org, workspace, actor string, transitions int) string {
	return "tenancy\x00member\x00" + org + "\x00" + workspace + "\x00" + actor + "\x00" + strconv.Itoa(transitions)
}

func bindingClaim(provider, emailDomain string, transitions int) string {
	return "tenancy\x00sso\x00" + provider + "\x00" + emailDomain + "\x00" + strconv.Itoa(transitions)
}

// RecordQuotaExhausted records the first refusal of a quota at a limit in a
// period. Later refusals at the same limit in the same period are the same
// fact and append nothing, so a caller retrying against an exhausted quota
// cannot grow the log.
func (h *Handler) RecordQuotaExhausted(
	ctx context.Context, by identity.Identity, exhausted events.QuotaExhausted,
) error {
	claim := fmt.Sprintf("tenancy\x00quota\x00%s\x00%s\x00%s\x00%s\x00%s\x00%d",
		exhausted.OrgKey, exhausted.Workspace, exhausted.Scope, exhausted.Quota,
		exhausted.Period, exhausted.Limit)
	_, err := h.append(ctx, by, events.TypeQuotaExhausted, exhausted, claim)
	if errors.Is(err, eventlog.ErrConflict) {
		return nil
	}
	return err
}

func (h *Handler) append(
	ctx context.Context,
	by identity.Identity,
	typ string,
	payload any,
	claim string,
) (eventlog.Envelope, error) {
	return eventlog.AppendJSONUnique(
		ctx, h.log, by.Org, by.Workspace, by.Actor, events.StreamTenancy, typ, h.now(), payload, claim,
	)
}

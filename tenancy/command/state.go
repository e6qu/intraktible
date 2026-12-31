// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
)

// orgState folds one organization's lifecycle. transitions counts the events
// applied to it, so a claim built from it fences two commands racing from the
// same state while letting a later command repeat an earlier transition.
type orgState struct {
	status      domain.OrganizationStatus
	config      domain.OrganizationConfig
	transitions int
}

type workspaceKey struct{ org, key string }

type workspaceState struct {
	status      domain.WorkspaceStatus
	transitions int
}

type memberKey struct{ org, workspace, actor string }

type memberState struct {
	status domain.MembershipStatus
	role   domain.MembershipRole
	source string
	// suspendedBy is who suspended a suspended membership.
	suspendedBy string
	transitions int
}

type bindingKey struct{ provider, domain string }

type bindingState struct {
	binding     domain.SSOBinding
	live        bool
	transitions int
}

// state is the folded tenancy stream. The stream describes every tenant, so
// it is read whole rather than by one tenant's envelopes: a platform
// operator's command about organization B is recorded under the operator's
// own organization.
type state struct {
	orgs       map[string]*orgState
	workspaces map[workspaceKey]*workspaceState
	members    map[memberKey]*memberState
	bindings   map[bindingKey]*bindingState
}

func (h *Handler) fold(ctx context.Context) (*state, error) {
	envelopes, err := h.log.ReadStream(ctx, events.StreamTenancy, 0)
	if err != nil {
		return nil, err
	}
	s := &state{
		orgs:       map[string]*orgState{},
		workspaces: map[workspaceKey]*workspaceState{},
		members:    map[memberKey]*memberState{},
		bindings:   map[bindingKey]*bindingState{},
	}
	for _, e := range envelopes {
		if err := s.apply(e); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *state) apply(e eventlog.Envelope) error {
	switch e.Type {
	case events.TypeOrganizationCreated:
		var p events.OrganizationCreated
		if err := decode(e, &p); err != nil {
			return err
		}
		s.orgs[p.OrgKey] = &orgState{status: domain.OrganizationActive, config: p.Config, transitions: 1}
		if p.AdminActor != "" {
			s.workspaces[workspaceKey{p.OrgKey, domain.MainWorkspace}] = &workspaceState{
				status: domain.WorkspaceActive, transitions: 1,
			}
			s.members[memberKey{p.OrgKey, domain.MainWorkspace, p.AdminActor}] = &memberState{
				status: domain.MembershipActive, role: domain.MembershipAdmin,
				source: domain.SourceManual, transitions: 1,
			}
		}
	case events.TypeOrganizationConfigured:
		var p events.OrganizationConfigured
		if err := decode(e, &p); err != nil {
			return err
		}
		s.org(p.OrgKey, func(o *orgState) { o.config = p.Config })
	case events.TypeOrganizationSuspended:
		var p events.OrganizationSuspended
		if err := decode(e, &p); err != nil {
			return err
		}
		s.org(p.OrgKey, func(o *orgState) { o.status = domain.OrganizationSuspended })
	case events.TypeOrganizationResumed:
		var p events.OrganizationResumed
		if err := decode(e, &p); err != nil {
			return err
		}
		s.org(p.OrgKey, func(o *orgState) { o.status = domain.OrganizationActive })
	case events.TypeOrganizationDeleted:
		var p events.OrganizationDeleted
		if err := decode(e, &p); err != nil {
			return err
		}
		s.org(p.OrgKey, func(o *orgState) { o.status = domain.OrganizationDeleted })
	case events.TypeWorkspaceCreated:
		var p events.WorkspaceCreated
		if err := decode(e, &p); err != nil {
			return err
		}
		s.workspaces[workspaceKey{p.OrgKey, p.Key}] = &workspaceState{
			status: domain.WorkspaceActive, transitions: 1,
		}
	case events.TypeWorkspaceConfigured:
		var p events.WorkspaceConfigured
		if err := decode(e, &p); err != nil {
			return err
		}
		s.workspace(p.OrgKey, p.Key, func(*workspaceState) {})
	case events.TypeWorkspaceSuspended:
		var p events.WorkspaceSuspended
		if err := decode(e, &p); err != nil {
			return err
		}
		s.workspace(p.OrgKey, p.Key, func(w *workspaceState) { w.status = domain.WorkspaceSuspended })
	case events.TypeWorkspaceResumed:
		var p events.WorkspaceResumed
		if err := decode(e, &p); err != nil {
			return err
		}
		s.workspace(p.OrgKey, p.Key, func(w *workspaceState) { w.status = domain.WorkspaceActive })
	case events.TypeWorkspaceDeleted:
		var p events.WorkspaceDeleted
		if err := decode(e, &p); err != nil {
			return err
		}
		s.workspace(p.OrgKey, p.Key, func(w *workspaceState) { w.status = domain.WorkspaceDeleted })
	case events.TypeMembershipGranted:
		var p events.MembershipGranted
		if err := decode(e, &p); err != nil {
			return err
		}
		key := memberKey{p.OrgKey, p.Workspace, p.Actor}
		source := p.Source
		if source == "" {
			source = domain.SourceManual
		}
		transitions := 1
		if prior, ok := s.members[key]; ok {
			transitions = prior.transitions + 1
		}
		s.members[key] = &memberState{
			status: domain.MembershipActive, role: p.Role, source: source, transitions: transitions,
		}
	case events.TypeMembershipRevoked:
		var p events.MembershipRevoked
		if err := decode(e, &p); err != nil {
			return err
		}
		s.member(p.OrgKey, p.Workspace, p.Actor, func(m *memberState) { m.status = domain.MembershipRemoved })
	case events.TypeMembershipSuspended:
		var p events.MembershipSuspended
		if err := decode(e, &p); err != nil {
			return err
		}
		s.member(p.OrgKey, p.Workspace, p.Actor, func(m *memberState) {
			m.status, m.suspendedBy = domain.MembershipSuspended, p.SuspendedBy
		})
	case events.TypeMembershipResumed:
		var p events.MembershipResumed
		if err := decode(e, &p); err != nil {
			return err
		}
		s.member(p.OrgKey, p.Workspace, p.Actor, func(m *memberState) {
			m.status, m.suspendedBy = domain.MembershipActive, ""
		})
	case events.TypeMembershipRoleChanged:
		var p events.MembershipRoleChanged
		if err := decode(e, &p); err != nil {
			return err
		}
		s.member(p.OrgKey, p.Workspace, p.Actor, func(m *memberState) { m.role = p.Role })
	case events.TypeSSOBindingCreated:
		var p events.SSOBindingCreated
		if err := decode(e, &p); err != nil {
			return err
		}
		key := bindingKey{p.Binding.Provider, p.Binding.Domain}
		transitions := 1
		if prior, ok := s.bindings[key]; ok {
			transitions = prior.transitions + 1
		}
		s.bindings[key] = &bindingState{binding: p.Binding, live: true, transitions: transitions}
	case events.TypeSSOBindingRemoved:
		var p events.SSOBindingRemoved
		if err := decode(e, &p); err != nil {
			return err
		}
		if b, ok := s.bindings[bindingKey{p.Provider, p.Domain}]; ok {
			b.live = false
			b.transitions++
		}
	}
	return nil
}

func (s *state) org(key string, mutate func(*orgState)) {
	if o, ok := s.orgs[key]; ok {
		mutate(o)
		o.transitions++
	}
}

func (s *state) workspace(org, key string, mutate func(*workspaceState)) {
	if w, ok := s.workspaces[workspaceKey{org, key}]; ok {
		mutate(w)
		w.transitions++
	}
}

func (s *state) member(org, workspace, actor string, mutate func(*memberState)) {
	if m, ok := s.members[memberKey{org, workspace, actor}]; ok {
		mutate(m)
		m.transitions++
	}
}

// liveWorkspaces counts an organization's workspaces that are not deleted.
func (s *state) liveWorkspaces(org string) int {
	n := 0
	for key, w := range s.workspaces {
		if key.org == org && w.status != domain.WorkspaceDeleted {
			n++
		}
	}
	return n
}

// otherActiveAdmins counts the active administrators of a workspace besides
// the named actor.
func (s *state) otherActiveAdmins(org, workspace, actor string) int {
	n := 0
	for key, m := range s.members {
		if key.org == org && key.workspace == workspace && key.actor != actor &&
			m.status == domain.MembershipActive && m.role == domain.MembershipAdmin {
			n++
		}
	}
	return n
}

// tenant reports the lifecycle state an access decision reads.
func (s *state) tenant(org, workspace string) domain.TenantState {
	var out domain.TenantState
	if o, ok := s.orgs[org]; ok {
		out.Organization = o.status
	}
	if w, ok := s.workspaces[workspaceKey{org, workspace}]; ok {
		out.Workspace = w.status
	}
	return out
}

func decode(envelope eventlog.Envelope, payload any) error {
	if err := json.Unmarshal(envelope.Payload, payload); err != nil {
		return fmt.Errorf("tenancy: decode %s seq %d: %w", envelope.Type, envelope.Seq, err)
	}
	return nil
}

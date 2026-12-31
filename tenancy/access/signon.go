// SPDX-License-Identifier: AGPL-3.0-or-later

package access

import (
	"context"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/tenancy/command"
	"github.com/e6qu/intraktible/tenancy/domain"
)

// SignOn is the tenancy control plane's part in a verified sign-on: it places
// the user in a tenant and records the membership the sign-on grants.
type SignOn struct {
	directory *Directory
	commands  *command.Handler
	// settle waits until the read model reflects the event at seq, so the
	// session a sign-on issues is admitted on its first request.
	settle func(ctx context.Context, seq uint64) error
}

// NewSignOn builds the sign-on admission over the tenancy commands.
func NewSignOn(
	directory *Directory,
	commands *command.Handler,
	settle func(ctx context.Context, seq uint64) error,
) *SignOn {
	return &SignOn{directory: directory, commands: commands, settle: settle}
}

// Place sends a user whose vouched email domain has a binding for the
// provider to that binding's workspace, with the binding's default role
// unless one of the user's groups maps to a higher one. A user without a
// vouched email, or without a binding, stays in the tenant the provider is
// configured with.
func (s *SignOn) Place(ctx context.Context, login httpx.SignOnLogin) (identity.Identity, auth.Role, error) {
	emailDomain, ok := domain.EmailDomain(login.Email)
	if !ok {
		return login.Identity, login.Role, nil
	}
	binding, found, err := s.directory.Binding(ctx, login.Provider, emailDomain)
	if err != nil || !found {
		return login.Identity, login.Role, err
	}
	placed, err := identity.New(binding.OrgKey, binding.Workspace, login.Identity.Actor)
	if err != nil {
		return identity.Identity{}, "", err
	}
	placed.Username, placed.Email = login.Identity.Username, login.Identity.Email
	role := auth.Role(binding.DefaultRole)
	if login.GroupRole.Rank() > role.Rank() {
		role = login.GroupRole
	}
	return placed, role, nil
}

// Admit records the membership a sign-on grants, or refuses the user.
func (s *SignOn) Admit(ctx context.Context, provider string, id identity.Identity, role auth.Role) error {
	seq, err := s.commands.AdmitSignOn(
		ctx, provider, id.Org, id.Workspace, id.Actor, domain.MembershipRole(role),
	)
	if err != nil || seq == 0 {
		return err
	}
	return s.settle(ctx, seq)
}

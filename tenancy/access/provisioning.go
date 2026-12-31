// SPDX-License-Identifier: AGPL-3.0-or-later

package access

import (
	"context"

	"github.com/e6qu/intraktible/tenancy/command"
)

// Provisioning carries what the identity provider's provisioning feed says
// about a person into their memberships, so that deactivating someone there
// stops their sessions and their API keys here, and stays so after a replay.
type Provisioning struct {
	commands *command.Handler
	// settle waits until the read model reflects the event at seq, so the
	// person's next request meets the membership as it now is.
	settle func(ctx context.Context, seq uint64) error
}

// NewProvisioning builds the provisioning effects over the tenancy commands.
func NewProvisioning(
	commands *command.Handler,
	settle func(ctx context.Context, seq uint64) error,
) *Provisioning {
	return &Provisioning{commands: commands, settle: settle}
}

// Deactivated suspends the person's memberships in the organization.
func (p *Provisioning) Deactivated(ctx context.Context, org, actor string) error {
	seq, err := p.commands.DeactivateActor(ctx, org, actor, "deactivated by the identity provider")
	return p.settled(ctx, seq, err)
}

// Reactivated resumes the memberships a deactivation suspended.
func (p *Provisioning) Reactivated(ctx context.Context, org, actor string) error {
	seq, err := p.commands.ReactivateActor(ctx, org, actor)
	return p.settled(ctx, seq, err)
}

// Removed revokes the person's memberships in the organization.
func (p *Provisioning) Removed(ctx context.Context, org, actor string) error {
	seq, err := p.commands.RemoveActor(ctx, org, actor, "removed by the identity provider")
	return p.settled(ctx, seq, err)
}

func (p *Provisioning) settled(ctx context.Context, seq uint64, err error) error {
	if err != nil || seq == 0 {
		return err
	}
	return p.settle(ctx, seq)
}

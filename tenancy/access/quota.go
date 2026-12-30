// SPDX-License-Identifier: AGPL-3.0-or-later

package access

import (
	"context"
	"time"

	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/metrics"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/tenantgate"
	"github.com/e6qu/intraktible/tenancy/command"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
	"github.com/e6qu/intraktible/tenancy/projection"
	"github.com/e6qu/intraktible/tenancy/usage"
)

// Quotas admits metered work against a tenant's quotas. It compares the
// limits in the tenancy read model with the usage counters projected from
// the events that create the metered things. Both are read models, so work
// admitted in the instant before a counter catches up is not refused; the
// limit holds to within the work in flight.
type Quotas struct {
	store    store.Store
	commands *command.Handler
}

// NewQuotas builds the admission check over the read models, recording each
// first exhaustion through the tenancy commands.
func NewQuotas(st store.Store, commands *command.Handler) *Quotas {
	return &Quotas{store: st, commands: commands}
}

// Limits is the pair of quotas that apply to one tenant.
type Limits struct {
	Organization domain.OrganizationConfig
	Workspace    domain.WorkspaceConfig
}

// Limits reads the quotas configured for a tenant. A tenant the control
// plane does not know has none: the access gate, not the quota, refuses it.
func (q *Quotas) Limits(ctx context.Context, org, workspace string) (Limits, error) {
	var limits Limits
	orgView, _, err := store.GetDoc[projection.OrganizationView](
		ctx, q.store, projection.CollectionOrgs, projection.OrgKey(org),
	)
	if err != nil {
		return limits, err
	}
	workspaceView, _, err := store.GetDoc[projection.WorkspaceView](
		ctx, q.store, projection.CollectionWorkspaces, projection.WorkspaceKey(org, workspace),
	)
	if err != nil {
		return limits, err
	}
	limits.Organization, limits.Workspace = orgView.Config, workspaceView.Config
	return limits, nil
}

// AdmitDecision implements tenantgate.Quotas.
func (q *Quotas) AdmitDecision(ctx context.Context, id identity.Identity, at time.Time) error {
	period := domain.Period(at)
	return q.admit(ctx, id, period, domain.QuotaDecisions,
		func(l Limits) (int64, int64) { return l.Workspace.MaxDecisions, l.Organization.MaxDecisions },
		func(v usage.View) int64 { return v.Decisions[period] })
}

// AdmitArtifact implements tenantgate.Quotas.
func (q *Quotas) AdmitArtifact(ctx context.Context, id identity.Identity, at time.Time) error {
	return q.admit(ctx, id, domain.Period(at), domain.QuotaArtifacts,
		func(l Limits) (int64, int64) { return l.Workspace.MaxArtifacts, l.Organization.MaxArtifacts },
		func(v usage.View) int64 { return v.Artifacts })
}

func (q *Quotas) admit(
	ctx context.Context,
	id identity.Identity,
	period string,
	quota domain.Quota,
	limitsOf func(Limits) (workspace, organization int64),
	usedOf func(usage.View) int64,
) error {
	limits, err := q.Limits(ctx, id.Org, id.Workspace)
	if err != nil {
		return err
	}
	workspaceLimit, organizationLimit := limitsOf(limits)
	if workspaceLimit > 0 {
		view, err := usage.Workspace(ctx, q.store, id.Org, id.Workspace)
		if err != nil {
			return err
		}
		if used := usedOf(view); domain.Exhausted(workspaceLimit, used) {
			return q.refuse(ctx, id, domain.ScopeWorkspace, quota, period, workspaceLimit, used)
		}
	}
	if organizationLimit > 0 {
		view, err := usage.Organization(ctx, q.store, id.Org)
		if err != nil {
			return err
		}
		if used := usedOf(view); domain.Exhausted(organizationLimit, used) {
			return q.refuse(ctx, id, domain.ScopeOrganization, quota, period, organizationLimit, used)
		}
	}
	return nil
}

func (q *Quotas) refuse(
	ctx context.Context,
	id identity.Identity,
	scope domain.QuotaScope,
	quota domain.Quota,
	period string,
	limit, used int64,
) error {
	exhausted := events.QuotaExhausted{
		OrgKey: id.Org, Scope: scope, Quota: quota, Period: period, Limit: limit, Used: used,
	}
	if scope == domain.ScopeWorkspace {
		exhausted.Workspace = id.Workspace
	}
	if err := q.commands.RecordQuotaExhausted(ctx, id, exhausted); err != nil {
		return err
	}
	metrics.RecordQuotaRefusal(string(quota), string(scope))
	return &tenantgate.QuotaRefusal{
		Org: id.Org, Workspace: id.Workspace, Scope: string(scope), Quota: string(quota),
		Period: period, Limit: limit, Used: used,
	}
}

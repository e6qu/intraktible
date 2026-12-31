// SPDX-License-Identifier: AGPL-3.0-or-later

package access_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	decisionevents "github.com/e6qu/intraktible/decision-engine/events"
	modelingdomain "github.com/e6qu/intraktible/modeling/domain"
	modelingevents "github.com/e6qu/intraktible/modeling/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	platformprojection "github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/tenantgate"
	"github.com/e6qu/intraktible/tenancy/access"
	"github.com/e6qu/intraktible/tenancy/command"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
	"github.com/e6qu/intraktible/tenancy/projection"
	"github.com/e6qu/intraktible/tenancy/usage"
)

// plane is a tenancy control plane over one log, with its read models
// rebuilt from the log before each question so every answer is what a replay
// of the log would give.
type plane struct {
	t        *testing.T
	log      eventlog.Log
	commands *command.Handler
	operator identity.Identity
}

func newPlane(t *testing.T) *plane {
	t.Helper()
	log := eventlog.NewMemory()
	return &plane{
		t: t, log: log, commands: command.NewHandler(log),
		operator: identity.Identity{Org: "demo", Workspace: "main", Actor: "operator"},
	}
}

func (p *plane) ok(_ eventlog.Envelope, err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatal(err)
	}
}

func (p *plane) quotas() *access.Quotas {
	p.t.Helper()
	st := store.NewMemory()
	if _, err := platformprojection.New(p.log, st, projection.Projector{}, usage.Projector{}).
		RebuildTo(context.Background(), 0); err != nil {
		p.t.Fatal(err)
	}
	return access.NewQuotas(st, p.commands)
}

func (p *plane) record(at time.Time, workspace, stream, typ string, payload any) {
	p.t.Helper()
	p.ok(eventlog.AppendJSON(context.Background(), p.log, "acme", workspace, "caller", stream, typ, at, payload))
}

func (p *plane) decided(at time.Time, workspace string) {
	p.t.Helper()
	p.record(at, workspace, decisionevents.StreamDecisions, decisionevents.TypeDecisionStarted,
		decisionevents.DecisionStarted{DecisionID: "d"})
}

// exhaustions lists the recorded quota exhaustions, in order.
func (p *plane) exhaustions() []events.QuotaExhausted {
	p.t.Helper()
	recorded, err := p.log.ReadStream(context.Background(), events.StreamTenancy, 0)
	if err != nil {
		p.t.Fatal(err)
	}
	var out []events.QuotaExhausted
	for _, e := range recorded {
		if e.Type != events.TypeQuotaExhausted {
			continue
		}
		var payload events.QuotaExhausted
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			p.t.Fatal(err)
		}
		out = append(out, payload)
	}
	return out
}

func refusal(t *testing.T, err error) *tenantgate.QuotaRefusal {
	t.Helper()
	var refused *tenantgate.QuotaRefusal
	if !errors.As(err, &refused) {
		t.Fatalf("got %v, want a quota refusal", err)
	}
	return refused
}

func TestADecisionQuotaRefusesAtItsLimitOncePerPeriodAndLimit(t *testing.T) {
	ctx := context.Background()
	p := newPlane(t)
	december := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	january := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	p.ok(p.commands.CreateOrganization(ctx, p.operator, "acme", "Acme",
		domain.OrganizationConfig{MaxDecisions: 3}, "alice"))
	p.ok(p.commands.CreateWorkspace(ctx, p.operator, "acme", "west", "West", domain.WorkspaceConfig{}))
	p.ok(p.commands.ConfigureWorkspace(ctx, p.operator, "acme", "main", domain.WorkspaceConfig{MaxDecisions: 2}))
	main := identity.Identity{Org: "acme", Workspace: "main", Actor: "alice"}
	west := identity.Identity{Org: "acme", Workspace: "west", Actor: "wendy"}

	p.decided(december, "main")
	if err := p.quotas().AdmitDecision(ctx, main, december); err != nil {
		t.Fatalf("one of two used: %v", err)
	}
	p.decided(december, "main")

	// The workspace's own limit refuses first, and names itself.
	refused := refusal(t, p.quotas().AdmitDecision(ctx, main, december))
	want := tenantgate.QuotaRefusal{
		Org: "acme", Workspace: "main", Scope: "workspace", Quota: "decisions_per_month",
		Period: "2026-12", Limit: 2, Used: 2,
	}
	if *refused != want {
		t.Fatalf("refusal = %+v, want %+v", *refused, want)
	}
	// Refusing again records nothing new.
	refusal(t, p.quotas().AdmitDecision(ctx, main, december))
	if got := p.exhaustions(); len(got) != 1 || got[0].Scope != domain.ScopeWorkspace || got[0].Workspace != "main" {
		t.Fatalf("recorded exhaustions = %+v, want the one workspace exhaustion", got)
	}

	// Another workspace is admitted until the organization's limit is used.
	if err := p.quotas().AdmitDecision(ctx, west, december); err != nil {
		t.Fatalf("west with two of the organization's three used: %v", err)
	}
	p.decided(december, "west")
	refused = refusal(t, p.quotas().AdmitDecision(ctx, west, december))
	if refused.Scope != "organization" || refused.Limit != 3 || refused.Used != 3 {
		t.Fatalf("west refusal = %+v, want the organization's 3 of 3", *refused)
	}
	if got := p.exhaustions(); len(got) != 2 || got[1].Scope != domain.ScopeOrganization || got[1].Workspace != "" {
		t.Fatalf("recorded exhaustions = %+v, want the organization's second", got)
	}

	// A new month starts every counter again.
	if err := p.quotas().AdmitDecision(ctx, main, january); err != nil {
		t.Fatalf("a new month: %v", err)
	}
	if err := p.quotas().AdmitDecision(ctx, west, january); err != nil {
		t.Fatalf("a new month, organization: %v", err)
	}

	// Raising a limit admits again, and exhausting the new limit is a new fact.
	p.ok(p.commands.ConfigureOrganization(ctx, p.operator, "acme", domain.OrganizationConfig{}))
	p.ok(p.commands.ConfigureWorkspace(ctx, p.operator, "acme", "main", domain.WorkspaceConfig{MaxDecisions: 3}))
	if err := p.quotas().AdmitDecision(ctx, main, december); err != nil {
		t.Fatalf("after raising the limit: %v", err)
	}
	p.decided(december, "main")
	refused = refusal(t, p.quotas().AdmitDecision(ctx, main, december))
	if refused.Limit != 3 || refused.Used != 3 {
		t.Fatalf("refusal at the raised limit = %+v", *refused)
	}
	if got := p.exhaustions(); len(got) != 3 || got[2].Limit != 3 {
		t.Fatalf("recorded exhaustions = %+v, want a third at the raised limit", got)
	}
	// With no limit anywhere, nothing is refused.
	if err := p.quotas().AdmitDecision(ctx, west, december); err != nil {
		t.Fatalf("no limit: %v", err)
	}
}

func TestAnArtifactQuotaCountsWhatExistsAndIsNotArchived(t *testing.T) {
	ctx := context.Background()
	p := newPlane(t)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	p.ok(p.commands.CreateOrganization(ctx, p.operator, "acme", "Acme", domain.OrganizationConfig{}, "alice"))
	p.ok(p.commands.ConfigureWorkspace(ctx, p.operator, "acme", "main", domain.WorkspaceConfig{MaxArtifacts: 1}))
	main := identity.Identity{Org: "acme", Workspace: "main", Actor: "alice"}

	if err := p.quotas().AdmitArtifact(ctx, main, now); err != nil {
		t.Fatalf("none of one used: %v", err)
	}
	p.record(now, "main", modelingevents.StreamModeling, modelingevents.TypeArtifactRegistered,
		modelingevents.ArtifactRegistered{Registration: modelingdomain.ArtifactRegistration{ArtifactID: "a1"}})
	refused := refusal(t, p.quotas().AdmitArtifact(ctx, main, now))
	if refused.Quota != "artifacts" || refused.Scope != "workspace" || refused.Limit != 1 || refused.Used != 1 {
		t.Fatalf("refusal = %+v", *refused)
	}
	// Decisions are metered apart from artifacts.
	if err := p.quotas().AdmitDecision(ctx, main, now); err != nil {
		t.Fatalf("a decision under an exhausted artifact quota: %v", err)
	}
	// Archiving the artifact frees its place.
	p.record(now, "main", modelingevents.StreamModeling, modelingevents.TypeArtifactStageChanged,
		modelingevents.ArtifactStageChanged{ArtifactID: "a1", To: modelingdomain.ArtifactArchived})
	if err := p.quotas().AdmitArtifact(ctx, main, now); err != nil {
		t.Fatalf("after archiving: %v", err)
	}
}

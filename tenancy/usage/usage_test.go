// SPDX-License-Identifier: AGPL-3.0-or-later

package usage_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	decisionevents "github.com/e6qu/intraktible/decision-engine/events"
	modelingdomain "github.com/e6qu/intraktible/modeling/domain"
	modelingevents "github.com/e6qu/intraktible/modeling/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
	"github.com/e6qu/intraktible/tenancy/usage"
)

type recorder struct {
	t   *testing.T
	log eventlog.Log
}

func (r recorder) at(when time.Time, org, workspace, stream, typ string, payload any) {
	r.t.Helper()
	if _, err := eventlog.AppendJSON(context.Background(), r.log, org, workspace, "someone", stream, typ, when, payload); err != nil {
		r.t.Fatal(err)
	}
}

func rebuilt(t *testing.T, log eventlog.Log) store.Store {
	t.Helper()
	st := store.NewMemory()
	if _, err := projection.New(log, st, usage.Projector{}).RebuildTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestUsageCountsDecisionsByTheMonthOfEachEventAndReplaysTheSame(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	r := recorder{t, log}
	december := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	january := december.Add(time.Second)
	decided := func(when time.Time, workspace, id string) {
		r.at(when, "acme", workspace, decisionevents.StreamDecisions, decisionevents.TypeDecisionStarted,
			decisionevents.DecisionStarted{DecisionID: id})
	}
	decided(december, "main", "d1")
	decided(december, "main", "d2")
	decided(december, "west", "d3")
	decided(january, "main", "d4")
	// An instant written in another zone is still counted in its UTC month.
	decided(time.Date(2027, 1, 1, 1, 0, 0, 0, time.FixedZone("east", 3*3600)), "main", "d5")
	// Another organization's decisions are not this one's.
	r.at(december, "other", "main", decisionevents.StreamDecisions, decisionevents.TypeDecisionStarted,
		decisionevents.DecisionStarted{DecisionID: "d6"})
	// Only a started decision is a decision.
	r.at(december, "acme", "main", decisionevents.StreamDecisions, decisionevents.TypeDecisionCompleted,
		decisionevents.DecisionCompleted{DecisionID: "d1"})

	st := rebuilt(t, log)
	main, err := usage.Workspace(ctx, st, "acme", "main")
	if err != nil {
		t.Fatal(err)
	}
	if main.Decisions["2026-12"] != 3 || main.Decisions["2027-01"] != 1 {
		t.Fatalf("main decisions = %v, want 3 in 2026-12 and 1 in 2027-01", main.Decisions)
	}
	org, err := usage.Organization(ctx, st, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if org.Decisions["2026-12"] != 4 || org.Decisions["2027-01"] != 1 {
		t.Fatalf("organization decisions = %v, want 4 in 2026-12 and 1 in 2027-01", org.Decisions)
	}
	unused, err := usage.Workspace(ctx, st, "acme", "never-used")
	if err != nil || unused.Decisions["2026-12"] != 0 || unused.Artifacts != 0 {
		t.Fatalf("an unused workspace = %+v err=%v, want zero", unused, err)
	}

	// The same log rebuilds the same counters, whenever it is replayed.
	again, err := usage.Workspace(ctx, rebuilt(t, log), "acme", "main")
	if err != nil || !reflect.DeepEqual(main, again) {
		t.Fatalf("replay differs:\n live   %+v\n replay %+v (err %v)", main, again, err)
	}
}

func TestUsageCountsEachLiveArtifactOnce(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	r := recorder{t, log}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	registered := func(workspace, id string) {
		r.at(now, "acme", workspace, modelingevents.StreamModeling, modelingevents.TypeArtifactRegistered,
			modelingevents.ArtifactRegistered{Registration: modelingdomain.ArtifactRegistration{ArtifactID: id}})
	}
	staged := func(id string, to modelingdomain.ArtifactStage) {
		r.at(now, "acme", "main", modelingevents.StreamModeling, modelingevents.TypeArtifactStageChanged,
			modelingevents.ArtifactStageChanged{ArtifactID: id, To: to})
	}
	registered("main", "external-1")
	registered("main", "external-1") // a duplicate registration is one artifact
	registered("west", "external-2")
	// A trained model is an artifact; a hand-authored one is not.
	r.at(now, "acme", "main", decisionevents.StreamModels, decisionevents.TypeModelDefined,
		decisionevents.ModelDefined{
			Name:     "trained",
			Lineage:  &decisionevents.ModelLineage{ArtifactID: "trained-1"},
			Training: &decisionevents.TrainingPublication{Attempt: 1},
		})
	r.at(now, "acme", "main", decisionevents.StreamModels, decisionevents.TypeModelDefined,
		decisionevents.ModelDefined{Name: "hand-authored"})
	staged("external-1", modelingdomain.ArtifactValidated) // a promotion is not a new artifact

	count := func(want int64, orgWant int64, when string) {
		t.Helper()
		st := rebuilt(t, log)
		main, err := usage.Workspace(ctx, st, "acme", "main")
		if err != nil {
			t.Fatal(err)
		}
		org, err := usage.Organization(ctx, st, "acme")
		if err != nil {
			t.Fatal(err)
		}
		if main.Artifacts != want || org.Artifacts != orgWant {
			t.Fatalf("%s: main=%d organization=%d, want %d and %d (ids %v)",
				when, main.Artifacts, org.Artifacts, want, orgWant, main.ArtifactIDs)
		}
	}
	count(2, 3, "after registration and training")

	staged("external-1", modelingdomain.ArtifactArchived)
	staged("external-1", modelingdomain.ArtifactArchived)
	count(1, 2, "after archiving one, twice")
}

func TestUsageKeepsEachRecordedExhaustionWithItsScope(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	r := recorder{t, log}
	now := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	r.at(now, "acme", "main", events.StreamTenancy, events.TypeQuotaExhausted, events.QuotaExhausted{
		OrgKey: "acme", Workspace: "main", Scope: domain.ScopeWorkspace,
		Quota: domain.QuotaDecisions, Period: "2026-12", Limit: 2, Used: 2,
	})
	r.at(now, "acme", "west", events.StreamTenancy, events.TypeQuotaExhausted, events.QuotaExhausted{
		OrgKey: "acme", Scope: domain.ScopeOrganization,
		Quota: domain.QuotaArtifacts, Period: "2026-12", Limit: 5, Used: 5,
	})
	st := rebuilt(t, log)
	main, err := usage.Workspace(ctx, st, "acme", "main")
	if err != nil {
		t.Fatal(err)
	}
	org, err := usage.Organization(ctx, st, "acme")
	if err != nil {
		t.Fatal(err)
	}
	want := usage.Refusal{Quota: domain.QuotaDecisions, Period: "2026-12", Limit: 2, Used: 2, At: "2026-12-09T09:00:00Z"}
	if len(main.Exhausted) != 1 || main.Exhausted[0] != want {
		t.Fatalf("workspace exhaustions = %+v, want [%+v]", main.Exhausted, want)
	}
	if len(org.Exhausted) != 1 || org.Exhausted[0].Quota != domain.QuotaArtifacts || org.Exhausted[0].Limit != 5 {
		t.Fatalf("organization exhaustions = %+v", org.Exhausted)
	}
	west, err := usage.Workspace(ctx, st, "acme", "west")
	if err != nil || len(west.Exhausted) != 0 {
		t.Fatalf("an organization's exhaustion was filed under the workspace that hit it: %+v err=%v", west.Exhausted, err)
	}
}

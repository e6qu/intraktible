// SPDX-License-Identifier: AGPL-3.0-or-later

package command_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	agentevents "github.com/e6qu/intraktible/agent-manager/events"
	"github.com/e6qu/intraktible/case-manager/cases"
	"github.com/e6qu/intraktible/case-manager/command"
	"github.com/e6qu/intraktible/case-manager/domain"
	"github.com/e6qu/intraktible/case-manager/events"
	contextevents "github.com/e6qu/intraktible/context-layer/events"
	decisionevents "github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/monitor"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/testutil"
)

// record appends another module's event to a workspace's log, as that module
// does when the record comes into existence.
func record(t *testing.T, log eventlog.Log, id identity.Identity, stream, typ string, payload any) {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(context.Background(), eventlog.Envelope{
		Org: id.Org, Workspace: id.Workspace, Actor: id.Actor, Stream: stream, Type: typ,
		Time: time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC), Payload: encoded,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestACaseIsNotClosedOnALinkToADecisionThatDoesNotExist(t *testing.T) {
	ctx := context.Background()
	log, st := testutil.NewLogStore(t)
	reviewer := identity.Identity{Org: "demo", Workspace: "main", Actor: "reviewer"}
	elsewhere := identity.Identity{Org: "demo", Workspace: "west", Actor: "reviewer"}
	handler := command.NewHandler(log)
	definition := governedType()
	definition.Evidence = []domain.EvidenceRequirement{{
		Key: "decision_record", Label: "Decision record", Kinds: []string{"decision"}, Required: true,
	}}
	if _, _, err := handler.PublishCaseType(ctx, reviewer, definition); err != nil {
		t.Fatal(err)
	}
	caseID, _, err := handler.RequestReview(ctx, reviewer, domain.RequestReview{
		CompanyName: "Acme", CaseType: "edd", Context: json.RawMessage(`{"country":"RO"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handler.SetStatus(ctx, reviewer, domain.SetStatus{
		CaseID: caseID, Status: "investigating", Role: "operator",
	}); err != nil {
		t.Fatal(err)
	}
	link := func(evidenceID, subject string) error {
		_, err := handler.LinkEvidence(ctx, reviewer, events.CaseEvidenceLinked{
			CaseID: caseID, EvidenceID: evidenceID, Requirement: "decision_record",
			Kind: "decision", SubjectType: "decision", SubjectID: subject, Label: "Decision record",
		})
		return err
	}
	closes := func() error {
		_, err := handler.RecordDisposition(ctx, reviewer, caseID, "clear", "verified", "checked", "operator", false)
		return err
	}

	if err := closes(); err == nil {
		t.Fatal("the case closed without its required decision evidence")
	}
	// A link to a decision nobody made is refused, and so the case stays open.
	if err := link("invented", "no-such-decision"); err == nil ||
		!strings.Contains(err.Error(), "names no decision") {
		t.Fatalf("linked a decision that does not exist: %v", err)
	}
	if err := closes(); err == nil {
		t.Fatal("the case closed on a link to a decision that does not exist")
	}
	// The decision exists, in another workspace of the same organization.
	record(t, log, elsewhere, decisionevents.StreamDecisions, decisionevents.TypeDecisionStarted,
		decisionevents.DecisionStarted{DecisionID: "decision-7", FlowID: "flow-1", Slug: "onboarding", Version: 1})
	if err := link("borrowed", "decision-7"); err == nil {
		t.Fatal("linked another workspace's decision")
	}
	if err := closes(); err == nil {
		t.Fatal("the case closed on another workspace's decision")
	}

	record(t, log, reviewer, decisionevents.StreamDecisions, decisionevents.TypeDecisionStarted,
		decisionevents.DecisionStarted{DecisionID: "decision-7", FlowID: "flow-1", Slug: "onboarding", Version: 1})
	if err := link("real", "decision-7"); err != nil {
		t.Fatal(err)
	}
	if err := closes(); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, cases.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	view, found, err := cases.Read(ctx, st, reviewer, caseID)
	if err != nil || !found || view.Disposition != "clear" || len(view.Evidence) != 1 ||
		view.Evidence[0].SubjectID != "decision-7" {
		t.Fatalf("closed case = %+v found=%v err=%v", view, found, err)
	}
}

func TestEvidenceOfEveryKindNamesARecordInTheWorkspace(t *testing.T) {
	ctx := context.Background()
	log, _ := testutil.NewLogStore(t)
	reviewer := identity.Identity{Org: "demo", Workspace: "main", Actor: "reviewer"}
	elsewhere := identity.Identity{Org: "other", Workspace: "main", Actor: "reviewer"}
	handler := command.NewHandler(log)
	open := func(as identity.Identity, company string) string {
		t.Helper()
		caseID, _, err := handler.RequestReview(ctx, as, domain.RequestReview{
			CompanyName: company, CaseType: "kyb", Priority: domain.PriorityNormal,
		})
		if err != nil {
			t.Fatal(err)
		}
		return caseID
	}
	caseID, otherCase, foreignCase := open(reviewer, "Acme"), open(reviewer, "Globex"), open(elsewhere, "Initech")

	for _, tenant := range []identity.Identity{reviewer, elsewhere} {
		suffix := "-" + tenant.Org
		record(t, log, tenant, decisionevents.StreamDecisions, decisionevents.TypeDecisionStarted,
			decisionevents.DecisionStarted{DecisionID: "decision" + suffix})
		record(t, log, tenant, contextevents.StreamContext, contextevents.TypeEntityRecorded,
			contextevents.EntityRecorded{EntityType: "company", EntityID: "acme" + suffix})
		record(t, log, tenant, agentevents.StreamAgents, agentevents.TypeAgentRunStarted,
			agentevents.AgentRunStarted{RunID: "queued" + suffix, Agent: "summarizer"})
		record(t, log, tenant, agentevents.StreamAgents, agentevents.TypeAgentRunRecorded,
			agentevents.AgentRunRecorded{RunID: "inline" + suffix, Agent: "summarizer"})
		record(t, log, tenant, contextevents.StreamContext, contextevents.TypeConnectorDefined,
			contextevents.ConnectorDefined{Name: "registry" + suffix, Type: "http"})
		record(t, log, tenant, contextevents.StreamContext, contextevents.TypeConnectorFetched,
			contextevents.ConnectorFetched{FetchID: "fetch" + suffix, Connector: "registry" + suffix})
		record(t, log, tenant, monitor.StreamMonitors, monitor.TypeDefined,
			monitor.Defined{MonitorID: "quiet" + suffix, FlowID: "flow-1"})
		record(t, log, tenant, monitor.StreamMonitors, monitor.TypeAlerted,
			monitor.Alerted{MonitorID: "fired" + suffix, FlowID: "flow-1"})
	}

	linked := 0
	link := func(kind, subjectType, subject string) error {
		linked++
		_, err := handler.LinkEvidence(ctx, reviewer, events.CaseEvidenceLinked{
			CaseID: caseID, EvidenceID: "evidence-" + strings.Repeat("i", linked),
			Kind: kind, SubjectType: subjectType, SubjectID: subject, Label: "Evidence",
		})
		return err
	}
	for _, real := range []struct{ kind, subject string }{
		{"decision", "decision-demo"},
		{"entity", "company/acme-demo"},
		{"agent_run", "queued-demo"},
		{"agent_run", "inline-demo"},
		{"connector", "registry-demo"},
		{"connector", "fetch-demo"},
		{"case", otherCase},
		{"alert", "fired-demo"},
	} {
		if err := link(real.kind, real.kind, real.subject); err != nil {
			t.Fatalf("%s %q: %v", real.kind, real.subject, err)
		}
	}
	for _, unreal := range []struct{ kind, subject, why string }{
		{"decision", "decision-other", "another organization's decision"},
		{"decision", "company/acme-demo", "an entity offered as a decision"},
		{"entity", "company/acme-other", "another organization's entity"},
		{"entity", "person/acme-demo", "an entity of another type"},
		{"entity", "acme-demo", "an entity without its type"},
		{"agent_run", "queued-other", "another organization's agent run"},
		{"agent_run", "summarizer", "an agent offered as a run"},
		{"connector", "registry-other", "another organization's connector"},
		{"connector", "fetch-other", "another organization's fetch"},
		{"case", foreignCase, "another organization's case"},
		{"case", caseID, "the case itself"},
		{"case", "no-such-case", "a case that does not exist"},
		{"alert", "quiet-demo", "a monitor that never alerted"},
		{"alert", "fired-other", "another organization's alert"},
	} {
		if err := link(unreal.kind, unreal.kind, unreal.subject); err == nil {
			t.Fatalf("linked %s as %s evidence", unreal.why, unreal.kind)
		}
	}
	// The record is found by the subject type and the requirement is met by
	// the kind, so the two cannot differ.
	if err := link("decision", "entity", "company/acme-demo"); err == nil ||
		!strings.Contains(err.Error(), "must equal its kind") {
		t.Fatalf("an entity was linked as decision evidence: %v", err)
	}
}

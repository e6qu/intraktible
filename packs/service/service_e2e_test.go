// SPDX-License-Identifier: AGPL-3.0-or-later

package service_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/e6qu/intraktible/decision-engine/authoring"
	enginecmd "github.com/e6qu/intraktible/decision-engine/command"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/packs/catalog"
	"github.com/e6qu/intraktible/packs/command"
	"github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/packs/projection"
	"github.com/e6qu/intraktible/packs/service"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
)

const flowSource = `{
	"format_version": "intraktible.authoring/v1", "kind": "flow", "slug": "score-a", "name": "Score A",
	"graph": {
		"nodes": [
			{"id": "in", "type": "input"},
			{"id": "score", "type": "scorecard", "config": {"output": "score", "factors": [{"when": "amount > 100", "weight": 10}]}},
			{"id": "out", "type": "output", "config": {"fields": ["score"]}}
		],
		"edges": [{"from": "in", "to": "score"}, {"from": "score", "to": "out"}]
	}
}`

func TestPacksOverHTTP(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	trust, err := domain.ParseTrustStore("acme=" + base64.StdEncoding.EncodeToString(public))
	if err != nil {
		t.Fatal(err)
	}
	firstParty, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	authoringHandler := authoring.NewHandler(log, st, enginecmd.NewHandler(log))
	svc := service.New(command.NewHandler(log, authoringHandler, trust, firstParty), firstParty, st)
	owner := identity.Identity{Org: "demo", Workspace: "main", Actor: "owner"}
	api := testutil.StartAPI(t, log, st, "test-key", owner, svc.Routes,
		projection.Projector{}, flows.Projector{}, authoring.Projector{})

	// The catalog lists what the binary ships, with each flow's node types.
	var listed struct {
		Packs []projection.CatalogEntry `json:"packs"`
	}
	api.Request(t, http.MethodGet, "/v1/pack-catalog", nil, http.StatusOK, &listed)
	var starter *projection.CatalogEntry
	for i := range listed.Packs {
		if listed.Packs[i].Name == "credit-policy-starter" {
			starter = &listed.Packs[i]
		}
	}
	if starter == nil || starter.Version != 1 || len(starter.Flows) != 1 || len(starter.Flows[0].NodeTypes) < 4 {
		t.Fatalf("catalog = %+v", listed.Packs)
	}
	var publishers struct {
		Publishers []domain.TrustedPublisher `json:"publishers"`
	}
	api.Request(t, http.MethodGet, "/v1/pack-publishers", nil, http.StatusOK, &publishers)
	if len(publishers.Publishers) != 1 || publishers.Publishers[0].Publisher != "acme" {
		t.Fatalf("publishers = %+v", publishers.Publishers)
	}

	// A first-party pack is registered by name; nothing else can be.
	api.Request(t, http.MethodPost, "/v1/packs/no-such-pack/register", nil, http.StatusBadRequest, nil)
	api.Request(t, http.MethodPost, "/v1/packs/credit-policy-starter/install", map[string]any{"version": 1}, http.StatusBadRequest, nil)
	api.Request(t, http.MethodPost, "/v1/packs/credit-policy-starter/register", nil, http.StatusOK, nil)
	api.Request(t, http.MethodPost, "/v1/packs/credit-policy-starter/register", nil, http.StatusOK, nil)

	// A published pack: an untrusted signature is 422 and registers nothing.
	manifest := domain.Manifest{
		FormatVersion: domain.FormatV1, Name: "scoring", Version: 1, Title: "Scoring", Description: "Scores an amount.",
		Artifacts: []domain.Artifact{{Kind: domain.ArtifactFlow, ID: "score-a", Content: json.RawMessage(flowSource)}},
	}
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := domain.Sign(manifest, "acme", stranger)
	if err != nil {
		t.Fatal(err)
	}
	api.Request(t, http.MethodPost, "/v1/packs", forged, http.StatusUnprocessableEntity, nil)
	api.Request(t, http.MethodGet, "/v1/packs/scoring", nil, http.StatusNotFound, nil)
	signed, err := domain.Sign(manifest, "acme", private)
	if err != nil {
		t.Fatal(err)
	}
	api.Request(t, http.MethodPost, "/v1/packs", signed, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/packs", map[string]any{"manifest": "nope"}, http.StatusBadRequest, nil)

	// The plan is read-only and says what an install would propose.
	var plan command.Plan
	api.Request(t, http.MethodGet, "/v1/packs/scoring/versions/1/plan", nil, http.StatusOK, &plan)
	if len(plan.Flows) != 1 || plan.Flows[0].Exists || len(plan.Flows[0].Proposed) == 0 {
		t.Fatalf("plan = %+v", plan)
	}
	api.Request(t, http.MethodGet, "/v1/packs/scoring/versions/9/plan", nil, http.StatusBadRequest, nil)
	api.Request(t, http.MethodGet, "/v1/packs/scoring/versions/x/plan", nil, http.StatusBadRequest, nil)

	var applied struct {
		Changes []struct {
			ChangeSetID string `json:"changeset_id"`
			FlowID      string `json:"flow_id"`
		} `json:"changes"`
	}
	api.Request(t, http.MethodPost, "/v1/packs/scoring/install", map[string]any{"version": 1}, http.StatusOK, &applied)
	if len(applied.Changes) != 1 || applied.Changes[0].ChangeSetID == "" {
		t.Fatalf("applied = %+v", applied)
	}
	api.Request(t, http.MethodPost, "/v1/packs/scoring/install", map[string]any{"version": 1}, http.StatusBadRequest, nil)

	// The pack reports where its proposal stands, as authoring has it.
	read := func() projection.PackStatus {
		t.Helper()
		var status projection.PackStatus
		api.Request(t, http.MethodGet, "/v1/packs/scoring", nil, http.StatusOK, &status)
		return status
	}
	status := read()
	if status.Installed != 1 || len(status.Versions) != 1 || status.Versions[0].Origin != domain.OriginPublished ||
		status.Versions[0].Publisher != "acme" || len(status.Versions[0].Digest) != 64 ||
		len(status.Changes) != 1 || status.Changes[0].ChangeSetState != authoring.ChangeSetInReview || status.Changes[0].PublishedVersion != 0 {
		t.Fatalf("status after install = %+v", status)
	}
	checker := identity.Identity{Org: owner.Org, Workspace: owner.Workspace, Actor: "checker"}
	changeSetID := applied.Changes[0].ChangeSetID
	if _, err := authoringHandler.ReviewChangeSet(t.Context(), checker, changeSetID, authoring.ReviewInput{Decision: authoring.ReviewApprove, Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := authoringHandler.PublishChangeSet(t.Context(), checker, changeSetID); err != nil {
		t.Fatal(err)
	}
	if status = read(); status.Changes[0].ChangeSetState != authoring.ChangeSetPublished || status.Changes[0].PublishedVersion != 1 {
		t.Fatalf("status after publication = %+v", status.Changes)
	}

	var all struct {
		Packs []projection.PackStatus `json:"packs"`
	}
	api.Request(t, http.MethodGet, "/v1/packs", nil, http.StatusOK, &all)
	if len(all.Packs) != 2 || all.Packs[0].Name != "credit-policy-starter" || all.Packs[0].Installed != 0 || all.Packs[1].Name != "scoring" {
		t.Fatalf("list = %+v", all.Packs)
	}

	api.Request(t, http.MethodPost, "/v1/packs/scoring/retire", map[string]any{"reason": ""}, http.StatusBadRequest, nil)
	api.Request(t, http.MethodPost, "/v1/packs/scoring/retire", map[string]any{"reason": "done"}, http.StatusAccepted, nil)
	if status = read(); status.Installed != 0 || len(status.Changes) != 0 || len(status.History) != 2 || status.History[1].Reason != "done" {
		t.Fatalf("status after retiring = %+v", status)
	}
}

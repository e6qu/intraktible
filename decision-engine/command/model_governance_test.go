// SPDX-License-Identifier: AGPL-3.0-or-later

package command_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/decision-engine/command"
	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/models"
	modelingdomain "github.com/e6qu/intraktible/modeling/domain"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

var modelSpec = json.RawMessage(`{"kind":"logistic","intercept":0,"coefficients":{"x":1}}`)

func idFor(actor string) identity.Identity {
	return identity.Identity{Org: "o", Workspace: "w", Actor: actor}
}

// foldModels rebuilds the model registry read model from the log, so a test can
// assert the governance state the projector materializes.
func foldModels(t *testing.T, log eventlog.Log, st store.Store) {
	t.Helper()
	evs, err := log.Read(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	p := models.Projector{}
	for _, e := range evs {
		if err := p.Apply(context.Background(), e, st); err != nil {
			t.Fatal(err)
		}
	}
}

func readModel(t *testing.T, st store.Store, name string) models.ModelView {
	t.Helper()
	mv, ok, err := models.Read(context.Background(), st, idFor("any"), name)
	if err != nil || !ok {
		t.Fatalf("read model %q: ok=%v err=%v", name, ok, err)
	}
	return mv
}

// defineFromArtifact defines the model as the modeling registry does once it has
// fetched and checked a registered artifact's bytes.
func defineFromArtifact(
	t *testing.T, h *command.Handler, owner identity.Identity, name, artifactID string,
) {
	t.Helper()
	if _, err := h.DefineModelFromArtifact(background(), owner, name, modelSpec, events.ArtifactSource{
		ArtifactID: artifactID, ArtifactHash: strings.Repeat("a", 64), Publisher: "model-ci",
		StorageRef: "https://models.example.test/" + artifactID,
		CheckedAt:  time.Date(2026, 7, 31, 8, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
}

func background() context.Context { return context.Background() }

// promote records the artifact registry's stage changes up to production.
func promote(t *testing.T, log eventlog.Log, actor, artifactID string, to modelingdomain.ArtifactStage) {
	t.Helper()
	switch to {
	case modelingdomain.ArtifactValidated:
		appendArtifactStage(t, log, actor, artifactID,
			modelingdomain.ArtifactRegistered, modelingdomain.ArtifactValidated)
	case modelingdomain.ArtifactProduction:
		appendArtifactStage(t, log, actor, artifactID,
			modelingdomain.ArtifactValidated, modelingdomain.ArtifactProduction)
	default:
		t.Fatalf("unsupported promotion to %q", to)
	}
}

// passed is a passing validation of the model version the artifact defines.
func passed(artifactID string) events.ModelValidationRecorded {
	return events.ModelValidationRecorded{
		Dataset: "holdout-2026q2", Metrics: map[string]float64{"auc": 0.82},
		Notes: "Meets the documented AUC threshold", Passed: true, ArtifactID: artifactID,
	}
}

func TestAHandAuthoredModelServesTheSandboxOnly(t *testing.T) {
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	ava, marcus := idFor("ava"), idFor("marcus")

	// Neither door that takes a model from the caller's own hands leads to an
	// approval: not the posted spec, and not the fit of a posted dataset.
	if _, err := h.DefineModel(background(), ava, "authored", modelSpec); err != nil {
		t.Fatal(err)
	}
	rows := []models.Row{
		{Features: map[string]float64{"x": 0}, Label: 0}, {Features: map[string]float64{"x": 1}, Label: 1},
		{Features: map[string]float64{"x": 0.1}, Label: 0}, {Features: map[string]float64{"x": 0.9}, Label: 1},
	}
	if _, _, err := h.TrainModel(background(), ava, "fitted", rows, models.TrainOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"authored", "fitted"} {
		// Validation is evidence about a sandbox model too; it does not open the gate.
		if _, err := h.RecordModelValidation(background(), marcus, name, passed("")); err != nil {
			t.Fatal(err)
		}
		_, _, err := h.RequestModelApproval(background(), ava, name)
		if !errors.Is(err, command.ErrModelWithoutLineage) {
			t.Fatalf("approval request for %q = %v", name, err)
		}
		if !strings.Contains(err.Error(), "signed artifact") {
			t.Fatalf("the refusal names no way forward: %v", err)
		}
	}
	st := store.NewMemory()
	foldModels(t, log, st)
	for _, name := range []string{"authored", "fitted"} {
		if approved, err := (models.Provider{Store: st}).ApprovedForServing(background(), ava, name); err != nil || approved {
			t.Fatalf("%q servable outside the sandbox: %v, %v", name, approved, err)
		}
	}
}

// appendModelEvent plants a models-stream fact as a deployment that ran before
// lineage was required would hold it.
func appendModelEvent(t *testing.T, log eventlog.Log, actor, typ string, payload any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(background(), eventlog.Envelope{
		Org: "o", Workspace: "w", Actor: actor, Stream: events.StreamModels, Type: typ,
		Time: time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC), Payload: raw,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAModelApprovedBeforeLineageWasRequiredServesUntilItIsRedefined(t *testing.T) {
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	ava, marcus := idFor("ava"), idFor("marcus")

	// "served" was approved under the old rule. "waiting" had a request open.
	if _, err := h.DefineModel(background(), ava, "served", modelSpec); err != nil {
		t.Fatal(err)
	}
	appendModelEvent(t, log, "ava", events.TypeModelApprovalRequested,
		events.ModelApprovalRequested{RequestID: "old-1", Name: "served", Version: 1})
	appendModelEvent(t, log, "marcus", events.TypeModelApprovalApproved,
		events.ModelApprovalApproved{RequestID: "old-1", Name: "served", Version: 1})
	if _, err := h.DefineModel(background(), ava, "waiting", modelSpec); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordModelValidation(background(), marcus, "waiting", passed("")); err != nil {
		t.Fatal(err)
	}
	appendModelEvent(t, log, "ava", events.TypeModelApprovalRequested,
		events.ModelApprovalRequested{RequestID: "old-2", Name: "waiting", Version: 1})

	servable := func(name string) bool {
		t.Helper()
		st := store.NewMemory()
		foldModels(t, log, st)
		approved, err := (models.Provider{Store: st}).ApprovedForServing(background(), ava, name)
		if err != nil {
			t.Fatal(err)
		}
		return approved
	}
	if !servable("served") {
		t.Fatal("a model approved before the rule stopped serving")
	}
	// The open request is not approved now, and can still be closed.
	if _, err := h.ApproveModelApproval(background(), marcus, "waiting", "old-2", ""); !errors.Is(err, command.ErrModelWithoutLineage) {
		t.Fatalf("approval of a request raised before the rule = %v", err)
	}
	if _, err := h.RejectModelApproval(background(), marcus, "waiting", "old-2", "needs lineage"); err != nil {
		t.Fatal(err)
	}

	// Redefining by hand is where the rule bites: the new version is unapproved
	// and has no way to an approval.
	if _, err := h.DefineModel(background(), ava, "served", modelSpec); err != nil {
		t.Fatal(err)
	}
	if servable("served") {
		t.Fatal("a hand-redefined version serves outside the sandbox")
	}
	if _, _, err := h.RequestModelApproval(background(), ava, "served"); !errors.Is(err, command.ErrModelWithoutLineage) {
		t.Fatalf("approval request after a hand redefinition = %v", err)
	}

	// Re-registering it from a signed artifact is the way back.
	defineFromArtifact(t, h, ava, "served", "served-v3")
	promote(t, log, "marcus", "served-v3", modelingdomain.ArtifactValidated)
	if _, err := h.RecordModelValidation(background(), marcus, "served", passed("served-v3")); err != nil {
		t.Fatal(err)
	}
	promote(t, log, "marcus", "served-v3", modelingdomain.ArtifactProduction)
	requestID, _, err := h.RequestModelApproval(background(), ava, "served")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveModelApproval(background(), marcus, "served", requestID, ""); err != nil {
		t.Fatal(err)
	}
	if !servable("served") {
		t.Fatal("the re-registered version does not serve")
	}
}

func TestAnArtifactDefinesOneModelVersion(t *testing.T) {
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	defineFromArtifact(t, h, idFor("ava"), "m", "artifact-1")
	_, err := h.DefineModelFromArtifact(background(), idFor("ava"), "m", modelSpec, events.ArtifactSource{
		ArtifactID: "artifact-1", ArtifactHash: strings.Repeat("a", 64), Publisher: "model-ci",
		StorageRef: "https://models.example.test/artifact-1",
		CheckedAt:  time.Date(2026, 7, 31, 8, 0, 0, 0, time.UTC),
	})
	if !errors.Is(err, eventlog.ErrConflict) {
		t.Fatalf("a second definition from the same artifact = %v", err)
	}
	if _, err := h.DefineModelFromArtifact(
		background(), idFor("ava"), "m", modelSpec, events.ArtifactSource{ArtifactID: "artifact-2"},
	); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("a source with no checked bytes = %v", err)
	}
}

func TestModelFourEyesApproval(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	ava, marcus := idFor("ava"), idFor("marcus")

	defineFromArtifact(t, h, ava, "m", "m-v1")
	promote(t, log, "marcus", "m-v1", modelingdomain.ArtifactValidated)
	reqID, _, err := h.RequestModelApproval(ctx, ava, "m")
	if err != nil {
		t.Fatal(err)
	}

	// A second request while one is pending is refused.
	if _, _, err := h.RequestModelApproval(ctx, ava, "m"); err == nil {
		t.Fatal("expected a second approval request to be refused")
	}
	// The requester (also the author) cannot approve their own model — four-eyes.
	if _, err := h.ApproveModelApproval(ctx, ava, "m", reqID, ""); err == nil {
		t.Fatal("expected four-eyes to block self-approval")
	}
	// A different actor still cannot approve until they have recorded a substantive
	// current-version validation, and the model author cannot provide that evidence.
	if _, err := h.ApproveModelApproval(ctx, marcus, "m", reqID, ""); err == nil || !strings.Contains(err.Error(), "requires independent validation") {
		t.Fatalf("expected missing validation to block approval, got %v", err)
	}
	if _, err := h.RecordModelValidation(ctx, ava, "m", events.ModelValidationRecorded{
		Dataset: "holdout-2026q2", Metrics: map[string]float64{"auc": 0.77}, Notes: "Author backtest", Passed: true,
		ArtifactID: "m-v1",
	}); err == nil || !strings.Contains(err.Error(), "cannot validate") {
		t.Fatalf("expected self-validation to be refused, got %v", err)
	}
	if _, err := h.RecordModelValidation(ctx, marcus, "m", events.ModelValidationRecorded{
		Dataset: "holdout-2026q2", Metrics: map[string]float64{"auc": 0.61}, Notes: "Below acceptance threshold", Passed: false,
		ArtifactID: "m-v1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveModelApproval(ctx, marcus, "m", reqID, ""); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("expected failed validation to block approval, got %v", err)
	}
	if _, err := h.RecordModelValidation(ctx, marcus, "m", passed("m-v1")); err != nil {
		t.Fatal(err)
	}
	// Passing validation is not enough while the artifact is short of production.
	if _, err := h.ApproveModelApproval(ctx, marcus, "m", reqID, ""); err == nil || !strings.Contains(err.Error(), "must be production") {
		t.Fatalf("expected the artifact stage to block approval, got %v", err)
	}
	promote(t, log, "marcus", "m-v1", modelingdomain.ArtifactProduction)
	// The independent validator/checker now approves.
	if _, err := h.ApproveModelApproval(ctx, marcus, "m", reqID, ""); err != nil {
		t.Fatal(err)
	}

	st := store.NewMemory()
	foldModels(t, log, st)
	mv := readModel(t, st, "m")
	if !mv.Approved() || mv.Version != 1 || mv.ApprovedVersion != 1 || mv.ApprovedBy != "marcus" {
		t.Fatalf("model view after approval = %+v", mv)
	}
	if mv.Source == nil || mv.Source.ArtifactID != "m-v1" || mv.Source.Publisher != "model-ci" {
		t.Fatalf("model view names no source artifact: %+v", mv.Source)
	}

	// The provider's serving gate agrees.
	approved, err := (models.Provider{Store: st}).ApprovedForServing(ctx, ava, "m")
	if err != nil || !approved {
		t.Fatalf("ApprovedForServing = %v, %v", approved, err)
	}
}

func TestModelRedefineInvalidatesApproval(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	ava, marcus := idFor("ava"), idFor("marcus")

	defineFromArtifact(t, h, ava, "m", "m-v1")
	promote(t, log, "marcus", "m-v1", modelingdomain.ArtifactValidated)
	reqID, _, _ := h.RequestModelApproval(ctx, ava, "m")
	if _, err := h.RecordModelValidation(ctx, marcus, "m", passed("m-v1")); err != nil {
		t.Fatal(err)
	}
	promote(t, log, "marcus", "m-v1", modelingdomain.ArtifactProduction)
	if _, err := h.ApproveModelApproval(ctx, marcus, "m", reqID, ""); err != nil {
		t.Fatal(err)
	}

	// Redefining the model is a new version; the old approval no longer applies.
	defineFromArtifact(t, h, ava, "m", "m-v2")
	st := store.NewMemory()
	foldModels(t, log, st)
	mv := readModel(t, st, "m")
	if mv.Version != 2 || mv.ApprovedVersion != 1 || mv.Approved() {
		t.Fatalf("redefine should invalidate approval: %+v", mv)
	}
	approved, _ := (models.Provider{Store: st}).ApprovedForServing(ctx, ava, "m")
	if approved {
		t.Fatal("a redefined (unapproved) version must not be servable")
	}
}

func TestModelApprovalAuthorCannotApprove(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	ava, priya := idFor("ava"), idFor("priya")

	defineFromArtifact(t, h, ava, "m", "m-v1")
	// priya requests approval of ava's model; ava (the author) still cannot approve.
	reqID, _, err := h.RequestModelApproval(ctx, priya, "m")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.ApproveModelApproval(ctx, ava, "m", reqID, "")
	if err == nil || !strings.Contains(err.Error(), "authored") {
		t.Fatalf("expected the author to be blocked from approving, got %v", err)
	}
}

func TestModelReject(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	ava, marcus := idFor("ava"), idFor("marcus")

	defineFromArtifact(t, h, ava, "m", "m-v1")
	reqID, _, _ := h.RequestModelApproval(ctx, ava, "m")
	if _, err := h.RejectModelApproval(ctx, marcus, "m", reqID, "insufficient validation"); err != nil {
		t.Fatal(err)
	}
	st := store.NewMemory()
	foldModels(t, log, st)
	mv := readModel(t, st, "m")
	if mv.Approved() || mv.Pending != nil {
		t.Fatalf("after reject: approved=%v pending=%+v", mv.Approved(), mv.Pending)
	}
	// A fresh request can be raised after a rejection.
	if _, _, err := h.RequestModelApproval(ctx, ava, "m"); err != nil {
		t.Fatalf("should be able to re-request after reject: %v", err)
	}
}

func TestRecordModelValidation(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	h := command.NewHandler(log)
	ava, marcus := idFor("ava"), idFor("marcus")

	if _, err := h.DefineModel(ctx, ava, "m", modelSpec); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordModelValidation(ctx, marcus, "m", events.ModelValidationRecorded{
		Dataset: "backtest", Metrics: map[string]float64{"auc": 0.8}, Notes: "Independent holdout review", Passed: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordModelValidation(ctx, ava, "missing", events.ModelValidationRecorded{}); err == nil {
		t.Fatal("validation on an unknown model should fail")
	}
	st := store.NewMemory()
	foldModels(t, log, st)
	mv := readModel(t, st, "m")
	if len(mv.Validations) != 1 || mv.Validations[0].Metrics["auc"] != 0.8 ||
		mv.Validations[0].Version != 1 || mv.Validations[0].Validator != "marcus" ||
		mv.Validations[0].RecordedBy != "marcus" {
		t.Fatalf("validations = %+v", mv.Validations)
	}
	if _, err := h.RecordModelValidation(ctx, marcus, "m", events.ModelValidationRecorded{
		Metrics: map[string]float64{"auc": 0.8}, Notes: "missing dataset", Passed: true,
	}); err == nil || !strings.Contains(err.Error(), "dataset is required") {
		t.Fatalf("expected empty dataset to fail, got %v", err)
	}
	if _, err := h.RecordModelValidation(ctx, marcus, "m", events.ModelValidationRecorded{
		Dataset: "backtest", Notes: "missing metrics", Passed: true,
	}); err == nil || !strings.Contains(err.Error(), "at least one named metric") {
		t.Fatalf("expected empty metrics to fail, got %v", err)
	}
	if _, err := h.RecordModelValidation(ctx, marcus, "m", events.ModelValidationRecorded{
		Dataset: "backtest", Metrics: map[string]float64{"auc": 0.8}, Passed: true,
	}); err == nil || !strings.Contains(err.Error(), "notes are required") {
		t.Fatalf("expected empty notes to fail, got %v", err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package decisionengine_test

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/e6qu/intraktible/decision-engine/command"
	"github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/internal/flowtest"
	"github.com/e6qu/intraktible/decision-engine/models"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
)

// TestDecideRecordsPredictEffect exercises the full registry → yielded effect →
// evaluate → inject → evidence path: a logistic model is registered, the shell
// scores the reached input, branches on the prediction, and records it for replay.
func TestDecideRecordsPredictEffect(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "caller"}
	st := store.NewMemory()
	publishFlow(t, ctx, log, st, id, "score", "Score", flowtest.PredictGraph())

	// Register a logistic model and materialize the registry read model.
	if _, err := command.NewHandler(log).DefineModel(ctx, id, "risk",
		json.RawMessage(`{"kind":"logistic","intercept":-3,"coefficients":{"fico":0.005}}`)); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, models.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}

	dh := command.NewDecideHandler(log, st, command.WithModels(models.Provider{Store: st}))

	// fico=700: z = -3 + 0.005*700 = 0.5; sigmoid(0.5) ≈ 0.62 >= 0.5 -> high.
	res, err := dh.Decide(ctx, id, "score", "sandbox", map[string]any{"fico": 700}, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.StatusCompleted || res.Output["tier"] != "high" {
		t.Fatalf("want high, got %+v (%s)", res.Output, res.Error)
	}

	// fico=400: z = -3 + 2 = -1; sigmoid(-1) ≈ 0.27 < 0.5 -> low.
	low, err := dh.Decide(ctx, id, "score", "sandbox", map[string]any{"fico": 400}, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if low.Status != domain.StatusCompleted || low.Output["tier"] != "low" {
		t.Fatalf("want low, got %+v (%s)", low.Output, low.Error)
	}

	// The prediction is recorded as successful effect evidence, while
	// DecisionStarted remains the caller's unmodified input.
	recorded := recordedPredictions(t, ctx, log)
	if len(recorded) != 2 {
		t.Fatalf("recorded %d predictions, want one for each decision", len(recorded))
	}
	for _, prediction := range recorded {
		if _, ok := prediction["probability"]; !ok {
			t.Fatalf("probability not recorded: %v", prediction)
		}
	}
}

// recordedPredictions are the outputs of the Predict effects in the log, in order.
func recordedPredictions(t *testing.T, ctx context.Context, log eventlog.Log) []map[string]any {
	t.Helper()
	evs, err := log.Read(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var recorded []map[string]any
	for _, e := range evs {
		if e.Type != events.TypeEffectSucceeded {
			continue
		}
		var p events.DecisionEffectSucceeded
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.Kind != string(domain.EffectPredict) || p.NodeID != "p" {
			continue
		}
		var prediction map[string]any
		if err := json.Unmarshal(p.Output, &prediction); err != nil {
			t.Fatal(err)
		}
		recorded = append(recorded, prediction)
	}
	return recorded
}

// A model with a points scale and a reference is served as a score a flow can branch
// on, and the decision records why: what each input moved the applicant by, against
// the reference, adding up to the log-odds of the probability it was decided on.
func TestADecisionBranchesOnPointsAndRecordsWhy(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "caller"}
	st := store.NewMemory()
	publishFlow(t, ctx, log, st, id, "score", "Score", flowtest.ScoredGraph())
	// Default risk rises with utilization. Even odds score 600, and each doubling of
	// the odds against default adds 20.
	if _, err := command.NewHandler(log).DefineModel(ctx, id, "risk", json.RawMessage(`{
		"kind":"logistic","intercept":0,"coefficients":{"utilization":4,"tenure":-0.1},
		"reference":{"utilization":0.5,"tenure":5},
		"scaling":{"base_points":600,"base_odds":1,"pdo":20}}`)); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, models.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	dh := command.NewDecideHandler(log, st, command.WithModels(models.Provider{Store: st}))

	safe, err := dh.Decide(ctx, id, "score", "sandbox",
		map[string]any{"utilization": 0.1, "tenure": 5}, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	risky, err := dh.Decide(ctx, id, "score", "sandbox",
		map[string]any{"utilization": 0.9, "tenure": 5}, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if safe.Output["tier"] != "high" || risky.Output["tier"] != "low" {
		t.Fatalf("tiers: safe %v, risky %v", safe.Output["tier"], risky.Output["tier"])
	}

	recorded := recordedPredictions(t, ctx, log)
	if len(recorded) != 2 {
		t.Fatalf("recorded %d predictions, want 2", len(recorded))
	}
	prediction := recorded[1] // the risky applicant
	contributions, ok := prediction["contributions"].(map[string]any)
	if !ok {
		t.Fatalf("no contributions recorded: %v", prediction)
	}
	// 0.4 above the reference utilization, at a weight of 4; tenure at its reference.
	if got := contributions["utilization"].(float64); math.Abs(got-1.6) > 1e-9 {
		t.Fatalf("utilization contributes %v, want 1.6", got)
	}
	if contributions["tenure"].(float64) != 0 {
		t.Fatalf("tenure is at its reference and contributes %v", contributions["tenure"])
	}
	probability := prediction["probability"].(float64)
	total := prediction["baseline"].(float64) + 1.6
	if want := math.Log(probability / (1 - probability)); math.Abs(total-want) > 1e-9 {
		t.Fatalf("baseline and contributions add up to %v, the probability's log-odds is %v", total, want)
	}
	// The log-odds of default is 4*0.9 - 0.1*5 = 3.1, so the odds against it are
	// exp(-3.1) to 1: 600 - 20*3.1/ln 2 points.
	if got, want := prediction["points"].(float64), 600-20*3.1/math.Ln2; math.Abs(got-want) > 1e-9 {
		t.Fatalf("points = %v, want %v", got, want)
	}
}

func TestDecidePredictNodeWithoutProviderFailsLoudly(t *testing.T) {
	decideFailsWithoutProvider(t, "score", flowtest.PredictGraph())
}

// TestModelMonitorThresholdPersists proves SetModelMonitor flows through the event
// stream + DriftProjector onto the model's drift report.
func TestModelMonitorThresholdPersists(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "caller"}
	st := store.NewMemory()

	cmd := command.NewHandler(log)
	if _, err := cmd.DefineModel(ctx, id, "risk", json.RawMessage(`{"kind":"logistic","coefficients":{"x":1}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.SetModelMonitor(ctx, id, "risk", 0.3); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, models.DriftProjector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	rep, err := models.Drift(ctx, st, id, "risk", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Threshold != 0.3 {
		t.Fatalf("threshold = %v, want 0.3", rep.Threshold)
	}
}

func TestModelMonitoringCommandsRejectUnknownModelAndUnrecordedActual(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "caller"}
	cmd := command.NewHandler(log)

	if _, err := cmd.SetModelMonitor(ctx, id, "missing", 0.2); err == nil {
		t.Fatal("monitoring an unknown model should fail")
	}
	if _, err := cmd.CaptureModelBaseline(ctx, id, "missing"); err == nil {
		t.Fatal("capturing a baseline for an unknown model should fail")
	}
	if _, err := cmd.RecordModelOutcome(ctx, id, "missing", 1, "d1", ""); err == nil {
		t.Fatal("recording an outcome for an unknown model should fail")
	}

	if _, err := cmd.DefineModel(ctx, id, "risk",
		json.RawMessage(`{"kind":"logistic","coefficients":{"x":1}}`)); err != nil {
		t.Fatal(err)
	}
	// Ground truth without an immutable in-platform prediction is not performance
	// evidence; accepting it would let a caller author the model's probability.
	if _, err := cmd.RecordModelOutcome(ctx, id, "risk", 1, "d1", ""); err == nil {
		t.Fatal("recording an outcome without a decision prediction should fail")
	}
}

// TestModelDriftMonitoring proves predictions accumulate into a per-model
// probability histogram, a baseline can be captured, and a post-baseline shift in
// the predicted distribution is detected as PSI > 0.
func TestModelDriftMonitoring(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "caller"}
	st := store.NewMemory()
	publishFlow(t, ctx, log, st, id, "score", "Score", flowtest.PredictGraph())

	cmd := command.NewHandler(log)
	if _, err := cmd.DefineModel(ctx, id, "risk",
		json.RawMessage(`{"kind":"logistic","intercept":-3,"coefficients":{"fico":0.005}}`)); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, models.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	dh := command.NewDecideHandler(log, st, command.WithModels(models.Provider{Store: st}))

	// Three decisions at fico=700 (probability ≈ 0.62), then capture the baseline,
	// then two at fico=400 (probability ≈ 0.27) — a real shift in the distribution.
	for i := 0; i < 3; i++ {
		if _, err := dh.Decide(ctx, id, "score", "sandbox", map[string]any{"fico": 700}, command.EntityRef{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cmd.CaptureModelBaseline(ctx, id, "risk"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := dh.Decide(ctx, id, "score", "sandbox", map[string]any{"fico": 400}, command.EntityRef{}); err != nil {
			t.Fatal(err)
		}
	}

	// Fold the predict-node outputs + the baseline into the drift stats.
	if err := projection.New(log, st, models.DriftProjector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	rep, err := models.Drift(ctx, st, id, "risk", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Count != 5 {
		t.Fatalf("drift count = %d, want 5", rep.Count)
	}
	if !rep.HasBaseline || rep.PSI == nil {
		t.Fatalf("expected a baseline + PSI, got %+v", rep)
	}
	if *rep.PSI <= 0 {
		t.Fatalf("expected PSI > 0 after a distribution shift, got %v", *rep.PSI)
	}
}

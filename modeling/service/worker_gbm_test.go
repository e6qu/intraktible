// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	decisionmodels "github.com/e6qu/intraktible/decision-engine/models"
	"github.com/e6qu/intraktible/modeling/domain"
	modelprojection "github.com/e6qu/intraktible/modeling/projection"
)

// bandRows are bad only in the middle of utilization's range, which a weight on
// utilization cannot express. Half train, a quarter validate, a quarter test.
func bandRows(partitions []string) []domain.DatasetRow {
	rows := make([]domain.DatasetRow, 0, 400)
	for i := 0; i < 400; i++ {
		utilization := float64(i%100) / 100
		rows = append(rows, benchRow(
			fmt.Sprintf("applicant-%03d", i), partitions[(i/100)%len(partitions)],
			utilization >= 0.3 && utilization < 0.7,
			map[string]float64{"utilization": utilization, "tenure": float64((i*37)%50) / 10},
		))
	}
	return rows
}

func reports(t *testing.T, artifact modelprojection.ArtifactView) (decisionmodels.TrainReport, domain.BinaryEvaluation) {
	t.Helper()
	var training decisionmodels.TrainReport
	if err := json.Unmarshal(artifact.Publication.TrainingReport, &training); err != nil {
		t.Fatal(err)
	}
	var evaluation domain.BinaryEvaluation
	if err := json.Unmarshal(artifact.Publication.EvaluationReport, &evaluation); err != nil {
		t.Fatal(err)
	}
	return training, evaluation
}

func TestTheBoostedRuntimeTrainsThroughTheGovernedJob(t *testing.T) {
	t.Parallel()
	bench := newTrainingBench(t, []string{"utilization", "tenure"},
		bandRows([]string{"train", "train", "validation", "test"}))
	boosted := func(idempotency string) modelprojection.ArtifactView {
		return bench.train(domain.TrainingRequest{
			ModelName: "utilization-risk", Runtime: domain.RuntimeGBMV1,
			CodeRevision: "git:abc123", Seed: 17,
			Parameters:     domain.TrainingParameters{Trees: 60, Depth: 3, MinLeaf: 5},
			IdempotencyKey: idempotency,
		})
	}
	first := boosted("boosted-attempt-one")
	second := boosted("boosted-attempt-two")
	if first.Lineage.ArtifactHash != second.Lineage.ArtifactHash {
		t.Fatalf("two boosted fits of one snapshot differ: %s != %s",
			first.Lineage.ArtifactHash, second.Lineage.ArtifactHash)
	}
	if first.Lineage.Runtime != string(domain.RuntimeGBMV1) || first.Runtime != string(domain.RuntimeGBMV1) {
		t.Fatalf("the artifact does not name its runtime: lineage %q, artifact %q",
			first.Lineage.Runtime, first.Runtime)
	}
	if !first.Explanation.LocalSupported || !strings.Contains(first.Explanation.Method, "decision-path") {
		t.Fatalf("explanation contract = %+v", first.Explanation)
	}
	training, evaluation := reports(t, first)
	if training.Trees == 0 || training.ValidationRows != 100 || training.Importance[0].Feature != "utilization" {
		t.Fatalf("training report = %+v", training)
	}
	// The validation rows chose where boosting stopped, so they are not evidence of
	// how the model does on rows it has not read: only the test partition is scored.
	if evaluation.Rows != 100 || !evaluation.PassedLeakageChecks {
		t.Fatalf("evaluated %d rows, want the 100 test rows; leakage %v", evaluation.Rows, evaluation.LeakageFindings)
	}
	if evaluation.AUC < 0.97 {
		t.Fatalf("boosted held-out AUC = %v, want at least 0.97", evaluation.AUC)
	}

	// The same snapshot defeats the logistic runtime, which reads no validation rows
	// and so is scored on both held-out partitions.
	linear := bench.train(domain.TrainingRequest{
		ModelName: "utilization-risk-linear", Runtime: domain.RuntimeLogisticV1,
		CodeRevision: "git:abc123", Seed: 17, IdempotencyKey: "linear-attempt-one",
	})
	_, linearEvaluation := reports(t, linear)
	if linearEvaluation.Rows != 200 {
		t.Fatalf("logistic evaluated %d rows, want the 200 it did not fit", linearEvaluation.Rows)
	}
	if linearEvaluation.AUC > 0.7 {
		t.Fatalf("the dataset is meant to defeat a linear fit, but it scored AUC %v", linearEvaluation.AUC)
	}

	// What the job registered is a model the decision engine serves.
	model, found, err := decisionmodels.Read(bench.ctx, bench.st, bench.id, "utilization-risk")
	if err != nil || !found || model.Lineage == nil || model.Lineage.Runtime != string(domain.RuntimeGBMV1) {
		t.Fatalf("model=%+v found=%v err=%v", model, found, err)
	}
	spec, err := decisionmodels.ParseSpec(model.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Kind != decisionmodels.KindGBM || len(spec.Trees) != training.Trees {
		t.Fatalf("registered a %s model with %d trees, report says %d", spec.Kind, len(spec.Trees), training.Trees)
	}
	inside, err := decisionmodels.Evaluate(spec, map[string]any{"utilization": 0.5, "tenure": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	outside, err := decisionmodels.Evaluate(spec, map[string]any{"utilization": 0.9, "tenure": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	if *inside.Probability < 0.9 || *outside.Probability > 0.1 {
		t.Fatalf("served probabilities: inside the band %v, outside %v", *inside.Probability, *outside.Probability)
	}
}

// A boosted fit reads the train and validation partitions. With no test partition
// there is nothing left to say how the model does, and the job says so instead of
// publishing an artifact scored on rows that tuned it.
func TestABoostedFitWithNoRowsLeftToEvaluateFails(t *testing.T) {
	t.Parallel()
	bench := newTrainingBench(t, []string{"utilization", "tenure"},
		bandRows([]string{"train", "validation"}))
	jobID, artifactID, err := bench.submit(domain.TrainingRequest{
		ModelName: "utilization-risk", Runtime: domain.RuntimeGBMV1,
		CodeRevision: "git:abc123", IdempotencyKey: "boosted-no-test",
		Parameters: domain.TrainingParameters{MinLeaf: 5},
	})
	if err != nil {
		t.Fatal(err)
	}
	job, found, err := modelprojection.ReadJob(bench.ctx, bench.st, bench.id, jobID)
	if err != nil || !found {
		t.Fatalf("job found=%v err=%v", found, err)
	}
	if job.State != "failed" || !strings.Contains(job.Error, "leaves no labelled rows to evaluate") {
		t.Fatalf("job state %q, error %q", job.State, job.Error)
	}
	if _, found, err := modelprojection.ReadArtifact(bench.ctx, bench.st, bench.id, artifactID); err != nil || found {
		t.Fatalf("a failed fit published an artifact: found=%v err=%v", found, err)
	}
	if _, found, err := decisionmodels.Read(bench.ctx, bench.st, bench.id, "utilization-risk"); err != nil || found {
		t.Fatalf("a failed fit registered a model: found=%v err=%v", found, err)
	}
}

// noisyRows go bad with a probability that rises smoothly with utilization, which is
// the shape a logistic model can express exactly.
func noisyRows() []domain.DatasetRow {
	state := uint64(7)
	next := func() float64 {
		state = state*6364136223846793005 + 1442695040888963407
		return float64(state>>11) / float64(1<<53)
	}
	partitions := []string{"train", "train", "validation", "test"}
	rows := make([]domain.DatasetRow, 0, 1600)
	for i := 0; i < 1600; i++ {
		utilization := next()
		bad := next() < 1/(1+math.Exp(-8*(utilization-0.5)))
		rows = append(rows, benchRow(
			fmt.Sprintf("applicant-%04d", i), partitions[i%len(partitions)], bad,
			map[string]float64{"utilization": utilization, "tenure": next() * 10},
		))
	}
	return rows
}

func TestACalibratedScaledModelIsPublishedAndScoredOnRowsNothingWasFittedTo(t *testing.T) {
	t.Parallel()
	bench := newTrainingBench(t, []string{"utilization", "tenure"}, noisyRows())
	// A heavy penalty shrinks the weights, so the model has the direction right and
	// is far less sure of itself than the data allows.
	timid := domain.TrainingParameters{L2: 2, Folds: 1}
	raw := bench.train(domain.TrainingRequest{
		ModelName: "risk-raw", Runtime: domain.RuntimeLogisticV1, CodeRevision: "git:abc123",
		Parameters: timid, IdempotencyKey: "uncalibrated-fit",
	})
	calibratedParameters := timid
	calibratedParameters.Calibrate = true
	calibratedParameters.Scaling = &domain.ScoreScaling{BasePoints: 600, BaseOdds: 50, PDO: 20}
	calibrated := bench.train(domain.TrainingRequest{
		ModelName: "risk-calibrated", Runtime: domain.RuntimeLogisticV1, CodeRevision: "git:abc123",
		Parameters: calibratedParameters, IdempotencyKey: "calibrated-fit",
	})

	_, rawEvaluation := reports(t, raw)
	training, evaluation := reports(t, calibrated)
	if training.Calibration == nil || training.Calibration.Rows != 400 || training.Calibration.Slope <= 1 {
		t.Fatalf("calibration fit = %+v, want one on the 400 validation rows that emboldens the model", training.Calibration)
	}
	// The plain fit read only the train rows and is scored on the other 800. The
	// calibration read the validation rows, which leaves the 400 test rows.
	if rawEvaluation.Rows != 800 || evaluation.Rows != 400 {
		t.Fatalf("evaluated %d and %d rows, want 800 and 400", rawEvaluation.Rows, evaluation.Rows)
	}
	if rawEvaluation.CalibrationError == nil || rawEvaluation.UncalibratedCalibrationError != nil {
		t.Fatalf("an uncalibrated model reports one calibration error: %+v", rawEvaluation)
	}
	if evaluation.CalibrationError == nil || evaluation.UncalibratedCalibrationError == nil {
		t.Fatalf("a calibrated model reports its error with and without the calibration: %+v", evaluation)
	}
	before, after := *evaluation.UncalibratedCalibrationError, *evaluation.CalibrationError
	if before < 0.15 {
		t.Fatalf("the fit is meant to be badly calibrated, but its held-out calibration error is %v", before)
	}
	if after > before/2 {
		t.Fatalf("held-out calibration error: %v without the calibration, %v with it", before, after)
	}

	// The published model carries both, and a prediction reports points.
	model, found, err := decisionmodels.Read(bench.ctx, bench.st, bench.id, "risk-calibrated")
	if err != nil || !found {
		t.Fatalf("model found=%v err=%v", found, err)
	}
	spec, err := decisionmodels.ParseSpec(model.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Calibration == nil || spec.Calibration.Slope != training.Calibration.Slope ||
		spec.Scaling == nil || spec.Scaling.PDO != 20 {
		t.Fatalf("spec calibration %+v scaling %+v", spec.Calibration, spec.Scaling)
	}
	safe, err := decisionmodels.Evaluate(spec, map[string]any{"utilization": 0.1, "tenure": 5.0})
	if err != nil {
		t.Fatal(err)
	}
	risky, err := decisionmodels.Evaluate(spec, map[string]any{"utilization": 0.9, "tenure": 5.0})
	if err != nil {
		t.Fatal(err)
	}
	if safe.Points == nil || risky.Points == nil || *safe.Points <= *risky.Points {
		t.Fatalf("points: safe %v, risky %v", safe.Points, risky.Points)
	}
	if risky.Contributions["utilization"] <= 0 {
		t.Fatalf("high utilization should raise the risk, contributes %v", risky.Contributions["utilization"])
	}
}

// A calibration is fitted to the validation partition. One class there, and there
// is nothing to fit it to: the job fails instead of publishing an uncalibrated
// model under a request that asked for a calibrated one.
func TestACalibrationWithNothingToFitFailsTheJob(t *testing.T) {
	t.Parallel()
	x := func(value float64) map[string]float64 { return map[string]float64{"x": value} }
	bench := newTrainingBench(t, []string{"x"}, []domain.DatasetRow{
		benchRow("t0", "train", false, x(-2)), benchRow("t1", "train", false, x(-1)),
		benchRow("t2", "train", true, x(1)), benchRow("t3", "train", true, x(2)),
		benchRow("v0", "validation", false, x(-1.5)), benchRow("v1", "validation", false, x(-0.5)),
		benchRow("s0", "test", false, x(-0.5)), benchRow("s1", "test", true, x(1.5)),
	})
	jobID, _, err := bench.submit(domain.TrainingRequest{
		ModelName: "credit-risk", Runtime: domain.RuntimeLogisticV1, CodeRevision: "git:abc123",
		Parameters:     domain.TrainingParameters{Calibrate: true, Folds: 2},
		IdempotencyKey: "calibrate-one-class",
	})
	if err != nil {
		t.Fatal(err)
	}
	job, found, err := modelprojection.ReadJob(bench.ctx, bench.st, bench.id, jobID)
	if err != nil || !found {
		t.Fatalf("job found=%v err=%v", found, err)
	}
	if job.State != "failed" || !strings.Contains(job.Error, "calibration on the validation partition") ||
		!strings.Contains(job.Error, "both classes") {
		t.Fatalf("job state %q, error %q", job.State, job.Error)
	}
	if _, found, err := decisionmodels.Read(bench.ctx, bench.st, bench.id, "credit-risk"); err != nil || found {
		t.Fatalf("a failed calibration registered a model: found=%v err=%v", found, err)
	}
}

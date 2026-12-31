// SPDX-License-Identifier: AGPL-3.0-or-later

package models_test

import (
	"math"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/decision-engine/models"
)

func logit(p float64) float64 { return math.Log(p / (1 - p)) }

// explained checks the one promise contributions make: with the baseline they add up
// to the log-odds of the probability the prediction reports.
func explained(t *testing.T, prediction models.Prediction) {
	t.Helper()
	if prediction.Baseline == nil || prediction.Probability == nil {
		t.Fatalf("prediction is not explained: %+v", prediction)
	}
	total := *prediction.Baseline
	for _, contribution := range prediction.Contributions {
		total += contribution
	}
	if want := logit(*prediction.Probability); math.Abs(total-want) > 1e-9 {
		t.Fatalf("baseline and contributions add up to %v, the probability's log-odds is %v", total, want)
	}
}

func TestALogisticPredictionIsExplainedAgainstItsReference(t *testing.T) {
	spec := models.Spec{
		Kind: models.KindLogistic, Intercept: -1,
		Coefficients: map[string]float64{"utilization": 4, "tenure": -0.5},
		Reference:    map[string]float64{"utilization": 0.3, "tenure": 6},
	}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	average, err := models.Evaluate(spec, map[string]any{"utilization": 0.3, "tenure": 6.0})
	if err != nil {
		t.Fatal(err)
	}
	explained(t, average)
	// The reference applicant is the baseline: nothing about them moves the score.
	for name, contribution := range average.Contributions {
		if contribution != 0 {
			t.Fatalf("%s moves the reference applicant by %v", name, contribution)
		}
	}
	risky, err := models.Evaluate(spec, map[string]any{"utilization": 0.9, "tenure": 6.0})
	if err != nil {
		t.Fatal(err)
	}
	explained(t, risky)
	if got := risky.Contributions["utilization"]; math.Abs(got-4*0.6) > 1e-12 {
		t.Fatalf("utilization contributes %v, want its weight times the distance from the reference", got)
	}
	if risky.Contributions["tenure"] != 0 {
		t.Fatalf("tenure is at its reference and contributes %v", risky.Contributions["tenure"])
	}

	// With no reference a feature is measured against zero, and the baseline is the
	// intercept.
	spec.Reference = nil
	plain, err := models.Evaluate(spec, map[string]any{"utilization": 0.9, "tenure": 6.0})
	if err != nil {
		t.Fatal(err)
	}
	explained(t, plain)
	if *plain.Baseline != -1 || plain.Contributions["tenure"] != -3 {
		t.Fatalf("baseline %v, tenure %v", *plain.Baseline, plain.Contributions["tenure"])
	}
	if *plain.Probability != *risky.Probability {
		t.Fatal("a reference changes the explanation, never the prediction")
	}
}

func TestATrainedBoostedPredictionIsExplainedByItsPath(t *testing.T) {
	spec, _, err := models.FitGBM(bandDataset(600), nil, models.GBMOptions{Trees: 30})
	if err != nil {
		t.Fatal(err)
	}
	inside, err := models.Evaluate(spec, map[string]any{"utilization": 0.5, "noise": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	outside, err := models.Evaluate(spec, map[string]any{"utilization": 0.9, "noise": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	explained(t, inside)
	explained(t, outside)
	// Utilization is what separates the two applicants, in opposite directions.
	if inside.Contributions["utilization"] <= 1 || outside.Contributions["utilization"] >= -1 {
		t.Fatalf("utilization contributes %v inside the band and %v outside",
			inside.Contributions["utilization"], outside.Contributions["utilization"])
	}
	if math.Abs(inside.Contributions["noise"]) > 0.2*math.Abs(inside.Contributions["utilization"]) {
		t.Fatalf("noise is credited with %v", inside.Contributions["noise"])
	}
	// Both start from the same place: what the model says before it knows anything.
	if *inside.Baseline != *outside.Baseline {
		t.Fatalf("baselines differ: %v and %v", *inside.Baseline, *outside.Baseline)
	}
}

// A tree written by hand has no record of how many rows reached each node, so there
// is no expected output to measure a split against. It predicts, and says nothing
// about why, which is different from saying no feature mattered.
func TestAHandWrittenTreeIsNotExplained(t *testing.T) {
	spec := models.Spec{Kind: models.KindGBM, Link: models.LinkLogit, Trees: []models.Tree{{
		Feature: "utilization", Threshold: 0.5,
		Left: &models.Tree{Leaf: true, Value: -1}, Right: &models.Tree{Leaf: true, Value: 1},
	}}}
	prediction, err := models.Evaluate(spec, map[string]any{"utilization": 0.9})
	if err != nil {
		t.Fatal(err)
	}
	if prediction.Baseline != nil || prediction.Contributions != nil {
		t.Fatalf("an unexplainable prediction carries an explanation: %+v", prediction)
	}
	if prediction.Probability == nil || *prediction.Probability <= 0.5 {
		t.Fatalf("prediction = %+v", prediction)
	}
}

func TestDoublingTheOddsAddsExactlyThePointsToDoubleTheOdds(t *testing.T) {
	spec := models.Spec{
		Kind: models.KindLogistic, Coefficients: map[string]float64{"z": 1},
		Scaling: &models.Scaling{BasePoints: 600, BaseOdds: 50, PDO: 20},
	}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	// z is the log-odds of default, so the odds against default are exp(-z).
	at := func(oddsAgainst float64) float64 {
		prediction, err := models.Evaluate(spec, map[string]any{"z": -math.Log(oddsAgainst)})
		if err != nil {
			t.Fatal(err)
		}
		if prediction.Points == nil {
			t.Fatal("a scaled model must report points")
		}
		return *prediction.Points
	}
	if got := at(50); math.Abs(got-600) > 1e-9 {
		t.Fatalf("at the base odds the score is %v, want 600", got)
	}
	for _, odds := range []float64{1, 12.5, 50, 400} {
		if step := at(2*odds) - at(odds); math.Abs(step-20) > 1e-9 {
			t.Fatalf("doubling odds of %v:1 adds %v points, want 20", odds, step)
		}
	}
	if at(100) <= at(50) {
		t.Fatal("a safer applicant must score higher")
	}
}

// overconfident is a model that has the direction right and the strength wrong: it
// reports log-odds three times what the data supports.
func overconfident() (models.Spec, func(n int, seed uint64) []models.Row) {
	spec := models.Spec{Kind: models.KindLogistic, Intercept: -1.5, Coefficients: map[string]float64{"x": 3}}
	rows := func(n int, seed uint64) []models.Row {
		stream := lcg(seed)
		out := make([]models.Row, 0, n)
		for i := 0; i < n; i++ {
			x := stream.next()*4 - 2
			truth := 1 / (1 + math.Exp(-(x - 0.5)))
			label := 0.0
			if stream.next() < truth {
				label = 1
			}
			out = append(out, models.Row{Features: map[string]float64{"x": x}, Label: label})
		}
		return out
	}
	return spec, rows
}

// reliabilityError is the expected calibration error over ten equal-width bins.
func reliabilityError(t *testing.T, spec models.Spec, rows []models.Row) float64 {
	t.Helper()
	var count [10]int
	var predicted, observed [10]float64
	for _, row := range rows {
		prediction, err := models.Evaluate(spec, map[string]any{"x": row.Features["x"]})
		if err != nil {
			t.Fatal(err)
		}
		bin := int(*prediction.Probability * 10)
		if bin > 9 {
			bin = 9
		}
		count[bin]++
		predicted[bin] += *prediction.Probability
		observed[bin] += row.Label
	}
	total := 0.0
	for bin := range count {
		if count[bin] > 0 {
			total += math.Abs(predicted[bin]-observed[bin]) / float64(len(rows))
		}
	}
	return total
}

func TestCalibrationMakesAnOverconfidentModelReliableOnRowsItNeverSaw(t *testing.T) {
	spec, rows := overconfident()
	calibrated, fit, err := models.Calibrate(spec, rows(2000, 11))
	if err != nil {
		t.Fatal(err)
	}
	// The data supports a third of the model's strength and an offset of zero.
	if math.Abs(fit.Slope-1.0/3) > 0.05 || math.Abs(fit.Offset) > 0.1 {
		t.Fatalf("fitted slope %v and offset %v, want about 1/3 and 0", fit.Slope, fit.Offset)
	}
	if fit.Rows != 2000 || fit.LogLossAfter >= fit.LogLossBefore {
		t.Fatalf("fit = %+v", fit)
	}
	unseen := rows(4000, 12)
	before, after := reliabilityError(t, spec, unseen), reliabilityError(t, calibrated, unseen)
	if before < 0.1 {
		t.Fatalf("the model is meant to be badly calibrated, but its error is %v", before)
	}
	if after > 0.03 || after > before/3 {
		t.Fatalf("reliability error on unseen rows: %v before, %v after", before, after)
	}

	// A calibration is a monotone map: it changes how sure the model is, never which
	// of two applicants it thinks riskier.
	low, _ := models.Evaluate(calibrated, map[string]any{"x": -1.0})
	high, _ := models.Evaluate(calibrated, map[string]any{"x": 1.0})
	if *low.Probability >= *high.Probability {
		t.Fatal("calibration reversed the order of two applicants")
	}
	explained(t, high)
	uncalibrated, _ := models.Evaluate(spec, map[string]any{"x": 1.0})
	if high.Score != uncalibrated.Score {
		t.Fatal("the raw score is the model's own and a calibration leaves it alone")
	}
}

func TestCalibrationRefusesWhatItCannotImprove(t *testing.T) {
	spec, rows := overconfident()
	sample := rows(200, 5)
	oneClass := make([]models.Row, 0, len(sample))
	for _, row := range sample {
		if row.Label == 1 {
			oneClass = append(oneClass, row)
		}
	}
	backwards := spec
	backwards.Coefficients = map[string]float64{"x": -3}
	cases := []struct {
		name string
		spec models.Spec
		rows []models.Row
		want string
	}{
		{"rows of one class", spec, oneClass, "needs rows of both classes"},
		{"no rows", spec, nil, "needs rows of both classes"},
		{"a model that ranks the rows backwards", backwards, sample, "ranks the calibration rows backwards"},
		{"a model with no log-odds", models.Spec{Kind: models.KindExpression, Expr: "x"}, sample, "only a model whose score is a log-odds"},
		{"a row without the model's feature", spec, []models.Row{{Features: map[string]float64{}, Label: 1}, {Features: map[string]float64{"x": 1}}}, `feature "x" is missing`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := models.Calibrate(tc.spec, tc.rows)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestASpecRefusesTransformsItsKindCannotCarry(t *testing.T) {
	logistic := func(change func(*models.Spec)) models.Spec {
		spec := models.Spec{Kind: models.KindLogistic, Coefficients: map[string]float64{"x": 1}}
		change(&spec)
		return spec
	}
	cases := []struct {
		name string
		spec models.Spec
		want string
	}{
		{"a calibration with no slope", logistic(func(s *models.Spec) { s.Calibration = &models.ScoreCalibration{} }), "slope above 0"},
		{"a calibration that reverses the order", logistic(func(s *models.Spec) { s.Calibration = &models.ScoreCalibration{Slope: -1} }), "slope above 0"},
		{"a scaling with no points to double the odds", logistic(func(s *models.Spec) { s.Scaling = &models.Scaling{BasePoints: 600, BaseOdds: 50} }), "pdo above 0"},
		{"a scaling with no base odds", logistic(func(s *models.Spec) { s.Scaling = &models.Scaling{BasePoints: 600, PDO: 20} }), "base_odds above 0"},
		{"a reference for a feature the model does not read", logistic(func(s *models.Spec) { s.Reference = map[string]float64{"y": 1} }), `reference names "y"`},
		{"a scaling on an expression", models.Spec{Kind: models.KindExpression, Expr: "x", Scaling: &models.Scaling{BasePoints: 600, BaseOdds: 50, PDO: 20}}, "need a model whose score is a log-odds"},
		{"a calibration on trees with no link", models.Spec{Kind: models.KindGBM, Trees: []models.Tree{{Leaf: true, Value: 1}}, Calibration: &models.ScoreCalibration{Slope: 1}}, "need a model whose score is a log-odds"},
		{"a reference on trees", models.Spec{Kind: models.KindGBM, Link: models.LinkLogit, Trees: []models.Tree{{Leaf: true, Value: 1}}, Reference: map[string]float64{"x": 1}}, "must not set a logistic reference"},
		{"a negative cover", models.Spec{Kind: models.KindGBM, Trees: []models.Tree{{Leaf: true, Value: 1, Cover: -3}}}, "cover must not be negative"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.spec.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package models_test

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/decision-engine/models"
)

// bandDataset is positive only in the middle of `utilization`'s range, which no
// single weight on that feature can express: a linear model sees as many positives
// above the mean as below it.
func bandDataset(n int) []models.Row {
	rows := make([]models.Row, 0, n)
	for i := 0; i < n; i++ {
		utilization := float64(i%100) / 100
		label := 0.0
		if utilization >= 0.3 && utilization < 0.7 {
			label = 1
		}
		rows = append(rows, models.Row{
			Features: map[string]float64{
				"utilization": utilization,
				"noise":       float64((i*37)%50) / 10,
			},
			Label: label,
		})
	}
	return rows
}

func TestBoostedTreesSeparateWhatALinearModelCannot(t *testing.T) {
	rows := bandDataset(600)
	_, linear, err := models.FitLogistic(rows, models.TrainOptions{})
	if err != nil {
		t.Fatal(err)
	}
	spec, report, err := models.FitGBM(rows, nil, models.GBMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if linear.CVAUC > 0.7 {
		t.Fatalf("the dataset is meant to defeat a linear fit, but it scored AUC %v", linear.CVAUC)
	}
	if report.CVAUC < 0.97 {
		t.Fatalf("boosted cross-validated AUC = %v, want at least 0.97", report.CVAUC)
	}
	if report.Importance[0].Feature != "utilization" || report.Importance[0].Importance < 0.9 {
		t.Fatalf("utilization carries the label, importance = %+v", report.Importance)
	}
	if report.Importance[0].Coefficient != nil {
		t.Fatal("a boosted model has no coefficient to report")
	}

	// What training returns is what the Predict node serves.
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	inside, err := models.Evaluate(spec, map[string]any{"utilization": 0.5, "noise": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	below, err := models.Evaluate(spec, map[string]any{"utilization": 0.1, "noise": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	above, err := models.Evaluate(spec, map[string]any{"utilization": 0.9, "noise": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	if *inside.Probability < 0.9 || *below.Probability > 0.1 || *above.Probability > 0.1 {
		t.Fatalf("served probabilities: inside %v, below %v, above %v",
			*inside.Probability, *below.Probability, *above.Probability)
	}
}

func TestTheSameRowsAndOptionsGiveTheSameTrees(t *testing.T) {
	rows := bandDataset(400)
	options := models.GBMOptions{Trees: 40, Depth: 4, Bins: 16}
	first, firstReport, err := models.FitGBM(rows, nil, options)
	if err != nil {
		t.Fatal(err)
	}
	second, secondReport, err := models.FitGBM(rows, nil, options)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(struct {
		Spec   models.Spec
		Report models.TrainReport
	}{first, firstReport})
	b, _ := json.Marshal(struct {
		Spec   models.Spec
		Report models.TrainReport
	}{second, secondReport})
	if !bytes.Equal(a, b) {
		t.Fatal("two fits of the same rows and options differ")
	}
}

// lcg is a small fixed pseudo-random stream, so a test's data is the same on every
// run without the features of a row giving away its noise.
type lcg uint64

func (g *lcg) next() float64 {
	*g = *g*6364136223846793005 + 1442695040888963407
	return float64(uint64(*g)>>11) / float64(1<<53)
}

// noisyDataset's label follows `signal`, but one row in five is flipped by a draw
// no feature carries. Trees past the first few can only fit those flips, and so do
// worse on rows they have not seen.
func noisyDataset(n int, seed uint64) []models.Row {
	stream := lcg(seed)
	rows := make([]models.Row, 0, n)
	for i := 0; i < n; i++ {
		signal := stream.next()
		label := 0.0
		if signal >= 0.5 {
			label = 1
		}
		if stream.next() < 0.2 {
			label = 1 - label
		}
		rows = append(rows, models.Row{
			Features: map[string]float64{
				"signal": signal, "a": stream.next(), "b": stream.next(), "c": stream.next(),
			},
			Label: label,
		})
	}
	return rows
}

func TestBoostingStopsWhereHeldOutRowsStopImproving(t *testing.T) {
	train, validation := noisyDataset(400, 1), noisyDataset(200, 2)
	options := models.GBMOptions{Trees: 300, Depth: 5, MinLeaf: 2, LearningRate: 0.3, Folds: 1}
	stopped, report, err := models.FitGBM(train, validation, options)
	if err != nil {
		t.Fatal(err)
	}
	if !report.StoppedEarly || report.Trees >= 300 {
		t.Fatalf("expected an early stop, kept %d of 300 trees", report.Trees)
	}
	if report.Trees != len(stopped.Trees) || report.ValidationRows != len(validation) {
		t.Fatalf("report does not describe the published model: %+v", report)
	}
	full, _, err := models.FitGBM(train, nil, options)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Trees) <= len(stopped.Trees) {
		t.Fatalf("without validation rows boosting runs on: %d trees against %d", len(full.Trees), len(stopped.Trees))
	}
	// The stop is worth having only if the shorter model is the better one on rows
	// neither fit has seen.
	fresh := noisyDataset(2000, 3)
	if short, long := logLoss(t, stopped, fresh), logLoss(t, full, fresh); short >= long {
		t.Fatalf("the stopped model should do better on unseen rows: %v against %v", short, long)
	}
	if math.Abs(report.ValidationLogLoss-logLoss(t, stopped, validation)) > 1e-12 {
		t.Fatalf("reported validation log-loss %v is not the published model's", report.ValidationLogLoss)
	}
}

func logLoss(t *testing.T, spec models.Spec, rows []models.Row) float64 {
	t.Helper()
	total := 0.0
	for _, row := range rows {
		inputs := make(map[string]any, len(row.Features))
		for name, value := range row.Features {
			inputs[name] = value
		}
		prediction, err := models.Evaluate(spec, inputs)
		if err != nil {
			t.Fatal(err)
		}
		p := math.Max(1e-15, math.Min(1-1e-15, *prediction.Probability))
		total += -(row.Label*math.Log(p) + (1-row.Label)*math.Log(1-p))
	}
	return total / float64(len(rows))
}

func TestBoostedTrainingRefusesWhatItCannotFit(t *testing.T) {
	rows := bandDataset(200)
	cases := []struct {
		name       string
		rows       []models.Row
		validation []models.Row
		options    models.GBMOptions
		want       string
	}{
		{"a leaf larger than half the rows", rows, nil, models.GBMOptions{MinLeaf: 150}, "no feature splits"},
		{"a row without a feature", append([]models.Row{{Features: map[string]float64{"noise": 1}, Label: 1}}, rows...), nil, models.GBMOptions{}, `lacks feature "utilization"`},
		{"a validation row without a feature", rows, []models.Row{{Features: map[string]float64{"noise": 1}}}, models.GBMOptions{}, `validation row 0 lacks feature`},
		{"a value that is not a number", append([]models.Row{{Features: map[string]float64{"utilization": math.NaN(), "noise": 1}, Label: 1}}, rows...), nil, models.GBMOptions{}, "is not finite"},
		{"too many trees", rows, nil, models.GBMOptions{Trees: 5000}, "trees must be"},
		{"too deep", rows, nil, models.GBMOptions{Depth: 20}, "depth must be"},
		{"a learning rate above one", rows, nil, models.GBMOptions{LearningRate: 1.5}, "learning_rate must be"},
		{"a negative penalty", rows, nil, models.GBMOptions{L2: -1}, "l2 must be"},
		{"one bin", rows, nil, models.GBMOptions{Bins: 1}, "bins must be"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := models.FitGBM(tc.rows, tc.validation, tc.options)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// A feature with more distinct values than bins is cut where the rows are, not
// where the values are: a long tail must not take the thresholds from the bulk.
func TestThresholdsFollowTheRowsNotTheRange(t *testing.T) {
	rows := make([]models.Row, 0, 1000)
	for i := 0; i < 1000; i++ {
		income := float64(i) // the bulk: 0..989
		if i >= 990 {
			income = 1e6 + float64(i) // ten rows far out in the tail
		}
		label := 0.0
		if i >= 500 && i < 990 {
			label = 1
		}
		rows = append(rows, models.Row{Features: map[string]float64{"income": income}, Label: label})
	}
	spec, _, err := models.FitGBM(rows, nil, models.GBMOptions{Trees: 20, Bins: 8})
	if err != nil {
		t.Fatal(err)
	}
	low, _ := models.Evaluate(spec, map[string]any{"income": 200.0})
	high, _ := models.Evaluate(spec, map[string]any{"income": 800.0})
	if *low.Probability > 0.2 || *high.Probability < 0.8 {
		t.Fatalf("a split inside the bulk was not found: P(200)=%v P(800)=%v", *low.Probability, *high.Probability)
	}
}

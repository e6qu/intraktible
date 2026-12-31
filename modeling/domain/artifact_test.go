// SPDX-License-Identifier: AGPL-3.0-or-later

package domain_test

import (
	"strings"
	"testing"

	"github.com/e6qu/intraktible/modeling/domain"
)

func trainingRequest(runtime domain.TrainingRuntime, parameters domain.TrainingParameters) domain.TrainingRequest {
	return domain.TrainingRequest{
		ModelName: "credit-risk", SnapshotID: "snapshot-1", Runtime: runtime,
		CodeRevision: "git:abc123", IdempotencyKey: "training-request",
		Parameters: parameters,
	}
}

// A parameter is hashed into the lineage as something the fit was run with. One the
// runtime never reads would be recorded as a control that controlled nothing.
func TestATrainingRequestCarriesOnlyItsRuntimesParameters(t *testing.T) {
	cases := []struct {
		name       string
		runtime    domain.TrainingRuntime
		parameters domain.TrainingParameters
		want       string // empty: accepted
	}{
		{"logistic with its own controls", domain.RuntimeLogisticV1, domain.TrainingParameters{Iterations: 200, LearningRate: 0.2, L2: 0.1, Folds: 3}, ""},
		{"boosted with its own controls", domain.RuntimeGBMV1, domain.TrainingParameters{Trees: 80, Depth: 4, MinLeaf: 10, Bins: 16, Patience: 5, LearningRate: 0.1, L2: 1, Folds: 3}, ""},
		{"boosted with defaults", domain.RuntimeGBMV1, domain.TrainingParameters{}, ""},
		{"logistic given trees", domain.RuntimeLogisticV1, domain.TrainingParameters{Trees: 80}, "trees is not a parameter of runtime intraktible-logistic/v1"},
		{"logistic given a depth", domain.RuntimeLogisticV1, domain.TrainingParameters{Depth: 3}, "depth is not a parameter"},
		{"logistic given patience", domain.RuntimeLogisticV1, domain.TrainingParameters{Patience: 3}, "patience is not a parameter"},
		{"boosted given iterations", domain.RuntimeGBMV1, domain.TrainingParameters{Iterations: 200}, "iterations is not a parameter of runtime intraktible-gbm/v1"},
		{"boosted given a negative leaf size", domain.RuntimeGBMV1, domain.TrainingParameters{MinLeaf: -1}, "min_leaf must not be negative"},
		{"a runtime that does not exist", "intraktible-forest/v1", domain.TrainingParameters{}, "unsupported training runtime"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := trainingRequest(tc.runtime, tc.parameters).Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// A row the fit has read cannot say how the model does on rows it has not, so what
// a request reads decides what its evaluation may score.
func TestARequestNamesThePartitionsItsFitReads(t *testing.T) {
	calibrated := domain.TrainingParameters{Calibrate: true}
	for _, tc := range []struct {
		name       string
		runtime    domain.TrainingRuntime
		parameters domain.TrainingParameters
		reads      map[string]bool
	}{
		{"logistic", domain.RuntimeLogisticV1, domain.TrainingParameters{}, map[string]bool{"train": true, "validation": false, "test": false}},
		{"logistic, calibrated", domain.RuntimeLogisticV1, calibrated, map[string]bool{"train": true, "validation": true, "test": false}},
		{"boosted", domain.RuntimeGBMV1, domain.TrainingParameters{}, map[string]bool{"train": true, "validation": true, "test": false}},
		{"boosted, calibrated", domain.RuntimeGBMV1, calibrated, map[string]bool{"train": true, "validation": true, "test": false}},
	} {
		request := trainingRequest(tc.runtime, tc.parameters)
		for partition, want := range tc.reads {
			if got := request.ReadsPartition(partition); got != want {
				t.Errorf("%s reads %s = %v, want %v", tc.name, partition, got, want)
			}
		}
	}
}

func TestATrainingRequestRefusesAScaleThatIsNotOne(t *testing.T) {
	scale := func(basePoints, baseOdds, pdo float64) domain.TrainingParameters {
		return domain.TrainingParameters{Scaling: &domain.ScoreScaling{
			BasePoints: basePoints, BaseOdds: baseOdds, PDO: pdo,
		}}
	}
	for _, runtime := range []domain.TrainingRuntime{domain.RuntimeLogisticV1, domain.RuntimeGBMV1} {
		if err := trainingRequest(runtime, scale(600, 50, 20)).Validate(); err != nil {
			t.Fatalf("%s refused a points scale: %v", runtime, err)
		}
	}
	for _, tc := range []struct {
		name       string
		parameters domain.TrainingParameters
		want       string
	}{
		{"no points to double the odds", scale(600, 50, 0), "pdo must be finite and above 0"},
		{"points that fall as the odds improve", scale(600, 50, -20), "pdo must be finite and above 0"},
		{"no base odds", scale(600, 0, 20), "base_odds must be finite and above 0"},
	} {
		err := trainingRequest(domain.RuntimeLogisticV1, tc.parameters).Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want one containing %q", tc.name, err, tc.want)
		}
	}
}

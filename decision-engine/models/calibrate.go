// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"fmt"
	"math"
)

// CalibrationFit is what fitting a calibration found: the rows it read, the map it
// chose, and those rows' log-loss before and after. The rows were used to choose
// the map, so the after figure flatters it; how the published model does on rows
// nothing was fitted to is the evaluation's to say.
type CalibrationFit struct {
	Rows          int     `json:"rows"`
	Slope         float64 `json:"slope"`
	Offset        float64 `json:"offset"`
	LogLossBefore float64 `json:"log_loss_before"`
	LogLossAfter  float64 `json:"log_loss_after"`
}

// Calibrate fits a calibration for spec on rows it was not trained on and returns
// the spec carrying it. The fit is Platt's: a slope and an offset on the model's
// log-odds, chosen to minimize the log-loss of the rows, with his smoothed targets
// so that rows the model already separates perfectly do not send the slope to
// infinity. It is deterministic: Newton steps from the uncalibrated model.
//
// It refuses a model that does not output a log-odds, rows of one class, and a
// model that ranks the rows backwards, where the best slope is not above zero and a
// calibration would have to reverse the order of applicants to help.
func Calibrate(spec Spec, rows []Row) (Spec, CalibrationFit, error) {
	if !spec.logOdds() {
		return Spec{}, CalibrationFit{}, fmt.Errorf(
			"models: only a model whose score is a log-odds can be calibrated, not a %s model", spec.Kind)
	}
	uncalibrated := spec
	uncalibrated.Calibration, uncalibrated.Scaling = nil, nil
	scores := make([]float64, len(rows))
	positives := 0
	for i, row := range rows {
		if row.Label != 0 && row.Label != 1 {
			return Spec{}, CalibrationFit{}, fmt.Errorf("models: calibration row %d label %v is not binary (0 or 1)", i, row.Label)
		}
		inputs := make(map[string]any, len(row.Features))
		for name, value := range row.Features {
			inputs[name] = value
		}
		prediction, err := Evaluate(uncalibrated, inputs)
		if err != nil {
			return Spec{}, CalibrationFit{}, fmt.Errorf("models: calibration row %d: %w", i, err)
		}
		scores[i] = prediction.Score
		if row.Label == 1 {
			positives++
		}
	}
	if positives == 0 || positives == len(rows) {
		return Spec{}, CalibrationFit{}, fmt.Errorf(
			"models: calibration needs rows of both classes (got %d positives of %d)", positives, len(rows))
	}
	slope, offset := platt(scores, rows, positives)
	if !(slope > 0) || math.IsInf(slope, 0) || math.IsNaN(offset) || math.IsInf(offset, 0) {
		return Spec{}, CalibrationFit{}, fmt.Errorf(
			"models: the model ranks the calibration rows backwards (best slope %v), so no calibration can help it", slope)
	}
	fit := CalibrationFit{
		Rows: len(rows), Slope: slope, Offset: offset,
		LogLossBefore: scoreLogLoss(scores, rows, 1, 0),
		LogLossAfter:  scoreLogLoss(scores, rows, slope, offset),
	}
	spec.Calibration = &ScoreCalibration{Slope: slope, Offset: offset}
	return spec, fit, nil
}

// platt minimizes the smoothed log-loss of sigmoid(slope·z + offset) by Newton's
// method with a backtracking step, starting from the model as it is.
func platt(scores []float64, rows []Row, positives int) (slope, offset float64) {
	negatives := len(rows) - positives
	high := (float64(positives) + 1) / (float64(positives) + 2)
	low := 1 / (float64(negatives) + 2)
	target := func(i int) float64 {
		if rows[i].Label == 1 {
			return high
		}
		return low
	}
	loss := func(a, b float64) float64 {
		total := 0.0
		for i, z := range scores {
			p := clamp01(sigmoid(a*z + b))
			t := target(i)
			total += -(t*math.Log(p) + (1-t)*math.Log(1-p))
		}
		return total
	}
	const (
		maxSteps  = 100
		tolerance = 1e-10
		ridge     = 1e-12 // keeps the Newton system solvable when every score is the same
	)
	slope, offset = 1, 0
	current := loss(slope, offset)
	for step := 0; step < maxSteps; step++ {
		var ga, gb, haa, hab, hbb float64
		for i, z := range scores {
			p := sigmoid(slope*z + offset)
			d := p - target(i)
			w := p * (1 - p)
			ga += d * z
			gb += d
			haa += w * z * z
			hab += w * z
			hbb += w
		}
		if math.Abs(ga) < tolerance && math.Abs(gb) < tolerance {
			break
		}
		haa += ridge
		hbb += ridge
		det := haa*hbb - hab*hab
		da := -(hbb*ga - hab*gb) / det
		db := -(haa*gb - hab*ga) / det
		// Halve the step until it lowers the loss; a full Newton step can overshoot
		// when the scores are far from calibrated.
		scale := 1.0
		improved := false
		for scale >= 1e-10 {
			next := loss(slope+scale*da, offset+scale*db)
			if next < current {
				slope, offset, current = slope+scale*da, offset+scale*db, next
				improved = true
				break
			}
			scale /= 2
		}
		if !improved {
			break
		}
	}
	return slope, offset
}

// scoreLogLoss is the log-loss of sigmoid(slope·z + offset) against the rows' labels.
func scoreLogLoss(scores []float64, rows []Row, slope, offset float64) float64 {
	total := 0.0
	for i, z := range scores {
		p := clamp01(sigmoid(slope*z + offset))
		total += -(rows[i].Label*math.Log(p) + (1-rows[i].Label)*math.Log(1-p))
	}
	return total / float64(len(rows))
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"fmt"
	"math"
	"sort"
)

// This file trains gradient-boosted regression trees on the logistic loss and
// returns an ordinary KindGBM Spec, the kind the Predict node already serves.
//
// The fit is deterministic. Nothing is sampled: every tree sees every row and every
// feature, features are scanned in a fixed order, and a tie between two splits goes
// to the one met first. Sums are taken in row order. The same rows and options
// therefore give the same trees to the last bit, which is what lets a training job
// publish a content hash and have a second run reproduce it.

// Bounds on the boosted fit. They keep one request from wedging a worker and keep a
// served tree shallow enough to read.
const (
	maxGBMTrees = 2000
	maxGBMDepth = 8
	maxGBMBins  = 256
)

// GBMOptions configures the boosted fit. Zero values pick the defaults named on
// each field.
type GBMOptions struct {
	// Features fixes the feature set and the order splits are searched in. Empty
	// means the sorted union of the dataset's feature keys.
	Features     []string `json:"features,omitempty"`
	Trees        int      `json:"trees,omitempty"`         // boosting rounds (default 100)
	Depth        int      `json:"depth,omitempty"`         // splits on the longest path (default 3)
	LearningRate float64  `json:"learning_rate,omitempty"` // shrinkage per tree (default 0.1)
	MinLeaf      int      `json:"min_leaf,omitempty"`      // fewest rows a leaf may hold (default 20)
	L2           float64  `json:"l2,omitempty"`            // penalty on leaf values (default 1)
	Bins         int      `json:"bins,omitempty"`          // candidate thresholds per feature, plus one (default 32)
	Folds        int      `json:"folds,omitempty"`         // CV folds (default 5; 1 disables CV)
	// Patience stops boosting when the validation log-loss has not improved for this
	// many rounds, and keeps the trees up to the best round (default 10). It applies
	// only when validation rows are given.
	Patience int `json:"patience,omitempty"`
}

func (o GBMOptions) withDefaults() GBMOptions {
	if o.Trees == 0 {
		o.Trees = 100
	}
	if o.Depth == 0 {
		o.Depth = 3
	}
	if o.LearningRate == 0 {
		o.LearningRate = 0.1
	}
	if o.MinLeaf == 0 {
		o.MinLeaf = 20
	}
	if o.L2 == 0 {
		o.L2 = 1
	}
	if o.Bins == 0 {
		o.Bins = 32
	}
	if o.Folds == 0 {
		o.Folds = 5
	}
	if o.Patience == 0 {
		o.Patience = 10
	}
	return o
}

func (o GBMOptions) validate() error {
	switch {
	case o.Trees < 1 || o.Trees > maxGBMTrees:
		return fmt.Errorf("models: trees must be from 1 through %d", maxGBMTrees)
	case o.Depth < 1 || o.Depth > maxGBMDepth:
		return fmt.Errorf("models: depth must be from 1 through %d", maxGBMDepth)
	case !(o.LearningRate > 0 && o.LearningRate <= 1):
		return fmt.Errorf("models: learning_rate must be above 0 and at most 1")
	case o.MinLeaf < 1:
		return fmt.Errorf("models: min_leaf must be at least 1")
	case !(o.L2 > 0) || math.IsInf(o.L2, 0):
		return fmt.Errorf("models: l2 must be a finite number above 0")
	case o.Bins < 2 || o.Bins > maxGBMBins:
		return fmt.Errorf("models: bins must be from 2 through %d", maxGBMBins)
	case o.Folds < 0:
		return fmt.Errorf("models: folds must not be negative")
	case o.Patience < 1:
		return fmt.Errorf("models: patience must be at least 1")
	default:
		return nil
	}
}

// FitGBM fits boosted trees to rows and returns a servable Spec and a TrainReport.
// Validation rows, when given, are never fitted: they decide where boosting stops.
// It fails on an unusable dataset, on a row that lacks one of the features, and when
// no split is possible at all, since a model that is only a constant is not a model.
func FitGBM(rows, validation []Row, opts GBMOptions) (Spec, TrainReport, error) {
	opts = opts.withDefaults()
	if err := opts.validate(); err != nil {
		return Spec{}, TrainReport{}, err
	}
	pos, err := checkTrainingRows(rows)
	if err != nil {
		return Spec{}, TrainReport{}, err
	}
	feats := opts.Features
	if len(feats) == 0 {
		feats = unionFeatures(rows)
	}
	if len(feats) == 0 {
		return Spec{}, TrainReport{}, fmt.Errorf("models: training rows carry no features")
	}
	if err := requireFeatures("training", rows, feats); err != nil {
		return Spec{}, TrainReport{}, err
	}
	if err := requireFeatures("validation", validation, feats); err != nil {
		return Spec{}, TrainReport{}, err
	}
	for i, r := range validation {
		if r.Label != 0 && r.Label != 1 {
			return Spec{}, TrainReport{}, fmt.Errorf("models: validation row %d label %v is not binary (0 or 1)", i, r.Label)
		}
	}

	fit, err := boost(rows, validation, feats, opts)
	if err != nil {
		return Spec{}, TrainReport{}, err
	}
	report := TrainReport{
		Rows: len(rows), Positives: pos, Features: feats, Iterations: fit.rounds,
		Trees:        len(fit.spec.Trees),
		TrainLogLoss: logLossWith(fit.spec, rows, gbmProb),
		Importance:   gainImportance(feats, fit.gain),
	}
	report.StoppedEarly = report.Trees < opts.Trees
	if len(validation) > 0 {
		report.ValidationRows = len(validation)
		report.ValidationLogLoss = fit.validationLoss
	}
	if opts.Folds >= 2 && opts.Folds <= len(rows) {
		// Each fold refits with the number of trees the full fit kept, so the estimate
		// is of the model that is published and not of a longer one.
		foldOpts := opts
		foldOpts.Trees = report.Trees
		err := report.crossValidate(rows, opts.Folds, func(train []Row) (Spec, error) {
			folded, err := boost(train, nil, feats, foldOpts)
			return folded.spec, err
		}, gbmProb)
		if err != nil {
			return Spec{}, TrainReport{}, err
		}
	}
	return fit.spec, report, nil
}

// requireFeatures fails when a row lacks a feature the model will read. Serving
// refuses a missing input, so training on an assumed value would fit a model to
// data it can never be given.
func requireFeatures(what string, rows []Row, feats []string) error {
	for i, r := range rows {
		for _, f := range feats {
			x, ok := r.Features[f]
			if !ok {
				return fmt.Errorf("models: %s row %d lacks feature %q", what, i, f)
			}
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return fmt.Errorf("models: %s row %d feature %q is not finite", what, i, f)
			}
		}
	}
	return nil
}

// boosted is one finished fit.
type boosted struct {
	spec           Spec
	gain           []float64 // total split gain per feature, in feature order
	rounds         int       // boosting rounds run before stopping
	validationLoss float64   // log-loss on the validation rows at the kept round
}

// boost runs the boosting rounds.
func boost(rows, validation []Row, feats []string, opts GBMOptions) (boosted, error) {
	n := len(rows)
	y := make([]float64, n)
	pos := 0.0
	for i, r := range rows {
		y[i] = r.Label
		pos += r.Label
	}
	// Start every row at the log-odds of the positive rate, so the first tree fits
	// what the rate alone does not explain.
	base := math.Log(pos / (float64(n) - pos))
	raw := make([]float64, n)
	for i := range raw {
		raw[i] = base
	}
	rawValidation := make([]float64, len(validation))
	for i := range rawValidation {
		rawValidation[i] = base
	}

	b := newBuilder(rows, feats, opts)
	fit := boosted{gain: make([]float64, len(feats))}
	trees := make([]Tree, 0, opts.Trees)
	gainAt := make([][]float64, 0, opts.Trees) // cumulative gain after each kept tree
	best, bestLoss := 0, math.Inf(1)
	grad := make([]float64, n)
	hess := make([]float64, n)
	all := make([]int32, n)
	for i := range all {
		all[i] = int32(i)
	}
	for round := 0; round < opts.Trees; round++ {
		for i := 0; i < n; i++ {
			p := sigmoid(raw[i])
			grad[i] = p - y[i]
			hess[i] = p * (1 - p)
		}
		tree := b.grow(all, grad, hess, 0, fit.gain)
		if tree.Leaf {
			break // no split improves the fit any further
		}
		fit.rounds++
		trees = append(trees, *tree)
		gainAt = append(gainAt, append([]float64(nil), fit.gain...))
		b.advance(tree, raw)
		if len(validation) == 0 {
			continue
		}
		loss := 0.0
		for i, r := range validation {
			rawValidation[i] += tree.evalRow(r.Features)
			p := sigmoid(rawValidation[i])
			loss += -(r.Label*math.Log(clamp01(p)) + (1-r.Label)*math.Log(clamp01(1-p)))
		}
		loss /= float64(len(validation))
		if loss < bestLoss {
			best, bestLoss = len(trees), loss
		} else if len(trees)-best >= opts.Patience {
			break
		}
	}
	if len(trees) == 0 {
		return boosted{}, fmt.Errorf(
			"models: no feature splits the training rows into two leaves of at least %d rows", opts.MinLeaf)
	}
	if len(validation) > 0 {
		trees = trees[:best]
		fit.gain = gainAt[best-1]
		fit.validationLoss = bestLoss
	}
	fit.spec = Spec{Kind: KindGBM, Base: base, Trees: trees, Link: LinkLogit}
	return fit, nil
}

// builder holds what is fixed for a fit: each feature's candidate thresholds, and
// every row's position among them.
type builder struct {
	feats []string
	cuts  [][]float64 // per feature, ascending thresholds; bin k holds x with exactly k cuts <= x
	bins  [][]int     // per feature, each row's bin
	opts  GBMOptions
}

func newBuilder(rows []Row, feats []string, opts GBMOptions) *builder {
	b := &builder{feats: feats, opts: opts, cuts: make([][]float64, len(feats)), bins: make([][]int, len(feats))}
	values := make([]float64, len(rows))
	for j, f := range feats {
		for i, r := range rows {
			values[i] = r.Features[f]
		}
		b.cuts[j] = thresholds(values, opts.Bins)
		col := make([]int, len(rows))
		for i, x := range values {
			// The number of cuts at or below x: the first index whose cut is above x.
			col[i] = sort.Search(len(b.cuts[j]), func(k int) bool { return b.cuts[j][k] > x })
		}
		b.bins[j] = col
	}
	return b
}

// thresholds picks at most bins-1 split points for one feature. Each sits between
// two neighbouring distinct values, so a row never lies on one. With few distinct
// values every gap is a candidate; with many, the candidates are spread so each bin
// holds about the same number of rows.
func thresholds(values []float64, bins int) []float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	type run struct {
		value float64
		end   int // rows at or below this value
	}
	runs := make([]run, 0, len(sorted))
	for i, v := range sorted {
		if len(runs) > 0 && runs[len(runs)-1].value == v {
			runs[len(runs)-1].end = i + 1
			continue
		}
		runs = append(runs, run{value: v, end: i + 1})
	}
	between := func(k int) float64 {
		lo, hi := runs[k].value, runs[k+1].value
		cut := lo + (hi-lo)/2
		if cut <= lo {
			return hi // neighbouring floats: the higher value is the only point between
		}
		return cut
	}
	if len(runs)-1 <= bins-1 {
		cuts := make([]float64, 0, len(runs))
		for k := 0; k+1 < len(runs); k++ {
			cuts = append(cuts, between(k))
		}
		return cuts
	}
	cuts := make([]float64, 0, bins-1)
	next := 1
	for k := 0; k+1 < len(runs) && next < bins; k++ {
		if runs[k].end*bins < next*len(sorted) {
			continue
		}
		cuts = append(cuts, between(k))
		for next < bins && runs[k].end*bins >= next*len(sorted) {
			next++
		}
	}
	return cuts
}

// split is the best division found for a node.
type split struct {
	feature int
	cut     int // rows whose bin is <= cut go left
	gain    float64
}

// grow builds the subtree for the given rows. Every node records the value it would
// output as a leaf, so the difference between a node and the child a row moves to is
// what that split contributed to the row's score.
func (b *builder) grow(rows []int32, grad, hess []float64, depth int, gain []float64) *Tree {
	var g, h float64
	for _, i := range rows {
		g += grad[i]
		h += hess[i]
	}
	node := &Tree{Leaf: true, Value: -g / (h + b.opts.L2) * b.opts.LearningRate}
	if depth >= b.opts.Depth || len(rows) < 2*b.opts.MinLeaf {
		return node
	}
	best, found := b.bestSplit(rows, grad, hess, g, h)
	if !found {
		return node
	}
	left := make([]int32, 0, len(rows))
	right := make([]int32, 0, len(rows))
	col := b.bins[best.feature]
	for _, i := range rows {
		if col[i] <= best.cut {
			left = append(left, i)
		} else {
			right = append(right, i)
		}
	}
	gain[best.feature] += best.gain
	node.Leaf = false
	node.Feature = b.feats[best.feature]
	node.Threshold = b.cuts[best.feature][best.cut]
	node.Left = b.grow(left, grad, hess, depth+1, gain)
	node.Right = b.grow(right, grad, hess, depth+1, gain)
	return node
}

// minSplitGain is the least improvement worth a split. It is above zero so a
// division that changes nothing but rounding is not taken.
const minSplitGain = 1e-9

func (b *builder) bestSplit(rows []int32, grad, hess []float64, g, h float64) (split, bool) {
	lambda := b.opts.L2
	parent := g * g / (h + lambda)
	best := split{gain: minSplitGain}
	found := false
	for j := range b.feats {
		nb := len(b.cuts[j]) + 1
		if nb == 1 {
			continue // one distinct value: nothing to split on
		}
		gs := make([]float64, nb)
		hs := make([]float64, nb)
		ns := make([]int, nb)
		col := b.bins[j]
		for _, i := range rows {
			k := col[i]
			gs[k] += grad[i]
			hs[k] += hess[i]
			ns[k]++
		}
		var gl, hl float64
		nl := 0
		for k := 0; k+1 < nb; k++ {
			gl += gs[k]
			hl += hs[k]
			nl += ns[k]
			if nl < b.opts.MinLeaf {
				continue
			}
			if len(rows)-nl < b.opts.MinLeaf {
				break
			}
			gr, hr := g-gl, h-hl
			improvement := gl*gl/(hl+lambda) + gr*gr/(hr+lambda) - parent
			if improvement > best.gain {
				best = split{feature: j, cut: k, gain: improvement}
				found = true
			}
		}
	}
	return best, found
}

// advance adds a finished tree's output to every training row's raw score.
func (b *builder) advance(tree *Tree, raw []float64) {
	index := make(map[string]int, len(b.feats))
	for j, f := range b.feats {
		index[f] = j
	}
	for i := range raw {
		node := tree
		for !node.Leaf {
			j := index[node.Feature]
			// A row goes left when it is below the threshold, which is when fewer cuts
			// are at or below it than the threshold's own position among them.
			k := sort.SearchFloat64s(b.cuts[j], node.Threshold)
			if b.bins[j][i] <= k {
				node = node.Left
			} else {
				node = node.Right
			}
		}
		raw[i] += node.Value
	}
}

// evalRow evaluates a tree over a training-style row, whose features are known to
// be present and numeric.
func (t *Tree) evalRow(features map[string]float64) float64 {
	node := t
	for !node.Leaf {
		if features[node.Feature] < node.Threshold {
			node = node.Left
		} else {
			node = node.Right
		}
	}
	return node.Value
}

// gbmProb serves a boosted spec against a row.
func gbmProb(s Spec, r Row) float64 {
	raw := s.Base
	for i := range s.Trees {
		raw += s.Trees[i].evalRow(r.Features)
	}
	return sigmoid(raw)
}

// gainImportance ranks features by their share of the total split gain: how much of
// the loss the trees removed by splitting on each.
func gainImportance(feats []string, gain []float64) []FeatureImportance {
	total := 0.0
	for _, g := range gain {
		total += g
	}
	out := make([]FeatureImportance, 0, len(feats))
	for j, f := range feats {
		share := 0.0
		if total > 0 {
			share = gain[j] / total
		}
		out = append(out, FeatureImportance{Feature: f, Importance: share})
	}
	sortImportance(out)
	return out
}

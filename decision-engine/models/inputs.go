// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"context"
	"math"
	"sort"

	"github.com/e6qu/intraktible/platform/stats"
	"github.com/e6qu/intraktible/platform/store"
)

// InputsCollection holds, per model, the distribution of each input it was scored
// on: one document for every prediction of the current version, one snapshot of
// that taken when the baseline was captured, and one for each day. They live apart
// from the model's stats document, which is rewritten on every prediction and read
// by the drift scheduler for every model, so it stays small.
const InputsCollection = "decision_model_inputs"

// The periods an inputs document covers. Any other period is a day, YYYY-MM-DD.
const (
	inputsAll      = "all"
	inputsBaseline = "baseline"
)

// Inputs are counted on a fixed logarithmic grid: each bucket's upper bound is
// inputGrowth times its lower one, from inputMinMagnitude up, mirrored for negative
// values, with one bucket for everything nearer zero than that. The grid does not
// depend on the data, so two periods' counts can be added and compared bucket for
// bucket, and a replay lands every value where it landed before.
//
// What the grid cannot tell apart is values closer together than a twenty-fifth of
// their own size: a year, or an identifier, falls in one bucket whatever it is.
const (
	inputGrowth       = 1.04
	inputMinMagnitude = 1e-9
	// inputMaxBucket is the bucket that holds 1e15 and everything larger.
	inputMaxBucket = 1410
)

var logInputGrowth = math.Log(inputGrowth)

// inputBucket is the grid bucket a finite value falls in. Buckets are numbered in
// the order of the values they hold: negative for negative values, 0 around zero.
func inputBucket(x float64) int {
	magnitude := math.Abs(x)
	if magnitude < inputMinMagnitude {
		return 0
	}
	bucket := 1 + int(math.Floor(math.Log(magnitude/inputMinMagnitude)/logInputGrowth))
	if bucket > inputMaxBucket {
		bucket = inputMaxBucket
	}
	if x < 0 {
		return -bucket
	}
	return bucket
}

// inputBucketUpper is the value a bucket ends at.
func inputBucketUpper(bucket int) float64 {
	switch {
	case bucket > 0:
		return inputMinMagnitude * math.Pow(inputGrowth, float64(bucket))
	case bucket == 0:
		return inputMinMagnitude
	default:
		return -inputMinMagnitude * math.Pow(inputGrowth, float64(-bucket-1))
	}
}

// InputDistribution is the values one input took over a period: how many fell in
// each grid bucket, and their running mean and variance.
type InputDistribution struct {
	Buckets map[int]int `json:"buckets"`
	Stat    FeatureStat `json:"stat"`
}

func (d *InputDistribution) observe(x float64) {
	if d.Buckets == nil {
		d.Buckets = map[int]int{}
	}
	d.Buckets[inputBucket(x)]++
	d.Stat.observe(x)
}

// add folds another period's values into this one.
func (d *InputDistribution) add(other InputDistribution) {
	if d.Buckets == nil {
		d.Buckets = make(map[int]int, len(other.Buckets))
	}
	for bucket, count := range other.Buckets {
		d.Buckets[bucket] += count
	}
	d.Stat.add(other.Stat)
}

// add combines two running summaries as if their values had been observed together.
func (f *FeatureStat) add(other FeatureStat) {
	if other.Count == 0 {
		return
	}
	if f.Count == 0 {
		*f = other
		return
	}
	total := float64(f.Count + other.Count)
	delta := other.Mean - f.Mean
	f.M2 += other.M2 + delta*delta*float64(f.Count)*float64(other.Count)/total
	f.Mean += delta * float64(other.Count) / total
	f.Count += other.Count
}

// ModelInputs is one period's input distributions for a model.
type ModelInputs struct {
	Org       string                       `json:"org"`
	Workspace string                       `json:"workspace"`
	Name      string                       `json:"name"`
	Period    string                       `json:"period"`
	Features  map[string]InputDistribution `json:"features"`
}

// inputsKey addresses a model's inputs document for a period. The period is one of
// a closed set of spellings, none containing the separator, so it is always the
// text after the last one whatever the model is called.
func inputsKey(org, workspace, model, period string) string {
	return store.Key(org, workspace, model) + "@" + period
}

func readInputs(ctx context.Context, s store.Store, org, workspace, model, period string) (ModelInputs, bool, error) {
	return store.GetDoc[ModelInputs](ctx, s, InputsCollection, inputsKey(org, workspace, model, period))
}

// observeInputs adds one prediction's inputs to a period's document.
func observeInputs(ctx context.Context, s store.Store, org, workspace, model, period string, values map[string]float64) error {
	inputs, found, err := readInputs(ctx, s, org, workspace, model, period)
	if err != nil {
		return err
	}
	if !found {
		inputs = ModelInputs{Org: org, Workspace: workspace, Name: model, Period: period}
	}
	if inputs.Features == nil {
		inputs.Features = make(map[string]InputDistribution, len(values))
	}
	for name, value := range values {
		distribution := inputs.Features[name]
		distribution.observe(value)
		inputs.Features[name] = distribution
	}
	return store.PutDoc(ctx, s, InputsCollection, inputsKey(org, workspace, model, period), inputs)
}

// snapshotInputBaseline keeps the inputs seen so far as what later ones are measured
// against. A model that has scored nothing with inputs yet has nothing to keep, and
// its report says its baseline carries no inputs.
func snapshotInputBaseline(ctx context.Context, s store.Store, org, workspace, model string) error {
	inputs, found, err := readInputs(ctx, s, org, workspace, model, inputsAll)
	if err != nil || !found {
		return err
	}
	inputs.Period = inputsBaseline
	return store.PutDoc(ctx, s, InputsCollection, inputsKey(org, workspace, model, inputsBaseline), inputs)
}

// deleteInputs removes a model's inputs documents for the given periods.
func deleteInputs(ctx context.Context, s store.Store, org, workspace, model string, periods ...string) error {
	for _, period := range periods {
		if err := s.Delete(ctx, InputsCollection, inputsKey(org, workspace, model, period)); err != nil {
			return err
		}
	}
	return nil
}

// inputsOver is each input's distribution over the days given, added together.
// A day on which the model scored nothing with inputs has no document.
func inputsOver(ctx context.Context, s store.Store, org, workspace, model string, days []string) (map[string]InputDistribution, error) {
	total := map[string]InputDistribution{}
	for _, day := range days {
		inputs, found, err := readInputs(ctx, s, org, workspace, model, day)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		for name, distribution := range inputs.Features {
			sum := total[name]
			sum.add(distribution)
			total[name] = sum
		}
	}
	return total, nil
}

// stabilityGroups is the most groups of about equal baseline share an input's
// values are cut into. A small sample is cut into fewer, so that each group can
// expect enough observations for the index to mean something.
const stabilityGroups = 10

// significantShift is the population stability index above which a distribution is
// conventionally said to have shifted: under 0.1 stable, up to 0.25 moderate.
const significantShift = 0.25

// stabilityCuts partitions the grid by the baseline: each cut is the last bucket of
// a group, and the groups each hold about an equal share of the baseline's values,
// as near as whole buckets allow. The first group reaches down from its cut without limit
// and the last reaches up from the final cut, so a value outside everything the
// baseline saw still lands in a group. An input with fewer distinct buckets than
// groups gets fewer groups.
//
// A baseline that sat in one bucket is a constant, and there is no spread to cut.
// It gets three groups: below it, it, and above it. Anything that is not that value
// is then a move, as an unseen category would be.
func stabilityCuts(baseline map[int]int, groups int) []int {
	buckets := make([]int, 0, len(baseline))
	total := 0
	for bucket, count := range baseline {
		if count > 0 {
			buckets = append(buckets, bucket)
			total += count
		}
	}
	sort.Ints(buckets)
	switch len(buckets) {
	case 0:
		return nil
	case 1:
		return []int{buckets[0] - 1, buckets[0]}
	}
	var cuts []int
	seen, next := 0, 1
	for _, bucket := range buckets[:len(buckets)-1] {
		seen += baseline[bucket]
		if seen*groups >= next*total {
			cuts = append(cuts, bucket)
			next = seen*groups/total + 1
		}
	}
	return cuts
}

// groupCounts counts a distribution's values by the groups the cuts define.
func groupCounts(buckets map[int]int, cuts []int) []int {
	counts := make([]int, len(cuts)+1)
	for bucket, count := range buckets {
		counts[sort.SearchInts(cuts, bucket)] += count
	}
	return counts
}

// stabilityIndex is the population stability index of cur against base over the
// same groups: the sum over groups of (cur share − base share) · ln(cur share /
// base share). It is undefined when either side is empty. A small floor on each
// share keeps an empty group from making the logarithm infinite.
func stabilityIndex(base, cur []int) (float64, bool) {
	baseTotal, curTotal := 0, 0
	for i := range base {
		baseTotal += base[i]
		curTotal += cur[i]
	}
	if baseTotal == 0 || curTotal == 0 {
		return 0, false
	}
	const floor = 1e-4
	index := 0.0
	for i := range base {
		b := math.Max(float64(base[i])/float64(baseTotal), floor)
		c := math.Max(float64(cur[i])/float64(curTotal), floor)
		index += (c - b) * math.Log(c/b)
	}
	return index, true
}

// FeatureBin is one group of an input's values: where it ends, and the share of
// the baseline and of the reported window that fell in it.
type FeatureBin struct {
	// Upper is the value the group ends at; absent for the last group, which has
	// no upper end.
	Upper         *float64 `json:"upper,omitempty"`
	BaselineShare float64  `json:"baseline_share"`
	Share         float64  `json:"share"`
}

// FeatureDrift reports how far one input's distribution has moved since the
// baseline was captured. A shift in what a model is fed usually shows before the
// shift in what it predicts.
type FeatureDrift struct {
	Feature string `json:"feature"`
	// Count is the input's observations in the reported window.
	Count         int `json:"count"`
	BaselineCount int `json:"baseline_count"`
	// PSI is the population stability index over Bins; absent when the window holds
	// no observations of the input.
	PSI *float64 `json:"psi,omitempty"`
	// PSINoise is the index sampling alone reaches one time in twenty for these two
	// counts and this many groups. It is absent when either side has too few
	// observations to judge at all: about five a group.
	PSINoise *float64     `json:"psi_noise,omitempty"`
	Bins     []FeatureBin `json:"bins"`
	// Drifting is a PSI above 0.25 that is also above PSINoise. A large index from
	// a handful of observations is not a shift.
	Drifting bool `json:"drifting"`
	// The moments describe the two distributions; they do not decide Drifting. Two
	// populations can share a mean and a spread and still differ.
	Mean         float64 `json:"mean"`
	Std          float64 `json:"std"`
	BaselineMean float64 `json:"baseline_mean"`
	BaselineStd  float64 `json:"baseline_std"`
	// MeanShift is |mean − baseline mean| in baseline standard deviations, and
	// VarRatio is std over baseline std; both 0 when the baseline had no spread.
	MeanShift float64 `json:"mean_shift"`
	VarRatio  float64 `json:"var_ratio"`
}

// inputDrift measures every baseline input against the same input now, the one
// that has moved furthest first.
func inputDrift(baseline, current map[string]InputDistribution) []FeatureDrift {
	out := make([]FeatureDrift, 0, len(baseline))
	for name, base := range baseline {
		cur := current[name]
		drift := FeatureDrift{
			Feature: name, Count: cur.Stat.Count, BaselineCount: base.Stat.Count,
			Mean: cur.Stat.Mean, Std: cur.Stat.Std(),
			BaselineMean: base.Stat.Mean, BaselineStd: base.Stat.Std(),
		}
		if drift.BaselineStd > 0 && drift.Count > 0 {
			drift.MeanShift = math.Abs(drift.Mean-drift.BaselineMean) / drift.BaselineStd
			drift.VarRatio = drift.Std / drift.BaselineStd
		}
		cuts := stabilityCuts(base.Buckets,
			stats.StabilityGroups(stabilityGroups, base.Stat.Count, cur.Stat.Count))
		baseCounts, curCounts := groupCounts(base.Buckets, cuts), groupCounts(cur.Buckets, cuts)
		drift.Bins = make([]FeatureBin, len(baseCounts))
		for i := range baseCounts {
			if i < len(cuts) {
				upper := inputBucketUpper(cuts[i])
				drift.Bins[i].Upper = &upper
			}
			drift.Bins[i].BaselineShare = share(baseCounts[i], base.Stat.Count)
			drift.Bins[i].Share = share(curCounts[i], cur.Stat.Count)
		}
		if index, ok := stabilityIndex(baseCounts, curCounts); ok {
			drift.PSI = &index
			if noise, judged := stats.StabilityNoise(len(baseCounts), base.Stat.Count, cur.Stat.Count); judged {
				drift.PSINoise = &noise
				drift.Drifting = index > significantShift && index > noise
			}
		}
		out = append(out, drift)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.PSI != nil && b.PSI != nil && *a.PSI != *b.PSI:
			return *a.PSI > *b.PSI
		case (a.PSI == nil) != (b.PSI == nil):
			return a.PSI != nil
		default:
			return a.Feature < b.Feature
		}
	})
	return out
}

func share(count, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(count) / float64(total)
}

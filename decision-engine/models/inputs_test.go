// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
)

func TestTheInputGridKeepsValuesInOrderAndInsideTheirBucket(t *testing.T) {
	values := []float64{
		-1e20, -4e6, -850, -1, -1e-3, -1e-12, 0, 1e-12, 1e-9, 0.004, 0.5, 1, 300, 850, 52000, 1e15, 1e20,
	}
	previous := math.MinInt
	for _, x := range values {
		bucket := inputBucket(x)
		if bucket < previous {
			t.Fatalf("bucket(%v) = %d, below the %d of a smaller value", x, bucket, previous)
		}
		previous = bucket
		if bucket == inputMaxBucket || bucket == -inputMaxBucket {
			continue // the end buckets hold everything beyond the grid
		}
		// A bucket ends where the next begins: the value sits between the two ends.
		lower, upper := inputBucketUpper(bucket-1), inputBucketUpper(bucket)
		if slack := 1e-9 * math.Abs(x); x < lower-slack || x > upper+slack {
			t.Fatalf("%v is in bucket %d, which runs from %v to %v", x, bucket, lower, upper)
		}
	}
	if inputBucket(1e-12) != 0 || inputBucket(-1e-12) != 0 || inputBucket(0) != 0 {
		t.Fatal("values nearer zero than the grid starts share one bucket")
	}
	if inputBucket(-300) != -inputBucket(300) {
		t.Fatal("the grid is mirrored for negative values")
	}
	if inputBucket(1e20) != inputMaxBucket || inputBucket(1e15) != inputMaxBucket || inputBucket(9e14) >= inputMaxBucket {
		t.Fatalf("the last bucket starts at 1e15: 9e14 → %d, 1e15 → %d", inputBucket(9e14), inputBucket(1e15))
	}
	// Two values a twenty-fifth apart are told apart; two a thousandth apart may not be.
	if inputBucket(700) == inputBucket(700*1.04) {
		t.Fatal("values 4% apart share a bucket")
	}
}

func distributionOf(values ...float64) InputDistribution {
	var d InputDistribution
	for _, x := range values {
		d.observe(x)
	}
	return d
}

func TestABaselineIsCutIntoGroupsOfAboutEqualShare(t *testing.T) {
	var scores []float64
	for i := 0; i < 1100; i++ {
		scores = append(scores, 300+float64(i)*0.5) // 300 to 850, evenly
	}
	spread := distributionOf(scores...)
	drift := inputDrift(
		map[string]InputDistribution{"fico": spread},
		map[string]InputDistribution{"fico": spread},
	)[0]
	if len(drift.Bins) != stabilityGroups {
		t.Fatalf("a spread input has %d groups, want %d", len(drift.Bins), stabilityGroups)
	}
	total := 0.0
	for i, bin := range drift.Bins {
		if bin.BaselineShare < 0.05 || bin.BaselineShare > 0.15 {
			t.Fatalf("group %d holds %.3f of the baseline, want about a tenth", i, bin.BaselineShare)
		}
		if (bin.Upper == nil) != (i == len(drift.Bins)-1) {
			t.Fatalf("only the last group has no upper end; group %d upper = %v", i, bin.Upper)
		}
		if i > 0 && i < len(drift.Bins)-1 && *bin.Upper <= *drift.Bins[i-1].Upper {
			t.Fatalf("group ends are not ascending at %d", i)
		}
		total += bin.BaselineShare
	}
	if math.Abs(total-1) > 1e-9 {
		t.Fatalf("baseline shares sum to %v", total)
	}
	// Measured against itself, nothing has moved.
	if drift.PSI == nil || *drift.PSI != 0 || drift.Drifting {
		t.Fatalf("an input measured against itself: psi=%v drifting=%v", drift.PSI, drift.Drifting)
	}

	// A flag has two values, so two groups.
	flag := distributionOf(0, 0, 0, 0, 0, 0, 0, 1, 1, 1)
	if bins := inputDrift(
		map[string]InputDistribution{"thin_file": flag},
		map[string]InputDistribution{"thin_file": flag},
	)[0].Bins; len(bins) != 2 || bins[0].BaselineShare != 0.7 || bins[1].BaselineShare != 0.3 {
		t.Fatalf("a flag's groups = %+v", bins)
	}
}

// A value far outside anything the baseline saw still lands in a group: the end
// groups have no outer limit.
func TestAValueOutsideTheBaselineRangeIsStillCounted(t *testing.T) {
	var seen, now []float64
	for i := 0; i < 50; i++ {
		seen = append(seen, 600+float64(i)*4) // 600 to 796
	}
	for i := 0; i < 20; i++ {
		now = append(now, 100, 5000)
	}
	baseline, current := distributionOf(seen...), distributionOf(now...)
	drift := inputDrift(
		map[string]InputDistribution{"fico": baseline},
		map[string]InputDistribution{"fico": current},
	)[0]
	shares := 0.0
	for _, bin := range drift.Bins {
		shares += bin.Share
	}
	if math.Abs(shares-1) > 1e-9 {
		t.Fatalf("current shares sum to %v: a value fell outside every group", shares)
	}
	if drift.Bins[0].Share != 0.5 || drift.Bins[len(drift.Bins)-1].Share != 0.5 {
		t.Fatalf("out-of-range values belong to the end groups: %+v", drift.Bins)
	}
	if !drift.Drifting {
		t.Fatalf("a population at the two extremes has shifted: psi=%v", *drift.PSI)
	}
}

// A handful of observations leaves groups empty by chance, and the index that
// produces is large. It is reported, with nothing to judge it against, and the input
// is not called drifting.
func TestAHandfulOfObservationsIsNotCalledAShift(t *testing.T) {
	var seen []float64
	for i := 0; i < 52; i++ {
		seen = append(seen, 600+float64(i)*4)
	}
	baseline := distributionOf(seen...)
	few := inputDrift(
		map[string]InputDistribution{"fico": baseline},
		map[string]InputDistribution{"fico": distributionOf(612, 640, 655, 700, 704, 731, 760, 772, 790)},
	)[0]
	if few.PSI == nil || few.PSINoise != nil || few.Drifting {
		t.Fatalf("nine observations: psi=%v noise=%v drifting=%v", few.PSI, few.PSINoise, few.Drifting)
	}
	// Enough to judge, and drawn from the same range: the index is under the level
	// chance alone reaches, whatever its size.
	var again []float64
	for i := 0; i < 26; i++ {
		again = append(again, 602+float64(i)*8)
	}
	same := inputDrift(
		map[string]InputDistribution{"fico": baseline},
		map[string]InputDistribution{"fico": distributionOf(again...)},
	)[0]
	if same.PSINoise == nil || *same.PSI > *same.PSINoise || same.Drifting {
		t.Fatalf("the same population again: psi=%v noise=%v drifting=%v", *same.PSI, same.PSINoise, same.Drifting)
	}
	if len(same.Bins) != 5 {
		t.Fatalf("26 observations are cut into %d groups, want 5 of about five each", len(same.Bins))
	}
}

// An input that was constant has no spread to cut. Anything that is not that value
// is a move, as a category the baseline never saw would be.
func TestAConstantInputThatStartsToVaryHasShifted(t *testing.T) {
	constant := make([]float64, 200)
	baseline := distributionOf(constant...)
	same := inputDrift(
		map[string]InputDistribution{"prior_default": baseline},
		map[string]InputDistribution{"prior_default": distributionOf(constant...)},
	)[0]
	if same.PSI == nil || *same.PSI != 0 || same.Drifting {
		t.Fatalf("still constant: psi=%v drifting=%v", same.PSI, same.Drifting)
	}
	varying := append(make([]float64, 180), make([]float64, 20)...)
	for i := 180; i < 200; i++ {
		varying[i] = 1
	}
	moved := inputDrift(
		map[string]InputDistribution{"prior_default": baseline},
		map[string]InputDistribution{"prior_default": distributionOf(varying...)},
	)[0]
	if !moved.Drifting || len(moved.Bins) != 3 || moved.Bins[2].Share != 0.1 {
		t.Fatalf("a tenth of applicants now differ: psi=%v bins=%+v", moved.PSI, moved.Bins)
	}
	// The moments cannot say this: a constant baseline has no standard deviation to
	// measure the move in.
	if moved.MeanShift != 0 || moved.VarRatio != 0 {
		t.Fatalf("moments against a constant baseline: shift=%v ratio=%v", moved.MeanShift, moved.VarRatio)
	}
}

func TestSummariesAddAsIfObservedTogether(t *testing.T) {
	first, second := []float64{3, 9, 4, 12}, []float64{100, -5, 7}
	together := distributionOf(append(append([]float64{}, first...), second...)...)
	sum := distributionOf(first...)
	sum.add(distributionOf(second...))
	if sum.Stat.Count != together.Stat.Count ||
		math.Abs(sum.Stat.Mean-together.Stat.Mean) > 1e-9 ||
		math.Abs(sum.Stat.Std()-together.Stat.Std()) > 1e-9 {
		t.Fatalf("added %+v, observed together %+v", sum.Stat, together.Stat)
	}
	if !reflect.DeepEqual(sum.Buckets, together.Buckets) {
		t.Fatalf("buckets: added %v, together %v", sum.Buckets, together.Buckets)
	}
	var empty InputDistribution
	empty.add(distributionOf(first...))
	if empty.Stat != distributionOf(first...).Stat {
		t.Fatalf("adding to nothing = %+v", empty.Stat)
	}
}

// inputBench drives the drift projector from a real event log, so a report can be
// rebuilt from the log and compared.
type inputBench struct {
	t   *testing.T
	ctx context.Context
	log eventlog.Log
	id  identity.Identity
	at  time.Time
	n   int
}

func newInputBench(t *testing.T) *inputBench {
	t.Helper()
	log := eventlog.NewMemory()
	t.Cleanup(func() { _ = log.Close() })
	return &inputBench{
		t: t, ctx: context.Background(), log: log,
		id: identity.Identity{Org: "demo", Workspace: "main", Actor: "builder"},
		at: time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC),
	}
}

func (b *inputBench) emit(stream, typ string, payload any) {
	b.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.log.Append(b.ctx, eventlog.Envelope{
		Org: b.id.Org, Workspace: b.id.Workspace, Actor: b.id.Actor,
		Stream: stream, Type: typ, Time: b.at, Payload: raw,
	}); err != nil {
		b.t.Fatal(err)
	}
}

func (b *inputBench) define() {
	b.emit(events.StreamModels, events.TypeModelDefined, events.ModelDefined{
		Name: "risk", Spec: json.RawMessage(`{"kind":"logistic","coefficients":{"utilization":1}}`),
	})
}

func (b *inputBench) baseline() {
	b.emit(events.StreamModels, events.TypeModelBaselineCaptured, events.ModelBaselineCaptured{Name: "risk"})
}

func (b *inputBench) predict(inputs map[string]float64) {
	b.n++
	features, err := json.Marshal(inputs)
	if err != nil {
		b.t.Fatal(err)
	}
	b.emit(events.StreamDecisions, events.TypeNodeEvaluated, events.NodeEvaluated{
		DecisionID: fmt.Sprintf("d%d", b.n), NodeID: "p", NodeType: events.NodePredict,
		Output: json.RawMessage(fmt.Sprintf(
			`{"risk":{"model":"risk","probability":0.3,"features":%s}}`, features)),
	})
}

func (b *inputBench) nextDay() { b.at = b.at.Add(24 * time.Hour) }

// rebuild replays the log into a fresh store.
func (b *inputBench) rebuild() store.Store {
	b.t.Helper()
	st := store.NewMemory()
	if _, err := projection.New(b.log, st, DriftProjector{}).RebuildTo(b.ctx, 0); err != nil {
		b.t.Fatal(err)
	}
	return st
}

func (b *inputBench) report(st store.Store, windowDays int) DriftReport {
	b.t.Helper()
	report, err := Drift(b.ctx, st, b.id, "risk", windowDays)
	if err != nil {
		b.t.Fatal(err)
	}
	return report
}

func featureNamed(t *testing.T, report DriftReport, name string) FeatureDrift {
	t.Helper()
	for _, feature := range report.Features {
		if feature.Feature == name {
			return feature
		}
	}
	t.Fatalf("no input %q in %+v", name, report.Features)
	return FeatureDrift{}
}

// uniformDraws is a repeatable stream of values in [0, 1).
func uniformDraws(seed uint64) func() float64 {
	state := seed
	return func() float64 {
		state = state*6364136223846793005 + 1442695040888963407
		return float64(state>>11) / float64(1<<53)
	}
}

// The applicants of one day set the baseline. The next day's use far more of their
// credit, and earn what the first day's did.
func TestAnInputThatShiftsShowsInItsStabilityIndexAndOneThatDoesNotStaysLow(t *testing.T) {
	bench := newInputBench(t)
	draw := uniformDraws(11)
	income := func() float64 { // roughly log-normal around 50,000
		z := draw() + draw() + draw() + draw() - 2
		return 50000 * math.Exp(0.6*z)
	}
	bench.define()
	for i := 0; i < 1500; i++ {
		u := draw()
		bench.predict(map[string]float64{"utilization": u * u, "income": income()})
	}
	bench.baseline()
	bench.nextDay()
	for i := 0; i < 1500; i++ {
		u := draw()
		bench.predict(map[string]float64{"utilization": 1 - (1-u)*(1-u), "income": income()})
	}

	st := bench.rebuild()
	day := bench.report(st, 1)
	if !day.HasInputBaseline || len(day.Features) != 2 {
		t.Fatalf("report = %+v", day)
	}
	utilization, earned := featureNamed(t, day, "utilization"), featureNamed(t, day, "income")
	if utilization.PSI == nil || *utilization.PSI <= significantShift || !utilization.Drifting {
		t.Fatalf("utilization shifted, psi = %v", utilization.PSI)
	}
	if earned.PSI == nil || *earned.PSI >= 0.1 || earned.Drifting {
		t.Fatalf("income did not shift, psi = %v", *earned.PSI)
	}
	// 1,500 against 1,500 leaves little to chance: the shift is far past the noise
	// level and the unshifted input is inside it.
	if utilization.PSINoise == nil || *utilization.PSINoise > 0.05 || *earned.PSI > *earned.PSINoise {
		t.Fatalf("noise level %v; income psi %v", utilization.PSINoise, *earned.PSI)
	}
	if utilization.Count != 1500 || utilization.BaselineCount != 1500 {
		t.Fatalf("counts: window %d, baseline %d", utilization.Count, utilization.BaselineCount)
	}
	if day.Features[0].Feature != "utilization" {
		t.Fatalf("the input that moved furthest comes first, got %q", day.Features[0].Feature)
	}
	// The moments describe the same move: mean utilization doubled.
	if utilization.Mean < 0.6 || utilization.BaselineMean > 0.4 || utilization.MeanShift < 1 {
		t.Fatalf("utilization moments = %+v", utilization)
	}
	// The window's groups hold the whole window.
	shares := 0.0
	for _, bin := range utilization.Bins {
		shares += bin.Share
	}
	if math.Abs(shares-1) > 1e-9 {
		t.Fatalf("window shares sum to %v", shares)
	}

	// Over all time the baseline's own day is half of what is measured, so the same
	// shift reads smaller: the windowed view exists to show it undiluted.
	allTime := featureNamed(t, bench.report(st, 0), "utilization")
	if allTime.Count != 3000 || allTime.PSI == nil || *allTime.PSI <= 0 || *allTime.PSI >= *utilization.PSI {
		t.Fatalf("all-time psi = %v over %d, windowed = %v", allTime.PSI, allTime.Count, *utilization.PSI)
	}

	t.Logf("psi: utilization %.3f in the window and %.3f over all time, income %.3f",
		*utilization.PSI, *allTime.PSI, *earned.PSI)

	// A replay rebuilds the same report.
	if again := bench.report(bench.rebuild(), 1); !reflect.DeepEqual(day, again) {
		t.Fatalf("replay differs:\nfirst=%+v\nagain=%+v", day, again)
	}
}

func inputPeriods(t *testing.T, st store.Store) []string {
	t.Helper()
	docs, err := store.ListDocs[ModelInputs](context.Background(), st, InputsCollection, "")
	if err != nil {
		t.Fatal(err)
	}
	periods := make([]string, 0, len(docs))
	for _, doc := range docs {
		periods = append(periods, doc.Period)
	}
	sort.Strings(periods)
	return periods
}

// What a model was fed is evidence about that version of it. A redefinition starts
// again with none, and a baseline captured before anything is scored carries no
// inputs, which the report says instead of showing every input as stable.
func TestARedefinedModelStartsWithNoInputEvidence(t *testing.T) {
	bench := newInputBench(t)
	bench.define()
	bench.predict(map[string]float64{"utilization": 0.2})
	bench.predict(map[string]float64{"utilization": 0.4})
	bench.baseline()
	bench.nextDay()
	bench.predict(map[string]float64{"utilization": 0.9})
	if got, want := inputPeriods(t, bench.rebuild()), []string{"2026-07-01", "2026-07-02", "all", "baseline"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("periods = %v, want %v", got, want)
	}

	bench.define()
	st := bench.rebuild()
	if periods := inputPeriods(t, st); len(periods) != 0 {
		t.Fatalf("a redefined model kept inputs for %v", periods)
	}
	bench.baseline() // before the new version has scored anything
	st = bench.rebuild()
	report := bench.report(st, 0)
	if !report.HasBaseline || report.HasInputBaseline || report.InputsRecorded || report.Features != nil {
		t.Fatalf("report = %+v", report)
	}

	// Scored once: inputs are recorded now, and the baseline still predates them.
	bench.predict(map[string]float64{"utilization": 0.5})
	report = bench.report(bench.rebuild(), 0)
	if !report.InputsRecorded || report.HasInputBaseline || report.Features != nil {
		t.Fatalf("after scoring, before capturing again: %+v", report)
	}
	bench.baseline()
	report = bench.report(bench.rebuild(), 0)
	if !report.HasInputBaseline || len(report.Features) != 1 || report.Features[0].BaselineCount != 1 {
		t.Fatalf("after scoring and capturing again: %+v", report)
	}
}

func TestInputDaysFallOutOfTheWindowWithTheirPredictions(t *testing.T) {
	bench := newInputBench(t)
	bench.define()
	for day := 0; day < maxDailyDays+5; day++ {
		bench.predict(map[string]float64{"utilization": 0.3})
		bench.nextDay()
	}
	st := bench.rebuild()
	periods := inputPeriods(t, st)
	if len(periods) != maxDailyDays+1 { // the days kept, and "all"
		t.Fatalf("%d input documents, want %d", len(periods), maxDailyDays+1)
	}
	if periods[0] != "2026-07-06" {
		t.Fatalf("oldest day kept = %s, want the sixth", periods[0])
	}
	stats, _, err := store.GetDoc[ModelStats](bench.ctx, st, StatsCollection, store.Key("demo", "main", "risk"))
	if err != nil {
		t.Fatal(err)
	}
	for _, period := range periods[:len(periods)-1] {
		if _, kept := stats.Daily[period]; !kept {
			t.Fatalf("inputs kept for %s, a day with no predictions left", period)
		}
	}
	// Everything ever scored is still in the all-time distribution.
	all, _, err := readInputs(bench.ctx, st, "demo", "main", "risk", inputsAll)
	if err != nil || all.Features["utilization"].Stat.Count != maxDailyDays+5 {
		t.Fatalf("all-time count = %d, err %v", all.Features["utilization"].Stat.Count, err)
	}
}

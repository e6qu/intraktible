// SPDX-License-Identifier: AGPL-3.0-or-later

package monitor

import (
	"context"
	"math"
	"testing"

	"github.com/e6qu/intraktible/decision-engine/analytics"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
)

func TestEvaluate(t *testing.T) {
	snap := Snapshot{Metrics: analytics.FlowMetrics{
		Total: 150, Completed: 90, Failed: 10, AvgDurationMS: 120,
		ByDisposition: map[string]int{"approve": 60, "decline": 10, "refer": 30},
	}}
	cases := []struct {
		name           string
		rule           Rule
		wantActual     float64
		wantComputable bool
		wantFiring     bool
	}{
		{"failure rate breaches", Rule{MetricFailureRate, OpGreaterThan, 0.05}, 0.1, true, true},
		{"failure rate within", Rule{MetricFailureRate, OpGreaterThan, 0.2}, 0.1, true, false},
		{"refer rate breaches", Rule{MetricReferRate, OpGreaterThan, 0.25}, 0.3, true, true},
		{"automation below floor", Rule{MetricAutomationRate, OpLessThan, 0.8}, 0.7, true, true},
		{"approve rate", Rule{MetricApproveRate, OpLessThan, 0.5}, 0.6, true, false},
		{"decline rate", Rule{MetricDeclineRate, OpGreaterThan, 0.05}, 0.1, true, true},
		{"avg latency breaches", Rule{MetricAvgLatencyMS, OpGreaterThan, 50}, 120, true, true},
		{"volume floor", Rule{MetricVolume, OpLessThan, 200}, 150, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := Evaluate(snap, c.rule)
			if s.Computable != c.wantComputable || s.Firing != c.wantFiring || s.Actual != c.wantActual {
				t.Fatalf("got %+v, want actual=%v computable=%v firing=%v",
					s, c.wantActual, c.wantComputable, c.wantFiring)
			}
		})
	}
}

func TestEvaluateNoData(t *testing.T) {
	// An unused flow: rates have no denominator and must read as "no data", never firing.
	empty := Snapshot{Metrics: analytics.FlowMetrics{ByDisposition: map[string]int{}}}
	for _, m := range []Metric{MetricFailureRate, MetricReferRate, MetricAutomationRate, MetricAvgLatencyMS, MetricDistributionDrift} {
		s := Evaluate(empty, Rule{Metric: m, Op: OpGreaterThan, Threshold: 0})
		if s.Computable || s.Firing {
			t.Fatalf("%s on empty snapshot: got %+v, want not computable", m, s)
		}
	}
	// Volume is always computable (zero is a real count).
	if s := Evaluate(empty, Rule{Metric: MetricVolume, Op: OpGreaterThan, Threshold: 0}); !s.Computable {
		t.Fatalf("volume should be computable on empty metrics: %+v", s)
	}
}

func TestDistributionDrift(t *testing.T) {
	// Baseline: 70% approve / 10% decline / 20% refer. Current shifts toward refer.
	base := &Baseline{Approve: 0.7, Decline: 0.1, Refer: 0.2, Total: 100}
	snap := Snapshot{
		Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": 50, "decline": 10, "refer": 40}},
		Baseline: base,
	}
	// Shares now 0.5/0.1/0.4 → max drift = |0.4-0.2| = |0.5-0.7| = 0.2.
	st := Evaluate(snap, Rule{Metric: MetricDistributionDrift, Op: OpGreaterThan, Threshold: 0.15})
	if !st.Computable || !st.Firing || st.Actual < 0.199 || st.Actual > 0.201 {
		t.Fatalf("drift should fire at ~0.2: %+v", st)
	}
	// Without a baseline, drift is not computable.
	if s := Evaluate(Snapshot{Metrics: snap.Metrics}, Rule{Metric: MetricDistributionDrift, Op: OpGreaterThan, Threshold: 0}); s.Computable {
		t.Fatalf("drift without a baseline must be not computable: %+v", s)
	}

	rep := ComputeDrift(snap)
	if !rep.HasBaseline || !rep.HasCurrent || rep.MaxDrift < 0.199 || len(rep.Buckets) != 3 {
		t.Fatalf("unexpected drift report: %+v", rep)
	}
	if rep.PSI <= 0 || rep.KL <= 0 {
		t.Fatalf("report should carry PSI/KL: %+v", rep)
	}
}

// A baseline of six decisions and four since: one disposition unseen by chance puts
// the index far past any threshold. That is not a shift, and the rule says why it
// did not fire.
func TestAStabilityRuleDoesNotFireOnAHandfulOfDecisions(t *testing.T) {
	rule := Rule{Metric: MetricDistributionDriftPSI, Op: OpGreaterThan, Threshold: 0.25}
	few := Evaluate(Snapshot{
		Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": 4}},
		Baseline: &Baseline{Approve: 0.5, Decline: 0.17, Refer: 0.33, Total: 6},
	}, rule)
	if !few.Computable || few.Actual <= rule.Threshold || few.Firing || !few.WithinNoise {
		t.Fatalf("ten decisions in all: %+v", few)
	}
	// The same mix over a hundred times the decisions is a shift.
	many := Evaluate(Snapshot{
		Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": 400}},
		Baseline: &Baseline{Approve: 0.5, Decline: 0.17, Refer: 0.33, Total: 600},
	}, rule)
	if !many.Firing || many.WithinNoise {
		t.Fatalf("a thousand decisions in all: %+v", many)
	}
	// An index under its threshold is simply not firing; noise has nothing to add.
	steady := Evaluate(Snapshot{
		Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": 2, "decline": 1, "refer": 1}},
		Baseline: &Baseline{Approve: 0.5, Decline: 0.17, Refer: 0.33, Total: 6},
	}, rule)
	if steady.Firing || steady.WithinNoise {
		t.Fatalf("an index under its threshold: %+v", steady)
	}
}

// The divergence rule is read against the same noise as the index: between two
// samples of one population it is half the index, so it clears the noise level
// about as often, one time in twenty.
func TestADivergenceRuleIsReadAgainstTheSameNoiseAsTheIndex(t *testing.T) {
	rule := Rule{Metric: MetricDistributionDriftKL, Op: OpGreaterThan, Threshold: 0.1}
	few := Evaluate(Snapshot{
		Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": 4}},
		Baseline: &Baseline{Approve: 0.5, Decline: 0.17, Refer: 0.33, Total: 6},
	}, rule)
	if !few.Computable || few.Actual <= rule.Threshold || few.Firing || !few.WithinNoise {
		t.Fatalf("ten decisions in all: %+v", few)
	}
	many := Evaluate(Snapshot{
		Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": 400}},
		Baseline: &Baseline{Approve: 0.5, Decline: 0.17, Refer: 0.33, Total: 600},
	}, rule)
	if !many.Firing || many.WithinNoise {
		t.Fatalf("a thousand decisions in all: %+v", many)
	}

	// Draw a baseline and a current sample from one disposition mix, many times, and
	// count how often each rule would fire with no threshold to hold it back.
	state := uint64(20261231)
	draw := func() float64 {
		state = state*6364136223846793005 + 1442695040888963407
		return float64(state>>11) / float64(1<<53)
	}
	sample := func(n int) (approve, decline, refer int) {
		for i := 0; i < n; i++ {
			switch u := draw(); {
			case u < 0.6:
				approve++
			case u < 0.8:
				decline++
			default:
				refer++
			}
		}
		return approve, decline, refer
	}
	const trials, base, current = 4000, 300, 200
	fired := map[Metric]int{}
	for trial := 0; trial < trials; trial++ {
		a, d, r := sample(base)
		ca, cd, cr := sample(current)
		snap := Snapshot{
			Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": ca, "decline": cd, "refer": cr}},
			Baseline: &Baseline{Approve: float64(a) / base, Decline: float64(d) / base, Refer: float64(r) / base, Total: base},
		}
		for _, metric := range []Metric{MetricDistributionDriftPSI, MetricDistributionDriftKL} {
			if Evaluate(snap, Rule{Metric: metric, Op: OpGreaterThan, Threshold: 0}).Firing {
				fired[metric]++
			}
		}
	}
	for _, metric := range []Metric{MetricDistributionDriftPSI, MetricDistributionDriftKL} {
		rate := float64(fired[metric]) / trials
		t.Logf("%s fired by chance in %.1f%% of trials", metric, 100*rate)
		if rate < 0.03 || rate > 0.08 {
			t.Errorf("%s fired by chance in %.1f%% of trials, want about 5%%", metric, 100*rate)
		}
	}
}

func TestDistributionDriftPSIandKL(t *testing.T) {
	base := &Baseline{Approve: 0.7, Decline: 0.1, Refer: 0.2, Total: 100}
	snap := Snapshot{
		Metrics:  analytics.FlowMetrics{ByDisposition: map[string]int{"approve": 50, "decline": 10, "refer": 40}},
		Baseline: base,
	}
	// PSI = sum (c-b)·ln(c/b) over {0.5/0.7, 0.1/0.1, 0.4/0.2}.
	wantPSI := (0.5-0.7)*math.Log(0.5/0.7) + 0 + (0.4-0.2)*math.Log(0.4/0.2)
	psi := Evaluate(snap, Rule{Metric: MetricDistributionDriftPSI, Op: OpGreaterThan, Threshold: 0})
	if !psi.Computable || math.Abs(psi.Actual-wantPSI) > 1e-9 {
		t.Fatalf("PSI = %+v, want ~%v", psi, wantPSI)
	}
	// KL = sum c·ln(c/b); the decline bucket (0.1→0.1) contributes ln(1)=0.
	wantKL := 0.5*math.Log(0.5/0.7) + 0.4*math.Log(0.4/0.2)
	kl := Evaluate(snap, Rule{Metric: MetricDistributionDriftKL, Op: OpGreaterThan, Threshold: 0})
	if !kl.Computable || math.Abs(kl.Actual-wantKL) > 1e-9 {
		t.Fatalf("KL = %+v, want ~%v", kl, wantKL)
	}
	// Both are not computable without a baseline.
	for _, m := range []Metric{MetricDistributionDriftPSI, MetricDistributionDriftKL} {
		if s := Evaluate(Snapshot{Metrics: snap.Metrics}, Rule{Metric: m, Op: OpGreaterThan, Threshold: 0}); s.Computable {
			t.Fatalf("%s without a baseline must be not computable", m)
		}
	}
	if !MetricDistributionDriftPSI.Valid() || !MetricDistributionDriftKL.Valid() {
		t.Fatal("PSI/KL metrics should be Valid")
	}
}

func TestTransition(t *testing.T) {
	cases := []struct {
		firing, alerting bool
		want             transitionAction
	}{
		{true, false, actionAlert},   // ok -> firing: notify
		{true, true, actionNone},     // still firing: no re-notify
		{false, true, actionResolve}, // firing -> ok: reset
		{false, false, actionNone},   // still ok: nothing
	}
	for _, c := range cases {
		if got := transition(c.firing, c.alerting); got != c.want {
			t.Fatalf("transition(%v,%v)=%v want %v", c.firing, c.alerting, got, c.want)
		}
	}
}

func TestValidation(t *testing.T) {
	if ValidMetric("nope") || !MetricFailureRate.Valid() {
		t.Fatal("ValidMetric")
	}
	if ValidOp("ge") || !OpLessThan.Valid() {
		t.Fatal("ValidOp")
	}
}

// A NaN/Inf threshold compares false against every value, so a monitor with one
// would silently never fire. Define must reject it at the write boundary.
func TestDefineRejectsNonFiniteThreshold(t *testing.T) {
	log, _ := testutil.NewLogStore(t)
	h := NewHandler(log)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "ops"}
	ctx := context.Background()
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, _, err := h.Define(ctx, id, DefineCmd{
			FlowID: "f", Metric: MetricFailureRate, Op: OpGreaterThan, Threshold: bad,
		})
		if err == nil {
			t.Fatalf("Define accepted a non-finite threshold %v", bad)
		}
	}
	// A finite threshold still works.
	if _, _, err := h.Define(ctx, id, DefineCmd{
		FlowID: "f", Metric: MetricFailureRate, Op: OpGreaterThan, Threshold: 0.5,
	}); err != nil {
		t.Fatalf("Define rejected a valid finite threshold: %v", err)
	}
}

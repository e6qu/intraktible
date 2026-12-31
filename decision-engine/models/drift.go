// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/stats"
	"github.com/e6qu/intraktible/platform/store"
)

// driftBuckets is the number of probability deciles tracked for drift.
const driftBuckets = 10

// StatsCollection holds per-model prediction-distribution stats for drift.
const StatsCollection = "decision_model_stats"

// Histogram counts predicted probabilities by decile ([0,0.1), …, [0.9,1.0]).
type Histogram [driftBuckets]int

// bucket maps a probability to its decile index, clamped to [0, driftBuckets-1].
// It is defensive against a NaN/±Inf or out-of-range value (int(NaN) is a large
// negative on amd64/arm64): the result is always a valid index, so a malformed
// probability from an external model can never panic the projector with an
// out-of-range Hist[idx] write.
func bucket(p float64) int {
	if math.IsNaN(p) || p <= 0 {
		return 0
	}
	idx := int(p * driftBuckets)
	if idx >= driftBuckets {
		return driftBuckets - 1
	}
	if idx < 0 {
		return 0
	}
	return idx
}

func (h Histogram) total() int {
	n := 0
	for _, c := range h {
		n += c
	}
	return n
}

// PSI is the Population Stability Index of cur against base over the deciles — the
// standard model-drift metric. It returns ok=false when either side is empty (drift
// is undefined). A small epsilon floors each share so an empty bucket can't blow up
// the log. Rule of thumb: <0.1 stable, 0.1–0.25 moderate shift, >0.25 significant.
func PSI(base, cur Histogram) (float64, bool) {
	return stabilityIndex(base[:], cur[:])
}

// psiNoise is the PSI that sampling alone reaches one time in twenty for these two
// histograms: the deciles either of them uses are the groups. ok is false when
// either holds too few predictions to judge.
func psiNoise(base, cur Histogram) (float64, bool) {
	used := 0
	for i := range base {
		if base[i] > 0 || cur[i] > 0 {
			used++
		}
	}
	return stats.StabilityNoise(used, base.total(), cur.total())
}

// shifted reports whether a PSI is past the threshold and past what sampling alone
// would show. A window of a few predictions leaves deciles empty by chance, and the
// index that produces is large and means nothing.
func shifted(psi, threshold float64, base, cur Histogram) bool {
	noise, judged := psiNoise(base, cur)
	return judged && threshold > 0 && psi > threshold && psi > noise
}

// maxDailyDays caps how many per-day histograms are retained for windowing.
const maxDailyDays = 90

// ModelStats is the materialized per-model prediction distribution: a cumulative
// histogram of predicted probabilities plus per-day histograms (for windowed drift),
// a captured baseline to measure PSI against, and an optional alert threshold.
// Predictions without a probability (e.g. an expression score) are counted but not
// bucketed.
type ModelStats struct {
	Org           string               `json:"org"`
	Workspace     string               `json:"workspace"`
	Name          string               `json:"name"`
	ModelVersion  int                  `json:"model_version,omitempty"`
	Count         int                  `json:"count"`               // predictions seen with a probability
	Hist          Histogram            `json:"hist"`                // cumulative distribution
	Daily         map[string]Histogram `json:"daily,omitempty"`     // day (YYYY-MM-DD) -> histogram
	HasBaseline   bool                 `json:"has_baseline"`        // a baseline was captured
	BaselineHist  Histogram            `json:"baseline_hist"`       // distribution at capture time
	BaselineCount int                  `json:"baseline_count"`      // predictions in the baseline
	Threshold     float64              `json:"threshold,omitempty"` // PSI alert threshold (0 = none)
	Alerting      bool                 `json:"alerting"`            // last-known firing state (scheduler dedup)
	// Actuals reconciles recorded outcomes against the prediction that produced them,
	// bucketed by predicted-probability decile ({positives, negatives}), so live model
	// performance (calibration, accuracy, Brier, realized AUC) is measured from ground
	// truth rather than inferred from the prediction distribution alone.
	Actuals     [driftBuckets]ActualBucket `json:"actuals"`
	ActualCount int                        `json:"actual_count"`
	// ExcludedActualCount is a visible concurrency/audit signal: an actual event
	// attributed to an older model version raced a redefine across replicas. The
	// event remains immutable evidence but is never blended into current metrics.
	ExcludedActualCount int    `json:"excluded_actual_count,omitempty"`
	UpdatedAt           string `json:"updated_at"`
}

// FeatureStat is a feature's running count/mean/variance (Welford's algorithm).
type FeatureStat struct {
	Count int     `json:"count"`
	Mean  float64 `json:"mean"`
	M2    float64 `json:"m2"` // Σ(x-mean)²; variance = M2/Count
}

func (f *FeatureStat) observe(x float64) {
	f.Count++
	d := x - f.Mean
	f.Mean += d / float64(f.Count)
	f.M2 += d * (x - f.Mean)
}

// Std is the population standard deviation (0 with fewer than 2 observations).
func (f FeatureStat) Std() float64 {
	if f.Count < 2 {
		return 0
	}
	return math.Sqrt(f.M2 / float64(f.Count))
}

// ActualBucket counts realized outcomes for a predicted-probability decile.
type ActualBucket struct {
	Pos int `json:"pos"`
	Neg int `json:"neg"`
}

// Firing reports whether the model's PSI over the given window exceeds its
// configured threshold and what sampling alone would show. windowDays > 0 measures
// the most recent day-buckets; 0 uses the cumulative histogram. ok is false when
// drift is undefined (no baseline, no threshold, or an empty side) — the scheduler
// treats that as not firing. It shares the windowing + PSI math with Drift so the
// read endpoint and the scheduler never diverge.
func (st ModelStats) Firing(windowDays int) (psi float64, firing, ok bool) {
	if !st.HasBaseline || st.Threshold <= 0 {
		return 0, false, false
	}
	hist := st.histFor(windowDays)
	psi, ok = PSI(st.BaselineHist, hist)
	if !ok {
		return 0, false, false
	}
	return psi, shifted(psi, st.Threshold, st.BaselineHist, hist), true
}

// histFor returns the histogram to measure drift over: a recent window (latest
// windowDays day-buckets) when windowDays > 0, else the all-time cumulative one.
func (st ModelStats) histFor(windowDays int) Histogram {
	if windowDays > 0 {
		return windowHist(st.Daily, windowDays)
	}
	return st.Hist
}

// DriftReport is the read-side drift view for one model.
type DriftReport struct {
	Model        string    `json:"model"`
	ModelVersion int       `json:"model_version,omitempty"`
	Count        int       `json:"count"`       // predictions in the reported window
	Hist         Histogram `json:"hist"`        // distribution over the window
	WindowDays   int       `json:"window_days"` // 0 = all-time (cumulative)
	HasBaseline  bool      `json:"has_baseline"`
	PSI          *float64  `json:"psi,omitempty"`
	// PSINoise is the PSI sampling alone reaches one time in twenty for the two
	// counts; absent when either holds too few predictions to judge.
	PSINoise  *float64 `json:"psi_noise,omitempty"`
	Threshold float64  `json:"threshold,omitempty"`
	// Firing: PSI exceeds the (set) threshold and PSINoise, computed live.
	Firing   bool `json:"firing"`
	Alerting bool `json:"alerting"` // the drift scheduler has pushed an alert (firing edge crossed)
	// InputsRecorded says this version of the model has recorded what it was scored
	// on. A logistic or boosted model does from its first prediction; an expression
	// or an external model names no inputs, and never does.
	InputsRecorded bool `json:"inputs_recorded"`
	// HasInputBaseline says the baseline carries the model's input distributions. It
	// does not when the baseline was captured before any inputs were recorded;
	// capturing it again once they are measures them.
	HasInputBaseline bool `json:"has_input_baseline"`
	// Features is each input's stability against the baseline over the same window,
	// the one that has moved furthest first. A shift in what a model is fed usually
	// shows before the shift in what it predicts.
	Features []FeatureDrift `json:"features,omitempty"`
}

// DriftProjector folds Predict-node outputs into per-model probability histograms
// and snapshots a baseline on demand. Its counters are non-idempotent, so it relies
// on the projection runtime's exactly-once checkpointing.
type DriftProjector struct{}

func (DriftProjector) Name() string { return "decision_model_stats" }
func (DriftProjector) Collections() []string {
	return []string{StatsCollection, InputsCollection}
}

func (DriftProjector) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	switch e.Type {
	case events.TypeModelDefined:
		return applyModelDefinedStats(ctx, e, s)
	case events.TypeNodeEvaluated:
		return applyPredictNode(ctx, e, s)
	case events.TypeModelBaselineCaptured:
		return applyBaseline(ctx, e, s)
	case events.TypeModelMonitorSet:
		return applyMonitorSet(ctx, e, s)
	case events.TypeModelDriftAlerted:
		return applyDriftAlerting(ctx, e, s, true)
	case events.TypeModelDriftResolved:
		return applyDriftAlerting(ctx, e, s, false)
	case events.TypeModelOutcomeRecorded:
		return applyOutcome(ctx, e, s)
	default:
		return nil
	}
}

// applyModelDefinedStats starts a clean prediction/performance cohort for the new
// immutable model version. A baseline and alerting state cannot carry across changed
// model logic; the operator's threshold is retained as configuration, while all
// evidence is reset.
func applyModelDefinedStats(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	var p events.ModelDefined
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("models: decode definition for stats seq %d: %w", e.Seq, err)
	}
	if p.Name == "" {
		return fmt.Errorf("models: definition for stats seq %d has no model name", e.Seq)
	}
	key := store.Key(e.Org, e.Workspace, p.Name)
	previous, _, err := store.GetDoc[ModelStats](ctx, s, StatsCollection, key)
	if err != nil {
		return err
	}
	next := ModelStats{
		Org: e.Org, Workspace: e.Workspace, Name: p.Name,
		ModelVersion:        previous.ModelVersion + 1,
		Threshold:           previous.Threshold,
		ExcludedActualCount: previous.ExcludedActualCount,
		UpdatedAt:           e.Time.UTC().Format(time.RFC3339),
	}
	// The inputs the previous version was scored on are evidence about that version.
	periods := []string{inputsAll, inputsBaseline}
	for day := range previous.Daily {
		periods = append(periods, day)
	}
	if err := deleteInputs(ctx, s, e.Org, e.Workspace, p.Name, periods...); err != nil {
		return err
	}
	return store.PutDoc(ctx, s, StatsCollection, key, next)
}

// applyOutcome buckets a realized outcome by the predicted-probability decile, so the
// read side can measure calibration and performance from ground truth.
func applyOutcome(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	var p events.ModelOutcomeRecorded
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("models: decode outcome seq %d: %w", e.Seq, err)
	}
	if p.Name == "" || math.IsNaN(p.Probability) || math.IsInf(p.Probability, 0) ||
		p.Probability < 0 || p.Probability > 1 || (p.Label != 0 && p.Label != 1) {
		return fmt.Errorf("models: invalid outcome at seq %d: model=%q probability=%v label=%v",
			e.Seq, p.Name, p.Probability, p.Label)
	}
	idx := bucket(p.Probability)
	key := store.Key(e.Org, e.Workspace, p.Name)
	st, ok, err := store.GetDoc[ModelStats](ctx, s, StatsCollection, key)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("models: outcome for undefined model %q at seq %d", p.Name, e.Seq)
	}
	// ModelVersion was added with authoritative decision lineage. A zero version is
	// a legacy event and replays into the version current at its original position.
	// A non-zero mismatch is a legitimate cross-replica redefine race: preserve a
	// visible exclusion count, but never poison the current cohort.
	if p.ModelVersion > 0 && p.ModelVersion != st.ModelVersion {
		st.ExcludedActualCount++
		st.UpdatedAt = e.Time.UTC().Format(time.RFC3339)
		return store.PutDoc(ctx, s, StatsCollection, key, st)
	}
	if p.Label == 1 {
		st.Actuals[idx].Pos++
	} else {
		st.Actuals[idx].Neg++
	}
	st.ActualCount++
	st.UpdatedAt = e.Time.UTC().Format(time.RFC3339)
	return store.PutDoc(ctx, s, StatsCollection, key, st)
}

// applyDriftAlerting flips a model's last-known firing state (scheduler dedup).
// Alerted and Resolved share the leading {name} field, so one decoder serves both.
func applyDriftAlerting(ctx context.Context, e eventlog.Envelope, s store.Store, alerting bool) error {
	var p events.ModelDriftResolved
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("models: decode drift alert seq %d: %w", e.Seq, err)
	}
	found, err := store.UpdateDoc(ctx, s, StatsCollection, store.Key(e.Org, e.Workspace, p.Name), func(st *ModelStats) {
		st.Alerting = alerting
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("models: drift alert transition for unknown stats %q at seq %d", p.Name, e.Seq)
	}
	return nil
}

// applyPredictNode bumps the histogram for each model named in a Predict node's
// output ({<output>:{score,probability,model}}). Non-predict nodes are ignored.
func applyPredictNode(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	var p events.NodeEvaluated
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("models: decode node_evaluated seq %d: %w", e.Seq, err)
	}
	if p.NodeType != events.NodePredict || len(p.Output) == 0 {
		return nil
	}
	// The predict output is a map of output-key to a prediction object, written by
	// the engine's own Predict node — so an output that will not decode that way is
	// a corrupt or mis-shaped event, not an input variation to absorb. Swallowing it
	// left drift monitoring silently blind: no buckets means "no drift detected",
	// which is indistinguishable from a healthy model and strictly worse than an
	// error. It fails loudly, exactly as the envelope decode above does.
	out := map[string]map[string]any{}
	if err := json.Unmarshal(p.Output, &out); err != nil {
		return fmt.Errorf("models: decode predict output at seq %d: %w", e.Seq, err)
	}
	for _, pred := range out {
		model, _ := pred["model"].(string)
		// Read via toFloat (handles json.Number) rather than a bare float64 assertion,
		// so a probability decoded under UseNumber is not silently dropped.
		prob, hasProb := toFloat(pred["probability"])
		// Skip a non-finite probability (a misbehaving external model can return
		// NaN/±Inf) — it isn't a meaningful decile and must not pollute the histogram.
		if model == "" || !hasProb || math.IsNaN(prob) || math.IsInf(prob, 0) {
			continue
		}
		if err := bumpModel(ctx, e, s, model, bucket(prob), featureValues(pred["features"])); err != nil {
			return err
		}
	}
	return nil
}

// featureValues reads the model's input features attached to a prediction (finite
// numbers only), for covariate-drift folding.
func featureValues(raw any) map[string]float64 {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]float64, len(m))
	for name, v := range m {
		if x, ok := toFloat(v); ok && !math.IsNaN(x) && !math.IsInf(x, 0) {
			out[name] = x
		}
	}
	return out
}

func bumpModel(ctx context.Context, e eventlog.Envelope, s store.Store, model string, idx int, feats map[string]float64) error {
	key := store.Key(e.Org, e.Workspace, model)
	st, ok, err := store.GetDoc[ModelStats](ctx, s, StatsCollection, key)
	if err != nil {
		return err
	}
	if !ok {
		st = ModelStats{Org: e.Org, Workspace: e.Workspace, Name: model}
	}
	st.Hist[idx]++
	st.Count++
	day := e.Time.UTC().Format("2006-01-02")
	if st.Daily == nil {
		st.Daily = map[string]Histogram{}
	}
	d := st.Daily[day]
	d[idx]++
	st.Daily[day] = d
	// A day that falls out of the window takes its inputs with it.
	if err := deleteInputs(ctx, s, e.Org, e.Workspace, model, pruneDaily(st.Daily)...); err != nil {
		return err
	}
	if len(feats) > 0 {
		for _, period := range []string{inputsAll, day} {
			if err := observeInputs(ctx, s, e.Org, e.Workspace, model, period, feats); err != nil {
				return err
			}
		}
	}
	st.UpdatedAt = e.Time.UTC().Format("2006-01-02T15:04:05Z07:00")
	return store.PutDoc(ctx, s, StatsCollection, key, st)
}

// pruneDaily keeps only the most recent maxDailyDays day-buckets (keys are
// lexicographically sortable dates), bounding the doc size on a long-lived model,
// and returns the days it dropped.
func pruneDaily(daily map[string]Histogram) []string {
	if len(daily) <= maxDailyDays {
		return nil
	}
	days := make([]string, 0, len(daily))
	for d := range daily {
		days = append(days, d)
	}
	sort.Strings(days)
	dropped := days[:len(days)-maxDailyDays]
	for _, d := range dropped {
		delete(daily, d)
	}
	return dropped
}

func applyMonitorSet(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	var p events.ModelMonitorSet
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("models: decode monitor seq %d: %w", e.Seq, err)
	}
	// The model may have no predictions yet, so seed the doc if absent.
	key := store.Key(e.Org, e.Workspace, p.Name)
	st, ok, err := store.GetDoc[ModelStats](ctx, s, StatsCollection, key)
	if err != nil {
		return err
	}
	if !ok {
		st = ModelStats{Org: e.Org, Workspace: e.Workspace, Name: p.Name}
	}
	st.Threshold = p.Threshold
	st.UpdatedAt = e.Time.UTC().Format("2006-01-02T15:04:05Z07:00")
	return store.PutDoc(ctx, s, StatsCollection, key, st)
}

func applyBaseline(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	var p events.ModelBaselineCaptured
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("models: decode baseline seq %d: %w", e.Seq, err)
	}
	// Seed the doc if absent, mirroring applyMonitorSet: a baseline captured before
	// the model's first prediction must still record the operator's intent (and
	// HasBaseline) rather than being silently dropped by UpdateDoc's no-op-on-missing.
	key := store.Key(e.Org, e.Workspace, p.Name)
	st, ok, err := store.GetDoc[ModelStats](ctx, s, StatsCollection, key)
	if err != nil {
		return err
	}
	if !ok {
		st = ModelStats{Org: e.Org, Workspace: e.Workspace, Name: p.Name}
	}
	st.BaselineHist = st.Hist
	st.BaselineCount = st.Count
	st.HasBaseline = true
	// Keep each input's distribution too, so what the model is fed is measured
	// against the same moment as what it predicts.
	if err := snapshotInputBaseline(ctx, s, e.Org, e.Workspace, p.Name); err != nil {
		return err
	}
	st.UpdatedAt = e.Time.UTC().Format("2006-01-02T15:04:05Z07:00")
	return store.PutDoc(ctx, s, StatsCollection, key, st)
}

// Drift returns the drift report for a model. windowDays > 0 measures only the most
// recent windowDays day-buckets (a windowed view that surfaces a recent shift the
// cumulative view would dilute); 0 uses the all-time cumulative distribution. PSI is
// computed against the captured baseline, and firing is set when it exceeds a
// configured threshold.
func Drift(ctx context.Context, s store.Store, id identity.Identity, model string, windowDays int) (DriftReport, error) {
	st, ok, err := store.GetDoc[ModelStats](ctx, s, StatsCollection, store.Key(id.Org, id.Workspace, model))
	if err != nil {
		return DriftReport{}, err
	}
	rep := DriftReport{Model: model, WindowDays: windowDays}
	if !ok {
		return rep, nil
	}
	rep.ModelVersion = st.ModelVersion
	hist := st.histFor(windowDays)
	rep.Hist = hist
	rep.Count = hist.total()
	rep.HasBaseline = st.HasBaseline
	rep.Threshold = st.Threshold
	rep.Alerting = st.Alerting
	if st.HasBaseline {
		// PSI is reported whenever a baseline exists (so drift is visible before a
		// threshold is set); firing additionally requires the threshold to be crossed.
		if psi, ok := PSI(st.BaselineHist, hist); ok {
			rep.PSI = &psi
			if noise, judged := psiNoise(st.BaselineHist, hist); judged {
				rep.PSINoise = &noise
			}
			rep.Firing = shifted(psi, st.Threshold, st.BaselineHist, hist)
		}
	}
	all, recorded, err := readInputs(ctx, s, id.Org, id.Workspace, model, inputsAll)
	if err != nil {
		return DriftReport{}, err
	}
	rep.InputsRecorded = recorded
	baseline, found, err := readInputs(ctx, s, id.Org, id.Workspace, model, inputsBaseline)
	if err != nil {
		return DriftReport{}, err
	}
	if !found {
		return rep, nil
	}
	rep.HasInputBaseline = true
	// The same window histFor measures predictions over.
	current := all.Features
	if windowDays > 0 {
		current, err = inputsOver(ctx, s, id.Org, id.Workspace, model, latestDays(st.Daily, windowDays))
		if err != nil {
			return DriftReport{}, err
		}
	}
	rep.Features = inputDrift(baseline.Features, current)
	return rep, nil
}

// latestDays is the most recent windowDays days that have predictions, latest first.
func latestDays(daily map[string]Histogram, windowDays int) []string {
	days := make([]string, 0, len(daily))
	for d := range daily {
		days = append(days, d)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	if len(days) > windowDays {
		days = days[:windowDays]
	}
	return days
}

// windowHist sums the most recent windowDays day-buckets (by date, latest first).
func windowHist(daily map[string]Histogram, windowDays int) Histogram {
	var sum Histogram
	for _, d := range latestDays(daily, windowDays) {
		h := daily[d]
		for i := range sum {
			sum[i] += h[i]
		}
	}
	return sum
}

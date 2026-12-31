// SPDX-License-Identifier: AGPL-3.0-or-later

// Package models hosts predictive models as data and evaluates them deterministically
// — no external runtime, no CGO (the §9 "ONNX serving at scale" non-goal stands).
// A model is a typed spec stored in the registry; Evaluate is a pure function so a
// prediction is reproducible and a decision that uses one stays replayable. The
// decision shell resolves a Predict node's model from the registry, evaluates it,
// and injects the result under predict.<output> (mirroring the Connect/AI nodes).
package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/expr-lang/expr"
)

// ModelKind names the evaluation strategy a model uses. It is a named type (not a
// bare string) so an invalid kind is caught at the boundary, not deep in Evaluate.
type ModelKind string

// Model kinds. The first three evaluate purely over a feature map; "external" is a
// bring-your-own served model — the shell calls an HTTP endpoint (it is not pure,
// so domain.Execute never touches it; the prediction is resolved + recorded like a
// connector, keeping replay stable).
const (
	KindLogistic   ModelKind = "logistic"   // sigmoid(intercept + Σ wᵢ·xᵢ)
	KindGBM        ModelKind = "gbm"        // sum of regression trees (+ base), optional logit link
	KindExpression ModelKind = "expression" // a single expr-lang scoring expression over features
	KindExternal   ModelKind = "external"   // POST features to an HTTP model-serving endpoint
)

// Valid reports whether k is a known model kind.
func (k ModelKind) Valid() bool {
	switch k {
	case KindLogistic, KindGBM, KindExpression, KindExternal:
		return true
	default:
		return false
	}
}

// GBMLink is a GBM model's output link. A named type (not a bare string) so the
// evaluator's `== LinkLogit` branch and Validate range over typed constants: a
// mistyped link such as "Logit" can no longer slip past Validate and silently apply
// the identity link (no sigmoid) at scoring time. Wire-identical to a string, so
// stored ModelDefined events still decode.
type GBMLink string

const (
	LinkNone  GBMLink = ""      // no transform — the raw tree sum is the score
	LinkLogit GBMLink = "logit" // apply a sigmoid to the raw sum (classifier probability)
)

// Valid reports whether l is a supported GBM link.
func (l GBMLink) Valid() bool { return l == LinkNone || l == LinkLogit }

// Spec is a model definition: a kind plus the kind-specific parameters. Unknown
// fields are rejected at decode so a misconfigured model fails loudly.
type Spec struct {
	Kind ModelKind `json:"kind"`

	// logistic
	Intercept    float64            `json:"intercept,omitempty"`
	Coefficients map[string]float64 `json:"coefficients,omitempty"`

	// gbm
	Base  float64 `json:"base,omitempty"`
	Trees []Tree  `json:"trees,omitempty"`
	Link  GBMLink `json:"link,omitempty"` // "logit" applies a sigmoid to the raw sum

	// expression
	Expr string `json:"expr,omitempty"`

	// external (BYO served model): POST the features as JSON to Endpoint and read a
	// {score, probability?} response. The call is egress-guarded by the shell.
	Endpoint  string `json:"endpoint,omitempty"`
	TimeoutMs int    `json:"timeout_ms,omitempty"`

	// Reference is, for a logistic model, the feature values of the applicant a
	// contribution is measured against, usually the training means. A feature
	// without one is measured against zero.
	Reference map[string]float64 `json:"reference,omitempty"`
	// Calibration and Scaling apply to a model whose score is a log-odds: a logistic
	// model, or a gbm with the logit link.
	Calibration *ScoreCalibration `json:"calibration,omitempty"`
	Scaling     *Scaling          `json:"scaling,omitempty"`
}

// ScoreCalibration corrects a model whose probabilities are too confident or not
// confident enough. It maps the raw log-odds z to Slope·z + Offset before the
// sigmoid. Slope is above zero, so the order of two applicants never changes.
type ScoreCalibration struct {
	Slope  float64 `json:"slope"`
	Offset float64 `json:"offset"`
}

// Scaling expresses a probability as points, the way a credit score reads. The odds
// are those against the modeled event: for a model of default, good-to-bad. An
// applicant at BaseOdds scores BasePoints, and every doubling of the odds adds PDO.
type Scaling struct {
	BasePoints float64 `json:"base_points"`
	BaseOdds   float64 `json:"base_odds"`
	PDO        float64 `json:"pdo"`
}

// points is the score of an applicant whose log-odds of the modeled event is z.
func (s Scaling) points(z float64) float64 {
	return s.BasePoints - s.PDO/math.Ln2*(z+math.Log(s.BaseOdds))
}

// Tree is a binary regression tree: a leaf carries Value; a split sends the row to
// Left when feature < Threshold, else Right. Cover is the number of training rows
// that reached the node. A trained tree records it on every node, and it is what
// lets a prediction be attributed to the features on its path.
type Tree struct {
	Leaf      bool    `json:"leaf,omitempty"`
	Value     float64 `json:"value,omitempty"`
	Feature   string  `json:"feature,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
	Cover     int     `json:"cover,omitempty"`
	Left      *Tree   `json:"left,omitempty"`
	Right     *Tree   `json:"right,omitempty"`
}

// Prediction is the model output injected under predict.<output>.
//
// Score is the model's raw output. Probability is present for classifiers (logistic,
// or a gbm with a logit link) and is calibrated when the model carries a
// calibration. Points is present when the model carries a scaling.
//
// Contributions says how the applicant came to that probability: Baseline is the
// log-odds of the reference applicant, each contribution is what one feature's
// value moved it by, and together they are the log-odds of Probability. A logistic
// model always has them; a gbm has them when its trees record their cover.
type Prediction struct {
	Score         float64            `json:"score"`
	Probability   *float64           `json:"probability,omitempty"`
	Points        *float64           `json:"points,omitempty"`
	Baseline      *float64           `json:"baseline,omitempty"`
	Contributions map[string]float64 `json:"contributions,omitempty"`
}

// ParseSpec strictly decodes a model spec (rejecting unknown fields).
func ParseSpec(raw json.RawMessage) (Spec, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s Spec
	if err := dec.Decode(&s); err != nil {
		return Spec{}, fmt.Errorf("models: spec: %w", err)
	}
	return s, nil
}

// Validate checks a spec is well-formed for its kind (cheap, structural).
func (s Spec) Validate() error {
	if err := s.noForeignFields(); err != nil {
		return err
	}
	switch s.Kind {
	case KindLogistic:
		if len(s.Coefficients) == 0 {
			return fmt.Errorf("models: logistic model needs coefficients")
		}
	case KindGBM:
		if len(s.Trees) == 0 {
			return fmt.Errorf("models: gbm model needs at least one tree")
		}
		for i := range s.Trees {
			if err := s.Trees[i].validate(); err != nil {
				return fmt.Errorf("models: gbm tree %d: %w", i, err)
			}
		}
		if !s.Link.Valid() {
			return fmt.Errorf("models: gbm link %q is not supported (logit only)", string(s.Link))
		}
	case KindExpression:
		if s.Expr == "" {
			return fmt.Errorf("models: expression model needs an expr")
		}
	case KindExternal:
		if !strings.HasPrefix(s.Endpoint, "http://") && !strings.HasPrefix(s.Endpoint, "https://") {
			return fmt.Errorf("models: external model needs an http(s) endpoint")
		}
	default:
		return fmt.Errorf("models: unknown model kind %q (logistic|gbm|expression|external)", s.Kind)
	}
	return s.validateTransforms()
}

// validateTransforms checks the reference, calibration, and scaling. The last two
// are arithmetic on a log-odds, so a model that does not output one cannot carry
// them.
func (s Spec) validateTransforms() error {
	for name, value := range s.Reference {
		if _, ok := s.Coefficients[name]; !ok {
			return fmt.Errorf("models: reference names %q, which is not a feature of the model", name)
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("models: reference for %q must be finite", name)
		}
	}
	if s.Calibration == nil && s.Scaling == nil {
		return nil
	}
	if !s.logOdds() {
		return fmt.Errorf("models: calibration and scaling need a model whose score is a log-odds (logistic, or gbm with the logit link)")
	}
	if c := s.Calibration; c != nil {
		if !(c.Slope > 0) || math.IsInf(c.Slope, 0) || math.IsNaN(c.Offset) || math.IsInf(c.Offset, 0) {
			return fmt.Errorf("models: calibration needs a finite slope above 0 and a finite offset")
		}
	}
	if sc := s.Scaling; sc != nil {
		if !(sc.PDO > 0) || math.IsInf(sc.PDO, 0) {
			return fmt.Errorf("models: scaling needs a finite pdo above 0")
		}
		if !(sc.BaseOdds > 0) || math.IsInf(sc.BaseOdds, 0) {
			return fmt.Errorf("models: scaling needs finite base_odds above 0")
		}
		if math.IsNaN(sc.BasePoints) || math.IsInf(sc.BasePoints, 0) {
			return fmt.Errorf("models: scaling needs finite base_points")
		}
	}
	return nil
}

// logOdds reports whether the model's raw score is the log-odds of an event.
func (s Spec) logOdds() bool {
	return s.Kind == KindLogistic || (s.Kind == KindGBM && s.Link == LinkLogit)
}

// noForeignFields rejects a spec carrying a field that belongs to a DIFFERENT kind
// (e.g. a stale "endpoint" left on a logistic model after flipping its kind). The
// strict decode already rejects unknown fields; this rejects known-but-wrong-kind
// ones so a misconfiguration fails loudly instead of silently POSTing to a
// forgotten endpoint / ignoring dead config. (Scalar fields with a zero default —
// Intercept/Base/Link/TimeoutMs — can't be told apart from unset, so are not
// checked; the structural fields below are the ones that bite.)
func (s Spec) noForeignFields() error {
	if s.Kind != KindLogistic && len(s.Coefficients) > 0 {
		return fmt.Errorf("models: %q model must not set logistic coefficients", s.Kind)
	}
	if s.Kind != KindGBM && len(s.Trees) > 0 {
		return fmt.Errorf("models: %q model must not set gbm trees", s.Kind)
	}
	if s.Kind != KindExpression && s.Expr != "" {
		return fmt.Errorf("models: %q model must not set an expression expr", s.Kind)
	}
	if s.Kind != KindExternal && s.Endpoint != "" {
		return fmt.Errorf("models: %q model must not set an external endpoint", s.Kind)
	}
	if s.Kind != KindLogistic && len(s.Reference) > 0 {
		return fmt.Errorf("models: %q model must not set a logistic reference", s.Kind)
	}
	return nil
}

func (t *Tree) validate() error {
	if t == nil {
		return fmt.Errorf("nil node")
	}
	if t.Cover < 0 {
		return fmt.Errorf("cover must not be negative")
	}
	if t.Leaf {
		return nil
	}
	if t.Feature == "" {
		return fmt.Errorf("split needs a feature")
	}
	if t.Left == nil || t.Right == nil {
		return fmt.Errorf("split needs left and right children")
	}
	if err := t.Left.validate(); err != nil {
		return err
	}
	return t.Right.validate()
}

// Evaluate runs the model over the feature map and returns its prediction. It is a
// pure, deterministic function (no clock, no I/O), so a recorded prediction replays
// identically. A coefficient/feature referenced but absent fails loudly.
// FeatureNames returns the input features a model reads: a logistic model's
// coefficient keys and a GBM's tree split features (sorted, de-duplicated). It is
// empty for expression/external kinds (their inputs aren't statically enumerable),
// so covariate-drift tracking simply has nothing to fold for them.
func (s Spec) FeatureNames() []string {
	set := map[string]struct{}{}
	switch s.Kind {
	case KindLogistic:
		for name := range s.Coefficients {
			set[name] = struct{}{}
		}
	case KindGBM:
		for i := range s.Trees {
			s.Trees[i].collectFeatures(set)
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// collectFeatures adds a tree's split features to set (leaves carry none).
func (t *Tree) collectFeatures(set map[string]struct{}) {
	if t == nil || t.Leaf {
		return
	}
	if t.Feature != "" {
		set[t.Feature] = struct{}{}
	}
	t.Left.collectFeatures(set)
	t.Right.collectFeatures(set)
}

func Evaluate(s Spec, features map[string]any) (Prediction, error) {
	var (
		pred Prediction
		err  error
	)
	switch s.Kind {
	case KindLogistic:
		pred, err = evalLogistic(s, features)
	case KindGBM:
		pred, err = evalGBM(s, features)
	case KindExpression:
		pred, err = evalExpression(s, features)
	case KindExternal:
		return Prediction{}, fmt.Errorf("models: external models are served over HTTP and cannot be evaluated in the core")
	default:
		return Prediction{}, fmt.Errorf("models: unknown model kind %q", s.Kind)
	}
	if err != nil {
		return Prediction{}, err
	}
	pred = s.transform(pred)
	return pred, finitePrediction(pred)
}

// transform applies the model's calibration and scaling to a raw prediction. The
// contributions move with the probability: a calibration multiplies each by its
// slope and shifts the baseline, so they still add up to the log-odds reported.
func (s Spec) transform(pred Prediction) Prediction {
	if !s.logOdds() {
		return pred
	}
	z := pred.Score
	if c := s.Calibration; c != nil {
		z = c.Slope*z + c.Offset
		p := sigmoid(z)
		pred.Probability = &p
		if pred.Baseline != nil {
			baseline := c.Slope**pred.Baseline + c.Offset
			pred.Baseline = &baseline
			for name, value := range pred.Contributions {
				pred.Contributions[name] = c.Slope * value
			}
		}
	}
	if s.Scaling != nil {
		points := s.Scaling.points(z)
		pred.Points = &points
	}
	return pred
}

// finitePrediction rejects a NaN/±Inf score or probability: a huge intercept,
// overflowing tree sum, or a scoring expression like `x*1e308 + y*1e308` can produce
// a non-finite result that, recorded, would poison downstream branching and the
// drift histogram. The external path already guards this at its HTTP boundary; this
// is the same guard for the in-core kinds.
func finitePrediction(p Prediction) error {
	if math.IsNaN(p.Score) || math.IsInf(p.Score, 0) {
		return fmt.Errorf("models: model produced a non-finite score")
	}
	if p.Probability != nil && (math.IsNaN(*p.Probability) || math.IsInf(*p.Probability, 0)) {
		return fmt.Errorf("models: model produced a non-finite probability")
	}
	if p.Points != nil && (math.IsNaN(*p.Points) || math.IsInf(*p.Points, 0)) {
		return fmt.Errorf("models: model produced a non-finite number of points")
	}
	return nil
}

func evalLogistic(s Spec, features map[string]any) (Prediction, error) {
	// Sum in sorted key order: Go randomizes map iteration and float addition is
	// non-associative, so an unordered sum could differ in the last bits between two
	// evaluations of the same model — breaking the "replays identically" contract and,
	// at a threshold boundary, flipping the outcome. The GBM/expression paths already
	// iterate ordered slices.
	names := make([]string, 0, len(s.Coefficients))
	for name := range s.Coefficients {
		names = append(names, name)
	}
	sort.Strings(names)
	z := s.Intercept
	baseline := s.Intercept
	contributions := make(map[string]float64, len(names))
	for _, name := range names {
		x, err := feature(features, name)
		if err != nil {
			return Prediction{}, err
		}
		weight := s.Coefficients[name]
		z += weight * x
		// What the model says of the reference applicant goes to the baseline, and
		// what this applicant's difference from them adds goes to the feature.
		baseline += weight * s.Reference[name]
		contributions[name] = weight * (x - s.Reference[name])
	}
	p := sigmoid(z)
	return Prediction{Score: z, Probability: &p, Baseline: &baseline, Contributions: contributions}, nil
}

func evalGBM(s Spec, features map[string]any) (Prediction, error) {
	raw := s.Base
	attribute := s.Link == LinkLogit && s.covered()
	baseline := s.Base
	var contributions map[string]float64
	if attribute {
		contributions = map[string]float64{}
	}
	for i := range s.Trees {
		v, err := s.Trees[i].eval(features, contributions)
		if err != nil {
			return Prediction{}, fmt.Errorf("models: gbm tree %d: %w", i, err)
		}
		raw += v
		if attribute {
			baseline += s.Trees[i].expected()
		}
	}
	if s.Link != LinkLogit {
		return Prediction{Score: raw}, nil
	}
	p := sigmoid(raw)
	pred := Prediction{Score: raw, Probability: &p}
	if attribute {
		pred.Baseline, pred.Contributions = &baseline, contributions
	}
	return pred, nil
}

// covered reports whether every node of every tree records its cover, which is what
// attribution needs. A tree written by hand usually does not.
func (s Spec) covered() bool {
	for i := range s.Trees {
		if !s.Trees[i].covered() {
			return false
		}
	}
	return true
}

func (t *Tree) covered() bool {
	if t.Cover <= 0 {
		return false
	}
	return t.Leaf || (t.Left.covered() && t.Right.covered())
}

// expected is the mean output of the training rows that reached the node: the
// cover-weighted mean of the leaves under it.
func (t *Tree) expected() float64 {
	if t.Leaf {
		return t.Value
	}
	return (float64(t.Left.Cover)*t.Left.expected() + float64(t.Right.Cover)*t.Right.expected()) /
		float64(t.Left.Cover+t.Right.Cover)
}

// eval walks the row down the tree to a leaf. With contributions given, each split
// on the way is credited with the change it made to the expected output, from the
// node's to that of the child the row moved to. The credits of a tree add up to its
// leaf value less its root's expected output.
func (t *Tree) eval(features map[string]any, contributions map[string]float64) (float64, error) {
	if t.Leaf {
		return t.Value, nil
	}
	x, err := feature(features, t.Feature)
	if err != nil {
		return 0, err
	}
	next := t.Right
	if x < t.Threshold {
		next = t.Left
	}
	if contributions != nil {
		contributions[t.Feature] += next.expected() - t.expected()
	}
	return next.eval(features, contributions)
}

func evalExpression(s Spec, features map[string]any) (Prediction, error) {
	// DisableBuiltin(now) keeps an expression model a pure function of its features —
	// no wall clock — so the prediction replays identically (mirrors domain execution).
	program, err := expr.Compile(s.Expr, expr.Env(features), expr.DisableBuiltin("now"))
	if err != nil {
		return Prediction{}, fmt.Errorf("models: compile expression: %w", err)
	}
	out, err := expr.Run(program, features)
	if err != nil {
		return Prediction{}, fmt.Errorf("models: run expression: %w", err)
	}
	score, ok := toFloat(out)
	if !ok {
		return Prediction{}, fmt.Errorf("models: expression did not evaluate to a number (got %T)", out)
	}
	return Prediction{Score: score}, nil
}

func sigmoid(z float64) float64 { return 1 / (1 + math.Exp(-z)) }

// feature reads a numeric feature by name, failing loudly when it is absent or
// non-numeric (a model must not silently score on missing data).
func feature(features map[string]any, name string) (float64, error) {
	v, ok := features[name]
	if !ok {
		return 0, fmt.Errorf("models: feature %q is missing from the input", name)
	}
	f, ok := toFloat(v)
	if !ok {
		return 0, fmt.Errorf("models: feature %q is not numeric (got %T)", name, v)
	}
	return f, nil
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

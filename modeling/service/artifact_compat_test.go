// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
)

// artifactContentBeforeBoostedRuntime is a training artifact's content exactly as
// the release before the boosted runtime serialized it: no trees, no calibration,
// no calibration error, and a constant feature whose coefficient of zero is written
// out. Its bytes are what that artifact's hash and signature cover.
const artifactContentBeforeBoostedRuntime = `{"model_spec":{"kind":"logistic","intercept":0.4874151224261063,"coefficients":{"x":3.2276710080847577}},"training_report":{"rows":40,"positives":22,"features":["constant","x"],"iterations":50,"train_log_loss":0.41892378133266267,"folds":2,"cv_auc":0.8879166666666667,"cv_log_loss":0.4256729205776045,"cv_accuracy":0.8,"importance":[{"feature":"x","coefficient":3.2276710080847577,"importance":1},{"feature":"constant","coefficient":0,"importance":0}]},"evaluation_report":{"rows":40,"positives":22,"threshold":0.5,"optimal_threshold":0.6921483336091077,"optimal_expected_cost":0.1,"auc":0.8888888888888888,"log_loss":0.41892378133266267,"brier":0.12603293045774294,"accuracy":0.8,"accuracy_ci":{"lower":0.652426936536005,"upper":0.895000102745623},"confusion":{"true_positive":18,"true_negative":14,"false_positive":4,"false_negative":4},"calibration":[{"lower_bound":0,"upper_bound":0.1,"count":4,"mean_score":0.0712440499833312,"observed_rate":0.5},{"lower_bound":0.1,"upper_bound":0.2,"count":6,"mean_score":0.14834565854536227,"observed_rate":0},{"lower_bound":0.2,"upper_bound":0.3,"count":2,"mean_score":0.24482231163233312,"observed_rate":0},{"lower_bound":0.3,"upper_bound":0.4,"count":4,"mean_score":0.3456437390578308,"observed_rate":0.25},{"lower_bound":0.4,"upper_bound":0.5,"count":2,"mean_score":0.4605523839106654,"observed_rate":0.5},{"lower_bound":0.5,"upper_bound":0.6,"count":2,"mean_score":0.5410692684955359,"observed_rate":0},{"lower_bound":0.6,"upper_bound":0.7,"count":4,"mean_score":0.6558228230420566,"observed_rate":0.5},{"lower_bound":0.7,"upper_bound":0.8,"count":2,"mean_score":0.7563827756223176,"observed_rate":1},{"lower_bound":0.8,"upper_bound":0.9,"count":6,"mean_score":0.8524702744562139,"observed_rate":1},{"lower_bound":0.9,"upper_bound":1,"count":8,"mean_score":0.9453637105447183,"observed_rate":1}],"segments":[],"intersections":[],"temporal":[{"period":"0001-01","count":40,"accuracy":0.8,"brier":0.12603293045774294}],"leakage_findings":[],"passed_leakage_checks":true},"request":{"model_name":"credit-risk-v1","snapshot_id":"snapshot-training","runtime":"intraktible-logistic/v1","code_revision":"git:abc123","parameters":{"iterations":50,"learning_rate":0.2,"folds":2},"seed":17,"idempotency_key":""},"snapshot_hash":"rows-hash"}`

// An artifact is verified by serializing its stored content again and comparing the
// hash, at every promotion. A field added to that content must therefore leave an
// older artifact's bytes exactly as they were, or every model trained before the
// change would stop verifying and could no longer be promoted.
func TestAnArtifactPublishedBeforeTheBoostedRuntimeStillVerifies(t *testing.T) {
	hash := sha256.Sum256([]byte(artifactContentBeforeBoostedRuntime))
	publicKey, privateKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := json.Marshal(map[string]any{
		"content":    json.RawMessage(artifactContentBeforeBoostedRuntime),
		"hash":       hex.EncodeToString(hash[:]),
		"signature":  base64.RawURLEncoding.EncodeToString(ed25519.Sign(privateKey, hash[:])),
		"public_key": base64.RawURLEncoding.EncodeToString(publicKey),
	})
	if err != nil {
		t.Fatal(err)
	}
	var blob artifactBlob
	if err := json.Unmarshal(stored, &blob); err != nil {
		t.Fatal(err)
	}
	if err := verifyArtifactBlob(blob); err != nil {
		t.Fatalf("an artifact from before the change no longer verifies: %v", err)
	}
	// The guard is only worth having if it would catch a change: content that does
	// differ must be refused.
	blob.Content.TrainingReport.Trees = 3
	if err := verifyArtifactBlob(blob); err == nil {
		t.Fatal("content that changed still verified")
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/server"
)

// specHost serves model-spec artifacts over TLS, as a build pipeline's object
// store does.
type specHost struct {
	server *httptest.Server
	bytes  map[string][]byte
}

func newSpecHost(t *testing.T) *specHost {
	t.Helper()
	host := &specHost{bytes: map[string][]byte{}}
	host.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, found := host.bytes[r.URL.Path]
		if !found {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(content)
	}))
	t.Cleanup(host.server.Close)
	return host
}

// specArtifact is a registration of the bytes as a model-spec artifact for the
// model, stored on the host.
func (h *specHost) specArtifact(artifactID, model string, content []byte, key ed25519.PrivateKey) map[string]any {
	registration := signedArtifact(artifactID, content, key)
	registration["model_name"] = model
	registration["format"] = "intraktible-model-spec"
	registration["runtime"] = "intraktible/v1"
	registration["storage_ref"] = h.server.URL + "/specs/" + artifactID
	return registration
}

func refusal(t *testing.T, out map[string]any, want string) {
	t.Helper()
	if message, _ := out["error"].(string); !strings.Contains(message, want) {
		t.Fatalf("refusal = %v, want one naming %q", out, want)
	}
}

func TestOnlyAModelWithLineageServesOutsideTheSandbox(t *testing.T) {
	publisher, signing, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS",
		"model-ci="+base64.RawURLEncoding.EncodeToString(publisher))
	host := newSpecHost(t)
	d := boot(t, func(cfg *server.Config) { cfg.ArtifactFetcher = host.server.Client() })
	admin := d.organization("acme", "alice")
	modeler := d.member(admin, "acme", "main", "mona", "editor")
	validator := d.member(admin, "acme", "main", "vera", "approver")

	// A flow that scores with the model, live in the sandbox and in staging.
	flow := d.want(modeler, http.MethodPost, "/v1/flows",
		map[string]any{"slug": "scoring", "name": "Scoring"}, http.StatusCreated)
	flowID, _ := flow["flow_id"].(string)
	d.want(modeler, http.MethodPost, "/v1/flows/"+flowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "p", "type": "predict", "config": map[string]any{"model": "risk", "output": "risk"}},
				{"id": "a", "type": "assignment", "config": map[string]any{
					"assignments": []map[string]any{{"target": "prob", "expr": "predict.risk.probability"}},
				}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"prob"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "p"}, {"from": "p", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated)
	for _, environment := range []string{"sandbox", "staging"} {
		d.want(validator, http.MethodPost, "/v1/flows/"+flowID+"/deployments",
			map[string]any{"environment": environment, "version": 1}, http.StatusCreated)
	}
	// score decides once and reports whether the decision completed and the
	// probability it produced.
	score := func(environment string) (bool, float64) {
		t.Helper()
		status, out := d.do(modeler, http.MethodPost, "/v1/flows/scoring/"+environment+"/decide",
			map[string]any{"data": map[string]any{"x": 0.0}})
		data, _ := out["data"].(map[string]any)
		prob, _ := data["prob"].(float64)
		return status == http.StatusOK && out["status"] == "completed", prob
	}

	// The model is written by hand: intercept 0, so it scores 0.5 at x = 0.
	d.want(modeler, http.MethodPost, "/v1/models", map[string]any{
		"name": "risk",
		"spec": map[string]any{"kind": "logistic", "intercept": 0, "coefficients": map[string]any{"x": 1}},
	}, http.StatusCreated)
	if completed, prob := score("sandbox"); !completed || prob != 0.5 {
		t.Fatalf("the hand-authored model does not serve the sandbox: %v %v", completed, prob)
	}
	if completed, _ := score("staging"); completed {
		t.Fatal("an unapproved model served staging")
	}
	// Independent validation is recorded, and still the model has no way to an
	// approval: nothing says where it came from.
	d.want(validator, http.MethodPost, "/v1/models/risk/validation", map[string]any{
		"dataset": "holdout", "metrics": map[string]any{"auc": 0.8},
		"notes": "Independent holdout review.", "passed": true,
	}, http.StatusOK)
	refusal(t, d.want(modeler, http.MethodPost, "/v1/models/risk/approval-request", nil,
		http.StatusBadRequest), "defined by hand and serves the sandbox only")
	if completed, _ := score("staging"); completed {
		t.Fatal("a hand-authored model served staging")
	}

	// The same model published by the build pipeline: a signed artifact whose
	// bytes are the spec. Its intercept differs, so what serves is identifiable.
	spec := []byte(`{"kind":"logistic","intercept":2,"coefficients":{"x":1}}`)
	d.want(modeler, http.MethodPost, "/v1/modeling/artifacts",
		host.specArtifact("risk-2", "risk", spec, signing), http.StatusAccepted)

	// Nothing is defined on the registrant's word: the platform reads the spec
	// from the bytes it fetches, and only when they are the signed ones.
	refusal(t, d.want(modeler, http.MethodPost, "/v1/modeling/artifacts/risk-2/model", nil,
		http.StatusBadRequest), "answered 404")
	host.bytes["/specs/risk-2"] = []byte(`{"kind":"logistic","intercept":9,"coefficients":{"x":1}}`)
	refusal(t, d.want(modeler, http.MethodPost, "/v1/modeling/artifacts/risk-2/model", nil,
		http.StatusBadRequest), "not the registered")
	// A signed artifact that is not a model spec defines nothing, whatever its
	// format says and whatever its bytes are.
	weights := []byte("opaque model weights")
	opaque := host.specArtifact("risk-onnx", "risk", weights, signing)
	opaque["format"] = "onnx/v1"
	host.bytes["/specs/risk-onnx"] = weights
	d.want(modeler, http.MethodPost, "/v1/modeling/artifacts", opaque, http.StatusAccepted)
	refusal(t, d.want(modeler, http.MethodPost, "/v1/modeling/artifacts/risk-onnx/model", nil,
		http.StatusBadRequest), "holds a model spec")
	host.bytes["/specs/risk-bad"] = weights
	d.want(modeler, http.MethodPost, "/v1/modeling/artifacts",
		host.specArtifact("risk-bad", "risk", weights, signing), http.StatusAccepted)
	d.want(modeler, http.MethodPost, "/v1/modeling/artifacts/risk-bad/model", nil, http.StatusBadRequest)
	model := d.want(modeler, http.MethodGet, "/v1/models/risk", nil, http.StatusOK)
	if model["version"] != 1.0 || model["source"] != nil {
		t.Fatalf("a refused definition changed the model: %v", model)
	}

	host.bytes["/specs/risk-2"] = spec
	d.want(modeler, http.MethodPost, "/v1/modeling/artifacts/risk-2/model", nil, http.StatusOK)
	model = d.want(modeler, http.MethodGet, "/v1/models/risk", nil, http.StatusOK)
	source, _ := model["source"].(map[string]any)
	if model["version"] != 2.0 || source["artifact_id"] != "risk-2" || source["publisher"] != "model-ci" {
		t.Fatalf("the model does not name its source artifact: %v", model)
	}
	registered := d.want(modeler, http.MethodGet, "/v1/modeling/artifacts/risk-2", nil, http.StatusOK)
	if defined, _ := registered["defined_model"].(map[string]any); defined["name"] != "risk" || defined["defined_by"] != "mona" {
		t.Fatalf("the artifact does not say which model it defined: %v", registered["defined_model"])
	}
	// One artifact is one version of the model.
	d.want(modeler, http.MethodPost, "/v1/modeling/artifacts/risk-2/model", nil, http.StatusBadRequest)
	if completed, prob := score("sandbox"); !completed || prob <= 0.8 {
		t.Fatalf("the sandbox does not serve the artifact's spec: %v %v", completed, prob)
	}

	// From here the artifact's stage gates each step, as for a trained model.
	validation := map[string]any{
		"dataset": "holdout", "metrics": map[string]any{"auc": 0.8},
		"notes": "Independent holdout review.", "passed": true, "artifact_id": "risk-2",
	}
	refusal(t, d.want(validator, http.MethodPost, "/v1/models/risk/validation", validation,
		http.StatusBadRequest), "must be validated")
	d.want(validator, http.MethodPost, "/v1/modeling/artifacts/risk-2/stage",
		map[string]any{"stage": "validated", "reason": "Signature and provenance reviewed."}, http.StatusAccepted)
	d.want(validator, http.MethodPost, "/v1/models/risk/validation", validation, http.StatusOK)
	requested := d.want(modeler, http.MethodPost, "/v1/models/risk/approval-request", nil, http.StatusOK)
	approve := map[string]any{"request_id": requested["request_id"], "reason": "Evidence reviewed."}
	refusal(t, d.want(validator, http.MethodPost, "/v1/models/risk/approve", approve,
		http.StatusBadRequest), "must be production")
	if completed, _ := score("staging"); completed {
		t.Fatal("the model served staging before its approval")
	}
	d.want(validator, http.MethodPost, "/v1/modeling/artifacts/risk-2/stage",
		map[string]any{"stage": "production", "reason": "Supply-chain gate passed."}, http.StatusAccepted)
	d.want(validator, http.MethodPost, "/v1/models/risk/approve", approve, http.StatusOK)

	if completed, prob := score("staging"); !completed || prob <= 0.8 {
		t.Fatalf("the approved model does not serve staging from the artifact's spec: %v %v", completed, prob)
	}

	// Its lineage is the artifact; the platform trained nothing and says so by
	// leaving the training chain out.
	lineage := d.want(modeler, http.MethodGet, "/v1/modeling/lineage/models/risk", nil, http.StatusOK)
	artifact, _ := lineage["artifact"].(map[string]any)
	if artifact["artifact_id"] != "risk-2" || artifact["stage"] != "production" || lineage["snapshot"] != nil {
		t.Fatalf("lineage of an artifact-sourced model = %v", lineage)
	}

	// Editing the approved model by hand takes it back to the sandbox.
	d.want(modeler, http.MethodPost, "/v1/models", map[string]any{
		"name": "risk",
		"spec": map[string]any{"kind": "logistic", "intercept": -2, "coefficients": map[string]any{"x": 1}},
	}, http.StatusCreated)
	if completed, _ := score("staging"); completed {
		t.Fatal("a hand edit of an approved model served staging")
	}
	refusal(t, d.want(modeler, http.MethodPost, "/v1/models/risk/approval-request", nil,
		http.StatusBadRequest), "defined by hand")
	refusal(t, d.want(modeler, http.MethodGet, "/v1/modeling/lineage/models/risk", nil,
		http.StatusBadRequest), "defined by hand")
}

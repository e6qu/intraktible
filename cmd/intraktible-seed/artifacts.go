// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// modelPublisher is the name the seeded deployment trusts the model build
// pipeline under.
const modelPublisher = "model-ci"

// artifactHost stands in for the model build pipeline and its object store:
// it signs each model spec it publishes and serves the bytes back when the
// platform fetches them. It runs inside the seeder, so the storage locations
// it hands out are on a reserved example domain that nothing serves; the
// registrations, the platform's fetch-and-hash checks, and the promotions
// recorded in the exported history are the platform's own.
type artifactHost struct {
	public  ed25519.PublicKey
	private ed25519.PrivateKey

	mu    sync.Mutex
	bytes map[string][]byte // storage location -> published bytes
}

func newArtifactHost() *artifactHost {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fatalf("artifact publisher key: %v", err)
	}
	return &artifactHost{public: public, private: private, bytes: map[string][]byte{}}
}

// trustedPublishers is the operator setting that lists this pipeline's key.
func (h *artifactHost) trustedPublishers() string {
	return modelPublisher + "=" + base64.RawURLEncoding.EncodeToString(h.public)
}

// RoundTrip serves a published artifact, as the object store would.
func (h *artifactHost) RoundTrip(request *http.Request) (*http.Response, error) {
	h.mu.Lock()
	content, found := h.bytes[request.URL.String()]
	h.mu.Unlock()
	status := http.StatusOK
	if !found {
		status, content = http.StatusNotFound, nil
	}
	return &http.Response{
		StatusCode: status, Status: http.StatusText(status),
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:  http.Header{"Content-Type": []string{"application/json"}},
		Body:    io.NopCloser(bytes.NewReader(content)),
		Request: request,
	}, nil
}

func hashOf(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		fatalf("marshal artifact evidence: %v", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// publish signs the model's spec as the pipeline's build of it, stores the
// bytes, and returns the registration the model's owner submits.
func (h *artifactHost) publish(m modelSpec, build int, at time.Time) (string, map[string]any) {
	spec, err := json.Marshal(m.spec)
	if err != nil {
		fatalf("marshal model spec %s: %v", m.name, err)
	}
	artifactID := m.name + "-spec-1"
	location := "https://artifacts.demo.example/model-specs/" + m.name + "/1.json"
	h.mu.Lock()
	h.bytes[location] = spec
	h.mu.Unlock()
	sum := sha256.Sum256(spec)
	// A spec is declarative JSON the platform evaluates itself: it ships no
	// code, so its bill of materials and its scan have nothing to list.
	sbom := map[string]any{"artifact": artifactID, "components": []string{}}
	scan := map[string]any{"artifact": artifactID, "findings": []string{}}
	return artifactID, map[string]any{
		"artifact_id": artifactID, "model_name": m.name, "owner_team": "risk-modeling",
		"format": "intraktible-model-spec", "runtime": "intraktible/v1",
		"size_bytes":      len(spec),
		"artifact_hash":   hex.EncodeToString(sum[:]),
		"signature":       base64.RawURLEncoding.EncodeToString(ed25519.Sign(h.private, sum[:])),
		"public_key":      base64.RawURLEncoding.EncodeToString(h.public),
		"storage_ref":     location,
		"source_revision": "git:" + hashOf(m.spec)[:12],
		"build_id":        modelPublisher + "-" + strconv.Itoa(build),
		"sbom_hash":       hashOf(sbom),
		"dependencies":    []any{},
		"vulnerability": map[string]any{
			"scanner": "spec-scan", "scanner_version": "1.4.0",
			"scanned_at": at.UTC().Format(time.RFC3339), "report_hash": hashOf(scan),
		},
		"explanation": map[string]any{
			"local_supported": true, "global_supported": true,
			"method":      "The spec is the model: every coefficient, split, and expression is readable.",
			"limitations": "Explains the scoring arithmetic, not how the parameters were chosen.",
		},
		"purpose":         "credit and fraud risk scoring",
		"retention_until": at.UTC().AddDate(7, 0, 0).Format(time.RFC3339),
	}
}

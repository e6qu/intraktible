// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/server"
)

// signedArtifact is a complete external artifact registration for the bytes,
// signed with the key.
func signedArtifact(artifactID string, content []byte, key ed25519.PrivateKey) map[string]any {
	hash := sha256.Sum256(content)
	return map[string]any{
		"artifact_id": artifactID, "model_name": "risk-v1", "owner_team": "risk",
		"format": "onnx/v1", "runtime": "isolated-serving/v1", "size_bytes": len(content),
		"artifact_hash": hex.EncodeToString(hash[:]),
		"signature":     base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, hash[:])),
		"public_key":    base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey)),
		// Nothing listens here, so no promotion can fetch the bytes.
		"storage_ref":     "https://127.0.0.1:1/models/" + artifactID,
		"source_revision": "git:0123456789ab", "build_id": "build-1",
		"sbom_hash": strings.Repeat("a", 64),
		"vulnerability": map[string]any{
			"scanner": "scanner", "scanner_version": "1.0.0",
			"scanned_at": time.Now().UTC().Format(time.RFC3339), "report_hash": strings.Repeat("b", 64),
		},
		"explanation":     map[string]any{"limitations": "Not platform verified."},
		"purpose":         "model-development",
		"retention_until": time.Now().UTC().Add(365 * 24 * time.Hour).Format(time.RFC3339),
	}
}

func TestAnArtifactSignedByAnUnknownKeyIsRefused(t *testing.T) {
	vendorPublic, vendor, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS",
		"vendor="+base64.RawURLEncoding.EncodeToString(vendorPublic))
	d := boot(t)
	admin := d.organization("acme", "alice")
	modeler := d.member(admin, "acme", "main", "mona", "editor")
	validator := d.member(admin, "acme", "main", "vera", "approver")
	content := []byte("external model bytes")

	// A registration whose signature is valid against the key it carries, by
	// a publisher the operator never listed.
	out := d.want(modeler, http.MethodPost, "/v1/modeling/artifacts",
		signedArtifact("strange-v1", content, stranger), http.StatusBadRequest)
	if message, _ := out["error"].(string); !strings.Contains(message, "does not trust") {
		t.Fatalf("refusal = %v", out)
	}
	d.want(modeler, http.MethodGet, "/v1/modeling/artifacts/strange-v1", nil, http.StatusNotFound)

	d.want(modeler, http.MethodPost, "/v1/modeling/artifacts",
		signedArtifact("vendor-v1", content, vendor), http.StatusAccepted)
	registered := d.want(modeler, http.MethodGet, "/v1/modeling/artifacts/vendor-v1", nil, http.StatusOK)
	if registered["publisher"] != "vendor" || registered["stage"] != "registered" || registered["content"] != nil {
		t.Fatalf("registered artifact = %v", registered)
	}

	// The platform cannot fetch the bytes, so the artifact is not validated on
	// the registrant's word, and verification says the same.
	out = d.want(validator, http.MethodPost, "/v1/modeling/artifacts/vendor-v1/stage",
		map[string]any{"stage": "validated", "reason": "reviewed"}, http.StatusBadRequest)
	if message, _ := out["error"].(string); !strings.Contains(message, "cannot be promoted") {
		t.Fatalf("promotion refusal = %v", out)
	}
	d.want(validator, http.MethodGet, "/v1/modeling/artifacts/vendor-v1/verify", nil, http.StatusBadRequest)
	still := d.want(modeler, http.MethodGet, "/v1/modeling/artifacts/vendor-v1", nil, http.StatusOK)
	if still["stage"] != "registered" {
		t.Fatalf("artifact after a refused promotion = %v", still)
	}
}

func TestADeploymentWithNoTrustedPublishersRegistersNoExternalArtifact(t *testing.T) {
	_, vendor, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS", "")
	d := boot(t)
	out := d.want(apiKey(devKey), http.MethodPost, "/v1/modeling/artifacts",
		signedArtifact("vendor-v1", []byte("bytes"), vendor), http.StatusBadRequest)
	if message, _ := out["error"].(string); !strings.Contains(message, "trusts no artifact publishers") {
		t.Fatalf("refusal = %v", out)
	}
}

func TestAMalformedTrustedPublisherListStopsTheBoot(t *testing.T) {
	t.Setenv("INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS", "vendor=not-a-key")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv, err := server.New(ctx, server.Config{Modules: "all", DevAPIKey: devKey, StoreKind: "memory"},
		eventlog.NewMemory(), store.NewMemory())
	if err == nil {
		srv.Close()
		t.Fatal("booted with a malformed publisher list")
	}
	if !strings.Contains(err.Error(), "INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS") {
		t.Fatalf("boot failure does not name the setting: %v", err)
	}
}

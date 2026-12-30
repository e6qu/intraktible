// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	modelingcmd "github.com/e6qu/intraktible/modeling/command"
	"github.com/e6qu/intraktible/modeling/domain"
	modelprojection "github.com/e6qu/intraktible/modeling/projection"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
)

// artifactHost serves artifact bytes over TLS, as an object store does, and
// counts what it was asked for.
type artifactHost struct {
	server *httptest.Server
	bytes  map[string][]byte
	asked  int
}

func newArtifactHost(t *testing.T) *artifactHost {
	t.Helper()
	host := &artifactHost{bytes: map[string][]byte{}}
	host.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.asked++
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

func TestAnExternalArtifactIsPromotedOnTheBytesThePlatformFetches(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	defer func() { _ = log.Close() }()
	st := store.NewMemory()
	runtime := projection.New(log, st, modelprojection.Projector{})
	if err := runtime.Start(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	maker := identity.Identity{Org: "demo", Workspace: "main", Actor: "modeler"}
	validator := identity.Identity{Org: "demo", Workspace: "main", Actor: "validator"}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host := newArtifactHost(t)
	content := []byte(strings.Repeat("model weights ", 512))
	hash := sha256.Sum256(content)
	registration := domain.ArtifactRegistration{
		ArtifactID: "external-risk-v1", ModelName: "risk-v1", OwnerTeam: "risk",
		Format: "onnx/v1", Runtime: "isolated-serving/v1", SizeBytes: int64(len(content)),
		ArtifactHash:   hex.EncodeToString(hash[:]),
		Signature:      base64.RawURLEncoding.EncodeToString(ed25519.Sign(privateKey, hash[:])),
		PublicKey:      base64.RawURLEncoding.EncodeToString(publicKey),
		StorageRef:     host.server.URL + "/models/risk-v1.onnx",
		SourceRevision: "git:0123456789ab", BuildID: "build-1",
		SBOMHash: strings.Repeat("a", 64),
		Vulnerability: domain.VulnerabilityEvidence{
			Scanner: "scanner", ScannerVersion: "1.0.0", ScannedAt: now,
			ReportHash: strings.Repeat("b", 64),
		},
		Explanation: domain.ExplanationContract{Limitations: "Not platform verified."},
		Purpose:     "model-development", RetentionUntil: now.Add(365 * 24 * time.Hour),
	}
	handler := modelingcmd.NewHandler(log).WithNow(clock).
		WithTrustedPublishers(domain.TrustedPublishers{"vendor": publicKey})
	service := New(handler, st, WithNow(clock), WithArtifactFetcher(host.server.Client()))
	if _, err := handler.RegisterExternalArtifact(ctx, maker, registration); err != nil {
		t.Fatal(err)
	}
	if host.asked != 0 {
		t.Fatal("registration fetched the artifact")
	}
	validate := func() error {
		_, err := handler.ChangeArtifactStage(
			ctx, validator, registration.ArtifactID, domain.ArtifactValidated, "reviewed",
		)
		return err
	}
	refused := func(what, want string) {
		t.Helper()
		if err := validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v, want a refusal naming %q", what, err, want)
		}
	}

	refused("nothing at the location", "answered 404")
	host.bytes["/models/risk-v1.onnx"] = []byte(strings.Repeat("other weights ", 512))
	refused("other bytes of the same size", "not the registered")
	host.bytes["/models/risk-v1.onnx"] = content[:len(content)-1]
	refused("a truncated artifact", "registered size")
	host.bytes["/models/risk-v1.onnx"] = append(append([]byte(nil), content...), "trailing payload"...)
	refused("the artifact with bytes appended", "registered size")

	waitApplied(t, runtime, log)
	if err := service.VerifyArtifact(ctx, validator, registration.ArtifactID); err == nil {
		t.Fatal("verification passed while the location serves other bytes")
	}

	host.bytes["/models/risk-v1.onnx"] = content
	asked := host.asked
	if err := validate(); err != nil {
		t.Fatal(err)
	}
	if host.asked != asked+1 {
		t.Fatalf("validation fetched the artifact %d times", host.asked-asked)
	}
	waitApplied(t, runtime, log)
	artifact, found, err := modelprojection.ReadArtifact(ctx, st, validator, registration.ArtifactID)
	if err != nil || !found || artifact.Stage != domain.ArtifactValidated || artifact.Content == nil ||
		artifact.Content.Hash != registration.ArtifactHash ||
		artifact.Content.SizeBytes != int64(len(content)) || !artifact.Content.CheckedAt.Equal(now) {
		t.Fatalf("artifact=%+v content=%+v found=%v err=%v", artifact, artifact.Content, found, err)
	}
	if err := service.VerifyArtifact(ctx, validator, registration.ArtifactID); err != nil {
		t.Fatal(err)
	}

	// Verification is a fresh fetch, and it asks whether the key is trusted
	// now: the same artifact fails once the operator drops its publisher.
	stranger, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	distrusting := New(
		modelingcmd.NewHandler(log).WithNow(clock).
			WithTrustedPublishers(domain.TrustedPublishers{"other": stranger}),
		st, WithNow(clock), WithArtifactFetcher(host.server.Client()),
	)
	if err := distrusting.VerifyArtifact(ctx, validator, registration.ArtifactID); err == nil ||
		!strings.Contains(err.Error(), "does not trust") {
		t.Fatalf("verified an artifact whose publisher is no longer trusted: %v", err)
	}

	// A service with no fetcher cannot check external bytes and says so.
	unfetching := New(
		modelingcmd.NewHandler(log).WithNow(clock).
			WithTrustedPublishers(domain.TrustedPublishers{"vendor": publicKey}),
		st, WithNow(clock),
	)
	if err := unfetching.VerifyArtifact(ctx, validator, registration.ArtifactID); err == nil ||
		!strings.Contains(err.Error(), "no artifact fetcher") {
		t.Fatalf("verified without a fetcher: %v", err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package command_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	modelingcmd "github.com/e6qu/intraktible/modeling/command"
	"github.com/e6qu/intraktible/modeling/domain"
	"github.com/e6qu/intraktible/modeling/events"
	modelprojection "github.com/e6qu/intraktible/modeling/projection"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/tenantgate"
	"github.com/e6qu/intraktible/platform/testutil"
)

var (
	artifactNow = time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC)
	maker       = identity.Identity{Org: "demo", Workspace: "main", Actor: "modeler"}
	validator   = identity.Identity{Org: "demo", Workspace: "main", Actor: "validator"}
)

// publisher is a party that signs artifacts with its own key.
type publisher struct {
	public  ed25519.PublicKey
	private ed25519.PrivateKey
}

func newPublisher(t *testing.T) publisher {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return publisher{public: public, private: private}
}

func (p publisher) key() string { return base64.RawURLEncoding.EncodeToString(p.public) }

// sign returns a complete registration of the given bytes, signed by p.
func (p publisher) sign(artifactID string, content []byte) domain.ArtifactRegistration {
	hash := sha256.Sum256(content)
	return domain.ArtifactRegistration{
		ArtifactID: artifactID, ModelName: "risk-v1", OwnerTeam: "risk",
		Format: "onnx/v1", Runtime: "isolated-serving/v1", SizeBytes: int64(len(content)),
		ArtifactHash:   hex.EncodeToString(hash[:]),
		Signature:      base64.RawURLEncoding.EncodeToString(ed25519.Sign(p.private, hash[:])),
		PublicKey:      p.key(),
		StorageRef:     "https://artifacts.example.com/" + artifactID,
		SourceRevision: "git:0123456789ab", BuildID: "build-1",
		SBOMHash: strings.Repeat("a", 64),
		Vulnerability: domain.VulnerabilityEvidence{
			Scanner: "scanner", ScannerVersion: "1.0.0", ScannedAt: artifactNow,
			ReportHash: strings.Repeat("b", 64),
		},
		Explanation: domain.ExplanationContract{
			Limitations: "Explanations are supplied by the isolated serving system and are not platform verified.",
		},
		Purpose: "model-development", RetentionUntil: artifactNow.Add(365 * 24 * time.Hour),
	}
}

// storage stands in for the place artifact bytes are kept. The registry asks
// it for the bytes of an artifact and hashes what it gets.
type storage struct {
	bytes map[string][]byte
	asked int
}

func (s *storage) VerifyContent(
	_ context.Context, _ identity.Identity, content domain.ArtifactContent,
) (domain.ContentVerification, error) {
	s.asked++
	stored, found := s.bytes[content.StorageRef]
	if !found {
		return domain.ContentVerification{}, errors.New("the location answered 404")
	}
	hash := sha256.Sum256(stored)
	return domain.ContentVerification{
		Hash: hex.EncodeToString(hash[:]), SizeBytes: int64(len(stored)),
		StorageRef: content.StorageRef, CheckedAt: artifactNow,
	}, nil
}

func registry(log eventlog.Log, trusted domain.TrustedPublishers) *modelingcmd.Handler {
	return modelingcmd.NewHandler(log).WithNow(func() time.Time { return artifactNow }).
		WithTrustedPublishers(trusted)
}

func artifactView(t *testing.T, log eventlog.Log, artifactID string) modelprojection.ArtifactView {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemory()
	if _, err := projection.New(log, st, modelprojection.Projector{}).RebuildTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	artifact, found, err := modelprojection.ReadArtifact(ctx, st, validator, artifactID)
	if err != nil || !found {
		t.Fatalf("artifact found=%v err=%v", found, err)
	}
	return artifact
}

func TestAnExternalArtifactIsRegisteredOnlyWhenATrustedPublisherSignedIt(t *testing.T) {
	ctx := context.Background()
	vendor, stranger := newPublisher(t), newPublisher(t)
	content := []byte("signed external model")

	// A deployment that trusts no publisher registers nothing, however valid
	// the signature is against the key that came with it.
	log, _ := testutil.NewLogStore(t)
	untrusting := registry(log, nil)
	if _, err := untrusting.RegisterExternalArtifact(ctx, maker, vendor.sign("a1", content)); err == nil ||
		!strings.Contains(err.Error(), "trusts no artifact publishers") {
		t.Fatalf("registered with no trusted publishers: %v", err)
	}

	handler := registry(log, domain.TrustedPublishers{"vendor": vendor.public})
	// A stranger's key signs its own registration correctly and is refused.
	if _, err := handler.RegisterExternalArtifact(ctx, maker, stranger.sign("a1", content)); err == nil ||
		!strings.Contains(err.Error(), "does not trust") {
		t.Fatalf("an artifact signed by an unknown key: %v", err)
	}
	// Naming the trusted key over a stranger's signature is refused too.
	forged := stranger.sign("a1", content)
	forged.PublicKey = vendor.key()
	if _, err := handler.RegisterExternalArtifact(ctx, maker, forged); err == nil {
		t.Fatal("a stranger's signature was accepted under the trusted publisher's key")
	}
	if head := log.Head(); head != 0 {
		t.Fatalf("refused registrations recorded %d events", head)
	}

	if _, err := handler.RegisterExternalArtifact(ctx, maker, vendor.sign("a1", content)); err != nil {
		t.Fatal(err)
	}
	artifact := artifactView(t, log, "a1")
	if artifact.Publisher != "vendor" || artifact.Stage != domain.ArtifactRegistered ||
		artifact.Content != nil || !strings.Contains(artifact.StageHistory[0].Reason, `"vendor"`) {
		t.Fatalf("artifact = %+v", artifact)
	}
}

func TestAnArtifactIsPromotedOnlyWhenItsBytesHashToItsRecord(t *testing.T) {
	ctx := context.Background()
	vendor := newPublisher(t)
	content := []byte("signed external model")
	registration := vendor.sign("external-risk-v1", content)
	log, _ := testutil.NewLogStore(t)
	handler := registry(log, domain.TrustedPublishers{"vendor": vendor.public})
	if _, err := handler.RegisterExternalArtifact(ctx, maker, registration); err != nil {
		t.Fatal(err)
	}
	promote := func(by identity.Identity, to domain.ArtifactStage) error {
		_, err := handler.ChangeArtifactStage(ctx, by, registration.ArtifactID, to, "reviewed")
		return err
	}
	stage := func() domain.ArtifactStage { return artifactView(t, log, registration.ArtifactID).Stage }

	// With no way to check the bytes, nothing is promoted.
	if err := promote(validator, domain.ArtifactValidated); err == nil ||
		!strings.Contains(err.Error(), "cannot check artifact bytes") {
		t.Fatalf("promoted without a check of the bytes: %v", err)
	}

	kept := &storage{bytes: map[string][]byte{}}
	handler.UseContentVerifier(kept)
	// The maker cannot promote their own artifact, and is refused before the
	// bytes are fetched.
	if err := promote(maker, domain.ArtifactValidated); err == nil {
		t.Fatal("artifact maker promoted their own artifact")
	}
	if kept.asked != 0 {
		t.Fatalf("the bytes were fetched %d times for a promotion that was never allowed", kept.asked)
	}
	// The bytes are not where the registration says.
	if err := promote(validator, domain.ArtifactValidated); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Fatalf("promoted an artifact whose bytes are missing: %v", err)
	}
	// Other bytes are there.
	kept.bytes[registration.StorageRef] = []byte("a different model")
	if err := promote(validator, domain.ArtifactValidated); err == nil ||
		!strings.Contains(err.Error(), "not the recorded") {
		t.Fatalf("promoted an artifact whose bytes do not hash to its record: %v", err)
	}
	if got := stage(); got != domain.ArtifactRegistered {
		t.Fatalf("stage after refused promotions = %s", got)
	}

	kept.bytes[registration.StorageRef] = content
	if err := promote(validator, domain.ArtifactValidated); err != nil {
		t.Fatal(err)
	}
	validated := artifactView(t, log, registration.ArtifactID)
	if validated.Stage != domain.ArtifactValidated || validated.Content == nil ||
		validated.Content.Hash != registration.ArtifactHash ||
		validated.Content.SizeBytes != int64(len(content)) ||
		validated.Content.StorageRef != registration.StorageRef {
		t.Fatalf("validated artifact = %+v content = %+v", validated, validated.Content)
	}

	// The bytes are checked again for production: swapped since validation,
	// the artifact stays validated.
	kept.bytes[registration.StorageRef] = []byte("swapped after validation")
	if err := promote(validator, domain.ArtifactProduction); err == nil {
		t.Fatal("promoted to production an artifact whose bytes changed after validation")
	}
	if got := stage(); got != domain.ArtifactValidated {
		t.Fatalf("stage after refused production = %s", got)
	}
	kept.bytes[registration.StorageRef] = content

	// A publisher the operator stops trusting can no longer be promoted.
	distrusting := registry(log, domain.TrustedPublishers{"other": newPublisher(t).public})
	distrusting.UseContentVerifier(kept)
	if _, err := distrusting.ChangeArtifactStage(
		ctx, validator, registration.ArtifactID, domain.ArtifactProduction, "reviewed",
	); err == nil || !strings.Contains(err.Error(), "does not trust") {
		t.Fatalf("promoted an artifact whose publisher is no longer trusted: %v", err)
	}

	if err := promote(validator, domain.ArtifactProduction); err != nil {
		t.Fatal(err)
	}
	production := artifactView(t, log, registration.ArtifactID)
	if production.Origin != domain.ArtifactExternal || production.Stage != domain.ArtifactProduction ||
		production.ArtifactHash != registration.ArtifactHash || len(production.StageHistory) != 3 ||
		production.Content == nil {
		t.Fatalf("artifact = %+v", production)
	}

	// The recorded check is the platform's: each promotion carries one.
	recorded, err := log.ReadTenantStream(ctx, maker.Org, maker.Workspace, events.StreamModeling, 0)
	if err != nil {
		t.Fatal(err)
	}
	checks := 0
	for _, envelope := range recorded {
		if envelope.Type != events.TypeArtifactStageChanged {
			continue
		}
		var change events.ArtifactStageChanged
		if err := json.Unmarshal(envelope.Payload, &change); err != nil {
			t.Fatal(err)
		}
		if change.Content == nil || change.Content.Hash != registration.ArtifactHash {
			t.Fatalf("promotion to %s recorded no check of the bytes: %+v", change.To, change)
		}
		checks++
	}
	if checks != 2 {
		t.Fatalf("%d promotions recorded, want 2", checks)
	}

	// Archiving needs no bytes: an artifact whose storage is gone can be retired.
	delete(kept.bytes, registration.StorageRef)
	if err := promote(validator, domain.ArtifactArchived); err != nil {
		t.Fatal(err)
	}
}

// exhausted refuses every artifact, as a workspace at its artifact quota does.
type exhausted struct{}

func (exhausted) AdmitDecision(context.Context, identity.Identity, time.Time) error { return nil }

func (exhausted) AdmitArtifact(_ context.Context, id identity.Identity, at time.Time) error {
	return &tenantgate.QuotaRefusal{
		Org: id.Org, Workspace: id.Workspace, Scope: "workspace", Quota: "artifacts",
		Period: at.UTC().Format("2006-01"), Limit: 1, Used: 1,
	}
}

func TestAnExhaustedArtifactQuotaRefusesRegistrationAndTraining(t *testing.T) {
	ctx := context.Background()
	vendor := newPublisher(t)
	log, _ := testutil.NewLogStore(t)
	handler := registry(log, domain.TrustedPublishers{"vendor": vendor.public}).WithQuotas(exhausted{})

	var refusal *tenantgate.QuotaRefusal
	_, err := handler.RegisterExternalArtifact(ctx, maker, vendor.sign("a1", []byte("model")))
	if !errors.As(err, &refusal) || refusal.Quota != "artifacts" || refusal.Workspace != "main" {
		t.Fatalf("registration at an exhausted quota: %v", err)
	}

	snapshot := domain.SnapshotManifest{
		SnapshotID: "snapshot-1", DatasetName: "risk-training", DatasetVersion: 1, RowsHash: "rows",
	}
	_, _, _, err = handler.RequestTraining(ctx, maker, domain.TrainingRequest{
		ModelName: "credit-risk-v1", SnapshotID: snapshot.SnapshotID,
		Runtime: domain.RuntimeLogisticV1, CodeRevision: "git:abc123",
		IdempotencyKey: "training-attempt-one",
	}, snapshot)
	refusal = nil
	if !errors.As(err, &refusal) || refusal.Quota != "artifacts" {
		t.Fatalf("training at an exhausted quota: %v", err)
	}
	if head := log.Head(); head != 0 {
		t.Fatalf("refused work recorded %d events", head)
	}

	// The same requests are admitted once the quota has room.
	admitted := registry(log, domain.TrustedPublishers{"vendor": vendor.public})
	if _, err := admitted.RegisterExternalArtifact(ctx, maker, vendor.sign("a1", []byte("model"))); err != nil {
		t.Fatal(err)
	}
}

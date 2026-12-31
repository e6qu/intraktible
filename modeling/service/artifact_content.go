// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	decisionevents "github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/modeling/domain"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// WithArtifactFetcher sets the client that fetches an external artifact's
// bytes to check their hash. It carries the deployment's egress policy and
// its timeout. Without one, an external artifact cannot be validated.
func WithArtifactFetcher(client *http.Client) Option {
	return func(service *Service) { service.fetcher = client }
}

// VerifyContent fetches an artifact's bytes and checks them against the hash
// its record claims: a trained artifact's from the platform's own store, an
// external artifact's from its storage location. It implements the registry's
// ContentVerifier.
func (s *Service) VerifyContent(
	ctx context.Context,
	id identity.Identity,
	content domain.ArtifactContent,
) (domain.ContentVerification, error) {
	switch content.Origin {
	case domain.ArtifactPlatformTrained:
		return s.verifyTrainedContent(ctx, id, content)
	case domain.ArtifactExternal:
		return s.verifyExternalContent(ctx, content)
	default:
		return domain.ContentVerification{}, fmt.Errorf(
			"modeling: artifact %q has unknown origin %q", content.ArtifactID, content.Origin,
		)
	}
}

func (s *Service) verifyTrainedContent(
	ctx context.Context,
	id identity.Identity,
	content domain.ArtifactContent,
) (domain.ContentVerification, error) {
	blob, found, err := store.GetDoc[artifactBlob](
		ctx, s.store, artifactBlobCollection,
		store.Key(id.Org, id.Workspace, content.StorageRef),
	)
	if err != nil {
		return domain.ContentVerification{}, err
	}
	if !found {
		return domain.ContentVerification{}, fmt.Errorf(
			"modeling: artifact %q blob is unavailable", content.ArtifactID,
		)
	}
	if err := verifyArtifactBlob(blob); err != nil {
		return domain.ContentVerification{}, err
	}
	if blob.Hash != content.Hash || blob.Signature != content.Signature ||
		blob.PublicKey != content.PublicKey {
		return domain.ContentVerification{}, fmt.Errorf(
			"modeling: artifact %q manifest does not match stored bytes", content.ArtifactID,
		)
	}
	contentJSON, err := json.Marshal(blob.Content)
	if err != nil {
		return domain.ContentVerification{}, err
	}
	return domain.ContentVerification{
		Hash: blob.Hash, SizeBytes: int64(len(contentJSON)),
		StorageRef: content.StorageRef, CheckedAt: s.now(),
	}, nil
}

// verifyExternalContent streams the artifact from its storage location,
// reading no more than the size its registration declared, and compares the
// SHA-256 and the size with the registration's.
func (s *Service) verifyExternalContent(
	ctx context.Context,
	content domain.ArtifactContent,
) (domain.ContentVerification, error) {
	return s.fetchExternalContent(ctx, content, io.Discard)
}

// fetchExternalContent streams an external artifact's bytes into sink while
// hashing them, and reports the check. Whatever reached sink is the artifact
// only if the check passed.
func (s *Service) fetchExternalContent(
	ctx context.Context,
	content domain.ArtifactContent,
	sink io.Writer,
) (domain.ContentVerification, error) {
	if s.fetcher == nil {
		return domain.ContentVerification{}, errors.New(
			"modeling: this deployment has no artifact fetcher configured",
		)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, content.StorageRef, http.NoBody)
	if err != nil {
		return domain.ContentVerification{}, fmt.Errorf("modeling: artifact storage_ref: %w", err)
	}
	if request.URL.Scheme != "https" {
		return domain.ContentVerification{}, fmt.Errorf(
			"modeling: the platform cannot fetch artifact bytes from a %q location", request.URL.Scheme,
		)
	}
	response, err := s.fetcher.Do(request)
	if err != nil {
		return domain.ContentVerification{}, fmt.Errorf("modeling: fetch artifact bytes: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return domain.ContentVerification{}, fmt.Errorf(
			"modeling: fetch artifact bytes: the location answered %d", response.StatusCode,
		)
	}
	digest := sha256.New()
	// One byte past the declared size is enough to know the artifact is larger.
	read, err := io.Copy(
		io.MultiWriter(digest, sink), io.LimitReader(response.Body, content.SizeBytes+1),
	)
	if err != nil {
		return domain.ContentVerification{}, fmt.Errorf("modeling: read artifact bytes: %w", err)
	}
	if read != content.SizeBytes {
		return domain.ContentVerification{}, fmt.Errorf(
			"modeling: the artifact's bytes do not have the registered size of %d", content.SizeBytes,
		)
	}
	hash := hex.EncodeToString(digest.Sum(nil))
	if hash != content.Hash {
		return domain.ContentVerification{}, fmt.Errorf(
			"modeling: the artifact's bytes hash to %s, not the registered %s", hash, content.Hash,
		)
	}
	return domain.ContentVerification{
		Hash: hash, SizeBytes: read, StorageRef: content.StorageRef, CheckedAt: s.now(),
	}, nil
}

// maxModelSpecBytes bounds a model spec read into memory from an artifact.
const maxModelSpecBytes = 4 << 20

// DefineModelFromArtifact defines the model a registered external artifact
// holds. The platform fetches the artifact's bytes, checks them against the
// registered hash, and registers them as the model's spec with the artifact as
// its source; the caller supplies only the artifact's id.
func (s *Service) DefineModelFromArtifact(
	ctx context.Context,
	id identity.Identity,
	artifactID string,
) (eventlog.Envelope, error) {
	if s.cmd == nil || s.models == nil {
		return eventlog.Envelope{}, errors.New(
			"modeling: this deployment has no model registry to define the artifact's model in",
		)
	}
	source, err := s.cmd.ModelSourceOf(ctx, id, artifactID)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if source.Content.SizeBytes > maxModelSpecBytes {
		return eventlog.Envelope{}, fmt.Errorf(
			"modeling: artifact %q is %d bytes; a model spec is at most %d",
			artifactID, source.Content.SizeBytes, maxModelSpecBytes,
		)
	}
	var spec bytes.Buffer
	checked, err := s.fetchExternalContent(ctx, source.Content, &spec)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	return s.models.DefineModelFromArtifact(
		ctx, id, source.ModelName, spec.Bytes(),
		decisionevents.ArtifactSource{
			ArtifactID: artifactID, ArtifactHash: checked.Hash,
			Publisher: source.Publisher, StorageRef: checked.StorageRef,
			CheckedAt: checked.CheckedAt,
		},
	)
}

func (s *Service) defineModelFromArtifact(w http.ResponseWriter, r *http.Request) {
	httpx.Act(w, r, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.DefineModelFromArtifact(r.Context(), id, r.PathValue("artifact_id"))
	})
}

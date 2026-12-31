// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	decisionevents "github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/modeling/domain"
	"github.com/e6qu/intraktible/modeling/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
)

type artifactState struct {
	exists  bool
	owner   string
	stage   domain.ArtifactStage
	content domain.ArtifactContent
	// modelName and format are set for an external artifact, from its registration.
	modelName string
	format    string
}

// ModelSource is a registered external artifact whose bytes are a model spec:
// what to fetch, the model it defines, and the trusted publisher that signed it.
type ModelSource struct {
	Content   domain.ArtifactContent
	ModelName string
	Publisher string
}

// ModelSourceOf reports the artifact as the source of a model. Only an external
// artifact in the model-spec format, not archived, whose signing key the
// deployment still trusts, can define one.
func (h *Handler) ModelSourceOf(
	ctx context.Context,
	id identity.Identity,
	artifactID string,
) (ModelSource, error) {
	if err := id.Valid(); err != nil {
		return ModelSource{}, err
	}
	state, err := h.foldArtifact(ctx, id, artifactID)
	if err != nil {
		return ModelSource{}, err
	}
	if !state.exists {
		return ModelSource{}, fmt.Errorf("modeling: unknown artifact %q", artifactID)
	}
	if state.content.Origin != domain.ArtifactExternal {
		return ModelSource{}, fmt.Errorf(
			"modeling: artifact %q was trained by the platform, which already defined its model", artifactID,
		)
	}
	if state.format != domain.ModelSpecFormat {
		return ModelSource{}, fmt.Errorf(
			"modeling: artifact %q is in format %q; only a %q artifact holds a model spec the platform can serve",
			artifactID, state.format, domain.ModelSpecFormat,
		)
	}
	if state.stage == domain.ArtifactArchived {
		return ModelSource{}, fmt.Errorf("modeling: artifact %q is archived", artifactID)
	}
	publisher, trusted := h.publishers.Publisher(state.content.PublicKey)
	if !trusted {
		return ModelSource{}, fmt.Errorf(
			"modeling: artifact %q is signed by a key this deployment does not trust", artifactID,
		)
	}
	return ModelSource{Content: state.content, ModelName: state.modelName, Publisher: publisher}, nil
}

// ContentVerifier fetches an artifact's bytes and checks them against the
// hash its record claims. It is the platform's own evidence: an artifact
// is promoted only through it.
type ContentVerifier interface {
	VerifyContent(
		ctx context.Context, id identity.Identity, content domain.ArtifactContent,
	) (domain.ContentVerification, error)
}

// WithTrustedPublishers sets the publishers whose signatures an external
// artifact registration may carry. Without any, no external artifact can be
// registered.
func (h *Handler) WithTrustedPublishers(publishers domain.TrustedPublishers) *Handler {
	h.publishers = publishers
	return h
}

// UseContentVerifier sets how an artifact's bytes are checked before it is
// promoted. Without one, no artifact can be promoted.
func (h *Handler) UseContentVerifier(verifier ContentVerifier) {
	h.verifier = verifier
}

// TrustedPublisher names the trusted publisher that holds a public key.
func (h *Handler) TrustedPublisher(publicKey string) (string, bool) {
	return h.publishers.Publisher(publicKey)
}

// RegisterExternalArtifact records an externally built artifact whose
// signature verifies against a publisher the deployment trusts. It does not
// fetch the bytes; validating the artifact does.
func (h *Handler) RegisterExternalArtifact(
	ctx context.Context,
	id identity.Identity,
	registration domain.ArtifactRegistration,
) (eventlog.Envelope, error) {
	if err := id.Valid(); err != nil {
		return eventlog.Envelope{}, err
	}
	if err := registration.Validate(h.now().UTC()); err != nil {
		return eventlog.Envelope{}, err
	}
	if len(h.publishers) == 0 {
		return eventlog.Envelope{}, errors.New(
			"modeling: this deployment trusts no artifact publishers, so no external artifact can be registered",
		)
	}
	publisher, trusted := h.publishers.Publisher(registration.PublicKey)
	if !trusted {
		return eventlog.Envelope{}, errors.New(
			"modeling: the artifact is signed by a key this deployment does not trust",
		)
	}
	state, err := h.foldArtifact(ctx, id, registration.ArtifactID)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if state.exists {
		return eventlog.Envelope{}, fmt.Errorf(
			"modeling: artifact %q already exists", registration.ArtifactID,
		)
	}
	if err := h.admitArtifact(ctx, id); err != nil {
		return eventlog.Envelope{}, err
	}
	return h.appendUnique(
		ctx, id, events.TypeArtifactRegistered,
		events.ArtifactRegistered{Registration: registration, Publisher: publisher},
		"modeling.artifact.register\x00"+registration.ArtifactID,
	)
}

// ChangeArtifactStage applies an ordered, independently authorized promotion
// or terminal archive. Each promotion is made only after the platform has
// fetched the artifact's bytes and found the hash its record claims, and it
// records that check. An external artifact's signing key must still be
// trusted when it is promoted.
func (h *Handler) ChangeArtifactStage(
	ctx context.Context,
	id identity.Identity,
	artifactID string,
	to domain.ArtifactStage,
	reason string,
) (eventlog.Envelope, error) {
	if err := id.Valid(); err != nil {
		return eventlog.Envelope{}, err
	}
	if strings.TrimSpace(artifactID) == "" || strings.TrimSpace(reason) == "" {
		return eventlog.Envelope{}, errors.New(
			"modeling: artifact_id and stage-change reason are required",
		)
	}
	state, err := h.foldArtifact(ctx, id, artifactID)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if !state.exists {
		return eventlog.Envelope{}, fmt.Errorf("modeling: unknown artifact %q", artifactID)
	}
	if err := domain.ValidateArtifactTransition(state.stage, to); err != nil {
		return eventlog.Envelope{}, err
	}
	if to != domain.ArtifactArchived && id.Actor == state.owner {
		return eventlog.Envelope{}, errors.New(
			"modeling: artifact promotion requires an independent actor",
		)
	}
	change := events.ArtifactStageChanged{
		ArtifactID: artifactID, From: state.stage, To: to,
		Reason: strings.TrimSpace(reason),
	}
	if to == domain.ArtifactValidated || to == domain.ArtifactProduction {
		if state.content.Origin == domain.ArtifactExternal {
			if _, trusted := h.publishers.Publisher(state.content.PublicKey); !trusted {
				return eventlog.Envelope{}, fmt.Errorf(
					"modeling: artifact %q is signed by a key this deployment does not trust", artifactID,
				)
			}
		}
		if h.verifier == nil {
			return eventlog.Envelope{}, errors.New(
				"modeling: this deployment cannot check artifact bytes, so no artifact can be promoted",
			)
		}
		checked, err := h.verifier.VerifyContent(ctx, id, state.content)
		if err != nil {
			return eventlog.Envelope{}, fmt.Errorf(
				"modeling: artifact %q cannot be promoted to %s: %w", artifactID, to, err,
			)
		}
		if checked.Hash != state.content.Hash {
			return eventlog.Envelope{}, fmt.Errorf(
				"modeling: artifact %q cannot be promoted to %s: its bytes hash to %s, not the recorded %s",
				artifactID, to, checked.Hash, state.content.Hash,
			)
		}
		change.Content = &checked
	}
	return h.appendUnique(
		ctx, id, events.TypeArtifactStageChanged, change,
		"modeling.artifact.stage\x00"+artifactID+"\x00"+string(state.stage),
	)
}

func (h *Handler) foldArtifact(
	ctx context.Context,
	id identity.Identity,
	artifactID string,
) (artifactState, error) {
	modelingEvents, err := h.log.ReadTenantStream(
		ctx, id.Org, id.Workspace, events.StreamModeling, 0,
	)
	if err != nil {
		return artifactState{}, err
	}
	modelEvents, err := h.log.ReadTenantStream(
		ctx, id.Org, id.Workspace, decisionevents.StreamModels, 0,
	)
	if err != nil {
		return artifactState{}, err
	}
	all := make([]eventlog.Envelope, 0, len(modelingEvents)+len(modelEvents))
	all = append(all, modelingEvents...)
	all = append(all, modelEvents...)
	sort.Slice(all, func(i, j int) bool { return all[i].Seq < all[j].Seq })
	var state artifactState
	for _, envelope := range all {
		switch envelope.Type {
		case events.TypeArtifactRegistered:
			var payload events.ArtifactRegistered
			if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
				return artifactState{}, err
			}
			if payload.Registration.ArtifactID == artifactID {
				registration := payload.Registration
				state = artifactState{
					exists: true, owner: envelope.Actor, stage: domain.ArtifactRegistered,
					modelName: registration.ModelName, format: registration.Format,
					content: domain.ArtifactContent{
						ArtifactID: artifactID, Origin: domain.ArtifactExternal,
						Hash: registration.ArtifactHash, SizeBytes: registration.SizeBytes,
						StorageRef: registration.StorageRef,
						Signature:  registration.Signature, PublicKey: registration.PublicKey,
					},
				}
			}
		case decisionevents.TypeModelDefined:
			var payload decisionevents.ModelDefined
			if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
				return artifactState{}, err
			}
			if payload.Lineage != nil && payload.Training != nil &&
				payload.Lineage.ArtifactID == artifactID {
				state = artifactState{
					exists: true, owner: envelope.Actor, stage: domain.ArtifactRegistered,
					content: domain.ArtifactContent{
						ArtifactID: artifactID, Origin: domain.ArtifactPlatformTrained,
						Hash:       payload.Lineage.ArtifactHash,
						StorageRef: payload.Training.StorageRef,
						Signature:  payload.Training.Signature, PublicKey: payload.Training.PublicKey,
					},
				}
			}
		case events.TypeArtifactStageChanged:
			var payload events.ArtifactStageChanged
			if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
				return artifactState{}, err
			}
			if payload.ArtifactID == artifactID && state.exists {
				if payload.From != state.stage {
					return artifactState{}, fmt.Errorf(
						"modeling: artifact %q stage history diverged at seq %d",
						artifactID, envelope.Seq,
					)
				}
				state.stage = payload.To
			}
		}
	}
	return state, nil
}

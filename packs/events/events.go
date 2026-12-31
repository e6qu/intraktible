// SPDX-License-Identifier: AGPL-3.0-or-later

// Package events defines the solution-pack event payloads.
package events

import "github.com/e6qu/intraktible/packs/domain"

// StreamPacks is the solution-pack lifecycle stream.
const StreamPacks = "packs"

const (
	TypePackDefined    = "packs.defined"
	TypePackInstalled  = "packs.installed"
	TypePackUpgraded   = "packs.upgraded"
	TypePackRolledBack = "packs.rolled_back"
	TypePackRetired    = "packs.retired"
)

// Defined records one immutable pack version registered in the workspace,
// with what it was trusted on. The manifest is carried whole, so a replay
// never depends on what a later binary ships or which keys it trusts.
type Defined struct {
	Manifest domain.Manifest `json:"manifest"`
	Origin   domain.Origin   `json:"origin"`
	Digest   string          `json:"digest"`
	// Publisher and Signature are set for a published pack: the signature was
	// verified against the publisher's configured key before this was recorded.
	Publisher string `json:"publisher,omitempty"`
	Signature string `json:"signature,omitempty"`
}

// ChangeAction is what applying a pack version did for one flow.
type ChangeAction string

const (
	// ChangeProposed means a draft was imported and a changeset opened for it.
	ChangeProposed ChangeAction = "proposed"
	// ChangeUnchanged means the workspace's published flow already matched.
	ChangeUnchanged ChangeAction = "unchanged"
)

// Change is the lineage of one flow artifact in one application of a pack: the
// authoring objects it produced. Nothing here is a published version; that is
// the outcome of reviewing the changeset.
type Change struct {
	Slug   string       `json:"slug"`
	FlowID string       `json:"flow_id"`
	Action ChangeAction `json:"action"`
	// CreatedFlow reports that the flow identity did not exist before.
	CreatedFlow bool   `json:"created_flow,omitempty"`
	DraftID     string `json:"draft_id,omitempty"`
	ChangeSetID string `json:"changeset_id,omitempty"`
	// BaseVersion is the published version the proposal was made against, or
	// the version that already matched.
	BaseVersion int `json:"base_version"`
}

// Installed records a pack version applied to a workspace that did not have
// the pack installed.
type Installed struct {
	Name    string   `json:"name"`
	Version int      `json:"version"`
	Changes []Change `json:"changes"`
}

// Upgraded records an installed pack moved to a newer version.
type Upgraded struct {
	Name        string   `json:"name"`
	FromVersion int      `json:"from_version"`
	ToVersion   int      `json:"to_version"`
	Changes     []Change `json:"changes"`
}

// RolledBack records an installed pack moved to an older version.
type RolledBack struct {
	Name        string   `json:"name"`
	FromVersion int      `json:"from_version"`
	ToVersion   int      `json:"to_version"`
	Changes     []Change `json:"changes"`
}

// Retired records that the workspace stopped tracking a pack. The flows it
// proposed, their versions, and their history are untouched.
type Retired struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Reason  string `json:"reason"`
}

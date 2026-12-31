// SPDX-License-Identifier: AGPL-3.0-or-later

package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/e6qu/intraktible/packs/command"
	"github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/packs/events"
	"github.com/e6qu/intraktible/packs/projection"
)

// PackStatus is a solution pack in the workspace: its registered versions, the
// installed version, and where each changeset it proposed stands.
type PackStatus = projection.PackStatus

// PackCatalogEntry is one first-party pack the server ships.
type PackCatalogEntry = projection.CatalogEntry

// PackPlan is what applying a pack version would propose.
type PackPlan = command.Plan

// PackRegistered names a registered pack version.
type PackRegistered struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Seq     uint64 `json:"seq"`
}

// PackApplied is the result of installing, upgrading, or rolling back a pack:
// the drafts and changesets it opened, one per flow.
type PackApplied struct {
	EventID string          `json:"event_id"`
	Seq     uint64          `json:"seq"`
	Changes []events.Change `json:"changes"`
}

// PackCatalog lists the first-party packs.
func (c *Client) PackCatalog(ctx context.Context) ([]PackCatalogEntry, error) {
	out, err := do[struct {
		Packs []PackCatalogEntry `json:"packs"`
	}](ctx, c, http.MethodGet, "/v1/pack-catalog", nil)
	return out.Packs, err
}

// PackPublishers lists the publishers whose signed packs the server accepts.
func (c *Client) PackPublishers(ctx context.Context) ([]domain.TrustedPublisher, error) {
	out, err := do[struct {
		Publishers []domain.TrustedPublisher `json:"publishers"`
	}](ctx, c, http.MethodGet, "/v1/pack-publishers", nil)
	return out.Publishers, err
}

// RegisterFirstPartyPack registers the first-party pack with the name in the
// workspace, so it can be installed.
func (c *Client) RegisterFirstPartyPack(ctx context.Context, name string) (PackRegistered, error) {
	return do[PackRegistered](ctx, c, http.MethodPost, "/v1/packs/"+url.PathEscape(name)+"/register", nil)
}

// DefinePack registers a published pack version. The server refuses a
// document that is not signed by a publisher key its operator trusts.
func (c *Client) DefinePack(ctx context.Context, signed domain.Signed) (PackRegistered, error) {
	return do[PackRegistered](ctx, c, http.MethodPost, "/v1/packs", signed)
}

// ListPacks lists the workspace's packs.
func (c *Client) ListPacks(ctx context.Context) ([]PackStatus, error) {
	out, err := do[struct {
		Packs []PackStatus `json:"packs"`
	}](ctx, c, http.MethodGet, "/v1/packs", nil)
	return out.Packs, err
}

// GetPack reads one pack.
func (c *Client) GetPack(ctx context.Context, name string) (PackStatus, error) {
	return do[PackStatus](ctx, c, http.MethodGet, "/v1/packs/"+url.PathEscape(name), nil)
}

// PlanPack reports what applying a registered version would propose, without
// changing anything.
func (c *Client) PlanPack(ctx context.Context, name string, version int) (PackPlan, error) {
	return do[PackPlan](ctx, c, http.MethodGet,
		"/v1/packs/"+url.PathEscape(name)+"/versions/"+strconv.Itoa(version)+"/plan", nil)
}

func (c *Client) applyPack(ctx context.Context, name, action string, version int) (PackApplied, error) {
	return do[PackApplied](ctx, c, http.MethodPost,
		"/v1/packs/"+url.PathEscape(name)+"/"+action, map[string]int{"version": version})
}

// InstallPack applies a registered version to a workspace that does not have
// the pack installed. Each flow becomes a draft with a changeset in review.
func (c *Client) InstallPack(ctx context.Context, name string, version int) (PackApplied, error) {
	return c.applyPack(ctx, name, "install", version)
}

// UpgradePack moves an installed pack to a newer version.
func (c *Client) UpgradePack(ctx context.Context, name string, version int) (PackApplied, error) {
	return c.applyPack(ctx, name, "upgrade", version)
}

// RollbackPack moves an installed pack to an older version.
func (c *Client) RollbackPack(ctx context.Context, name string, version int) (PackApplied, error) {
	return c.applyPack(ctx, name, "rollback", version)
}

// RetirePack stops the workspace tracking an installed pack.
func (c *Client) RetirePack(ctx context.Context, name, reason string) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/packs/"+url.PathEscape(name)+"/retire", map[string]string{"reason": reason})
}

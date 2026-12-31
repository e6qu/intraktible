// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// Collection is the webhooks read-model collection.
const Collection = "decision_webhooks"

// View is a stored channel plus the state of its last alert attempt. Active
// says alerts and deliveries are being sent to it: a paused channel is listed
// with Active false, and a retired one is not listed.
type View struct {
	Org            string    `json:"org"`
	Workspace      string    `json:"workspace"`
	WebhookID      string    `json:"webhook_id"`
	Name           string    `json:"name,omitempty"`
	URL            string    `json:"url"`
	Note           string    `json:"note,omitempty"`
	Template       string    `json:"template,omitempty"`
	Events         []string  `json:"events,omitempty"`
	ReceiptKey     string    `json:"receipt_key,omitempty"`
	MaxAttempts    int       `json:"max_attempts"`
	Stage          Stage     `json:"stage"`
	PausedReason   string    `json:"paused_reason,omitempty"`
	Active         bool      `json:"active"`
	DeliveryCount  int       `json:"delivery_count"`
	LastStatus     int       `json:"last_status,omitempty"`
	LastOK         bool      `json:"last_ok"`
	LastError      string    `json:"last_error,omitempty"`
	LastDeliveryAt time.Time `json:"last_delivery_at,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	CreatedBy      string    `json:"created_by"`
	// Seq is the creation event's log sequence — a strict monotonic tiebreaker so two
	// webhooks created in the same clock tick sort deterministically across reads and
	// across incremental-vs-rebuilt projections (the comments/notifications fix, here).
	Seq uint64 `json:"seq"`
}

// Projector folds the webhook stream into the read model.
type Projector struct{}

func (Projector) Name() string          { return Collection }
func (Projector) Collections() []string { return []string{Collection} }

func (Projector) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	switch e.Type {
	case TypeSubscribed:
		var p Subscribed
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_webhooks: decode subscribed seq %d: %w", e.Seq, err)
		}
		p = withChannelDefaults(p)
		v := View{
			Org: e.Org, Workspace: e.Workspace, WebhookID: p.WebhookID, Name: p.Name, URL: p.URL,
			Note: p.Note, Template: p.Template, Events: p.Events,
			ReceiptKey: p.ReceiptKey, MaxAttempts: p.MaxAttempts,
			Stage: StageActive, Active: true, CreatedAt: e.Time, CreatedBy: e.Actor, Seq: e.Seq,
		}
		return store.PutDoc(ctx, s, Collection, store.Key(e.Org, e.Workspace, p.WebhookID), v)
	case TypeUnsubscribed:
		var p Unsubscribed
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_webhooks: decode unsubscribed seq %d: %w", e.Seq, err)
		}
		return setStage(ctx, s, e, p.WebhookID, StageRetired, "")
	case TypePaused:
		var p Paused
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_webhooks: decode paused seq %d: %w", e.Seq, err)
		}
		return setStage(ctx, s, e, p.WebhookID, StagePaused, p.Reason)
	case TypeResumed:
		var p Resumed
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_webhooks: decode resumed seq %d: %w", e.Seq, err)
		}
		return setStage(ctx, s, e, p.WebhookID, StageActive, "")
	case TypeDelivered:
		var p Delivered
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_webhooks: decode delivered seq %d: %w", e.Seq, err)
		}
		ok, err := store.UpdateDoc(ctx, s, Collection, store.Key(e.Org, e.Workspace, p.WebhookID), func(v *View) {
			v.DeliveryCount++
			v.LastStatus, v.LastOK, v.LastError, v.LastDeliveryAt = p.Status, p.OK, p.Error, p.At
		})
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("decision_webhooks: delivered seq %d for unknown webhook %q", e.Seq, p.WebhookID)
		}
		return nil
	}
	return nil
}

func setStage(ctx context.Context, s store.Store, e eventlog.Envelope, webhookID string, stage Stage, pausedReason string) error {
	ok, err := store.UpdateDoc(ctx, s, Collection, store.Key(e.Org, e.Workspace, webhookID), func(v *View) {
		v.Stage, v.Active, v.PausedReason = stage, stage == StageActive, pausedReason
	})
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("decision_webhooks: %s seq %d for unknown webhook %q", e.Type, e.Seq, webhookID)
	}
	return nil
}

// List returns the tenant's channels that are not retired, newest first (Seq
// breaks same-tick ties).
func List(ctx context.Context, s store.Store, id identity.Identity) ([]View, error) {
	all, err := store.ListByTime(ctx, s, Collection, store.Key(id.Org, id.Workspace, ""),
		func(v View) time.Time { return v.CreatedAt }, func(v View) uint64 { return v.Seq }, true)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, v := range all {
		if v.stage() != StageRetired {
			out = append(out, v)
		}
	}
	return out, nil
}

// stage is the channel's stage. A record projected before channels had
// stages carries only Active.
func (v View) stage() Stage {
	switch {
	case v.Stage != "":
		return v.Stage
	case v.Active:
		return StageActive
	default:
		return StageRetired
	}
}

// active returns the tenant's active channels: the ones an alert is sent to.
func active(ctx context.Context, s store.Store, id identity.Identity) ([]View, error) {
	all, err := List(ctx, s, id)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, v := range all {
		if v.stage() == StageActive {
			out = append(out, v)
		}
	}
	return out, nil
}

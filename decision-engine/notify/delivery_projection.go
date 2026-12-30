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

// DeliveryCollection is the durable-delivery read-model collection.
const DeliveryCollection = "decision_deliveries"

// DeliveryStatus is where a durable delivery stands.
type DeliveryStatus string

// Delivery statuses. Accepted means the channel's endpoint answered 2xx: the
// provider has the artifact. Delivered and failed are said only by a receipt
// the provider signed.
const (
	StatusPending      DeliveryStatus = "pending"
	StatusAccepted     DeliveryStatus = "accepted"
	StatusDelivered    DeliveryStatus = "delivered"
	StatusFailed       DeliveryStatus = "failed"
	StatusDeadLettered DeliveryStatus = "dead_lettered"
)

// AttemptView is one attempt of a delivery.
type AttemptView struct {
	Attempt    int        `json:"attempt"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Outcome    Outcome    `json:"outcome,omitempty"`
	Status     int        `json:"status,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// ReceiptView is a verified provider receipt.
type ReceiptView struct {
	Status            ReceiptStatus `json:"status"`
	ProviderReference string        `json:"provider_reference"`
	OccurredAt        time.Time     `json:"occurred_at"`
	RecordedAt        time.Time     `json:"recorded_at"`
	RecordedBy        string        `json:"recorded_by"`
}

// DeliveryView is one durable delivery and everything that happened to it.
type DeliveryView struct {
	Org              string         `json:"org"`
	Workspace        string         `json:"workspace"`
	DeliveryID       string         `json:"delivery_id"`
	WebhookID        string         `json:"webhook_id"`
	Channel          string         `json:"channel"`
	Kind             string         `json:"kind"`
	Ref              string         `json:"ref"`
	Subject          string         `json:"subject,omitempty"`
	ContentType      string         `json:"content_type"`
	ContentHash      string         `json:"content_hash"`
	HashAlgo         string         `json:"hash_algo"`
	MaxAttempts      int            `json:"max_attempts"`
	Status           DeliveryStatus `json:"status"`
	Attempts         []AttemptView  `json:"attempts"`
	DeadLetterReason string         `json:"dead_letter_reason,omitempty"`
	Receipts         []ReceiptView  `json:"receipts,omitempty"`
	RedriveOf        string         `json:"redrive_of,omitempty"`
	RedrivenBy       string         `json:"redriven_by,omitempty"`
	RequestedAt      time.Time      `json:"requested_at"`
	RequestedBy      string         `json:"requested_by"`
	UpdatedAt        time.Time      `json:"updated_at"`
	Seq              uint64         `json:"seq"`
}

// DeliveryProjector folds the delivery stream into the read model.
type DeliveryProjector struct{}

// Name identifies the projector.
func (DeliveryProjector) Name() string { return DeliveryCollection }

// Collections lists the store collection this projector owns.
func (DeliveryProjector) Collections() []string { return []string{DeliveryCollection} }

// Apply maintains one record per delivery.
func (DeliveryProjector) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	update := func(deliveryID string, mutate func(*DeliveryView)) error {
		ok, err := store.UpdateDoc(ctx, s, DeliveryCollection, store.Key(e.Org, e.Workspace, deliveryID), func(v *DeliveryView) {
			mutate(v)
			v.UpdatedAt = e.Time
		})
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("decision_deliveries: %s seq %d for unknown delivery %q", e.Type, e.Seq, deliveryID)
		}
		return nil
	}
	switch e.Type {
	case TypeDeliveryRequested:
		var p DeliveryRequested
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_deliveries: decode requested seq %d: %w", e.Seq, err)
		}
		v := DeliveryView{
			Org: e.Org, Workspace: e.Workspace, DeliveryID: p.DeliveryID, WebhookID: p.WebhookID, Channel: p.Channel,
			Kind: p.Kind, Ref: p.Ref, Subject: p.Subject, ContentType: p.ContentType, ContentHash: p.ContentHash,
			HashAlgo: p.HashAlgo, MaxAttempts: p.MaxAttempts, Status: StatusPending, Attempts: []AttemptView{},
			RedriveOf: p.RedriveOf, RequestedAt: e.Time, RequestedBy: e.Actor, UpdatedAt: e.Time, Seq: e.Seq,
		}
		if err := store.PutDoc(ctx, s, DeliveryCollection, store.Key(e.Org, e.Workspace, p.DeliveryID), v); err != nil {
			return err
		}
		if p.RedriveOf == "" {
			return nil
		}
		return update(p.RedriveOf, func(v *DeliveryView) { v.RedrivenBy = p.DeliveryID })
	case TypeDeliveryAttemptStarted:
		var p DeliveryAttemptStarted
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_deliveries: decode attempt started seq %d: %w", e.Seq, err)
		}
		return update(p.DeliveryID, func(v *DeliveryView) {
			v.Attempts = append(v.Attempts, AttemptView{Attempt: p.Attempt, StartedAt: e.Time})
		})
	case TypeDeliveryAttempted:
		var p DeliveryAttempted
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_deliveries: decode attempted seq %d: %w", e.Seq, err)
		}
		return update(p.DeliveryID, func(v *DeliveryView) {
			for i := range v.Attempts {
				if v.Attempts[i].Attempt == p.Attempt {
					finished := e.Time
					v.Attempts[i].FinishedAt, v.Attempts[i].Outcome = &finished, p.Outcome
					v.Attempts[i].Status, v.Attempts[i].Error = p.Status, p.Error
				}
			}
			if p.Outcome == OutcomeAccepted && v.Status == StatusPending {
				v.Status = StatusAccepted
			}
		})
	case TypeDeliveryDeadLettered:
		var p DeliveryDeadLettered
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_deliveries: decode dead-lettered seq %d: %w", e.Seq, err)
		}
		return update(p.DeliveryID, func(v *DeliveryView) {
			v.DeadLetterReason = p.Reason
			// A receipt outranks the platform's own view of its attempts: the
			// provider has said what happened to the artifact.
			if len(v.Receipts) == 0 {
				v.Status = StatusDeadLettered
			}
		})
	case TypeDeliveryReceipt:
		var p DeliveryReceipt
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return fmt.Errorf("decision_deliveries: decode receipt seq %d: %w", e.Seq, err)
		}
		return update(p.DeliveryID, func(v *DeliveryView) {
			v.Receipts = append(v.Receipts, ReceiptView{
				Status: p.Status, ProviderReference: p.ProviderReference, OccurredAt: p.OccurredAt,
				RecordedAt: e.Time, RecordedBy: e.Actor,
			})
			v.Status = StatusDelivered
			if p.Status == ReceiptFailed {
				v.Status = StatusFailed
			}
		})
	}
	return nil
}

// DeliveryFilter narrows a delivery list. Empty fields match everything.
type DeliveryFilter struct {
	Kind   string
	Ref    string
	Status DeliveryStatus
}

// ListDeliveries returns the tenant's deliveries, newest first.
func ListDeliveries(ctx context.Context, s store.Store, id identity.Identity, filter DeliveryFilter) ([]DeliveryView, error) {
	all, err := store.ListByTime(ctx, s, DeliveryCollection, store.Key(id.Org, id.Workspace, ""),
		func(v DeliveryView) time.Time { return v.RequestedAt }, func(v DeliveryView) uint64 { return v.Seq }, true)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, v := range all {
		if (filter.Kind == "" || v.Kind == filter.Kind) && (filter.Ref == "" || v.Ref == filter.Ref) &&
			(filter.Status == "" || v.Status == filter.Status) {
			out = append(out, v)
		}
	}
	return out, nil
}

// ReadDelivery returns one delivery (false when the tenant has none by that id).
func ReadDelivery(ctx context.Context, s store.Store, id identity.Identity, deliveryID string) (DeliveryView, bool, error) {
	return store.GetDoc[DeliveryView](ctx, s, DeliveryCollection, store.Key(id.Org, id.Workspace, deliveryID))
}

// listOpen returns every tenant's deliveries that may still need an attempt.
func listOpen(ctx context.Context, s store.Store) ([]DeliveryView, error) {
	all, err := store.ListDocs[DeliveryView](ctx, s, DeliveryCollection, "")
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, v := range all {
		if v.Status == StatusPending {
			out = append(out, v)
		}
	}
	return out, nil
}

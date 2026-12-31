// SPDX-License-Identifier: AGPL-3.0-or-later

// Package notify is the platform's one outbound delivery subsystem. A channel
// is a webhook endpoint with a lifecycle: active, paused, or retired. Two
// things are sent to channels, over the same egress-guarded transport:
//
//   - Alerts (a firing monitor, model drift, an overdue case) are broadcast to
//     every active channel whose event filter matches, one attempt each. An
//     alert is a reading of current state, so the scheduler that raised it
//     raises it again on its next evaluation if nothing accepted it.
//   - Deliveries are addressed to one channel and carry an exact retained
//     artifact, such as an adverse-action notice. A delivery is durable: it is
//     retried with backoff to a bound, dead-lettered past it, and marked
//     delivered only by a receipt the channel's provider signed.
//
// A paused channel receives neither; a retired channel never does again.
// Every attempt is an effect performed in the imperative shell and recorded.
package notify

import "time"

// StreamWebhooks is the event stream for channels and alert attempts.
const StreamWebhooks = "decision.webhooks"

// StreamDeliveries is the event stream for durable deliveries.
const StreamDeliveries = "decision.deliveries"

// Event type identifiers.
const (
	TypeSubscribed   = "decision.webhook_subscribed"
	TypeUnsubscribed = "decision.webhook_unsubscribed"
	TypePaused       = "decision.webhook_paused"
	TypeResumed      = "decision.webhook_resumed"
	TypeDelivered    = "decision.webhook_delivered"

	TypeDeliveryRequested      = "decision.delivery_requested"
	TypeDeliveryAttemptStarted = "decision.delivery_attempt_started"
	TypeDeliveryAttempted      = "decision.delivery_attempted"
	TypeDeliveryDeadLettered   = "decision.delivery_dead_lettered"
	TypeDeliveryReceipt        = "decision.delivery_receipt_recorded"
)

// Subscribed registers a channel. Name, when set, is how a durable delivery
// addresses it; a channel without one receives alerts only. Template, when
// set, is a Go text/template rendered against an alert payload (empty sends
// the raw JSON). Events, when non-empty, routes only alerts whose reason is
// listed (empty receives all). ReceiptKey, when set, is the base64 Ed25519
// public key of the provider behind the endpoint: a delivery to this channel
// is marked delivered only by a receipt that key signed. MaxAttempts bounds
// the attempts of one durable delivery.
type Subscribed struct {
	WebhookID   string   `json:"webhook_id"`
	Name        string   `json:"name,omitempty"`
	URL         string   `json:"url"`
	Note        string   `json:"note,omitempty"`
	Template    string   `json:"template,omitempty"`
	Events      []string `json:"events,omitempty"`
	ReceiptKey  string   `json:"receipt_key,omitempty"`
	MaxAttempts int      `json:"max_attempts,omitempty"`
}

// Unsubscribed retires a channel. It is final.
type Unsubscribed struct {
	WebhookID string `json:"webhook_id"`
}

// Paused holds a channel: nothing is sent to it until it is resumed.
type Paused struct {
	WebhookID string `json:"webhook_id"`
	Reason    string `json:"reason"`
}

// Resumed releases a paused channel.
type Resumed struct {
	WebhookID string `json:"webhook_id"`
}

// Delivered records the outcome of one alert attempt.
type Delivered struct {
	WebhookID string    `json:"webhook_id"`
	URL       string    `json:"url"`
	OK        bool      `json:"ok"`
	Status    int       `json:"status,omitempty"`
	Error     string    `json:"error,omitempty"`
	Reason    string    `json:"reason,omitempty"` // what prompted the alert (e.g. "monitor check")
	At        time.Time `json:"at"`
}

// DeliveryRequested opens a durable delivery of one retained artifact to one
// channel. The bytes are not in the event: Kind and Ref name where they are
// retained, and ContentHash is what they must hash to when they are sent.
type DeliveryRequested struct {
	DeliveryID  string `json:"delivery_id"`
	WebhookID   string `json:"webhook_id"`
	Channel     string `json:"channel"`
	Kind        string `json:"kind"`
	Ref         string `json:"ref"`
	Subject     string `json:"subject,omitempty"`
	ContentType string `json:"content_type"`
	ContentHash string `json:"content_hash"`
	HashAlgo    string `json:"hash_algo"`
	MaxAttempts int    `json:"max_attempts"`
	// RedriveOf is the dead-lettered delivery this one repeats.
	RedriveOf string `json:"redrive_of,omitempty"`
}

// DeliveryAttemptStarted claims one numbered attempt before anything is sent,
// so two workers never send the same attempt and an attempt that never
// records a result is known to have been in flight.
type DeliveryAttemptStarted struct {
	DeliveryID string `json:"delivery_id"`
	Attempt    int    `json:"attempt"`
}

// DeliveryAttempted records how one attempt ended.
type DeliveryAttempted struct {
	DeliveryID string  `json:"delivery_id"`
	Attempt    int     `json:"attempt"`
	Outcome    Outcome `json:"outcome"`
	Status     int     `json:"status,omitempty"`
	Error      string  `json:"error,omitempty"`
}

// DeliveryDeadLettered ends a delivery that will not be attempted again.
type DeliveryDeadLettered struct {
	DeliveryID string `json:"delivery_id"`
	Reason     string `json:"reason"`
}

// ReceiptStatus is what a provider's receipt says became of the artifact.
type ReceiptStatus string

// Receipt statuses.
const (
	ReceiptDelivered ReceiptStatus = "delivered"
	ReceiptFailed    ReceiptStatus = "failed"
)

// DeliveryReceipt records a provider's receipt whose signature the platform
// verified against the channel's receipt key.
type DeliveryReceipt struct {
	DeliveryID        string        `json:"delivery_id"`
	Status            ReceiptStatus `json:"status"`
	ProviderReference string        `json:"provider_reference"`
	OccurredAt        time.Time     `json:"occurred_at"`
	Signature         string        `json:"signature"`
}

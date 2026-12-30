// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
)

// Stage is where a channel is in its lifecycle.
type Stage string

// Channel stages.
const (
	StageActive  Stage = "active"
	StagePaused  Stage = "paused"
	StageRetired Stage = "retired"
)

// Bounds on the attempts of one durable delivery.
const (
	DefaultMaxAttempts = 6
	MaxAttemptsLimit   = 12
)

var channelName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Handler is the channel write side (imperative shell).
type Handler struct {
	log   eventlog.Log
	now   func() time.Time
	newID func() string
}

// NewHandler builds a Handler using the system clock and a random id source.
func NewHandler(log eventlog.Log) *Handler {
	return &Handler{log: log, now: func() time.Time { return time.Now().UTC() }, newID: newID}
}

// WithNow overrides the clock used to stamp recorded events (deterministic
// tests, the demo seeder) and returns the handler.
func (h *Handler) WithNow(now func() time.Time) *Handler {
	h.now = now
	return h
}

func newID() string {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		panic("decision-engine: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// Subscription is the definition of a new channel.
type Subscription struct {
	URL         string   `json:"url"`
	Name        string   `json:"name,omitempty"`
	Note        string   `json:"note,omitempty"`
	Template    string   `json:"template,omitempty"`
	Events      []string `json:"events,omitempty"`
	ReceiptKey  string   `json:"receipt_key,omitempty"`
	MaxAttempts int      `json:"max_attempts,omitempty"`
}

// Subscribe registers a channel after validating its URL, name, template,
// receipt key, and retry bound. A name is unique in the workspace for good: a
// retired channel's name is not reused, so a delivery record never points at
// a different endpoint than the one it was sent to.
func (h *Handler) Subscribe(ctx context.Context, id identity.Identity, sub Subscription) (string, eventlog.Envelope, error) {
	if err := id.Valid(); err != nil {
		return "", eventlog.Envelope{}, err
	}
	u, err := url.Parse(sub.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", eventlog.Envelope{}, fmt.Errorf("notify: webhook url must be http(s), got %q", sub.URL)
	}
	// Validate the template up front so a malformed one is rejected at subscribe time,
	// not at every delivery.
	if err := validateTemplate(sub.Template); err != nil {
		return "", eventlog.Envelope{}, err
	}
	sub.Name = strings.TrimSpace(sub.Name)
	if sub.Name != "" && !channelName.MatchString(sub.Name) {
		return "", eventlog.Envelope{}, fmt.Errorf("notify: channel name %q must be lowercase letters, digits and hyphens, at most 63 characters", sub.Name)
	}
	if sub.ReceiptKey != "" {
		if _, err := parseReceiptKey(sub.ReceiptKey); err != nil {
			return "", eventlog.Envelope{}, err
		}
	}
	if sub.MaxAttempts < 0 || sub.MaxAttempts > MaxAttemptsLimit {
		return "", eventlog.Envelope{}, fmt.Errorf("notify: max_attempts must be between 1 and %d", MaxAttemptsLimit)
	}
	if sub.MaxAttempts == 0 {
		sub.MaxAttempts = DefaultMaxAttempts
	}
	wid := h.newID()
	unique := ""
	if sub.Name != "" {
		unique = "webhook.name\x00" + id.Org + "\x00" + id.Workspace + "\x00" + sub.Name
	}
	e, err := eventlog.AppendJSONUnique(ctx, h.log, id.Org, id.Workspace, id.Actor, StreamWebhooks, TypeSubscribed, h.now(), Subscribed{
		WebhookID: wid, Name: sub.Name, URL: sub.URL, Note: sub.Note, Template: sub.Template,
		Events: sub.Events, ReceiptKey: sub.ReceiptKey, MaxAttempts: sub.MaxAttempts,
	}, unique)
	if errors.Is(err, eventlog.ErrConflict) {
		return "", eventlog.Envelope{}, fmt.Errorf("notify: channel name %q is already taken in this workspace", sub.Name)
	}
	if err != nil {
		return "", eventlog.Envelope{}, err
	}
	return wid, e, nil
}

// parseReceiptKey decodes a base64 Ed25519 public key.
func parseReceiptKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("notify: receipt_key must be a base64 Ed25519 public key (%d bytes)", ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// Unsubscribe retires a channel. It is final: nothing is sent to it again,
// and the deliveries waiting on it are dead-lettered when next considered.
func (h *Handler) Unsubscribe(ctx context.Context, id identity.Identity, webhookID string) (eventlog.Envelope, error) {
	return h.transition(ctx, id, webhookID, TypeUnsubscribed, Unsubscribed{WebhookID: webhookID},
		func(c channelState) error {
			if c.stage == StageRetired {
				return fmt.Errorf("notify: active webhook %q not found", webhookID)
			}
			return nil
		})
}

// Pause holds an active channel. Alerts skip it and its deliveries wait.
func (h *Handler) Pause(ctx context.Context, id identity.Identity, webhookID, reason string) (eventlog.Envelope, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return eventlog.Envelope{}, errors.New("notify: a reason is required to pause a channel")
	}
	return h.transition(ctx, id, webhookID, TypePaused, Paused{WebhookID: webhookID, Reason: reason},
		func(c channelState) error {
			if c.stage != StageActive {
				return fmt.Errorf("notify: webhook %q is %s, not active", webhookID, c.stage)
			}
			return nil
		})
}

// Resume releases a paused channel.
func (h *Handler) Resume(ctx context.Context, id identity.Identity, webhookID string) (eventlog.Envelope, error) {
	return h.transition(ctx, id, webhookID, TypeResumed, Resumed{WebhookID: webhookID},
		func(c channelState) error {
			if c.stage != StagePaused {
				return fmt.Errorf("notify: webhook %q is %s, not paused", webhookID, c.stage)
			}
			return nil
		})
}

// transition appends one lifecycle event for a channel when allowed says its
// current state permits it. The claim on the channel's transition count
// fences two replicas that both read the same state.
func (h *Handler) transition(ctx context.Context, id identity.Identity, webhookID, typ string, payload any, allowed func(channelState) error) (eventlog.Envelope, error) {
	if err := id.Valid(); err != nil {
		return eventlog.Envelope{}, err
	}
	if webhookID == "" {
		return eventlog.Envelope{}, errors.New("notify: webhook_id is required")
	}
	channel, found, err := foldChannel(ctx, h.log, id, func(c channelState) bool { return c.sub.WebhookID == webhookID })
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if !found {
		return eventlog.Envelope{}, fmt.Errorf("notify: active webhook %q not found", webhookID)
	}
	if err := allowed(channel); err != nil {
		return eventlog.Envelope{}, err
	}
	unique := fmt.Sprintf("webhook.transition\x00%s\x00%s\x00%s\x00%d", id.Org, id.Workspace, webhookID, channel.transitions)
	e, err := eventlog.AppendJSONUnique(ctx, h.log, id.Org, id.Workspace, id.Actor, StreamWebhooks, typ, h.now(), payload, unique)
	if errors.Is(err, eventlog.ErrConflict) {
		return eventlog.Envelope{}, fmt.Errorf("notify: webhook %q changed while this was being applied; read it again", webhookID)
	}
	return e, err
}

// channelState is a channel folded from the log: what the write side and the
// delivery dispatcher decide from, never the read model, which may lag.
type channelState struct {
	sub         Subscribed
	stage       Stage
	transitions int
}

// foldChannel folds the tenant's channel stream and returns the first channel
// match accepts.
func foldChannel(ctx context.Context, log eventlog.Log, id identity.Identity, match func(channelState) bool) (channelState, bool, error) {
	evs, err := log.ReadTenantStream(ctx, id.Org, id.Workspace, StreamWebhooks, 0)
	if err != nil {
		return channelState{}, false, fmt.Errorf("notify: read channel lifecycle: %w", err)
	}
	channels := map[string]*channelState{}
	var order []string
	set := func(seq uint64, webhookID string, stage Stage) error {
		c, ok := channels[webhookID]
		if !ok {
			return fmt.Errorf("notify: lifecycle event seq %d for unknown webhook %q", seq, webhookID)
		}
		c.stage = stage
		c.transitions++
		return nil
	}
	for _, e := range evs {
		switch e.Type {
		case TypeSubscribed:
			var p Subscribed
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return channelState{}, false, fmt.Errorf("notify: decode subscribed seq %d: %w", e.Seq, err)
			}
			channels[p.WebhookID] = &channelState{sub: withChannelDefaults(p), stage: StageActive}
			order = append(order, p.WebhookID)
		case TypeUnsubscribed:
			var p Unsubscribed
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return channelState{}, false, fmt.Errorf("notify: decode unsubscribed seq %d: %w", e.Seq, err)
			}
			if err := set(e.Seq, p.WebhookID, StageRetired); err != nil {
				return channelState{}, false, err
			}
		case TypePaused:
			var p Paused
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return channelState{}, false, fmt.Errorf("notify: decode paused seq %d: %w", e.Seq, err)
			}
			if err := set(e.Seq, p.WebhookID, StagePaused); err != nil {
				return channelState{}, false, err
			}
		case TypeResumed:
			var p Resumed
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return channelState{}, false, fmt.Errorf("notify: decode resumed seq %d: %w", e.Seq, err)
			}
			if err := set(e.Seq, p.WebhookID, StageActive); err != nil {
				return channelState{}, false, err
			}
		}
	}
	for _, webhookID := range order {
		if c := channels[webhookID]; match(*c) {
			return *c, true, nil
		}
	}
	return channelState{}, false, nil
}

// withChannelDefaults gives a subscription recorded before channels had a
// retry bound the bound every channel now starts with.
func withChannelDefaults(p Subscribed) Subscribed {
	if p.MaxAttempts == 0 {
		p.MaxAttempts = DefaultMaxAttempts
	}
	return p
}

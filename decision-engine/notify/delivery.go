// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	platformscheduler "github.com/e6qu/intraktible/platform/scheduler"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/tenantgate"
)

// dispatchActor is the actor recorded on attempts the sweep makes.
const dispatchActor = "delivery-dispatcher"

// Headers a delivery request carries, so the receiving provider can tell
// repeats apart, verify what it was sent, and name the delivery in its receipt.
const (
	HeaderDeliveryID      = "Intraktible-Delivery-Id"
	HeaderDeliveryAttempt = "Intraktible-Delivery-Attempt"
	HeaderDeliveryKind    = "Intraktible-Delivery-Kind"
	HeaderDeliveryRef     = "Intraktible-Delivery-Ref"
	HeaderDeliverySubject = "Intraktible-Delivery-Subject"
	HeaderContentSHA256   = "Intraktible-Content-Sha256"
)

// Artifact is the exact bytes a delivery carries.
type Artifact struct {
	ContentType string
	Body        []byte
}

// ArtifactSource returns the retained artifact a delivery of one kind refers
// to, or false when it is no longer retained.
type ArtifactSource func(ctx context.Context, id identity.Identity, ref string) (Artifact, bool, error)

// ErrChannelUnavailable marks a send to a channel that cannot take one.
var ErrChannelUnavailable = errors.New("notify: channel unavailable")

// ErrDeliveryNotFound marks a delivery the tenant does not have.
var ErrDeliveryNotFound = errors.New("notify: delivery not found")

// Dispatcher sends durable deliveries. It decides from the log, never from
// the read model, so a decision made right after a write sees that write.
type Dispatcher struct {
	log     eventlog.Log
	store   store.Store
	client  *http.Client
	sources map[string]ArtifactSource
	now     func() time.Time
	newID   func() string
	leader  *platformscheduler.Leader
	tenants *tenantgate.Checker
	// backoffBase doubles after each failed attempt up to backoffCap.
	backoffBase time.Duration
	backoffCap  time.Duration
	// lease is how long an attempt that recorded no result is taken to be in
	// flight. Past it the attempt is known to be lost, and counts as failed.
	lease time.Duration
}

// NewDispatcher builds a Dispatcher. The client carries the egress policy and
// the per-attempt timeout.
func NewDispatcher(log eventlog.Log, st store.Store, client *http.Client) *Dispatcher {
	return &Dispatcher{
		log: log, store: st, client: client, sources: map[string]ArtifactSource{},
		now: func() time.Time { return time.Now().UTC() }, newID: newID,
		backoffBase: 30 * time.Second, backoffCap: time.Hour, lease: 2 * time.Minute,
	}
}

// WithNow overrides the clock and returns the dispatcher.
func (d *Dispatcher) WithNow(now func() time.Time) *Dispatcher {
	d.now = now
	return d
}

// WithTenants makes the dispatcher skip tenants the control plane refuses.
func (d *Dispatcher) WithTenants(gate tenantgate.Gate) *Dispatcher {
	d.tenants = tenantgate.NewChecker(gate, "delivery_dispatch")
	return d
}

// Gated reports whether the dispatcher consults the tenancy control plane.
func (d *Dispatcher) Gated() bool { return d.tenants.Wired() }

// WithLeader elects one leader per sweep epoch across redundant replicas.
func (d *Dispatcher) WithLeader(ldr *platformscheduler.Leader) *Dispatcher {
	d.leader = ldr
	return d
}

// WithSource registers where the artifacts of one kind are retained.
func (d *Dispatcher) WithSource(kind string, source ArtifactSource) *Dispatcher {
	d.sources[kind] = source
	return d
}

// SendCmd asks for one retained artifact to be delivered to one channel.
type SendCmd struct {
	Channel string
	Kind    string
	Ref     string
	Subject string
	// Artifact is the bytes as they were just retained. The request records
	// their hash; every attempt sends bytes that hash to it or does not send.
	Artifact Artifact
}

// Request opens a durable delivery and sends nothing. The channel must exist
// and not be retired; a paused channel takes the request and holds it.
func (d *Dispatcher) Request(ctx context.Context, id identity.Identity, cmd SendCmd) (string, error) {
	if err := id.Valid(); err != nil {
		return "", err
	}
	if _, ok := d.sources[cmd.Kind]; !ok {
		return "", fmt.Errorf("notify: no artifact source is registered for delivery kind %q", cmd.Kind)
	}
	if strings.TrimSpace(cmd.Ref) == "" {
		return "", errors.New("notify: a delivery needs the reference of the artifact it carries")
	}
	if len(cmd.Artifact.Body) == 0 || cmd.Artifact.ContentType == "" {
		return "", errors.New("notify: a delivery needs the artifact it carries and its content type")
	}
	channel, err := d.channelNamed(ctx, id, cmd.Channel)
	if err != nil {
		return "", err
	}
	return d.open(ctx, id, DeliveryRequested{
		WebhookID: channel.sub.WebhookID, Channel: channel.sub.Name,
		Kind: cmd.Kind, Ref: cmd.Ref, Subject: cmd.Subject,
		ContentType: cmd.Artifact.ContentType, ContentHash: hashBody(cmd.Artifact.Body), HashAlgo: "sha-256",
		MaxAttempts: channel.sub.MaxAttempts,
	}, "")
}

func (d *Dispatcher) channelNamed(ctx context.Context, id identity.Identity, name string) (channelState, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return channelState{}, fmt.Errorf("%w: a delivery is addressed to a channel by name", ErrChannelUnavailable)
	}
	channel, found, err := foldChannel(ctx, d.log, id, func(c channelState) bool { return c.sub.Name == name })
	if err != nil {
		return channelState{}, err
	}
	if !found {
		return channelState{}, fmt.Errorf("%w: no channel is named %q", ErrChannelUnavailable, name)
	}
	if channel.stage == StageRetired {
		return channelState{}, fmt.Errorf("%w: channel %q is retired", ErrChannelUnavailable, name)
	}
	return channel, nil
}

func (d *Dispatcher) open(ctx context.Context, id identity.Identity, request DeliveryRequested, unique string) (string, error) {
	request.DeliveryID = d.newID()
	if _, err := eventlog.AppendJSONUnique(ctx, d.log, id.Org, id.Workspace, id.Actor, StreamDeliveries, TypeDeliveryRequested, d.now(), request, unique); err != nil {
		return "", err
	}
	return request.DeliveryID, nil
}

func hashBody(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// deliveryState is one delivery folded from the log.
type deliveryState struct {
	request     DeliveryRequested
	requestedAt time.Time
	started     int
	startedAt   time.Time
	finished    int
	finishedAt  time.Time
	accepted    bool
	dead        bool
	receipts    []DeliveryReceipt
	redriven    bool
}

// settled reports that no further attempt will be made.
func (s deliveryState) settled() bool {
	return s.accepted || s.dead || len(s.receipts) > 0
}

func (d *Dispatcher) fold(ctx context.Context, id identity.Identity, deliveryID string) (deliveryState, error) {
	evs, err := d.log.ReadTenantStream(ctx, id.Org, id.Workspace, StreamDeliveries, 0)
	if err != nil {
		return deliveryState{}, fmt.Errorf("notify: read deliveries: %w", err)
	}
	var st deliveryState
	found := false
	for _, e := range evs {
		switch e.Type {
		case TypeDeliveryRequested:
			var p DeliveryRequested
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return deliveryState{}, fmt.Errorf("notify: decode delivery requested seq %d: %w", e.Seq, err)
			}
			if p.DeliveryID == deliveryID {
				st.request, st.requestedAt, found = p, e.Time, true
			}
			if p.RedriveOf == deliveryID {
				st.redriven = true
			}
		case TypeDeliveryAttemptStarted:
			var p DeliveryAttemptStarted
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return deliveryState{}, fmt.Errorf("notify: decode attempt started seq %d: %w", e.Seq, err)
			}
			if p.DeliveryID == deliveryID {
				st.started, st.startedAt = p.Attempt, e.Time
			}
		case TypeDeliveryAttempted:
			var p DeliveryAttempted
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return deliveryState{}, fmt.Errorf("notify: decode attempted seq %d: %w", e.Seq, err)
			}
			if p.DeliveryID == deliveryID {
				st.finished, st.finishedAt = p.Attempt, e.Time
				st.accepted = st.accepted || p.Outcome == OutcomeAccepted
			}
		case TypeDeliveryDeadLettered:
			var p DeliveryDeadLettered
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return deliveryState{}, fmt.Errorf("notify: decode dead-lettered seq %d: %w", e.Seq, err)
			}
			if p.DeliveryID == deliveryID {
				st.dead = true
			}
		case TypeDeliveryReceipt:
			var p DeliveryReceipt
			if err := json.Unmarshal(e.Payload, &p); err != nil {
				return deliveryState{}, fmt.Errorf("notify: decode receipt seq %d: %w", e.Seq, err)
			}
			if p.DeliveryID == deliveryID {
				st.receipts = append(st.receipts, p)
			}
		}
	}
	if !found {
		return deliveryState{}, fmt.Errorf("%w: %q", ErrDeliveryNotFound, deliveryID)
	}
	return st, nil
}

// backoff is the wait after the n-th failed attempt.
func (d *Dispatcher) backoff(n int) time.Duration {
	wait := d.backoffBase
	for i := 1; i < n && wait < d.backoffCap; i++ {
		wait *= 2
	}
	return min(wait, d.backoffCap)
}

// Attempt makes the next attempt of a delivery if one is due, and does
// nothing when the delivery is settled, held by a paused channel, waiting out
// its backoff, or being attempted by another worker. preloaded, when given,
// is the artifact as the caller just retained it, which spares the first
// attempt a read of a source that may not show it yet; it is checked against
// the requested hash like any other.
func (d *Dispatcher) Attempt(ctx context.Context, id identity.Identity, deliveryID string, preloaded *Artifact) error {
	st, err := d.fold(ctx, id, deliveryID)
	if err != nil {
		return err
	}
	if st.settled() {
		return nil
	}
	channel, found, err := foldChannel(ctx, d.log, id, func(c channelState) bool { return c.sub.WebhookID == st.request.WebhookID })
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("notify: delivery %q names unknown webhook %q", deliveryID, st.request.WebhookID)
	}
	switch channel.stage {
	case StageRetired:
		return d.deadLetter(ctx, id, deliveryID, fmt.Sprintf("channel %q was retired", st.request.Channel))
	case StagePaused:
		return nil
	case StageActive:
	}
	now := d.now()
	if st.started > st.finished {
		if now.Before(st.startedAt.Add(d.lease)) {
			return nil // in flight on another worker
		}
		// The worker that started this attempt recorded no result within the
		// lease: it is gone. What it sent, if anything, is unknown, so the
		// attempt counts as one that failed and may be repeated.
		lost := DeliveryAttempted{
			DeliveryID: deliveryID, Attempt: st.started, Outcome: OutcomeRetryable,
			Error: fmt.Sprintf("no result was recorded within %s of starting; the worker was lost", d.lease),
		}
		if err := d.finish(ctx, id, lost); err != nil {
			return err
		}
		if st.started >= st.request.MaxAttempts {
			return d.deadLetter(ctx, id, deliveryID, retryBoundReason(st.started, lost.Error))
		}
		// The lost attempt is its own backoff: the lease has already passed.
	} else if st.finished > 0 && now.Before(st.finishedAt.Add(d.backoff(st.finished))) {
		return nil
	}

	attempt := st.started + 1
	claim := fmt.Sprintf("delivery.attempt\x00%s\x00%s\x00%s\x00%d", id.Org, id.Workspace, deliveryID, attempt)
	_, err = eventlog.AppendJSONUnique(ctx, d.log, id.Org, id.Workspace, id.Actor, StreamDeliveries, TypeDeliveryAttemptStarted, now,
		DeliveryAttemptStarted{DeliveryID: deliveryID, Attempt: attempt}, claim)
	if errors.Is(err, eventlog.ErrConflict) {
		return nil // another worker claimed this attempt
	}
	if err != nil {
		return err
	}

	artifact, problem, err := d.artifact(ctx, id, st.request, preloaded)
	if err != nil {
		return err
	}
	if problem != "" {
		// Nothing was sent: what is retained is not what was requested.
		failed := DeliveryAttempted{DeliveryID: deliveryID, Attempt: attempt, Outcome: OutcomePermanent, Error: problem}
		if err := d.finish(ctx, id, failed); err != nil {
			return err
		}
		return d.deadLetter(ctx, id, deliveryID, problem)
	}
	result := d.post(ctx, channel.sub.URL, st.request, attempt, artifact)
	if err := d.finish(ctx, id, result); err != nil {
		return err
	}
	switch {
	case result.Outcome == OutcomePermanent:
		return d.deadLetter(ctx, id, deliveryID, "the endpoint refused the delivery: "+result.Error)
	case result.Outcome == OutcomeRetryable && attempt >= st.request.MaxAttempts:
		return d.deadLetter(ctx, id, deliveryID, retryBoundReason(attempt, result.Error))
	}
	return nil
}

func retryBoundReason(attempts int, last string) string {
	return fmt.Sprintf("the retry bound was reached after %d attempts; the last failed with: %s", attempts, last)
}

// artifact returns the bytes to send, or the reason they cannot be sent.
func (d *Dispatcher) artifact(ctx context.Context, id identity.Identity, request DeliveryRequested, preloaded *Artifact) (Artifact, string, error) {
	var artifact Artifact
	if preloaded != nil {
		artifact = *preloaded
	} else {
		source, ok := d.sources[request.Kind]
		if !ok {
			return Artifact{}, "", fmt.Errorf("notify: no artifact source is registered for delivery kind %q", request.Kind)
		}
		loaded, found, err := source(ctx, id, request.Ref)
		if err != nil {
			return Artifact{}, "", fmt.Errorf("notify: load %s %q: %w", request.Kind, request.Ref, err)
		}
		if !found {
			return Artifact{}, fmt.Sprintf("the %s for %q is no longer retained", request.Kind, request.Ref), nil
		}
		artifact = loaded
	}
	if hashBody(artifact.Body) != request.ContentHash || artifact.ContentType != request.ContentType {
		return Artifact{}, fmt.Sprintf("the retained %s for %q is not the one this delivery was opened for", request.Kind, request.Ref), nil
	}
	return artifact, "", nil
}

func (d *Dispatcher) post(ctx context.Context, url string, request DeliveryRequested, attempt int, artifact Artifact) DeliveryAttempted {
	result := DeliveryAttempted{DeliveryID: request.DeliveryID, Attempt: attempt}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(artifact.Body)) // #nosec G107 -- operator-configured channel, egress-guarded client
	if err != nil {
		result.Outcome, result.Error = OutcomePermanent, err.Error()
		return result
	}
	req.Header.Set("Content-Type", artifact.ContentType)
	req.Header.Set(HeaderDeliveryID, request.DeliveryID)
	req.Header.Set(HeaderDeliveryAttempt, strconv.Itoa(attempt))
	req.Header.Set(HeaderDeliveryKind, request.Kind)
	req.Header.Set(HeaderDeliveryRef, request.Ref)
	req.Header.Set(HeaderContentSHA256, request.ContentHash)
	if request.Subject != "" {
		req.Header.Set(HeaderDeliverySubject, request.Subject)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		result.Outcome, result.Error = OutcomeRetryable, scrubURL(err.Error(), url)
		return result
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	result.Status = resp.StatusCode
	result.Outcome = classifyStatus(resp.StatusCode)
	if result.Outcome != OutcomeAccepted {
		result.Error = fmt.Sprintf("non-2xx response: %d", resp.StatusCode)
	}
	return result
}

// scrubURL removes the endpoint's URL, which may carry a credential in its
// path or query, from a transport error before it is recorded.
func scrubURL(message, url string) string {
	return strings.ReplaceAll(message, url, "the channel endpoint")
}

func (d *Dispatcher) finish(ctx context.Context, id identity.Identity, result DeliveryAttempted) error {
	claim := fmt.Sprintf("delivery.attempted\x00%s\x00%s\x00%s\x00%d", id.Org, id.Workspace, result.DeliveryID, result.Attempt)
	_, err := eventlog.AppendJSONUnique(ctx, d.log, id.Org, id.Workspace, id.Actor, StreamDeliveries, TypeDeliveryAttempted, d.now(), result, claim)
	if errors.Is(err, eventlog.ErrConflict) {
		return nil // this attempt's result is already recorded
	}
	return err
}

func (d *Dispatcher) deadLetter(ctx context.Context, id identity.Identity, deliveryID, reason string) error {
	claim := fmt.Sprintf("delivery.dead\x00%s\x00%s\x00%s", id.Org, id.Workspace, deliveryID)
	_, err := eventlog.AppendJSONUnique(ctx, d.log, id.Org, id.Workspace, id.Actor, StreamDeliveries, TypeDeliveryDeadLettered, d.now(),
		DeliveryDeadLettered{DeliveryID: deliveryID, Reason: reason}, claim)
	if errors.Is(err, eventlog.ErrConflict) {
		return nil
	}
	return err
}

// Receipt is a provider's signed statement of what became of a delivery.
type Receipt struct {
	Status            ReceiptStatus `json:"status"`
	ProviderReference string        `json:"provider_reference"`
	OccurredAt        time.Time     `json:"occurred_at"`
	// Signature is the base64 Ed25519 signature of ReceiptMessage.
	Signature string `json:"signature"`
}

// ReceiptMessage is the exact bytes a provider signs. It binds the receipt to
// one delivery and to the hash of the bytes that delivery carried, so a
// receipt cannot be replayed for another delivery or another artifact.
func ReceiptMessage(deliveryID, contentHash string, status ReceiptStatus, providerReference string, occurredAt time.Time) []byte {
	return []byte(strings.Join([]string{
		"intraktible-delivery-receipt-v1",
		deliveryID,
		contentHash,
		string(status),
		providerReference,
		occurredAt.UTC().Format(time.RFC3339),
	}, "\n"))
}

// ErrReceiptRefused marks a receipt the platform will not record.
var ErrReceiptRefused = errors.New("notify: receipt refused")

// RecordReceipt verifies a provider's receipt against the channel's receipt
// key and records it. It is the only way a delivery becomes delivered.
func (d *Dispatcher) RecordReceipt(ctx context.Context, id identity.Identity, deliveryID string, receipt Receipt) (eventlog.Envelope, error) {
	if err := id.Valid(); err != nil {
		return eventlog.Envelope{}, err
	}
	st, err := d.fold(ctx, id, deliveryID)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	refuse := func(format string, args ...any) (eventlog.Envelope, error) {
		return eventlog.Envelope{}, fmt.Errorf("%w: %s", ErrReceiptRefused, fmt.Sprintf(format, args...))
	}
	if receipt.Status != ReceiptDelivered && receipt.Status != ReceiptFailed {
		return refuse("status must be %q or %q", ReceiptDelivered, ReceiptFailed)
	}
	if strings.TrimSpace(receipt.ProviderReference) == "" || strings.ContainsAny(receipt.ProviderReference, "\r\n") {
		return refuse("provider_reference is required and is one line")
	}
	if st.started == 0 {
		return refuse("nothing has been sent for this delivery")
	}
	if receipt.OccurredAt.IsZero() || receipt.OccurredAt.Before(st.requestedAt.Truncate(time.Second)) || receipt.OccurredAt.After(d.now().Add(5*time.Minute)) {
		return refuse("occurred_at must fall between the delivery's request and now")
	}
	channel, found, err := foldChannel(ctx, d.log, id, func(c channelState) bool { return c.sub.WebhookID == st.request.WebhookID })
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if !found || channel.sub.ReceiptKey == "" {
		return refuse("channel %q has no receipt key, so no receipt for it can be verified", st.request.Channel)
	}
	key, err := parseReceiptKey(channel.sub.ReceiptKey)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	signature, err := base64.StdEncoding.DecodeString(receipt.Signature)
	if err != nil {
		return refuse("signature is not base64")
	}
	message := ReceiptMessage(deliveryID, st.request.ContentHash, receipt.Status, receipt.ProviderReference, receipt.OccurredAt)
	if !ed25519.Verify(key, message, signature) {
		return refuse("the signature does not verify against the receipt key of channel %q", st.request.Channel)
	}
	claim := fmt.Sprintf("delivery.receipt\x00%s\x00%s\x00%s\x00%s", id.Org, id.Workspace, deliveryID, receipt.Signature)
	e, err := eventlog.AppendJSONUnique(ctx, d.log, id.Org, id.Workspace, id.Actor, StreamDeliveries, TypeDeliveryReceipt, d.now(), DeliveryReceipt{
		DeliveryID: deliveryID, Status: receipt.Status, ProviderReference: receipt.ProviderReference,
		OccurredAt: receipt.OccurredAt.UTC(), Signature: receipt.Signature,
	}, claim)
	if errors.Is(err, eventlog.ErrConflict) {
		return refuse("this receipt is already recorded")
	}
	return e, err
}

// Redrive opens a new delivery of the same artifact to the same channel in
// place of one that was dead-lettered or that the provider reported failed.
// A delivery is redriven once; the new one is redriven if it fails in turn.
func (d *Dispatcher) Redrive(ctx context.Context, id identity.Identity, deliveryID string) (string, error) {
	if err := id.Valid(); err != nil {
		return "", err
	}
	st, err := d.fold(ctx, id, deliveryID)
	if err != nil {
		return "", err
	}
	failed := len(st.receipts) > 0 && st.receipts[len(st.receipts)-1].Status == ReceiptFailed
	if !st.dead && !failed {
		return "", errors.New("notify: only a dead-lettered delivery, or one its provider reported failed, is redriven")
	}
	if st.redriven {
		return "", fmt.Errorf("notify: delivery %q was already redriven", deliveryID)
	}
	channel, err := d.channelNamed(ctx, id, st.request.Channel)
	if err != nil {
		return "", err
	}
	request := st.request
	request.RedriveOf, request.MaxAttempts = deliveryID, channel.sub.MaxAttempts
	claim := fmt.Sprintf("delivery.redrive\x00%s\x00%s\x00%s", id.Org, id.Workspace, deliveryID)
	newID, err := d.open(ctx, id, request, claim)
	if errors.Is(err, eventlog.ErrConflict) {
		return "", fmt.Errorf("notify: delivery %q was already redriven", deliveryID)
	}
	return newID, err
}

// TickSummary reports what one sweep did.
type TickSummary struct {
	Considered int
}

// Tick considers every delivery that is not settled and makes the attempts
// that are due. One delivery's failure to be considered does not stop the
// others; the first such failure is returned after the sweep.
func (d *Dispatcher) Tick(ctx context.Context) (TickSummary, error) {
	open, err := listOpen(ctx, d.store)
	if err != nil {
		return TickSummary{}, err
	}
	if open, err = tenantgate.Filter(ctx, d.tenants, open,
		func(v DeliveryView) (string, string) { return v.Org, v.Workspace }); err != nil {
		return TickSummary{}, err
	}
	var sum TickSummary
	var first error
	for _, v := range open {
		id := identity.Identity{Org: v.Org, Workspace: v.Workspace, Actor: dispatchActor}
		sum.Considered++
		if err := d.Attempt(ctx, id, v.DeliveryID, nil); err != nil && first == nil {
			first = fmt.Errorf("notify: delivery %s: %w", v.DeliveryID, err)
		}
	}
	return sum, first
}

// Run sweeps on a timer until ctx is cancelled.
func (d *Dispatcher) Run(ctx context.Context, interval time.Duration, report func(error)) {
	platformscheduler.RunLeader(ctx, d.leader, interval, "delivery_dispatch", "delivery dispatch", report, d.Tick, func(sum TickSummary) {
		if sum.Considered > 0 {
			slog.Info("delivery dispatch", "considered", sum.Considered)
		}
	})
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package notify_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/e6qu/intraktible/decision-engine/notify"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
)

const docKind = "test_document"

var tenant = identity.Identity{Org: "demo", Workspace: "main", Actor: "issuer"}

// endpoint is a channel's endpoint: it answers with the status the test last
// set and keeps what it received.
type endpoint struct {
	*httptest.Server
	mu       sync.Mutex
	status   int
	bodies   []string
	requests []http.Header
}

func newEndpoint(t *testing.T, status int) *endpoint {
	t.Helper()
	e := &endpoint{status: status}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		e.bodies = append(e.bodies, string(body))
		e.requests = append(e.requests, r.Header.Clone())
		status := e.status
		e.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(e.Close)
	return e
}

func (e *endpoint) answer(status int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.status = status
}

func (e *endpoint) hits() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.bodies)
}

// clock is the time every component of a test shares.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// crashing is a transport that takes the worker down in the middle of an
// attempt, after the attempt was claimed and before any result is recorded.
type crashing struct{}

func (crashing) RoundTrip(*http.Request) (*http.Response, error) { panic("worker lost mid-attempt") }

// rig is the delivery subsystem over one log and store, with the documents a
// delivery can carry held in memory as a feature that retains artifacts would.
type rig struct {
	*testutil.API
	clock      *clock
	dispatcher *notify.Dispatcher
	crasher    *notify.Dispatcher
	notifier   *notify.Notifier
	tenants    *testutil.TenantSwitch
	mu         sync.Mutex
	documents  map[string]string
}

func start(t *testing.T) *rig {
	t.Helper()
	log, st := testutil.NewLogStore(t)
	r := &rig{
		clock:     &clock{at: time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)},
		documents: map[string]string{}, tenants: &testutil.TenantSwitch{},
	}
	source := func(_ context.Context, id identity.Identity, ref string) (notify.Artifact, bool, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		body, ok := r.documents[id.Org+"/"+id.Workspace+"/"+ref]
		return notify.Artifact{ContentType: "text/plain", Body: []byte(body)}, ok, nil
	}
	r.dispatcher = notify.NewDispatcher(log, st, http.DefaultClient).
		WithNow(r.clock.now).WithSource(docKind, source).WithTenants(r.tenants)
	r.crasher = notify.NewDispatcher(log, st, &http.Client{Transport: crashing{}}).WithNow(r.clock.now).WithSource(docKind, source)
	r.notifier = notify.NewNotifier(log, st, http.DefaultClient).WithNow(r.clock.now)
	handler := notify.NewHandler(log).WithNow(r.clock.now)
	r.API = testutil.StartAPI(t, log, st, "test-key", tenant, func(mux *http.ServeMux) {
		notify.New(handler, r.dispatcher, st).Routes(mux)
	}, notify.Projector{}, notify.DeliveryProjector{})
	return r
}

func (r *rig) retain(id identity.Identity, ref, body string) notify.Artifact {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.documents[id.Org+"/"+id.Workspace+"/"+ref] = body
	return notify.Artifact{ContentType: "text/plain", Body: []byte(body)}
}

func (r *rig) channel(t *testing.T, body map[string]any) string {
	t.Helper()
	var out struct {
		WebhookID string `json:"webhook_id"`
	}
	r.Request(t, "POST", "/v1/webhooks", body, 201, &out)
	return out.WebhookID
}

// send retains a document and opens a delivery of it, as a platform feature
// does, then makes the first attempt.
func (r *rig) send(t *testing.T, channel, ref, body string) string {
	t.Helper()
	artifact := r.retain(tenant, ref, body)
	deliveryID, err := r.dispatcher.Request(context.Background(), tenant, notify.SendCmd{
		Channel: channel, Kind: docKind, Ref: ref, Subject: "applicant/7", Artifact: artifact,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.dispatcher.Attempt(context.Background(), tenant, deliveryID, &artifact); err != nil {
		t.Fatal(err)
	}
	return deliveryID
}

func (r *rig) view(t *testing.T, deliveryID string) notify.DeliveryView {
	t.Helper()
	var v notify.DeliveryView
	r.Request(t, "GET", "/v1/deliveries/"+deliveryID, nil, 200, &v)
	return v
}

// sweep runs the dispatcher's sweep once the read model has caught up.
func (r *rig) sweep(t *testing.T) {
	t.Helper()
	r.Request(t, "GET", "/v1/deliveries", nil, 200, nil)
	if _, err := r.dispatcher.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A delivery whose worker is lost mid-attempt is picked up again and reaches
// the provider, with the exact bytes and the headers that identify it.
func TestADeliverySurvivesALostWorker(t *testing.T) {
	r := start(t)
	target := newEndpoint(t, 200)
	r.channel(t, map[string]any{"url": target.URL, "name": "notices"})

	artifact := r.retain(tenant, "decision-1", "You were declined because of X.")
	deliveryID, err := r.dispatcher.Request(context.Background(), tenant, notify.SendCmd{
		Channel: "notices", Kind: docKind, Ref: "decision-1", Subject: "applicant/7", Artifact: artifact,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The worker claims the first attempt and dies before recording a result.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the crashing worker did not crash")
			}
		}()
		_ = r.crasher.Attempt(context.Background(), tenant, deliveryID, &artifact)
	}()
	if v := r.view(t, deliveryID); v.Status != notify.StatusPending || len(v.Attempts) != 1 || v.Attempts[0].FinishedAt != nil {
		t.Fatalf("after the crash: %+v", v)
	}

	// While the lost attempt could still be in flight, nobody sends a second.
	r.clock.advance(30 * time.Second)
	r.sweep(t)
	if target.hits() != 0 {
		t.Fatal("a second worker sent while the first attempt was still within its lease")
	}

	// Past the lease the attempt is known lost, and the next one is made.
	r.clock.advance(2 * time.Minute)
	r.sweep(t)
	v := r.view(t, deliveryID)
	if v.Status != notify.StatusAccepted || len(v.Attempts) != 2 {
		t.Fatalf("after recovery: %+v", v)
	}
	if v.Attempts[0].Outcome != notify.OutcomeRetryable || !strings.Contains(v.Attempts[0].Error, "the worker was lost") {
		t.Fatalf("the lost attempt was recorded as %+v", v.Attempts[0])
	}
	if target.hits() != 1 || target.bodies[0] != "You were declined because of X." {
		t.Fatalf("the endpoint received %v", target.bodies)
	}
	h := target.requests[0]
	if h.Get(notify.HeaderDeliveryID) != deliveryID || h.Get(notify.HeaderDeliveryAttempt) != "2" ||
		h.Get(notify.HeaderDeliveryKind) != docKind || h.Get(notify.HeaderDeliveryRef) != "decision-1" ||
		h.Get(notify.HeaderDeliverySubject) != "applicant/7" || h.Get(notify.HeaderContentSHA256) != v.ContentHash ||
		h.Get("Content-Type") != "text/plain" {
		t.Fatalf("headers = %v", h)
	}

	// An accepted delivery is not sent again.
	r.clock.advance(24 * time.Hour)
	r.sweep(t)
	if target.hits() != 1 {
		t.Fatalf("an accepted delivery was sent %d times", target.hits())
	}
}

// A suspended workspace's owed delivery is not sent while it is suspended,
// and is sent once the workspace is resumed.
func TestASuspendedWorkspacesDeliveryWaitsUntilItIsResumed(t *testing.T) {
	r := start(t)
	target := newEndpoint(t, 200)
	r.channel(t, map[string]any{"url": target.URL, "name": "notices"})
	artifact := r.retain(tenant, "decision-1", "You were declined because of X.")
	deliveryID, err := r.dispatcher.Request(context.Background(), tenant, notify.SendCmd{
		Channel: "notices", Kind: docKind, Ref: "decision-1", Subject: "applicant/7", Artifact: artifact,
	})
	if err != nil {
		t.Fatal(err)
	}

	r.tenants.Refuse(tenant.Org, tenant.Workspace, "workspace_suspended")
	r.sweep(t)
	if v := r.view(t, deliveryID); target.hits() != 0 || v.Status != notify.StatusPending || len(v.Attempts) != 0 {
		t.Fatalf("a suspended workspace's delivery was attempted: hits=%d view=%+v", target.hits(), v)
	}

	r.tenants.Allow(tenant.Org, tenant.Workspace)
	r.sweep(t)
	if v := r.view(t, deliveryID); target.hits() != 1 || v.Status != notify.StatusAccepted {
		t.Fatalf("the resumed workspace's delivery was not sent: hits=%d view=%+v", target.hits(), v)
	}
}

// A delivery to an endpoint that keeps failing is retried on a growing
// backoff, never before it is due, and dead-letters at the channel's bound.
func TestADeliveryDeadLettersAtItsRetryBound(t *testing.T) {
	r := start(t)
	target := newEndpoint(t, 503)
	r.channel(t, map[string]any{"url": target.URL, "name": "notices", "max_attempts": 3})
	deliveryID := r.send(t, "notices", "decision-1", "notice text")
	if target.hits() != 1 {
		t.Fatalf("first attempt: %d hits", target.hits())
	}

	// Not due: the first backoff is 30 seconds.
	r.clock.advance(20 * time.Second)
	r.sweep(t)
	if target.hits() != 1 {
		t.Fatal("an attempt was made before its backoff had passed")
	}
	r.clock.advance(15 * time.Second)
	r.sweep(t)
	if target.hits() != 2 {
		t.Fatalf("second attempt: %d hits", target.hits())
	}
	// The second backoff is a minute.
	r.clock.advance(45 * time.Second)
	r.sweep(t)
	if target.hits() != 2 {
		t.Fatal("the backoff did not grow")
	}
	r.clock.advance(20 * time.Second)
	r.sweep(t)

	v := r.view(t, deliveryID)
	if target.hits() != 3 || v.Status != notify.StatusDeadLettered || len(v.Attempts) != 3 ||
		!strings.Contains(v.DeadLetterReason, "retry bound was reached after 3 attempts") ||
		!strings.Contains(v.DeadLetterReason, "503") {
		t.Fatalf("hits=%d view=%+v", target.hits(), v)
	}
	// Dead is dead: the endpoint recovering does not revive it.
	target.answer(200)
	r.clock.advance(24 * time.Hour)
	r.sweep(t)
	if target.hits() != 3 {
		t.Fatal("a dead-lettered delivery was attempted again")
	}

	// It is redriven once, as a new delivery of the same bytes.
	var redriven struct {
		DeliveryID string `json:"delivery_id"`
	}
	r.Request(t, "POST", "/v1/deliveries/"+deliveryID+"/redrive", nil, 200, &redriven)
	next := r.view(t, redriven.DeliveryID)
	if next.Status != notify.StatusAccepted || next.RedriveOf != deliveryID || next.ContentHash != v.ContentHash || target.hits() != 4 {
		t.Fatalf("redrive: %+v", next)
	}
	if r.view(t, deliveryID).RedrivenBy != redriven.DeliveryID {
		t.Fatal("the dead delivery does not name the one that replaced it")
	}
	r.Request(t, "POST", "/v1/deliveries/"+deliveryID+"/redrive", nil, 400, nil)
	r.Request(t, "POST", "/v1/deliveries/"+redriven.DeliveryID+"/redrive", nil, 400, nil)
}

// An endpoint that refuses the delivery outright is not retried.
func TestARefusedDeliveryIsNotRetried(t *testing.T) {
	r := start(t)
	target := newEndpoint(t, 422)
	r.channel(t, map[string]any{"url": target.URL, "name": "notices"})
	deliveryID := r.send(t, "notices", "decision-1", "notice text")
	v := r.view(t, deliveryID)
	if v.Status != notify.StatusDeadLettered || !strings.Contains(v.DeadLetterReason, "refused the delivery") {
		t.Fatalf("view = %+v", v)
	}
	r.clock.advance(time.Hour)
	r.sweep(t)
	if target.hits() != 1 {
		t.Fatalf("a refused delivery was attempted %d times", target.hits())
	}
}

// Pausing a channel stops both kinds of sending to it, resuming releases what
// waited, and retiring ends what is still waiting.
func TestPauseAndRetireStopSending(t *testing.T) {
	r := start(t)
	target := newEndpoint(t, 200)
	webhookID := r.channel(t, map[string]any{"url": target.URL, "name": "notices"})

	r.Request(t, "POST", "/v1/webhooks/"+webhookID+"/pause", map[string]any{"reason": ""}, 400, nil)
	r.Request(t, "POST", "/v1/webhooks/"+webhookID+"/pause", map[string]any{"reason": "provider incident"}, 200, nil)
	r.Request(t, "POST", "/v1/webhooks/"+webhookID+"/pause", map[string]any{"reason": "again"}, 400, nil)
	var listed struct {
		Webhooks []notify.View `json:"webhooks"`
	}
	r.Request(t, "GET", "/v1/webhooks", nil, 200, &listed)
	if len(listed.Webhooks) != 1 || listed.Webhooks[0].Stage != notify.StagePaused || listed.Webhooks[0].Active ||
		listed.Webhooks[0].PausedReason != "provider incident" {
		t.Fatalf("paused channel listed as %+v", listed.Webhooks)
	}

	// A delivery to a paused channel is taken and held.
	held := r.send(t, "notices", "decision-1", "held notice")
	r.clock.advance(time.Hour)
	r.sweep(t)
	// An alert skips a paused channel.
	summary, err := r.notifier.Deliver(context.Background(), tenant, "monitor check", map[string]any{"fired": true})
	if err != nil {
		t.Fatal(err)
	}
	if target.hits() != 0 || len(summary.Results) != 0 || r.view(t, held).Status != notify.StatusPending {
		t.Fatalf("a paused channel received %d requests; alert results %+v", target.hits(), summary.Results)
	}

	r.Request(t, "POST", "/v1/webhooks/"+webhookID+"/resume", nil, 200, nil)
	r.sweep(t)
	if target.hits() != 1 || r.view(t, held).Status != notify.StatusAccepted {
		t.Fatalf("after resume: hits=%d view=%+v", target.hits(), r.view(t, held))
	}
	summary, err = r.notifier.Deliver(context.Background(), tenant, "monitor check", map[string]any{"fired": true})
	if err != nil || summary.Accepted != 1 {
		t.Fatalf("an alert to the resumed channel: %+v, %v", summary, err)
	}

	// Retire with a delivery still waiting: it is dead-lettered, nothing is
	// sent, and no new delivery can be addressed to the channel.
	target.answer(503)
	waiting := r.send(t, "notices", "decision-2", "second notice")
	hits := target.hits()
	r.Request(t, "DELETE", "/v1/webhooks/"+webhookID, nil, 200, nil)
	r.clock.advance(time.Hour)
	r.sweep(t)
	v := r.view(t, waiting)
	if v.Status != notify.StatusDeadLettered || !strings.Contains(v.DeadLetterReason, "was retired") || target.hits() != hits {
		t.Fatalf("after retire: hits %d→%d view=%+v", hits, target.hits(), v)
	}
	artifact := r.retain(tenant, "decision-3", "third")
	_, err = r.dispatcher.Request(context.Background(), tenant, notify.SendCmd{Channel: "notices", Kind: docKind, Ref: "decision-3", Artifact: artifact})
	if !errors.Is(err, notify.ErrChannelUnavailable) {
		t.Fatalf("a delivery to a retired channel: %v", err)
	}
	// A retired channel's name stays taken, so old records keep meaning one endpoint.
	r.Request(t, "POST", "/v1/webhooks", map[string]any{"url": target.URL, "name": "notices"}, 400, nil)
	r.Request(t, "POST", "/v1/deliveries/"+waiting+"/redrive", nil, 409, nil)
}

func signReceipt(key ed25519.PrivateKey, deliveryID, hash string, status notify.ReceiptStatus, reference string, at time.Time) map[string]any {
	signature := ed25519.Sign(key, notify.ReceiptMessage(deliveryID, hash, status, reference, at))
	return map[string]any{
		"status": status, "provider_reference": reference, "occurred_at": at.Format(time.RFC3339),
		"signature": base64.StdEncoding.EncodeToString(signature),
	}
}

// "Delivered" is said only by a receipt the channel's provider signed. The
// endpoint accepting the request is "accepted", and nothing a caller states
// changes that.
func TestOnlyAVerifiedReceiptMarksADeliveryDelivered(t *testing.T) {
	r := start(t)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	target := newEndpoint(t, 200)
	r.channel(t, map[string]any{"url": target.URL, "name": "notices", "receipt_key": base64.StdEncoding.EncodeToString(public)})
	r.channel(t, map[string]any{"url": target.URL, "name": "unsigned"})

	first := r.send(t, "notices", "decision-1", "notice one")
	second := r.send(t, "notices", "decision-2", "notice two")
	v := r.view(t, first)
	if v.Status != notify.StatusAccepted {
		t.Fatalf("an accepted request is %q", v.Status)
	}
	at := r.clock.now().Add(time.Minute)
	r.clock.advance(2 * time.Minute)
	path := "/v1/deliveries/" + first + "/receipt"

	// A caller's bare statement, a signature by another key, a receipt signed
	// for another delivery, and one for other bytes are all refused.
	r.Request(t, "POST", path, map[string]any{"status": "delivered", "provider_reference": "x", "occurred_at": at.Format(time.RFC3339)}, 422, nil)
	r.Request(t, "POST", path, signReceipt(stranger, first, v.ContentHash, notify.ReceiptDelivered, "mail-1", at), 422, nil)
	r.Request(t, "POST", path, signReceipt(private, second, v.ContentHash, notify.ReceiptDelivered, "mail-1", at), 422, nil)
	r.Request(t, "POST", path, signReceipt(private, first, r.view(t, second).ContentHash, notify.ReceiptDelivered, "mail-1", at), 422, nil)
	// A valid signature whose stated facts were altered afterwards is refused.
	altered := signReceipt(private, first, v.ContentHash, notify.ReceiptFailed, "mail-1", at)
	altered["status"] = "delivered"
	r.Request(t, "POST", path, altered, 422, nil)
	if got := r.view(t, first); got.Status != notify.StatusAccepted || len(got.Receipts) != 0 {
		t.Fatalf("a refused receipt changed the delivery: %+v", got)
	}

	receipt := signReceipt(private, first, v.ContentHash, notify.ReceiptDelivered, "mail-1", at)
	r.Request(t, "POST", path, receipt, 200, nil)
	got := r.view(t, first)
	if got.Status != notify.StatusDelivered || len(got.Receipts) != 1 || got.Receipts[0].ProviderReference != "mail-1" {
		t.Fatalf("after the receipt: %+v", got)
	}
	// The same receipt is recorded once.
	r.Request(t, "POST", path, receipt, 422, nil)

	// A channel with no receipt key can be sent to, and never reaches delivered.
	unsigned := r.send(t, "unsigned", "decision-3", "notice three")
	r.Request(t, "POST", "/v1/deliveries/"+unsigned+"/receipt",
		signReceipt(private, unsigned, r.view(t, unsigned).ContentHash, notify.ReceiptDelivered, "mail-3", at), 422, nil)

	// The provider reporting a failure makes the delivery failed, and redrivable.
	r.Request(t, "POST", "/v1/deliveries/"+second+"/receipt",
		signReceipt(private, second, r.view(t, second).ContentHash, notify.ReceiptFailed, "returned-to-sender", at), 200, nil)
	if got := r.view(t, second); got.Status != notify.StatusFailed {
		t.Fatalf("after a failure receipt: %+v", got)
	}
	r.Request(t, "POST", "/v1/deliveries/"+second+"/redrive", nil, 200, nil)
	r.Request(t, "POST", "/v1/deliveries/"+first+"/redrive", nil, 400, nil)

	r.Request(t, "POST", "/v1/deliveries/unknown/receipt", receipt, 404, nil)
	var filtered struct {
		Deliveries []notify.DeliveryView `json:"deliveries"`
	}
	r.Request(t, "GET", "/v1/deliveries?kind="+docKind+"&ref=decision-1", nil, 200, &filtered)
	if len(filtered.Deliveries) != 1 || filtered.Deliveries[0].DeliveryID != first {
		t.Fatalf("filtered list = %+v", filtered.Deliveries)
	}
}

// A delivery sends the bytes it was opened for or nothing: when what is
// retained has changed, or is gone, it dead-letters without a request.
func TestADeliveryNeverSendsBytesItWasNotOpenedFor(t *testing.T) {
	r := start(t)
	target := newEndpoint(t, 503)
	r.channel(t, map[string]any{"url": target.URL, "name": "notices"})

	changed := r.send(t, "notices", "decision-1", "original notice")
	r.retain(tenant, "decision-1", "corrected notice")
	gone := r.send(t, "notices", "decision-2", "another notice")
	r.mu.Lock()
	delete(r.documents, "demo/main/decision-2")
	r.mu.Unlock()
	hits := target.hits()

	target.answer(200)
	r.clock.advance(time.Minute)
	r.sweep(t)
	if target.hits() != hits {
		t.Fatalf("%d requests were sent for artifacts that no longer match", target.hits()-hits)
	}
	if v := r.view(t, changed); v.Status != notify.StatusDeadLettered || !strings.Contains(v.DeadLetterReason, "is not the one this delivery was opened for") {
		t.Fatalf("changed artifact: %+v", v)
	}
	if v := r.view(t, gone); v.Status != notify.StatusDeadLettered || !strings.Contains(v.DeadLetterReason, "no longer retained") {
		t.Fatalf("missing artifact: %+v", v)
	}
}

// A delivery belongs to its tenant: another tenant cannot read it, record a
// receipt for it, redrive it, or address the first tenant's channel.
func TestDeliveriesAreTenantScoped(t *testing.T) {
	r := start(t)
	target := newEndpoint(t, 200)
	r.channel(t, map[string]any{"url": target.URL, "name": "notices"})
	deliveryID := r.send(t, "notices", "decision-1", "notice")

	other := identity.Identity{Org: "demo", Workspace: "other", Actor: "intruder"}
	ctx := context.Background()
	if err := r.dispatcher.Attempt(ctx, other, deliveryID, nil); !errors.Is(err, notify.ErrDeliveryNotFound) {
		t.Fatalf("another tenant attempted the delivery: %v", err)
	}
	if _, err := r.dispatcher.RecordReceipt(ctx, other, deliveryID, notify.Receipt{}); !errors.Is(err, notify.ErrDeliveryNotFound) {
		t.Fatalf("another tenant recorded a receipt: %v", err)
	}
	if _, err := r.dispatcher.Redrive(ctx, other, deliveryID); !errors.Is(err, notify.ErrDeliveryNotFound) {
		t.Fatalf("another tenant redrove the delivery: %v", err)
	}
	artifact := r.retain(other, "decision-9", "theirs")
	if _, err := r.dispatcher.Request(ctx, other, notify.SendCmd{Channel: "notices", Kind: docKind, Ref: "decision-9", Artifact: artifact}); !errors.Is(err, notify.ErrChannelUnavailable) {
		t.Fatalf("another tenant addressed this tenant's channel: %v", err)
	}
}

func TestChannelDefinitionsAreValidated(t *testing.T) {
	r := start(t)
	for name, body := range map[string]map[string]any{
		"a name with capitals":      {"url": "https://x.example/h", "name": "Notices"},
		"a receipt key that is not": {"url": "https://x.example/h", "receipt_key": "bm90IGEga2V5"},
		"too many attempts":         {"url": "https://x.example/h", "max_attempts": 13},
		"negative attempts":         {"url": "https://x.example/h", "max_attempts": -1},
		"a url that is not http":    {"url": "ftp://x.example/h"},
	} {
		t.Run(name, func(t *testing.T) { r.Request(t, "POST", "/v1/webhooks", body, 400, nil) })
	}
	r.channel(t, map[string]any{"url": "https://x.example/h"})
	var listed struct {
		Webhooks []notify.View `json:"webhooks"`
	}
	r.Request(t, "GET", "/v1/webhooks", nil, 200, &listed)
	if len(listed.Webhooks) != 1 || listed.Webhooks[0].MaxAttempts != notify.DefaultMaxAttempts || listed.Webhooks[0].Stage != notify.StageActive {
		t.Fatalf("listed = %+v", listed.Webhooks)
	}
	// A delivery is addressed by name, so an unnamed channel takes alerts only,
	// and a kind with nowhere to read its artifacts from is refused.
	ctx := context.Background()
	artifact := notify.Artifact{ContentType: "text/plain", Body: []byte("x")}
	if _, err := r.dispatcher.Request(ctx, tenant, notify.SendCmd{Channel: "", Kind: docKind, Ref: "d", Artifact: artifact}); !errors.Is(err, notify.ErrChannelUnavailable) {
		t.Fatalf("a delivery with no channel: %v", err)
	}
	if _, err := r.dispatcher.Request(ctx, tenant, notify.SendCmd{Channel: "notices", Kind: "unregistered", Ref: "d", Artifact: artifact}); err == nil {
		t.Fatal("a delivery of an unregistered kind was opened")
	}
}

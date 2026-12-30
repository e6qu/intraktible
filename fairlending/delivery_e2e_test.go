// SPDX-License-Identifier: AGPL-3.0-or-later

package fairlending_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/e6qu/intraktible/decision-engine/notify"
	"github.com/e6qu/intraktible/fairlending"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
)

// A notice issued through a channel is sent by the platform: the provider
// receives the exact issued bytes, an endpoint that is down is retried by the
// sweep, and the notice is delivered only once the provider's receipt verifies.
func TestANoticeIssuedThroughAChannelIsDeliveredByThePlatform(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 7, 29, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
	log, st := testutil.NewLogStore(t)
	id := identity.Identity{Org: "acme", Workspace: "risk", Actor: "operator"}

	status := http.StatusServiceUnavailable
	var received []string
	var headers []http.Header
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, string(body))
		headers = append(headers, r.Header.Clone())
		answer := status
		mu.Unlock()
		w.WriteHeader(answer)
	}))
	defer provider.Close()

	dispatcher := notify.NewDispatcher(log, st, http.DefaultClient).WithNow(clock).
		WithSource(fairlending.DeliveryKindNotice, fairlending.NoticeSource(st))
	svc := fairlending.New(fairlending.NewHandler(log).WithNow(clock), st).WithNow(clock).WithDispatcher(dispatcher)
	channels := notify.New(notify.NewHandler(log).WithNow(clock), dispatcher, st)
	for _, decisionID := range []string{"dec-1", "dec-2"} {
		declined(t, st, id, decisionID, clock())
	}
	api := testutil.StartAPI(t, log, st, "operator-key", id, func(mux *http.ServeMux) {
		svc.Routes(mux)
		channels.Routes(mux)
	}, fairlending.SettingsProjector{}, fairlending.IssuanceProjector{}, notify.Projector{}, notify.DeliveryProjector{})
	api.Request(t, http.MethodPut, "/v1/fairlending/settings", fairlending.Settings{
		CreditorName: "Original Bank", CreditorAddress: "1 First Street",
	}, http.StatusOK, nil)

	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuePath := "/v1/decisions/dec-1/adverse-action/issue"
	// A channel is named exactly when the method is a channel, and it must exist.
	api.Request(t, http.MethodPost, issuePath, map[string]any{"method": "channel"}, http.StatusBadRequest, nil)
	api.Request(t, http.MethodPost, issuePath, map[string]any{"method": "mail", "channel": "mail-house"}, http.StatusBadRequest, nil)
	api.Request(t, http.MethodPost, issuePath, map[string]any{"method": "channel", "channel": "mail-house"}, http.StatusConflict, nil)
	api.Request(t, http.MethodGet, "/v1/decisions/dec-1/adverse-action/issued", nil, http.StatusNotFound, nil)

	api.Request(t, http.MethodPost, "/v1/webhooks", map[string]any{
		"url": provider.URL, "name": "mail-house", "max_attempts": 3,
		"receipt_key": base64.StdEncoding.EncodeToString(public),
	}, http.StatusCreated, nil)

	var issuedAck struct {
		DeliveryID string `json:"delivery_id"`
	}
	api.Request(t, http.MethodPost, issuePath, map[string]any{"method": "channel", "channel": "mail-house"}, http.StatusOK, &issuedAck)
	if issuedAck.DeliveryID == "" {
		t.Fatal("issuing through a channel returned no delivery")
	}
	issued := downloadArtifact(t, api, "/v1/decisions/dec-1/adverse-action/issued")
	hash, _ := fairlending.HashNotice(issued)

	var delivery notify.DeliveryView
	read := func() notify.DeliveryView {
		api.Request(t, http.MethodGet, "/v1/deliveries/"+issuedAck.DeliveryID, nil, http.StatusOK, &delivery)
		return delivery
	}
	// The provider was down for the first attempt: the notice is issued, and
	// not yet accepted.
	if v := read(); v.Status != notify.StatusPending || len(v.Attempts) != 1 || v.Kind != fairlending.DeliveryKindNotice ||
		v.Ref != "dec-1" || v.Subject != "applicant/APP-1" || v.ContentHash != hash || v.Channel != "mail-house" {
		t.Fatalf("after the first attempt: %+v", v)
	}
	var rendered struct {
		Issuance fairlending.IssuanceView `json:"issuance"`
	}
	api.Request(t, http.MethodGet, "/v1/decisions/dec-1/adverse-action?format=json", nil, http.StatusOK, &rendered)
	if rendered.Issuance.Method != fairlending.DeliveryChannel || rendered.Issuance.Channel != "mail-house" {
		t.Fatalf("issuance = %+v", rendered.Issuance)
	}

	// The provider recovers and the sweep sends the same bytes again.
	mu.Lock()
	status = http.StatusAccepted
	mu.Unlock()
	advance(time.Minute)
	if _, err := dispatcher.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if v := read(); v.Status != notify.StatusAccepted || len(v.Attempts) != 2 {
		t.Fatalf("after the retry: %+v", v)
	}
	mu.Lock()
	if len(received) != 2 || received[0] != issued || received[1] != issued {
		t.Fatalf("the provider received %q, want the issued notice twice", received)
	}
	if got := headers[1]; got.Get(notify.HeaderContentSHA256) != hash || got.Get(notify.HeaderDeliveryRef) != "dec-1" ||
		got.Get("Content-Type") != fairlending.NoticeContentType || got.Get(notify.HeaderDeliveryAttempt) != "2" {
		t.Fatalf("headers = %v", got)
	}
	mu.Unlock()

	// Accepted is not delivered. The provider's signed receipt is.
	occurred := clock().Add(time.Hour)
	advance(2 * time.Hour)
	signature := ed25519.Sign(private, notify.ReceiptMessage(issuedAck.DeliveryID, hash, notify.ReceiptDelivered, "USPS-9400", occurred))
	api.Request(t, http.MethodPost, "/v1/deliveries/"+issuedAck.DeliveryID+"/receipt", map[string]any{
		"status": "delivered", "provider_reference": "USPS-9400", "occurred_at": occurred.Format(time.RFC3339),
		"signature": base64.StdEncoding.EncodeToString(signature),
	}, http.StatusOK, nil)
	if v := read(); v.Status != notify.StatusDelivered || v.Receipts[0].ProviderReference != "USPS-9400" {
		t.Fatalf("after the receipt: %+v", v)
	}

	// A notice re-issued after a delivery was opened is different bytes: the
	// waiting delivery says so and does not send the newer text in its place.
	mu.Lock()
	status = http.StatusServiceUnavailable
	mu.Unlock()
	var second struct {
		DeliveryID string `json:"delivery_id"`
	}
	api.Request(t, http.MethodPost, "/v1/decisions/dec-2/adverse-action/issue", map[string]any{"method": "channel", "channel": "mail-house"}, http.StatusOK, &second)
	advance(24 * time.Hour) // the rendered notice carries its date
	api.Request(t, http.MethodPost, "/v1/decisions/dec-2/adverse-action/issue", map[string]any{"method": "mail"}, http.StatusOK, nil)
	api.Request(t, http.MethodGet, "/v1/deliveries", nil, http.StatusOK, nil)
	mu.Lock()
	sent := len(received)
	mu.Unlock()
	if _, err := dispatcher.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	var stale notify.DeliveryView
	api.Request(t, http.MethodGet, "/v1/deliveries/"+second.DeliveryID, nil, http.StatusOK, &stale)
	mu.Lock()
	defer mu.Unlock()
	if stale.Status != notify.StatusDeadLettered || !strings.Contains(stale.DeadLetterReason, "is not the one this delivery was opened for") || len(received) != sent {
		t.Fatalf("a superseded notice: sent %d more, view %+v", len(received)-sent, stale)
	}
}

// Without a delivery subsystem the channel method is refused, not recorded.
func TestTheChannelMethodNeedsADeliverySubsystem(t *testing.T) {
	now := time.Date(2026, 7, 29, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	log, st := testutil.NewLogStore(t)
	id := identity.Identity{Org: "acme", Workspace: "risk", Actor: "operator"}
	svc := fairlending.New(fairlending.NewHandler(log).WithNow(clock), st).WithNow(clock)
	declined(t, st, id, "dec-1", now)
	api := testutil.StartAPI(t, log, st, "operator-key", id, svc.Routes, fairlending.SettingsProjector{}, fairlending.IssuanceProjector{})
	api.Request(t, http.MethodPut, "/v1/fairlending/settings", fairlending.Settings{
		CreditorName: "Original Bank", CreditorAddress: "1 First Street",
	}, http.StatusOK, nil)
	api.Request(t, http.MethodPost, "/v1/decisions/dec-1/adverse-action/issue",
		map[string]any{"method": "channel", "channel": "mail-house"}, http.StatusBadRequest, nil)
	api.Request(t, http.MethodGet, "/v1/decisions/dec-1/adverse-action/issued", nil, http.StatusNotFound, nil)
}

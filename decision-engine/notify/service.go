// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// Service is the HTTP surface for channels and durable deliveries.
type Service struct {
	cmd        *Handler
	dispatcher *Dispatcher
	store      store.Store
}

// New wires the channel write side, the dispatcher and the read models to HTTP.
func New(cmd *Handler, dispatcher *Dispatcher, st store.Store) *Service {
	if cmd == nil || dispatcher == nil {
		panic("notify: a channel handler and a dispatcher are required")
	}
	return &Service{cmd: cmd, dispatcher: dispatcher, store: st}
}

// Routes registers the channel and delivery endpoints. There is no endpoint
// that opens a delivery: the platform feature that retains an artifact opens
// it, so what a delivery carries is never supplied by a caller.
func (s *Service) Routes(mux *http.ServeMux) {
	httpx.Register(mux, []httpx.Route{
		{Method: "POST", Pattern: "/v1/webhooks", Handler: s.subscribe},
		{Method: "GET", Pattern: "/v1/webhooks", Handler: s.list},
		{Method: "DELETE", Pattern: "/v1/webhooks/{webhook_id}", Handler: s.unsubscribe},
		{Method: "POST", Pattern: "/v1/webhooks/{webhook_id}/pause", Handler: s.pause},
		{Method: "POST", Pattern: "/v1/webhooks/{webhook_id}/resume", Handler: s.resume},
	})
	httpx.Register(mux, []httpx.Route{
		{Method: "GET", Pattern: "/v1/deliveries", Handler: s.deliveries},
		{Method: "GET", Pattern: "/v1/deliveries/{delivery_id}", Handler: s.delivery},
		{Method: "POST", Pattern: "/v1/deliveries/{delivery_id}/receipt", Handler: s.receipt},
		{Method: "POST", Pattern: "/v1/deliveries/{delivery_id}/redrive", Handler: s.redrive},
	})
}

func (s *Service) subscribe(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var sub Subscription
	if err := httpx.DecodeJSON(r, &sub); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	wid, e, err := s.cmd.Subscribe(r.Context(), id, sub)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"webhook_id": wid, "event_id": e.ID, "seq": e.Seq})
}

func (s *Service) unsubscribe(w http.ResponseWriter, r *http.Request) {
	httpx.Act(w, r, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.Unsubscribe(r.Context(), id, r.PathValue("webhook_id"))
	})
}

func (s *Service) pause(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.Act(w, r, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.Pause(r.Context(), id, r.PathValue("webhook_id"), req.Reason)
	})
}

func (s *Service) resume(w http.ResponseWriter, r *http.Request) {
	httpx.Act(w, r, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.Resume(r.Context(), id, r.PathValue("webhook_id"))
	})
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	vs, err := List(r.Context(), s.store, id)
	httpx.WriteList(w, "webhooks", vs, err)
}

func (s *Service) deliveries(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	vs, err := ListDeliveries(r.Context(), s.store, id, DeliveryFilter{
		Kind: q.Get("kind"), Ref: q.Get("ref"), Status: DeliveryStatus(q.Get("status")),
	})
	httpx.WriteList(w, "deliveries", vs, err)
}

func (s *Service) delivery(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	deliveryID := r.PathValue("delivery_id")
	v, found, err := ReadDelivery(r.Context(), s.store, id, deliveryID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("delivery %s not found", deliveryID))
		return
	}
	httpx.JSON(w, http.StatusOK, v)
}

// receipt records a provider's signed receipt. A receipt that does not verify
// records nothing.
func (s *Service) receipt(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req Receipt
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := s.dispatcher.RecordReceipt(r.Context(), id, r.PathValue("delivery_id"), req)
	switch {
	case errors.Is(err, ErrDeliveryNotFound):
		httpx.Error(w, http.StatusNotFound, err)
	case errors.Is(err, ErrReceiptRefused):
		httpx.Error(w, http.StatusUnprocessableEntity, err)
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, err)
	default:
		httpx.JSON(w, http.StatusOK, map[string]any{"event_id": e.ID, "seq": e.Seq})
	}
}

// redrive opens a new delivery in place of a dead-lettered or failed one and
// makes its first attempt.
func (s *Service) redrive(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	newID, err := s.dispatcher.Redrive(r.Context(), id, r.PathValue("delivery_id"))
	switch {
	case errors.Is(err, ErrDeliveryNotFound):
		httpx.Error(w, http.StatusNotFound, err)
		return
	case errors.Is(err, ErrChannelUnavailable):
		httpx.Error(w, http.StatusConflict, err)
		return
	case err != nil:
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := s.dispatcher.Attempt(r.Context(), id, newID, nil); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"delivery_id": newID})
}

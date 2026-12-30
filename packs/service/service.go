// SPDX-License-Identifier: AGPL-3.0-or-later

// Package service is the solution-packs HTTP shell.
package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/e6qu/intraktible/decision-engine/authoring"
	"github.com/e6qu/intraktible/packs/command"
	"github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/packs/projection"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// FirstParty lists the packs the binary ships.
type FirstParty interface {
	All() []domain.Manifest
}

// Service is the solution-packs HTTP shell.
type Service struct {
	cmd        *command.Handler
	firstParty FirstParty
	store      store.Store
}

// New constructs a packs Service.
func New(cmd *command.Handler, firstParty FirstParty, st store.Store) *Service {
	if cmd == nil || firstParty == nil || st == nil {
		panic("packs: service requires a command handler, a first-party catalog, and a store")
	}
	return &Service{cmd: cmd, firstParty: firstParty, store: st}
}

// Routes registers the solution-pack endpoints.
func (s *Service) Routes(mux *http.ServeMux) {
	httpx.Register(mux, []httpx.Route{
		{Method: "GET", Pattern: "/v1/pack-catalog", Handler: s.catalog},
		{Method: "GET", Pattern: "/v1/pack-publishers", Handler: s.publishers},
		{Method: "GET", Pattern: "/v1/packs", Handler: s.list},
		{Method: "POST", Pattern: "/v1/packs", Handler: s.defineSigned},
		{Method: "GET", Pattern: "/v1/packs/{name}", Handler: s.get},
		{Method: "POST", Pattern: "/v1/packs/{name}/register", Handler: s.registerFirstParty},
		{Method: "GET", Pattern: "/v1/packs/{name}/versions/{version}/plan", Handler: s.plan},
	})
	mux.HandleFunc("POST /v1/packs/{name}/install", s.applier(s.cmd.Install))
	mux.HandleFunc("POST /v1/packs/{name}/upgrade", s.applier(s.cmd.Upgrade))
	mux.HandleFunc("POST /v1/packs/{name}/rollback", s.applier(s.cmd.Rollback))
	mux.HandleFunc("POST /v1/packs/{name}/retire", s.retire)
}

func (s *Service) catalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := httpx.Caller(w, r); !ok {
		return
	}
	manifests := s.firstParty.All()
	entries := make([]projection.CatalogEntry, 0, len(manifests))
	for _, manifest := range manifests {
		flows, err := projection.Summarize(manifest)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		entries = append(entries, projection.CatalogEntry{
			Name: manifest.Name, Version: manifest.Version, Title: manifest.Title,
			Description: manifest.Description, Flows: flows,
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"packs": entries})
}

func (s *Service) publishers(w http.ResponseWriter, r *http.Request) {
	if _, ok := httpx.Caller(w, r); !ok {
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"publishers": s.cmd.Trusted()})
}

func (s *Service) status(r *http.Request, id identity.Identity, view projection.PackView) (projection.PackStatus, error) {
	out := projection.PackStatus{PackView: view, Changes: make([]projection.ChangeStatus, 0, len(view.Changes))}
	for _, change := range view.Changes {
		entry := projection.ChangeStatus{Change: change}
		if change.ChangeSetID != "" {
			changeSet, found, err := authoring.ReadChangeSet(r.Context(), s.store, id, change.ChangeSetID)
			if err != nil {
				return projection.PackStatus{}, err
			}
			if !found {
				return projection.PackStatus{}, fmt.Errorf("packs: pack %q names changeset %q, which authoring does not have", view.Name, change.ChangeSetID)
			}
			entry.ChangeSetState, entry.PublishedVersion = changeSet.State, changeSet.PublishedVersion
		}
		out.Changes = append(out.Changes, entry)
	}
	return out, nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	views, err := projection.List(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]projection.PackStatus, 0, len(views))
	for _, view := range views {
		item, err := s.status(r, id, view)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		items = append(items, item)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"packs": items})
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	view, found, err := projection.Read(r.Context(), s.store, id, r.PathValue("name"))
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, errors.New("packs: pack not found"))
		return
	}
	item, err := s.status(r, id, view)
	httpx.WriteOne(w, item, true, err, "packs: pack not found")
}

// defineSigned registers a published pack version. A document that does not
// trace to a trusted publisher key is refused with 422 and records nothing.
func (s *Service) defineSigned(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var signed domain.Signed
	if err := httpx.DecodeJSON(r, &signed); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	manifest, envelope, err := s.cmd.DefineSigned(r.Context(), id, signed)
	if errors.Is(err, domain.ErrUntrusted) {
		httpx.Error(w, http.StatusUnprocessableEntity, err)
		return
	}
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"name": manifest.Name, "version": manifest.Version, "seq": envelope.Seq,
	})
}

func (s *Service) registerFirstParty(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	version, envelope, err := s.cmd.DefineBuiltin(r.Context(), id, name)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"name": name, "version": version, "seq": envelope.Seq})
}

func (s *Service) plan(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	version, err := strconv.Atoi(r.PathValue("version"))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("packs: version %q is not a number", r.PathValue("version")))
		return
	}
	plan, err := s.cmd.Plan(r.Context(), id, r.PathValue("name"), version)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, plan)
}

type versionRequest struct {
	Version int `json:"version"`
}

// applier serves one of install, upgrade, and rollback: each applies a
// version and answers with the authoring objects that produced.
func (s *Service) applier(
	apply func(ctx context.Context, id identity.Identity, name string, version int) (command.Applied, error),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.Caller(w, r)
		if !ok {
			return
		}
		var request versionRequest
		if err := httpx.DecodeJSON(r, &request); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		applied, err := apply(r.Context(), id, r.PathValue("name"), request.Version)
		if errors.Is(err, domain.ErrUntrusted) {
			httpx.Error(w, http.StatusUnprocessableEntity, err)
			return
		}
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"event_id": applied.Event.ID, "seq": applied.Event.Seq, "changes": applied.Changes,
		})
	}
}

type retireRequest struct {
	Reason string `json:"reason"`
}

func (s *Service) retire(w http.ResponseWriter, r *http.Request) {
	var request retireRequest
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		return s.cmd.Retire(r.Context(), id, r.PathValue("name"), request.Reason)
	})
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package fairlending

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/intraktible/decision-engine/history"
	"github.com/e6qu/intraktible/decision-engine/notify"
	"github.com/e6qu/intraktible/decision-engine/policy"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/store"
)

// Service exposes the fair-lending surface: the disparate-impact report, the
// per-flow config that parameterizes it, the workspace adverse-action settings, and
// adverse-action notice generation. Reads are folded from existing read models; the
// two configs are the only write side.
type Service struct {
	cmd        *Handler
	store      store.Store
	dispatcher *notify.Dispatcher
	now        func() time.Time
}

// New wires the fair-lending write side and read models to HTTP.
func New(cmd *Handler, st store.Store) *Service {
	return &Service{cmd: cmd, store: st, now: func() time.Time { return time.Now().UTC() }}
}

// WithDispatcher lets a notice be issued through a delivery channel. Without
// one, that method is refused.
func (s *Service) WithDispatcher(dispatcher *notify.Dispatcher) *Service {
	s.dispatcher = dispatcher
	return s
}

// WithNow overrides the rendering clock. Production uses the UTC wall clock; tests
// and deterministic seeders record the exact date that became part of an artifact.
func (s *Service) WithNow(now func() time.Time) *Service {
	s.now = now
	return s
}

// Routes registers the fair-lending endpoints.
func (s *Service) Routes(mux *http.ServeMux) {
	httpx.Register(mux, []httpx.Route{
		{Method: "GET", Pattern: "/v1/fairlending/report", Handler: s.report},
		{Method: "GET", Pattern: "/v1/fairlending/settings", Handler: s.getSettings},
		{Method: "PUT", Pattern: "/v1/fairlending/settings", Handler: s.setSettings},
		{Method: "GET", Pattern: "/v1/flows/{flow_id}/fairlending", Handler: s.getConfig},
		{Method: "PUT", Pattern: "/v1/flows/{flow_id}/fairlending", Handler: s.setConfig},
		{Method: "GET", Pattern: "/v1/decisions/{decision_id}/adverse-action", Handler: s.adverseAction},
		{Method: "GET", Pattern: "/v1/decisions/{decision_id}/adverse-action/issued", Handler: s.issuedAdverseAction},
		{Method: "POST", Pattern: "/v1/decisions/{decision_id}/adverse-action/issue", Handler: s.issueAdverseAction},
		// The adverse-action work queue: declines and whether each has had its
		// notice issued yet (the 30-day-clock surface an operator works from).
		{Method: "GET", Pattern: "/v1/adverse-actions", Handler: s.adverseActions},
	})
}

// report builds the disparate-impact report for a flow. flow is required; the
// attribute/favorable/threshold come from the query, or from the flow's stored
// config when the query omits them. Rendered as JSON (default), CSV, or Markdown.
func (s *Service) report(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	p := Params{
		FlowID: q.Get("flow"), Attribute: q.Get("attribute"), Environment: q.Get("env"),
		ExperimentID: q.Get("experiment"), Arm: q.Get("arm"),
		MissingTreatment: q.Get("missing"),
	}
	if raw := strings.TrimSpace(q.Get("intersections")); raw != "" {
		for _, attribute := range strings.Split(raw, ",") {
			if attribute = strings.TrimSpace(attribute); attribute != "" {
				p.IntersectionAttributes = append(p.IntersectionAttributes, attribute)
			}
		}
	}
	if raw := q.Get("cohort"); raw != "" {
		cohort, err := strconv.Atoi(raw)
		if err != nil || cohort < 1 {
			httpx.Error(w, http.StatusBadRequest, fmt.Errorf("cohort must be a positive integer"))
			return
		}
		p.Cohort = cohort
	}
	if p.FlowID == "" {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("flow is required"))
		return
	}
	if fav := q.Get("favorable"); fav != "" {
		d := policy.Disposition(fav)
		if d != policy.Approve && d != policy.Decline && d != policy.Refer {
			httpx.Error(w, http.StatusBadRequest, fmt.Errorf("favorable must be approve, decline, or refer"))
			return
		}
		p.Favorable = d
	}

	// When the request omits the attribute, fall back to the flow's stored config so
	// the report can run from its first-class settings rather than ad-hoc params.
	if p.Attribute == "" {
		cfg, found, err := ReadConfig(r.Context(), s.store, id, p.FlowID)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		if !found {
			httpx.Error(w, http.StatusBadRequest, fmt.Errorf("attribute is required (no fair-lending config is set for this flow)"))
			return
		}
		p.Attribute, p.Favorable, p.Threshold = cfg.Attribute, cfg.Favorable, cfg.Threshold
	}

	rep, err := Build(r.Context(), s.store, id, p, s.now())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	switch q.Get("format") {
	case "csv":
		doc, err := CSV(rep)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		httpx.Download(w, "text/csv; charset=utf-8", "disparate-impact.csv", doc)
	case "md", "markdown":
		httpx.Download(w, "text/markdown; charset=utf-8", "disparate-impact.md", Markdown(rep))
	default:
		httpx.JSON(w, http.StatusOK, rep)
	}
}

func (s *Service) getConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	v, found, err := ReadConfig(r.Context(), s.store, id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		v = ConfigView{FlowID: flowID}
	}
	httpx.JSON(w, http.StatusOK, v)
}

type configRequest struct {
	Attribute string             `json:"attribute"`
	Favorable policy.Disposition `json:"favorable"`
	Threshold float64            `json:"threshold"`
}

func (s *Service) setConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req configRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := s.cmd.SetConfig(r.Context(), id, r.PathValue("flow_id"), req.Attribute, req.Favorable, req.Threshold)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"event_id": e.ID, "seq": e.Seq})
}

func (s *Service) getSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	v, found, err := ReadSettings(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		v = SettingsView{}
	}
	httpx.JSON(w, http.StatusOK, v)
}

func (s *Service) setSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req Settings
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := s.cmd.SetSettings(r.Context(), id, req)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"event_id": e.ID, "seq": e.Seq})
}

// adverseAction renders the ECOA / Reg B notice for a declined decision. Markdown by
// default (the filed document); ?format=json returns { notice } for embedding. It is
// a 400, not a 500, when the decision is not a decline or the workspace has no
// creditor configured — those are caller-fixable states, not server faults.
func (s *Service) adverseAction(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	decisionID := r.PathValue("decision_id")
	rec, found, err := history.Read(r.Context(), s.store, id, decisionID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("decision %s not found", decisionID))
		return
	}
	settings, _, err := ReadSettings(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	opts := NoticeOptions{BasedOnConsumerReport: r.URL.Query().Get("consumer_report") == "true"}
	notice, err := Notice(rec, settings.Settings, opts, s.now())
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if r.URL.Query().Get("format") == "json" {
		issuance, issued, err := ReadIssuance(r.Context(), s.store, id, decisionID)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		resp := map[string]any{"decision_id": decisionID, "notice": notice}
		if issued {
			resp["issuance"] = issuance
		}
		httpx.JSON(w, http.StatusOK, resp)
		return
	}
	httpx.Download(w, "text/markdown; charset=utf-8", "adverse-action-"+sanitize(decisionID)+".md", notice)
}

// issuedAdverseAction downloads the exact immutable bytes recorded at issuance. It
// never re-renders from current settings: a legacy issuance without retained bytes
// is reported explicitly instead of being passed off as the historical document.
func (s *Service) issuedAdverseAction(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	decisionID := r.PathValue("decision_id")
	issuance, issued, err := ReadIssuance(r.Context(), s.store, id, decisionID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !issued {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("adverse-action notice for decision %s has not been issued", decisionID))
		return
	}
	artifact, found, err := ReadIssuedArtifact(r.Context(), s.store, id, decisionID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusConflict, fmt.Errorf("exact artifact is unavailable for this legacy issuance"))
		return
	}
	hash, algo := HashNotice(artifact.Artifact)
	if algo != issuance.HashAlgo || hash != issuance.ContentHash ||
		artifact.HashAlgo != issuance.HashAlgo || artifact.ContentHash != issuance.ContentHash {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("issued adverse-action artifact failed its recorded integrity check"))
		return
	}
	if artifact.ContentType != NoticeContentType || issuance.ContentType != NoticeContentType {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("issued adverse-action artifact has unsupported content type"))
		return
	}
	httpx.Download(w, artifact.ContentType, "adverse-action-"+sanitize(decisionID)+"-issued.md", artifact.Artifact)
}

type issueRequest struct {
	Method DeliveryMethod `json:"method"`
	// Channel names the delivery channel, for the "channel" method.
	Channel               string `json:"channel,omitempty"`
	BasedOnConsumerReport bool   `json:"based_on_consumer_report"`
}

// issueAdverseAction issues the adverse-action notice for a declined decision.
// It renders the notice exactly as the download does — so the recorded content
// hash is of the served document — and refuses (400) if the decision is not a
// decline, the creditor/CRA is unconfigured, or the notice carries no reasons.
//
// With the "channel" method the platform sends the issued bytes itself: a
// durable delivery is opened before the issuance is recorded and its first
// attempt is made after, so a crash between the two leaves either a delivery
// with nothing to send, which dead-letters, or an issued notice the delivery
// sweep sends. With any other method the issuance records the issuer's own
// statement of how the notice was served.
func (s *Service) issueAdverseAction(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	decisionID := r.PathValue("decision_id")
	var req issueRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	rec, found, err := history.Read(r.Context(), s.store, id, decisionID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("decision %s not found", decisionID))
		return
	}
	settings, _, err := ReadSettings(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	opts := NoticeOptions{BasedOnConsumerReport: req.BasedOnConsumerReport}
	notice, err := Notice(rec, settings.Settings, opts, s.now())
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	cmd := IssueCmd{
		DecisionID:            decisionID,
		Subject:               subjectOf(rec),
		Method:                req.Method,
		Channel:               strings.TrimSpace(req.Channel),
		BasedOnConsumerReport: req.BasedOnConsumerReport,
		PrincipalReasons:      principalReasons(rec),
		Artifact:              notice,
	}
	if err := cmd.Validate(); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	artifact := notify.Artifact{ContentType: NoticeContentType, Body: []byte(notice)}
	deliveryID := ""
	if cmd.Method == DeliveryChannel {
		if s.dispatcher == nil {
			httpx.Error(w, http.StatusBadRequest, fmt.Errorf("this deployment has no delivery subsystem, so a notice cannot be issued through a channel"))
			return
		}
		deliveryID, err = s.dispatcher.Request(r.Context(), id, notify.SendCmd{
			Channel: cmd.Channel, Kind: DeliveryKindNotice, Ref: decisionID, Subject: cmd.Subject, Artifact: artifact,
		})
		if errors.Is(err, notify.ErrChannelUnavailable) {
			httpx.Error(w, http.StatusConflict, err)
			return
		}
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
	}
	e, err := s.cmd.Issue(r.Context(), id, cmd)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	resp := map[string]any{"event_id": e.ID, "seq": e.Seq}
	if deliveryID != "" {
		if err := s.dispatcher.Attempt(r.Context(), id, deliveryID, &artifact); err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		resp["delivery_id"] = deliveryID
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// adverseActionItem is one row of the work queue: a declined decision and whether its
// notice has been issued, with the age of the decision so the 30-day clock is visible.
type adverseActionItem struct {
	DecisionID string        `json:"decision_id"`
	FlowID     string        `json:"flow_id"`
	Slug       string        `json:"slug"`
	Subject    string        `json:"subject,omitempty"`
	DecidedAt  time.Time     `json:"decided_at"`
	AgeDays    int           `json:"age_days"`
	Issued     bool          `json:"issued"`
	Issuance   *IssuanceView `json:"issuance,omitempty"`
}

// adverseActions lists the tenant's declined decisions and their notice status.
// ?status=pending returns only declines with no issuance yet (the work to do);
// ?status=issued returns only those served; default returns both.
func (s *Service) adverseActions(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	recs, err := history.List(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	issuances, err := ListIssuances(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	byDecision := make(map[string]IssuanceView, len(issuances))
	for _, iv := range issuances {
		byDecision[iv.DecisionID] = iv
	}
	status := r.URL.Query().Get("status")
	now := s.now()
	items := make([]adverseActionItem, 0)
	for _, rec := range recs {
		if policy.Disposition(rec.Disposition) != policy.Decline {
			continue
		}
		iv, issued := byDecision[rec.DecisionID]
		if (status == "pending" && issued) || (status == "issued" && !issued) {
			continue
		}
		decidedAt := rec.EndedAt
		if decidedAt.IsZero() {
			decidedAt = rec.StartedAt
		}
		item := adverseActionItem{
			DecisionID: rec.DecisionID, FlowID: rec.FlowID, Slug: rec.Slug, Subject: subjectOf(rec),
			DecidedAt: decidedAt, AgeDays: int(now.Sub(decidedAt).Hours() / 24), Issued: issued,
		}
		if issued {
			ivCopy := iv
			item.Issuance = &ivCopy
		}
		items = append(items, item)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"adverse_actions": items, "total": len(items)})
}

// subjectOf keys a decision's data subject as "type/id" — the same key consent, PII
// sealing, and erasure use — or "" when the decision referenced no entity.
func subjectOf(rec history.Record) string {
	if rec.EntityType == "" || rec.EntityID == "" {
		return ""
	}
	return rec.EntityType + "/" + rec.EntityID
}

// sanitize keeps a decision id safe for a download filename.
func sanitize(s string) string {
	if s == "" {
		return "notice"
	}
	var b []rune
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b = append(b, r)
		default:
			b = append(b, '_')
		}
	}
	return string(b)
}

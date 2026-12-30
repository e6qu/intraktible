// SPDX-License-Identifier: AGPL-3.0-or-later

package scim

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/e6qu/intraktible/platform/identity"
)

// scimPage applies SCIM 1-based startIndex/count paging to a result set and returns
// the page plus the response metadata (startIndex, itemsPerPage, totalResults). A
// missing/invalid param defaults to "from the start, all rows", so an IdP that does
// not page still gets the full directory; one that does (Okta/Azure beyond a page
// size) now gets bounded pages instead of silently re-fetching everything.
func scimPage[T any](all []T, q url.Values) (page []T, startIndex, itemsPerPage, total int) {
	total = len(all)
	startIndex = 1
	if v, err := strconv.Atoi(q.Get("startIndex")); err == nil && v >= 1 {
		startIndex = v
	}
	count := total
	if v, err := strconv.Atoi(q.Get("count")); err == nil && v >= 0 {
		count = v
	}
	lo := min(startIndex-1, total)
	hi := min(lo+count, total)
	return all[lo:hi], startIndex, hi - lo, total
}

// Memberships is what a user's provisioning state does to their access. A
// user is a person in the organization's identity provider; userName is the
// actor their memberships and credentials carry.
type Memberships interface {
	// Deactivated is called before a user is recorded inactive.
	Deactivated(ctx context.Context, org, userName string) error
	// Reactivated is called before a user is recorded active again.
	Reactivated(ctx context.Context, org, userName string) error
	// Removed is called before a user's record is deleted.
	Removed(ctx context.Context, org, userName string) error
}

// Service is the SCIM 2.0 Users HTTP surface. It authenticates the IdP with a
// static bearer token and provisions into one configured tenant (org,
// workspace) — the tenant whose OIDC SSO it backs. A user's deactivation,
// reactivation and removal are carried into their memberships in that
// organization before they are recorded here, so a failure leaves the IdP
// with an error to retry and never a user recorded as handled who was not.
type Service struct {
	store       *Store
	token       string
	org         string
	workspace   string
	memberships Memberships
}

// NewService builds the SCIM service. token is the bearer credential the IdP
// presents; org/workspace is the tenant users are provisioned into;
// memberships carries provisioning changes into access.
func NewService(s *Store, token, org, workspace string, memberships Memberships) *Service {
	if memberships == nil {
		panic("scim: a service needs the memberships its provisioning changes act on")
	}
	return &Service{store: s, token: token, org: org, workspace: workspace, memberships: memberships}
}

// tenant is the fixed (org, workspace) this SCIM surface provisions into, as the
// identity.Identity the Store now takes — so the tenancy is one value, not a
// transposable (org, workspace) pair, at every Store call.
func (svc *Service) tenant() identity.Identity {
	return identity.Identity{Org: svc.org, Workspace: svc.workspace}
}

// Routes registers the SCIM Users endpoints (mounted public; bearer-authed here).
func (svc *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /scim/v2/Users", svc.auth(svc.create))
	mux.HandleFunc("GET /scim/v2/Users", svc.auth(svc.list))
	mux.HandleFunc("GET /scim/v2/Users/{id}", svc.auth(svc.get))
	mux.HandleFunc("PATCH /scim/v2/Users/{id}", svc.auth(svc.patch))
	mux.HandleFunc("DELETE /scim/v2/Users/{id}", svc.auth(svc.remove))
	mux.HandleFunc("POST /scim/v2/Groups", svc.auth(svc.createGroup))
	mux.HandleFunc("GET /scim/v2/Groups", svc.auth(svc.listGroups))
	mux.HandleFunc("GET /scim/v2/Groups/{id}", svc.auth(svc.getGroup))
	mux.HandleFunc("PUT /scim/v2/Groups/{id}", svc.auth(svc.replaceGroup))
	mux.HandleFunc("PATCH /scim/v2/Groups/{id}", svc.auth(svc.patchGroup))
	mux.HandleFunc("DELETE /scim/v2/Groups/{id}", svc.auth(svc.removeGroup))
}

func (svc *Service) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if svc.token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(svc.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "invalid bearer token")
			return
		}
		h(w, r)
	}
}

// maxSCIMBody caps any SCIM request body. IdP payloads are small; these endpoints
// sit outside the authenticated chain's body limit (behind only the static bearer
// token), so each handler must bound its own read to stop a hostile/huge body from
// exhausting memory. Routed through readSCIMBody/decodeSCIM so no handler can forget.
const maxSCIMBody = 1 << 20

func readSCIMBody(r *http.Request) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, maxSCIMBody))
}

// decodeSCIM bounds and JSON-decodes a SCIM request body into v, writing a 400 and
// returning false on a read/parse error.
func decodeSCIM(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := readSCIMBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read SCIM request body")
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid SCIM request body")
		return false
	}
	return true
}

func (svc *Service) create(w http.ResponseWriter, r *http.Request) {
	body, err := readSCIMBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read SCIM user body")
		return
	}
	var u User
	if err := json.Unmarshal(body, &u); err != nil {
		writeError(w, http.StatusBadRequest, "invalid SCIM user body")
		return
	}
	// SCIM (RFC 7643 §4.1.1) treats an omitted "active" as true. User.Active is a
	// plain bool, so an omitted field decodes to false and would provision the user
	// already-deactivated — locking them out of login. Probe for presence and
	// default to active when the IdP omitted it.
	var probe struct {
		Active *bool `json:"active"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		writeError(w, http.StatusBadRequest, "invalid SCIM user body")
		return
	}
	if probe.Active == nil {
		u.Active = true
	}
	u.Org, u.Workspace, u.ID = svc.org, svc.workspace, ""
	if err := svc.provisioned(r.Context(), u); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	created, err := svc.store.Create(r.Context(), u)
	if err != nil {
		// A duplicate userName is the SCIM 409 case IdPs expect.
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "already exists") {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	write(w, http.StatusCreated, created)
}

// provisioned carries a user the IdP is creating, or re-sending under an
// externalId it has sent before, into their memberships. A user sent inactive
// has no access from the start; one sent active gets back what an earlier
// deactivation suspended. A re-send under another userName is a rename: the
// name is the actor, so the old name's memberships end.
func (svc *Service) provisioned(ctx context.Context, u User) error {
	name := strings.TrimSpace(u.UserName)
	if name == "" {
		return nil // refused by the store, with the reason
	}
	if u.ExternalID != "" {
		prior, known, err := svc.store.byExternalID(ctx, svc.tenant(), u.ExternalID)
		if err != nil {
			return err
		}
		if known && !strings.EqualFold(prior.UserName, name) {
			if err := svc.memberships.Removed(ctx, svc.org, prior.UserName); err != nil {
				return err
			}
		}
	}
	if !u.Active {
		return svc.memberships.Deactivated(ctx, svc.org, name)
	}
	return svc.memberships.Reactivated(ctx, svc.org, name)
}

func (svc *Service) list(w http.ResponseWriter, r *http.Request) {
	name, filtered := userNameFilter(r.URL.Query().Get("filter"))
	users, err := svc.store.List(r.Context(), svc.tenant(), name, filtered)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	page, startIndex, itemsPerPage, total := scimPage(users, r.URL.Query())
	write(w, http.StatusOK, map[string]any{
		"schemas":      []string{"urn:ietf:params:scim:api:messages:2.0:ListResponse"},
		"totalResults": total,
		"startIndex":   startIndex,
		"itemsPerPage": itemsPerPage,
		"Resources":    page,
	})
}

func (svc *Service) get(w http.ResponseWriter, r *http.Request) {
	u, ok, err := svc.store.Get(r.Context(), svc.tenant(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	write(w, http.StatusOK, u)
}

// patch handles the deprovision/reactivate operation: a SCIM PatchOp that sets
// active. It tolerates the Okta ({value:{active:false}}) and Azure
// ({path:"active", value:false|"False"}) shapes.
func (svc *Service) patch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Operations []struct {
			Op    string          `json:"op"`
			Path  string          `json:"path"`
			Value json.RawMessage `json:"value"`
		} `json:"Operations"`
	}
	if !decodeSCIM(w, r, &req) {
		return
	}
	active, found := false, false
	for _, op := range req.Operations {
		if !strings.EqualFold(op.Op, "replace") && !strings.EqualFold(op.Op, "add") {
			continue
		}
		if strings.EqualFold(op.Path, "active") {
			if v, ok := parseBool(op.Value); ok {
				active, found = v, true
			}
		} else if op.Path == "" {
			var obj struct {
				Active *bool `json:"active"`
			}
			if json.Unmarshal(op.Value, &obj) == nil && obj.Active != nil {
				active, found = *obj.Active, true
			}
		}
	}
	if !found {
		writeError(w, http.StatusBadRequest, "patch must set active")
		return
	}
	existing, ok, err := svc.store.Get(r.Context(), svc.tenant(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	effect := svc.memberships.Reactivated
	if !active {
		effect = svc.memberships.Deactivated
	}
	if err := effect(r.Context(), svc.org, existing.UserName); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	u, err := svc.store.SetActive(r.Context(), svc.tenant(), existing.ID, active)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	write(w, http.StatusOK, u)
}

func (svc *Service) remove(w http.ResponseWriter, r *http.Request) {
	existing, ok, err := svc.store.Get(r.Context(), svc.tenant(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Deleting a user that is already gone is the outcome the IdP asked for.
	if ok {
		if err := svc.memberships.Removed(r.Context(), svc.org, existing.UserName); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := svc.store.Delete(r.Context(), svc.tenant(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (svc *Service) createGroup(w http.ResponseWriter, r *http.Request) {
	var g Group
	if !decodeSCIM(w, r, &g) {
		return
	}
	g.Org, g.Workspace, g.ID = svc.org, svc.workspace, ""
	created, err := svc.store.CreateGroup(r.Context(), g)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	write(w, http.StatusCreated, created)
}

func (svc *Service) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := svc.store.ListGroups(r.Context(), svc.tenant())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	page, startIndex, itemsPerPage, total := scimPage(groups, r.URL.Query())
	write(w, http.StatusOK, map[string]any{
		"schemas":      []string{"urn:ietf:params:scim:api:messages:2.0:ListResponse"},
		"totalResults": total,
		"startIndex":   startIndex,
		"itemsPerPage": itemsPerPage,
		"Resources":    page,
	})
}

func (svc *Service) getGroup(w http.ResponseWriter, r *http.Request) {
	g, ok, err := svc.store.GetGroup(r.Context(), svc.tenant(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "group not found")
		return
	}
	write(w, http.StatusOK, g)
}

// replaceGroup (PUT) sets the membership to exactly the body's members — the
// shape Okta uses to sync a group.
func (svc *Service) replaceGroup(w http.ResponseWriter, r *http.Request) {
	var g Group
	if !decodeSCIM(w, r, &g) {
		return
	}
	out, err := svc.store.SetMembers(r.Context(), svc.tenant(), r.PathValue("id"), memberIDs(g.Members), MembersReplace)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	write(w, http.StatusOK, out)
}

// patchGroup applies member add/remove operations — the shape Azure AD uses.
func (svc *Service) patchGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Operations []struct {
			Op    string          `json:"op"`
			Path  string          `json:"path"`
			Value json.RawMessage `json:"value"`
		} `json:"Operations"`
	}
	if !decodeSCIM(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	// Collect the member ops and apply them in one atomic read-modify-write, so a
	// multi-op PATCH is all-or-nothing (a partial apply + IdP retry would otherwise
	// double-apply adds/removes).
	var ops []MemberOp
	for _, op := range req.Operations {
		var ids []string
		switch {
		case strings.Contains(strings.ToLower(op.Path), "members"):
			// Path targets members directly: value is the member array.
			ids = memberValuesFromPatch(op.Value)
		case strings.TrimSpace(op.Path) == "":
			// Path-less op (Okta's full-membership replace): pull members from the
			// value object; skip if it carries no members field.
			m, ok := membersFromPathlessValue(op.Value)
			if !ok {
				continue
			}
			ids = m
		default:
			continue // a non-members attribute path — not our concern
		}
		mode := MembersAdd
		switch {
		case strings.EqualFold(op.Op, "remove"):
			mode = MembersRemove
			if filtered := memberIDFromPath(op.Path); filtered != "" {
				ids = []string{filtered}
			}
		case strings.EqualFold(op.Op, "replace"):
			mode = MembersReplace
		}
		ops = append(ops, MemberOp{Mode: mode, IDs: ids})
	}
	if len(ops) > 0 {
		if _, err := svc.store.PatchMembers(r.Context(), svc.tenant(), id, ops); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
	}
	g, ok, err := svc.store.GetGroup(r.Context(), svc.tenant(), id)
	if err != nil || !ok {
		writeError(w, http.StatusNotFound, "group not found")
		return
	}
	write(w, http.StatusOK, g)
}

func (svc *Service) removeGroup(w http.ResponseWriter, r *http.Request) {
	if err := svc.store.DeleteGroup(r.Context(), svc.tenant(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func memberIDs(ms []Member) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Value)
	}
	return out
}

// memberValuesFromPatch reads a PATCH op value that is an array of {value} member
// references (the add/replace form).
func memberValuesFromPatch(raw json.RawMessage) []string {
	var ms []Member
	if json.Unmarshal(raw, &ms) == nil {
		return memberIDs(ms)
	}
	return nil
}

// membersFromPathlessValue extracts member ids from a path-less PATCH value object
// ({"members":[{value:id}...]}) — the shape Okta sends for a full-membership
// replace (op:"replace" with no path). ok=false when the value carries no members
// field (a non-membership attribute op we don't apply).
func membersFromPathlessValue(raw json.RawMessage) (ids []string, ok bool) {
	var v struct {
		Members *[]Member `json:"members"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Members == nil {
		return nil, false
	}
	return memberIDs(*v.Members), true
}

// memberIDFromPath extracts ID from a `members[value eq "ID"]` remove path (the
// Azure single-member-remove form).
func memberIDFromPath(path string) string {
	i, j := strings.Index(path, `"`), strings.LastIndex(path, `"`)
	if i >= 0 && j > i {
		return path[i+1 : j]
	}
	return ""
}

// userNameFilter extracts X from a `userName eq "X"` SCIM filter (the only filter
// IdPs use to find an existing user); anything else yields no filter. The value is
// the quoted string between the first and last double-quote, so a value containing
// spaces (e.g. `userName eq "B Jensen"`) parses correctly — splitting on spaces
// would truncate it and let the deprovisioning gate miss the user.
// userNameFilter extracts X from a `userName eq "X"` SCIM filter. The second return
// reports whether a valid clause was PRESENT (distinct from absent): a present clause
// with an empty value (`userName eq ""`) is a precise filter that matches no user, NOT
// the absence of a filter — so it must not degrade into "list every user".
func userNameFilter(filter string) (string, bool) {
	f := strings.TrimSpace(filter)
	open := strings.IndexByte(f, '"')
	if open < 0 || f[len(f)-1] != '"' || len(f) < open+2 {
		return "", false
	}
	head := strings.Fields(f[:open])
	if len(head) != 2 || !strings.EqualFold(head[0], "userName") || !strings.EqualFold(head[1], "eq") {
		return "", false
	}
	return f[open+1 : len(f)-1], true
}

func parseBool(raw json.RawMessage) (bool, bool) {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseBool(s); err == nil {
			return v, true
		}
	}
	return false, false
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, detail string) {
	write(w, status, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:Error"},
		"detail":  detail,
		"status":  strconv.Itoa(status),
	})
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
)

const (
	idpClient   = "intraktible"
	idpNonce    = "nonce-1"
	idpVerifier = "verifier-1"
	scimToken   = "scim-secret-token"
)

// startIdentityProvider stands up an OIDC provider that authenticates whoever
// the authorization code names: the code is the user's email, vouched for in
// the ID token.
func startIdentityProvider(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := &oidctest.Server{
		PublicKeys: []oidctest.PublicKey{{PublicKey: &key.PublicKey, KeyID: "k1", Algorithm: oidc.RS256}},
	}
	var issuer string
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token",
			"jwks_uri": issuer + "/keys", "response_types_supported": []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{oidc.RS256},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.Form.Get("code_verifier") != idpVerifier {
			http.Error(w, "invalid PKCE verifier", http.StatusBadRequest)
			return
		}
		email := r.Form.Get("code")
		claims := fmt.Sprintf(
			`{"iss":%q,"aud":%q,"sub":%q,"email":%q,"email_verified":true,"nonce":%q,"exp":%d,"iat":%d}`,
			issuer, idpClient, email, email, idpNonce, time.Now().Add(time.Hour).Unix(), time.Now().Unix())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "a", "token_type": "Bearer",
			"id_token": oidctest.SignIDToken(key, "k1", oidc.RS256, claims),
		})
	})
	mux.Handle("/", keys)
	provider := httptest.NewServer(mux)
	t.Cleanup(provider.Close)
	issuer = provider.URL
	keys.SetIssuer(provider.URL)
	return issuer
}

// signIn completes a sign-on through the "corp" provider as the user and
// returns the status, the body, and the session the deployment issued, if any.
func (d *deployment) signIn(email string) (int, map[string]any, credential) {
	d.t.Helper()
	d.settle()
	req := httptest.NewRequest(http.MethodGet,
		"/v1/auth/oidc/corp/callback?state=s1&code="+url.QueryEscape(email), http.NoBody)
	req.AddCookie(&http.Cookie{Name: "oidc_state", Value: "s1"})
	req.AddCookie(&http.Cookie{Name: "oidc_nonce", Value: idpNonce})
	req.AddCookie(&http.Cookie{Name: "oidc_pkce", Value: idpVerifier})
	rec := httptest.NewRecorder()
	d.srv.Handler.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 && json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		out = map[string]any{"raw": rec.Body.String()}
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "session" && c.Value != "" {
			return rec.Code, out, credential{cookie: c}
		}
	}
	return rec.Code, out, credential{}
}

// signedIn fails unless the user's sign-on is given a session.
func (d *deployment) signedIn(email string) credential {
	d.t.Helper()
	status, out, session := d.signIn(email)
	if status != http.StatusFound || session.cookie == nil {
		d.t.Fatalf("sign-on of %s = %d %v, want a session", email, status, out)
	}
	return session
}

// scim issues one request as the identity provider's provisioning feed.
func (d *deployment) scim(method, path, body string, status int) map[string]any {
	d.t.Helper()
	d.settle()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+scimToken)
	req.Header.Set("Content-Type", "application/scim+json")
	rec := httptest.NewRecorder()
	d.srv.Handler.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 && json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		out = map[string]any{"raw": rec.Body.String()}
	}
	if rec.Code != status {
		d.t.Fatalf("SCIM %s %s = %d %v, want %d", method, path, rec.Code, out, status)
	}
	return out
}

// bootWithSignOn assembles a deployment with one OIDC provider and its SCIM
// feed, both for the demo organization, and a "west" workspace that people
// with an acme.com address are bound to as operators.
func bootWithSignOn(t *testing.T) *deployment {
	t.Helper()
	issuer := startIdentityProvider(t)
	t.Setenv("INTRAKTIBLE_OIDC_PROVIDERS", "corp")
	t.Setenv("INTRAKTIBLE_OIDC_CORP_ISSUER", issuer)
	t.Setenv("INTRAKTIBLE_OIDC_CORP_CLIENT_ID", idpClient)
	t.Setenv("INTRAKTIBLE_OIDC_CORP_REDIRECT_URL", "https://app.example.test/v1/auth/oidc/corp/callback")
	t.Setenv("INTRAKTIBLE_OIDC_CORP_ORG", "demo")
	t.Setenv("INTRAKTIBLE_OIDC_CORP_WORKSPACE", "main")
	t.Setenv("INTRAKTIBLE_OIDC_CORP_DEFAULT_ROLE", "viewer")
	t.Setenv("INTRAKTIBLE_SCIM_TOKEN", scimToken)
	t.Setenv("INTRAKTIBLE_SCIM_ORG", "demo")
	t.Setenv("INTRAKTIBLE_SCIM_WORKSPACE", "main")
	d := boot(t)
	operator := apiKey(devKey)
	d.want(operator, http.MethodPost, "/v1/orgs/demo/workspaces",
		map[string]any{"key": "west", "display": "West"}, http.StatusAccepted)
	d.want(operator, http.MethodPost, "/v1/platform/sso-bindings", map[string]any{
		"provider": "corp", "domain": "acme.com", "org_key": "demo", "workspace": "west", "default_role": "operator",
	}, http.StatusAccepted)
	return d
}

func TestASignOnIsPlacedByItsBindingAndAdmittedByItsMembership(t *testing.T) {
	d := bootWithSignOn(t)
	operator := apiKey(devKey)

	// A bound domain lands in the bound workspace with the binding's role, and
	// the first sign-on is what grants the membership.
	ada := d.signedIn("ada@acme.com")
	me := d.want(ada, http.MethodGet, "/v1/me", nil, http.StatusOK)
	if me["org"] != "demo" || me["workspace"] != "west" || me["role"] != "operator" || me["actor"] != "ada@acme.com" {
		t.Fatalf("a bound sign-on landed as %v", me)
	}
	listed := d.want(operator, http.MethodGet, "/v1/orgs/demo/workspaces/west/memberships", nil, http.StatusOK)
	members, _ := listed["memberships"].([]any)
	var granted map[string]any
	for _, m := range members {
		if entry, _ := m.(map[string]any); entry["actor"] == "ada@acme.com" {
			granted = entry
		}
	}
	if granted["source"] != "sso:corp" || granted["role"] != "operator" || granted["status"] != "active" {
		t.Fatalf("the membership the sign-on granted = %v (of %v)", granted, members)
	}

	// An address with no binding stays in the provider's own tenant.
	guest := d.signedIn("guest@elsewhere.org")
	me = d.want(guest, http.MethodGet, "/v1/me", nil, http.StatusOK)
	if me["workspace"] != "main" || me["role"] != "viewer" {
		t.Fatalf("an unbound sign-on landed as %v", me)
	}

	// The membership is the access record: suspended, the session it was given
	// stops and a fresh sign-on is refused, by name.
	suspend := "/v1/orgs/demo/workspaces/west/memberships/" + url.PathEscape("ada@acme.com")
	d.want(operator, http.MethodPost, suspend+"/suspend", map[string]any{"reason": "investigation"}, http.StatusAccepted)
	d.refused(ada, http.MethodGet, "/v1/flows", nil, "membership_suspended")
	if status, out, session := d.signIn("ada@acme.com"); status != http.StatusForbidden ||
		out["code"] != "membership_suspended" || session.cookie != nil {
		t.Fatalf("sign-on with a suspended membership = %d %v", status, out)
	}
	d.want(operator, http.MethodPost, suspend+"/resume", nil, http.StatusOK)
	d.want(ada, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// A suspended workspace admits nobody new.
	d.want(operator, http.MethodPost, "/v1/orgs/demo/workspaces/west/suspend",
		map[string]any{"reason": "audit"}, http.StatusAccepted)
	if status, out, session := d.signIn("bea@acme.com"); status != http.StatusForbidden ||
		out["code"] != "workspace_suspended" || session.cookie != nil {
		t.Fatalf("sign-on into a suspended workspace = %d %v", status, out)
	}
}

func TestDeactivatingAPersonInTheIdentityProviderStopsTheirSessionAndTheirKey(t *testing.T) {
	d := bootWithSignOn(t)
	operator := apiKey(devKey)

	// Ada signs in (placed in west by her domain) and holds an API key there.
	ada := d.signedIn("ada@acme.com")
	issued := d.want(operator, http.MethodPost, "/v1/api-keys", map[string]any{
		"name": "ada's key", "actor": "ada@acme.com", "workspace": "west", "role": "operator", "scope": "*",
	}, http.StatusCreated)
	secret, _ := issued["secret"].(string)
	key := apiKey(secret)
	d.want(key, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// The feed provisions people into the organization's main workspace; Ada
	// works in west. Deactivating her there still reaches her.
	user := d.scim(http.MethodPost, "/scim/v2/Users", `{"userName":"ada@acme.com","externalId":"ada-1"}`,
		http.StatusCreated)
	userID, _ := user["id"].(string)
	d.want(key, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	d.scim(http.MethodPatch, "/scim/v2/Users/"+userID,
		`{"Operations":[{"op":"replace","path":"active","value":false}]}`, http.StatusOK)
	d.refused(key, http.MethodGet, "/v1/flows", nil, "membership_suspended")
	if status, _ := d.do(ada, http.MethodGet, "/v1/flows", nil); status == http.StatusOK {
		t.Fatal("a deactivated person's session still works")
	}
	if status, out, session := d.signIn("ada@acme.com"); status != http.StatusForbidden || session.cookie != nil {
		t.Fatalf("sign-on of a deactivated person = %d %v", status, out)
	}

	// Reactivated, she is back without anyone re-granting anything.
	d.scim(http.MethodPatch, "/scim/v2/Users/"+userID,
		`{"Operations":[{"op":"replace","path":"active","value":true}]}`, http.StatusOK)
	d.want(key, http.MethodGet, "/v1/flows", nil, http.StatusOK)
	d.want(d.signedIn("ada@acme.com"), http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// Deleted, her membership is revoked: the key is dead and a sign-on does
	// not quietly grant a new one.
	d.scim(http.MethodDelete, "/scim/v2/Users/"+userID, "", http.StatusNoContent)
	d.refused(key, http.MethodGet, "/v1/flows", nil, "membership_revoked")
	if status, out, session := d.signIn("ada@acme.com"); status != http.StatusForbidden ||
		out["code"] != "membership_revoked" || session.cookie != nil {
		t.Fatalf("sign-on of a removed person = %d %v", status, out)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package httpx

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/identity"
)

// LoginGate decides whether a verified SSO user may obtain a session — the hook
// SCIM uses to block a deactivated user. A nil gate allows every verified login.
type LoginGate func(ctx context.Context, org, workspace, email string) bool

// RoleAugmenter may raise a verified user's role from an external source (e.g.
// SCIM group membership) — it takes the role derived from the IdP token and
// returns the effective role. A nil augmenter leaves the token-derived role.
// An augmenter that cannot read its source fails the sign-on: a session with
// a role that silently lacks what the source grants is not what was asked for.
type RoleAugmenter func(ctx context.Context, org, workspace, email string, base auth.Role) (auth.Role, error)

// SignOn is the tenancy control plane's part in a verified sign-on. A handler
// without one issues sessions for the tenant its provider is configured with
// and records nothing.
type SignOn interface {
	// Place decides which tenant a verified user of a provider belongs to and
	// the role the provider gives them there. email is the user's address when
	// the provider vouched for it, and empty otherwise.
	Place(ctx context.Context, login SignOnLogin) (identity.Identity, auth.Role, error)
	// Admit records the membership the sign-on grants, or refuses a user the
	// tenant's state does not admit with an error carrying a refusal code.
	Admit(ctx context.Context, provider string, id identity.Identity, role auth.Role) error
}

// SignOnLogin is a verified sign-on as its provider reported it.
type SignOnLogin struct {
	Provider string
	// Identity carries the tenant the provider's configuration names.
	Identity identity.Identity
	// Email is the user's address when the provider vouched for it.
	Email string
	// Role is the role the provider's configuration gives the user; GroupRole
	// is the part of it that came from a group, empty when no group matched.
	Role      auth.Role
	GroupRole auth.Role
	SSO       auth.SSOSession
}

// ssoHooks is what both sign-on protocols apply between verifying a user and
// issuing a session.
type ssoHooks struct {
	sessions    auth.SessionStore
	gate        LoginGate
	roleAugment RoleAugmenter
	signOn      SignOn
}

const (
	oidcStateCookie  = "oidc_state"
	oidcNonceCookie  = "oidc_nonce"
	oidcPKCECookie   = "oidc_pkce"
	oidcReturnCookie = "oidc_return"
	oidcCookiePath   = "/v1/auth/oidc/"
)

//go:embed assets/signed-out.html assets/signed-out.css
var signedOutAssets embed.FS

var signedOutTemplate = template.Must(template.ParseFS(signedOutAssets, "assets/signed-out.html"))

// OIDCHandler serves SSO login for the configured OIDC providers: a redirect to
// the IdP and a callback that verifies the result and issues a session. It is
// public (mounted outside the authenticated chain).
type OIDCHandler struct {
	authers map[string]*auth.OIDCAuthenticator
	ssoHooks
}

// SetSignOn installs the tenancy control plane's part in a sign-on.
func (h *OIDCHandler) SetSignOn(s SignOn) { h.signOn = s }

// SetGate installs a login gate (e.g. SCIM's active-user check) consulted after
// token verification, before a session is issued.
func (h *OIDCHandler) SetGate(g LoginGate) { h.gate = g }

// SetRoleAugmenter installs a role augmenter (e.g. SCIM group → role) applied to
// the token-derived role before the session is issued.
func (h *OIDCHandler) SetRoleAugmenter(a RoleAugmenter) { h.roleAugment = a }

// NewOIDCHandler builds the handler over the configured providers; the callback
// redirects to the validated local return target carried through the flow.
func NewOIDCHandler(sessions auth.SessionStore, authers ...*auth.OIDCAuthenticator) *OIDCHandler {
	m := make(map[string]*auth.OIDCAuthenticator, len(authers))
	for _, a := range authers {
		m[a.Name()] = a
	}
	return &OIDCHandler{authers: m, ssoHooks: ssoHooks{sessions: sessions}}
}

// Routes registers the public SSO endpoints.
func (h *OIDCHandler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/auth/oidc/providers", h.providers)
	mux.HandleFunc("GET /v1/auth/oidc/{provider}/login", h.login)
	mux.HandleFunc("GET /v1/auth/oidc/{provider}/callback", h.callback)
	mux.HandleFunc("GET /v1/auth/oidc/{provider}/frontchannel-logout", h.frontChannelLogout)
	mux.HandleFunc("POST /v1/auth/oidc/{provider}/backchannel-logout", h.backChannelLogout)
	mux.HandleFunc("GET /auth/shauth/logout/complete", h.shauthLogoutComplete)
	mux.HandleFunc("GET /v1/auth/signed-out", h.signedOut)
	mux.HandleFunc("GET /v1/auth/signed-out.css", signedOutStyles)
}

// shauthLogoutComplete is the fixed first-party bridge registered with Shauth.
// It never reflects request data across origins: Shauth owns the one-time
// completion grant and resolves the final application-local signed-out target.
func (h *OIDCHandler) shauthLogoutComplete(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authers["shauth"]
	if !ok {
		Error(w, http.StatusNotFound, errors.New("shauth is not configured"))
		return
	}
	issuer, err := url.Parse(a.Issuer())
	if err != nil || issuer.Scheme == "" || issuer.Host == "" || issuer.User != nil || issuer.RawQuery != "" || issuer.Fragment != "" {
		Error(w, http.StatusInternalServerError, errors.New("shauth issuer is invalid"))
		return
	}
	issuer.Path = "/oauth/logout/complete"
	issuer.RawPath = ""
	issuer.ForceQuery = false
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, issuer.String(), http.StatusSeeOther)
}

// providers lists the configured provider names so the login UI can render a
// button per provider.
func (h *OIDCHandler) providers(w http.ResponseWriter, _ *http.Request) {
	names := make([]string, 0, len(h.authers))
	for name := range h.authers {
		names = append(names, name)
	}
	sort.Strings(names)
	JSON(w, http.StatusOK, map[string]any{"providers": names})
}

// login starts the flow: it mints a CSRF state + a nonce, stashes them in
// short-lived cookies, and redirects to the IdP.
func (h *OIDCHandler) login(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authers[r.PathValue("provider")]
	if !ok {
		Error(w, http.StatusNotFound, errors.New("unknown sso provider"))
		return
	}
	returnTarget, ok := safeReturnTarget(r.URL.Query().Get("return_to"))
	if !ok {
		Error(w, http.StatusBadRequest, errors.New("sso: invalid return target"))
		return
	}
	state, nonce, verifier := randToken(), randToken(), randToken()
	setFlowCookie(w, r, oidcStateCookie, state, oidcCookiePath)
	setFlowCookie(w, r, oidcNonceCookie, nonce, oidcCookiePath)
	setFlowCookie(w, r, oidcPKCECookie, verifier, oidcCookiePath)
	setFlowCookie(w, r, oidcReturnCookie, base64.RawURLEncoding.EncodeToString([]byte(returnTarget)), oidcCookiePath)
	http.Redirect(w, r, a.AuthCodeURL(state, nonce, verifier), http.StatusFound)
}

// callback verifies the CSRF state and the returned ID token, then issues a
// session and redirects into the app.
func (h *OIDCHandler) callback(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authers[r.PathValue("provider")]
	if !ok {
		Error(w, http.StatusNotFound, errors.New("unknown sso provider"))
		return
	}
	state, err := r.Cookie(oidcStateCookie)
	if err != nil || state.Value == "" || !secureEqual(state.Value, r.URL.Query().Get("state")) {
		Error(w, http.StatusBadRequest, errors.New("sso: invalid or missing state"))
		return
	}
	nonce, err := r.Cookie(oidcNonceCookie)
	if err != nil || nonce.Value == "" {
		Error(w, http.StatusBadRequest, errors.New("sso: missing nonce"))
		return
	}
	verifier, err := r.Cookie(oidcPKCECookie)
	if err != nil || verifier.Value == "" {
		Error(w, http.StatusBadRequest, errors.New("sso: missing PKCE verifier"))
		return
	}
	returnTarget := "/"
	if returnCookie, cookieErr := r.Cookie(oidcReturnCookie); cookieErr == nil {
		decoded, decodeErr := base64.RawURLEncoding.DecodeString(returnCookie.Value)
		if decodeErr != nil {
			Error(w, http.StatusBadRequest, errors.New("sso: invalid return target"))
			return
		}
		var targetOK bool
		returnTarget, targetOK = safeReturnTarget(string(decoded))
		if !targetOK {
			Error(w, http.StatusBadRequest, errors.New("sso: invalid return target"))
			return
		}
	}
	clearFlowCookie(w, r, oidcStateCookie, oidcCookiePath)
	clearFlowCookie(w, r, oidcNonceCookie, oidcCookiePath)
	clearFlowCookie(w, r, oidcPKCECookie, oidcCookiePath)
	clearFlowCookie(w, r, oidcReturnCookie, oidcCookiePath)

	login, err := a.Exchange(r.Context(), r.URL.Query().Get("code"), nonce.Value, verifier.Value)
	if err != nil {
		Error(w, http.StatusUnauthorized, err)
		return
	}
	if !h.finishLogin(w, r, SignOnLogin{
		Provider: a.Name(), Identity: login.Identity, Email: login.Identity.Email,
		Role: login.Role, GroupRole: login.GroupRole, SSO: login.SSO,
	}) {
		return
	}
	http.Redirect(w, r, returnTarget, http.StatusFound)
}

func safeReturnTarget(raw string) (string, bool) {
	if raw == "" {
		return "/", true
	}
	parsed, err := url.ParseRequestURI(raw)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.User != nil || parsed.Fragment != "" || !strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") || strings.Contains(raw, `\`) || strings.Contains(parsed.Path, `\`) {
		return "", false
	}
	return raw, true
}

// finishLogin turns a verified sign-on into a session: it places the user in a
// tenant, applies the deprovisioning gate and the role augmenter there, has
// the tenancy control plane admit the user, and issues the session cookie. It
// returns false after writing a response when the sign-on is refused.
func (h ssoHooks) finishLogin(w http.ResponseWriter, r *http.Request, login SignOnLogin) bool {
	id, role := login.Identity, login.Role
	if h.signOn != nil {
		var err error
		if id, role, err = h.signOn.Place(r.Context(), login); err != nil {
			WriteAccessError(w, err)
			return false
		}
	}
	if h.gate != nil && !h.gate(r.Context(), id.Org, id.Workspace, id.Actor) {
		Error(w, http.StatusForbidden, errors.New("sso: user is deactivated"))
		return false
	}
	if h.roleAugment != nil {
		var err error
		if role, err = h.roleAugment(r.Context(), id.Org, id.Workspace, id.Actor, role); err != nil {
			Error(w, http.StatusInternalServerError, fmt.Errorf("sso: resolve the user's role: %w", err))
			return false
		}
	}
	if h.signOn != nil {
		if err := h.signOn.Admit(r.Context(), login.Provider, id, role); err != nil {
			WriteAccessError(w, err)
			return false
		}
	}
	// An SSO-authenticated human operates the builder across environments (subject
	// to their role); scope restriction is an API-key concept, so SSO sessions get
	// the unrestricted scope rather than no scope (which the env gate denies).
	tok, err := h.sessions.IssueSSO(id, role, auth.ScopeAll, login.SSO)
	if err != nil {
		Error(w, http.StatusInternalServerError, err)
		return false
	}
	setSessionCookie(w, r, tok, h.sessions.TTL())
	return true
}

func (h *OIDCHandler) backChannelLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a, ok := h.authers[r.PathValue("provider")]
	if !ok {
		Error(w, http.StatusNotFound, errors.New("unknown sso provider"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		Error(w, http.StatusBadRequest, errors.New("sso: invalid back-channel logout request"))
		return
	}
	raw := r.PostForm.Get("logout_token")
	if raw == "" {
		Error(w, http.StatusBadRequest, errors.New("sso: logout_token is required"))
		return
	}
	logout, err := a.VerifyLogoutToken(r.Context(), raw)
	if err != nil {
		Error(w, http.StatusBadRequest, err)
		return
	}
	accepted, err := h.sessions.RevokeOIDCSessions(a.Name(), a.Issuer(), a.ClientID(), logout.JTI, logout.SID, logout.Subject, time.Now().Add(10*time.Minute))
	if err != nil {
		Error(w, http.StatusServiceUnavailable, err)
		return
	}
	if !accepted {
		Error(w, http.StatusBadRequest, errors.New("sso: logout token was already used"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *OIDCHandler) frontChannelLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a, ok := h.authers[r.PathValue("provider")]
	if !ok {
		Error(w, http.StatusNotFound, errors.New("unknown sso provider"))
		return
	}
	issuer := r.URL.Query().Get("iss")
	sid := r.URL.Query().Get("sid")
	if issuer == "" || sid == "" || issuer != a.Issuer() {
		Error(w, http.StatusBadRequest, errors.New("sso: invalid front-channel logout request"))
		return
	}
	if err := h.sessions.RevokeOIDCFrontChannelSessions(a.Name(), issuer, sid); err != nil {
		Error(w, http.StatusServiceUnavailable, err)
		return
	}
	// Answer with a document rather than 204. The identity provider loads this
	// URL in an iframe, and a No Content reply leaves the browser nothing to
	// render, so it abandons the navigation and reports net::ERR_ABORTED for
	// the logout frame. The revocation above still happened, but the provider
	// cannot observe that the frame loaded, and anything watching the browser
	// for failed requests -- the SSO acceptance suite does -- reads it as a
	// broken logout.
	//
	// An empty HTML body is all Front-Channel Logout needs. Shauth's own
	// gateway answers its equivalent endpoint with 200 for the same reason.
	//
	// The document also has to be frameable by the provider, and the global
	// policy forbids that: SecurityHeaders sets frame-ancestors 'none' and
	// X-Frame-Options: DENY on every response, which is right everywhere else
	// and fatal here. Returning a document under that policy only moves the
	// failure from net::ERR_ABORTED to net::ERR_BLOCKED_BY_RESPONSE -- the
	// browser refuses to frame it and the provider still cannot observe the
	// logout.
	//
	// So this one response narrows frame-ancestors to the issuer, and only the
	// issuer: it is the validated a.Issuer(), not the caller's iss parameter,
	// which the check above has already required to match. Everything else is
	// tightened rather than relaxed -- default-src 'none' -- because the body
	// is a bare document with no subresources. This mirrors what Shauth's
	// gateway serves on its own front-channel endpoint.
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; frame-ancestors "+a.Issuer()+"; base-uri 'none'; form-action 'none'")
	// X-Frame-Options cannot express an allowed origin, so a lingering DENY
	// would veto the CSP above in any browser that still honours it.
	w.Header().Del("X-Frame-Options")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("<!doctype html><title>Signed out</title>"))
}

func (h *OIDCHandler) signedOut(w http.ResponseWriter, r *http.Request) {
	clearSessionCookie(w, r)
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		if err := h.sessions.Revoke(cookie.Value); err != nil {
			Error(w, http.StatusServiceUnavailable, err)
			return
		}
	}
	signInLabel := "Sign in to Intraktible"
	signInURL := "/login"
	if _, ok := h.authers["shauth"]; ok {
		signInLabel = "Sign in with Shauth"
		signInURL = "/v1/auth/oidc/shauth/login?return_to=%2F"
	}
	var page bytes.Buffer
	if err := signedOutTemplate.ExecuteTemplate(&page, "signed-out.html", map[string]string{
		"SignInLabel": signInLabel,
		"SignInURL":   signInURL,
	}); err != nil {
		Error(w, http.StatusInternalServerError, errors.New("render signed-out page"))
		return
	}
	setSignedOutHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page.Bytes())
}

func signedOutStyles(w http.ResponseWriter, _ *http.Request) {
	setSignedOutHeaders(w)
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write(mustSignedOutAsset("assets/signed-out.css"))
}

func setSignedOutHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
}

func mustSignedOutAsset(name string) []byte {
	asset, err := signedOutAssets.ReadFile(name)
	if err != nil {
		panic("httpx: embedded signed-out asset is unavailable: " + err.Error())
	}
	return asset
}

// setFlowCookie writes a short-lived, path-scoped cookie that carries SSO
// round-trip state (OIDC state/nonce, SAML relay-state/request-id). Shared by the
// OIDC and SAML handlers.
func setFlowCookie(w http.ResponseWriter, r *http.Request, name, value, path string) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure is gated on TLS, like the session cookie
		Name:     name,
		Value:    value,
		Path:     path,
		HttpOnly: true,
		Secure:   requestIsSecure(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600, // the login round-trip is short-lived
	})
}

func clearFlowCookie(w http.ResponseWriter, r *http.Request, name, path string) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- expiring cookie (MaxAge<0, empty value)
		Name: name, Value: "", Path: path,
		HttpOnly: true, Secure: requestIsSecure(r), SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

// randToken returns a 256-bit random hex string for CSRF state / nonce.
func randToken() string {
	var b [32]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		panic("httpx: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

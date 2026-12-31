// SPDX-License-Identifier: AGPL-3.0-or-later

package httpx

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/identity"
)

// TenantAccess is the tenancy control plane's decision about an authenticated
// caller: the role the caller acts with, or an error. An error that carries a
// refusal code is the control plane refusing the caller; any other error means
// the decision could not be read.
//
// administration is true for a request to the control plane itself, which the
// deployment's operator must be able to reach whatever state its own tenant is
// in.
type TenantAccess func(
	ctx context.Context, id identity.Identity, p Principal, administration bool,
) (auth.Role, error)

// accessRefusal is what a refusing TenantAccess error carries.
type accessRefusal interface {
	error
	RefusalCode() string
}

// TenantGate applies the tenancy control plane to every authenticated request.
// It runs after Authenticate and before the role check, and replaces the
// credential's role with the role the control plane grants, so a suspended
// tenant, a revoked member, and a demoted member are all refused or narrowed
// on their next request without touching the credential itself.
func TenantGate(access TenantAccess, mux *http.ServeMux) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, ok := identity.From(r.Context())
			p, authenticated := PrincipalOf(r.Context())
			if !ok || !authenticated {
				Error(w, http.StatusUnauthorized, errors.New("authentication required"))
				return
			}
			route := r.URL.Path
			if mux != nil {
				if _, pattern := mux.Handler(r); pattern != "" {
					route = patternPath(pattern)
				}
			}
			role, err := access(r.Context(), id, p, tenancyRoute(route))
			if err != nil {
				WriteAccessError(w, err)
				return
			}
			p.Role = role
			next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
		})
	}
}

// WriteAccessError answers a TenantAccess error: 403 with the refusal's code
// when the control plane refused the caller, 500 when it could not be asked.
func WriteAccessError(w http.ResponseWriter, err error) {
	var refusal accessRefusal
	if errors.As(err, &refusal) {
		JSON(w, http.StatusForbidden, map[string]string{
			"error": refusal.Error(), "code": refusal.RefusalCode(),
		})
		return
	}
	Error(w, http.StatusInternalServerError, err)
}

// tenancyRoute reports whether a route template belongs to the tenancy
// control plane.
func tenancyRoute(route string) bool {
	return strings.HasPrefix(route, "/v1/platform/") || strings.HasPrefix(route, "/v1/orgs/")
}

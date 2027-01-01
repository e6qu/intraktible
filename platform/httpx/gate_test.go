// SPDX-License-Identifier: AGPL-3.0-or-later

package httpx_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/platform/httpx"
)

func TestAStartingProcessIsAliveNotReadyAndAsksToBeRetried(t *testing.T) {
	gate := &httpx.Gate{}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
		return w
	}
	if w := get("/healthz"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "starting") {
		t.Fatalf("liveness while starting: %d %s", w.Code, w.Body.String())
	}
	if w := get("/readyz"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "starting") {
		t.Fatalf("readiness while starting: %d %s", w.Code, w.Body.String())
	}
	if w := get("/v1/flows"); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("a request while starting: %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}

	gate.Open(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	for _, path := range []string{"/healthz", "/readyz", "/v1/flows"} {
		if w := get(path); w.Code != http.StatusTeapot {
			t.Fatalf("%s once open: %d, want the handler's own answer", path, w.Code)
		}
	}
}

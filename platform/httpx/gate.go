// SPDX-License-Identifier: AGPL-3.0-or-later

package httpx

import (
	"errors"
	"net/http"
	"sync/atomic"
)

// Gate answers for a process that is listening but not yet able to serve, until
// Open hands it the handler that can.
//
// A process brings its read models up to the event log before it serves, and on a
// durable store the first start of a release replays the whole log to do it. That
// takes as long as the history is deep. A process that held its port and answered
// nothing for that time would fail its liveness probe and be killed in the middle,
// then start the same replay again. Behind the gate it says what is true: it is
// alive, it is not ready, and a request should come back later.
type Gate struct {
	open atomic.Pointer[http.Handler]
}

// Open routes every later request to handler.
func (g *Gate) Open(handler http.Handler) { g.open.Store(&handler) }

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if handler := g.open.Load(); handler != nil {
		(*handler).ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/healthz":
		JSON(w, http.StatusOK, map[string]string{"status": "starting"})
	case "/readyz":
		JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "starting"})
	default:
		w.Header().Set("Retry-After", "5")
		Error(w, http.StatusServiceUnavailable, errors.New("starting: the read models are being brought up to the event log"))
	}
}

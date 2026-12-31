// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"net/http"
	"testing"

	"github.com/e6qu/intraktible/server"
)

// The default selection is every product module. The example slice is
// scaffolding: it is served only when the selection names it.
func TestTheExampleSliceRunsOnlyWhenNamed(t *testing.T) {
	operator := credential{key: devKey}
	selections := []struct {
		modules      string
		hello, flows int
	}{
		{"all", http.StatusNotFound, http.StatusOK},
		{"", http.StatusNotFound, http.StatusOK},
		{"all,hello", http.StatusOK, http.StatusOK},
		{"hello", http.StatusOK, http.StatusNotFound},
		{"decision-engine", http.StatusNotFound, http.StatusOK},
	}
	for _, selection := range selections {
		t.Run("modules="+selection.modules, func(t *testing.T) {
			d := boot(t, func(cfg *server.Config) { cfg.Modules = selection.modules })
			if selection.hello == http.StatusOK {
				// The slice is real when it runs: a recorded greeting is counted.
				d.want(operator, http.MethodPost, "/v1/hello", map[string]any{"name": "ada"}, http.StatusAccepted)
				stats := d.want(operator, http.MethodGet, "/v1/hello/stats", nil, http.StatusOK)
				if stats["count"] != float64(1) || stats["last_name"] != "ada" {
					t.Fatalf("stats = %v, want one greeting from ada", stats)
				}
			} else {
				d.want(operator, http.MethodPost, "/v1/hello", map[string]any{"name": "ada"}, selection.hello)
				d.want(operator, http.MethodGet, "/v1/hello/stats", nil, selection.hello)
			}
			d.want(operator, http.MethodGet, "/v1/flows", nil, selection.flows)
		})
	}
}

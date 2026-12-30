// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tenantgate is how background work asks whether its tenant may run.
// The tenancy control plane answers; a worker that holds work for a suspended,
// deleted, or unregistered tenant leaves it where it is and says so.
package tenantgate

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/e6qu/intraktible/platform/metrics"
)

// Gate reports whether work may run for a tenant. It returns nil when it may,
// an error carrying a refusal code when the tenant's state refuses it, and any
// other error when the answer could not be read.
type Gate interface {
	Runnable(ctx context.Context, org, workspace string) error
}

// refusal is what a Gate's refusing error carries.
type refusal interface {
	error
	RefusalCode() string
}

// RefusalCode returns the code of a tenant refusal, and false for any other
// error.
func RefusalCode(err error) (string, bool) {
	var r refusal
	if errors.As(err, &r) {
		return r.RefusalCode(), true
	}
	return "", false
}

// Checker applies a Gate on behalf of one worker and reports what it skips:
// a counter for every skipped item, and a log line each time a tenant's
// answer changes, so a suspended tenant with a deep queue does not fill the
// log on every poll.
type Checker struct {
	gate   Gate
	worker string

	mu   sync.Mutex
	last map[tenant]string
}

type tenant struct{ org, workspace string }

// NewChecker builds the Checker a worker consults. worker names it in logs
// and metrics.
func NewChecker(gate Gate, worker string) *Checker {
	return &Checker{gate: gate, worker: worker, last: map[tenant]string{}}
}

// Wired reports whether the worker was given a gate. A worker assembled into
// a serving process must be; the composition root refuses to start one that
// was not, so the nil Checker below is only ever a worker driven directly.
func (c *Checker) Wired() bool { return c != nil }

// Run reports whether the worker may run work for the tenant now. A refusal
// is (false, nil): the work is skipped, not failed. An error means the
// tenant's state could not be read, which the worker must not treat as either.
//
// A nil Checker runs everything: it is a worker constructed without a
// tenancy control plane, which is how a package's own tests drive it.
func (c *Checker) Run(ctx context.Context, org, workspace string) (bool, error) {
	if c == nil {
		return true, nil
	}
	err := c.gate.Runnable(ctx, org, workspace)
	code, refused := RefusalCode(err)
	if err != nil && !refused {
		return false, err
	}
	key := tenant{org, workspace}
	c.mu.Lock()
	previous, seen := c.last[key]
	c.last[key] = code
	c.mu.Unlock()
	if refused {
		metrics.RecordTenantSkip(c.worker, code)
		if !seen || previous != code {
			slog.Warn("background work skipped for tenant",
				"worker", c.worker, "org", org, "workspace", workspace, "reason", code)
		}
		return false, nil
	}
	if seen && previous != "" {
		slog.Info("background work resumed for tenant",
			"worker", c.worker, "org", org, "workspace", workspace)
	}
	return true, nil
}

// Filter keeps the items whose tenant may run now, asking once per tenant. A
// sweep that lists work across every tenant passes each list through it
// before acting, so a refused tenant's work stays queued and untouched.
func Filter[T any](
	ctx context.Context,
	c *Checker,
	items []T,
	tenantOf func(T) (org, workspace string),
) ([]T, error) {
	if c == nil {
		return items, nil
	}
	decided := map[tenant]bool{}
	kept := make([]T, 0, len(items))
	for _, item := range items {
		org, workspace := tenantOf(item)
		key := tenant{org, workspace}
		run, known := decided[key]
		if !known {
			var err error
			if run, err = c.Run(ctx, org, workspace); err != nil {
				return nil, err
			}
			decided[key] = run
		}
		if run {
			kept = append(kept, item)
		}
	}
	return kept, nil
}

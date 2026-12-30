// SPDX-License-Identifier: AGPL-3.0-or-later

package monitor

import (
	"context"
	"log/slog"
	"time"

	"github.com/e6qu/intraktible/platform/identity"
	platformscheduler "github.com/e6qu/intraktible/platform/scheduler"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/tenantgate"
)

// Scheduler periodically evaluates every monitor and notifies on the firing edge.
// Unlike the on-demand check endpoint, it dedups: it delivers only when a monitor
// crosses ok→firing (recording an Alerted event) and resets on firing→ok (a
// Resolved event), so a steadily-firing monitor is not re-sent every tick.
type Scheduler struct {
	store    store.Store
	cmd      *Handler
	notifier notifier
	now      func() time.Time
	leader   *platformscheduler.Leader
	tenants  *tenantgate.Checker
}

// NewScheduler builds a Scheduler. notifier may be nil (it then only maintains the
// alert/resolve state without delivering).
func NewScheduler(st store.Store, cmd *Handler, n notifier) *Scheduler {
	return &Scheduler{store: st, cmd: cmd, notifier: n, now: func() time.Time { return time.Now().UTC() }}
}

// WithTenants makes the sweep skip tenants the control plane refuses.
func (s *Scheduler) WithTenants(gate tenantgate.Gate) *Scheduler {
	s.tenants = tenantgate.NewChecker(gate, "flow_monitor")
	return s
}

// Gated reports whether the sweep consults the tenancy control plane.
func (s *Scheduler) Gated() bool { return s.tenants.Wired() }

// WithLeader elects one leader per sweep epoch across redundant replicas.
func (s *Scheduler) WithLeader(ldr *platformscheduler.Leader) *Scheduler {
	s.leader = ldr
	return s
}

// WithNow overrides the clock (deterministic tests, the demo seeder) and
// returns the scheduler.
func (s *Scheduler) WithNow(now func() time.Time) *Scheduler {
	s.now = now
	return s
}

// TickSummary reports what one sweep did (for logging and tests).
type TickSummary struct {
	Flows            int
	Alerted          int
	Resolved         int
	Delivered        int
	DeliveryFailures int // flows whose webhook delivery failed this sweep (retried next tick)
}

// transitionAction is the dedup decision for one monitor.
type transitionAction int

const (
	actionNone transitionAction = iota
	actionAlert
	actionResolve
)

func transition(firing, alerting bool) transitionAction {
	switch {
	case firing && !alerting:
		return actionAlert
	case !firing && alerting:
		return actionResolve
	default:
		return actionNone
	}
}

type tenantFlow struct{ org, ws, flow string }

// Tick performs one sweep across all tenants' monitors. It is exported so it can
// be driven deterministically in tests (Run wraps it on a ticker).
func (s *Scheduler) Tick(ctx context.Context) (TickSummary, error) {
	all, err := ListAll(ctx, s.store)
	if err != nil {
		return TickSummary{}, err
	}
	if all, err = tenantgate.Filter(ctx, s.tenants, all,
		func(v View) (string, string) { return v.Org, v.Workspace }); err != nil {
		return TickSummary{}, err
	}
	groups := map[tenantFlow][]View{}
	var order []tenantFlow
	for _, v := range all {
		k := tenantFlow{v.Org, v.Workspace, v.FlowID}
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], v)
	}

	var sum TickSummary
	for _, k := range order {
		id := identity.Identity{Org: k.org, Workspace: k.ws, Actor: "scheduler"}
		snap, err := LoadSnapshot(ctx, s.store, id, k.flow)
		if err != nil {
			return sum, err
		}
		var fired []firedMonitor
		var toAlert []View
		for _, v := range groups[k] {
			st := Evaluate(snap, v.Rule())
			switch transition(st.Firing, v.Alerting) {
			case actionAlert:
				fired = append(fired, firedFrom(v, st))
				toAlert = append(toAlert, v)
			case actionResolve:
				if _, err := s.cmd.MarkResolved(ctx, id, v.FlowID, v.MonitorID); err != nil {
					return sum, err
				}
				sum.Resolved++
			case actionNone:
			}
		}
		// Deliver before recording the alert transition: if delivery fails we skip
		// marking alerted (so the next tick re-delivers rather than the monitor being
		// deduped into silence) — but we do NOT abort the sweep, so a single tenant's
		// down webhook can't starve every other tenant/flow processed after it.
		if len(fired) > 0 && s.notifier != nil {
			payload := map[string]any{"flow_id": k.flow, "checked_at": s.now(), "fired": fired}
			summary, err := s.notifier.Deliver(ctx, id, "monitor scheduler", payload)
			if err != nil || summary.RetryWorthy() {
				// A real error or a retryable total failure: leave the firing-edge alert
				// unrecorded so the next tick re-delivers, and don't starve the sweep.
				slog.Warn("monitor scheduler: delivery not completed, will retry next tick", "flow", k.flow, "err", err)
				sum.DeliveryFailures++
				sum.Flows++
				continue
			}
			// Count Delivered only when an endpoint accepted: an all-permanent-failure
			// summary records+dedups the alert (below) but delivered nothing. Say so —
			// otherwise a webhook misconfigured into 4xx eats every alert in silence,
			// and the flow's monitors look healthy because they never re-fire.
			if summary.Delivered() {
				sum.Delivered++
			} else if summary.Permanent > 0 {
				slog.Error("monitor scheduler: alert recorded but no webhook accepted it",
					"flow", k.flow, "permanent_failures", summary.Permanent)
			}
		}
		for _, v := range toAlert {
			if _, err := s.cmd.MarkAlerted(ctx, id, v.FlowID, v.MonitorID); err != nil {
				return sum, err
			}
			sum.Alerted++
		}
		sum.Flows++
	}
	return sum, nil
}

// Run sweeps on every tick of interval until ctx is cancelled. A tick error is
// logged and reported to operational health while the loop continues; only a
// later successful tick clears the failure.
func (s *Scheduler) Run(ctx context.Context, interval time.Duration, report func(error)) {
	slog.Info("monitor scheduler started", "interval", interval)
	platformscheduler.RunLeader(ctx, s.leader, interval, "flow_monitor", "monitor", report, s.Tick, func(sum TickSummary) {
		if sum.Alerted > 0 || sum.Resolved > 0 {
			slog.Info("monitor scheduler tick", "alerted", sum.Alerted, "resolved", sum.Resolved, "delivered", sum.Delivered)
		}
	})
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package schedule

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/metrics"
	platformscheduler "github.com/e6qu/intraktible/platform/scheduler"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/tenantgate"
)

// scheduleActor is the synthetic actor attributed to scheduler-driven deploys and
// reverts in the audit trail (it bypasses HTTP role checks, like the other
// schedulers).
const scheduleActor = "deploy-scheduler"

// Cmd is the narrow command surface the scheduler drives (kept narrow to avoid a
// command↔schedule import cycle and to make the scheduler testable with a fake).
type Cmd interface {
	ActivateSchedule(ctx context.Context, id identity.Identity, scheduleID, flowID, env string, version, priorVersion int) error
	RevertSchedule(ctx context.Context, id identity.Identity, scheduleID, flowID, env string, version, priorVersion int) error
}

// Scheduler activates due scheduled deploys and reverts expired time-boxed ones.
type Scheduler struct {
	store   store.Store
	cmd     Cmd
	now     func() time.Time
	leader  *platformscheduler.Leader
	tenants *tenantgate.Checker
}

// NewScheduler builds a deploy scheduler over the store and command surface.
func NewScheduler(st store.Store, cmd Cmd) *Scheduler {
	return &Scheduler{store: st, cmd: cmd, now: func() time.Time { return time.Now().UTC() }}
}

// WithTenants makes the sweep skip tenants the control plane refuses.
func (s *Scheduler) WithTenants(gate tenantgate.Gate) *Scheduler {
	s.tenants = tenantgate.NewChecker(gate, "deploy_schedule")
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

// TickSummary reports what one sweep did.
type TickSummary struct {
	Activated int
	Reverted  int
}

// Tick sweeps all schedules once: activates pending schedules whose time has
// arrived, and reverts active time-boxed schedules whose window has elapsed.
// Exported for deterministic tests.
func (s *Scheduler) Tick(ctx context.Context) (TickSummary, error) {
	views, err := ListAll(ctx, s.store)
	if err != nil {
		return TickSummary{}, err
	}
	if views, err = tenantgate.Filter(ctx, s.tenants, views,
		func(v View) (string, string) { return v.Org, v.Workspace }); err != nil {
		return TickSummary{}, err
	}
	now := s.now()
	var sum TickSummary
	for _, v := range views {
		id := identity.Identity{Org: v.Org, Workspace: v.Workspace, Actor: scheduleActor}
		switch v.Status {
		case StatusPending:
			if v.At.After(now) {
				continue // not due yet
			}
			prior, err := s.currentLive(ctx, id, v.FlowID, v.Environment)
			if err != nil {
				return sum, err
			}
			if err := s.cmd.ActivateSchedule(ctx, id, v.ScheduleID, v.FlowID, v.Environment, v.Version, prior); err != nil {
				return sum, err
			}
			sum.Activated++
		case StatusActive:
			if v.Until == nil || v.Until.After(now) {
				continue // not time-boxed, or window still open
			}
			if err := s.cmd.RevertSchedule(ctx, id, v.ScheduleID, v.FlowID, v.Environment, v.Version, v.PriorVersion); err != nil {
				return sum, err
			}
			sum.Reverted++
		}
	}
	return sum, nil
}

// currentLive reads the version currently live in an environment (0 when none),
// captured as the revert target before a time-boxed deploy goes live. A read error
// is not "nothing live": swallowing it records a schedule whose PriorVersion is 0,
// and RevertSchedule then closes the window without rolling anything back — leaving
// the time-boxed version live forever. So it propagates, and the next tick retries.
func (s *Scheduler) currentLive(ctx context.Context, id identity.Identity, flowID, env string) (int, error) {
	fv, ok, err := flows.Read(ctx, s.store, id, flowID)
	if err != nil {
		return 0, fmt.Errorf("decision-engine: read flow %q: %w", flowID, err)
	}
	if !ok {
		return 0, nil
	}
	return fv.Deployments[env].Version, nil
}

// Run sweeps on a timer until ctx is cancelled. Failed ticks remain visible in
// operational health until a later tick completes successfully.
func (s *Scheduler) Run(ctx context.Context, interval time.Duration, report func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			won, err := s.leader.Gate(ctx, "deploy_schedule", interval, report)
			if err != nil {
				metrics.RecordSchedulerTick("deploy_schedule", "error")
				continue
			}
			if !won {
				continue
			}
			summary, err := s.Tick(ctx)
			if err != nil {
				report(err)
				slog.Error("deploy scheduler: tick", "err", err)
				metrics.RecordSchedulerTick("deploy_schedule", "error")
				continue
			}
			report(nil)
			if summary.Activated > 0 || summary.Reverted > 0 {
				slog.Info("deploy scheduler", "activated", summary.Activated, "reverted", summary.Reverted)
			}
			metrics.RecordSchedulerTick("deploy_schedule", "ok")
		}
	}
}

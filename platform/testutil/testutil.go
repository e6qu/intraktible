// SPDX-License-Identifier: AGPL-3.0-or-later

// Package testutil holds small shared helpers used by tests across the tree.
package testutil

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Eventually polls cond until it returns true or a one-second deadline elapses,
// reporting whether it succeeded. Used to assert on asynchronous projection
// updates delivered via the in-process event bus.
func Eventually(t *testing.T, cond func() bool) bool {
	return EventuallyWithin(t, time.Second, cond)
}

// EventuallyWithin is Eventually with an explicit deadline for operations whose
// expected work is materially heavier than one in-process projection update, such
// as two race-instrumented replicas serializing durable SQLite transactions.
func EventuallyWithin(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The goroutine can be descheduled after the last poll until just beyond the
	// deadline, especially under the race detector. Observe the condition once at
	// the boundary so a completed asynchronous operation cannot be reported stale.
	return cond()
}

// TenantSwitch is a tenancy gate a test flips: every tenant may run until the
// test refuses it. It stands in for the tenancy control plane in a package's
// own worker tests.
type TenantSwitch struct {
	mu      sync.Mutex
	refused map[[2]string]string
	asked   int
}

// Asked reports how many times a worker has consulted the gate, so a test of
// an asynchronous worker can wait until its refusal has been seen.
func (s *TenantSwitch) Asked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

// Refuse makes the tenant's background work refused with the given code.
func (s *TenantSwitch) Refuse(org, workspace, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refused == nil {
		s.refused = map[[2]string]string{}
	}
	s.refused[[2]string{org, workspace}] = code
}

// Allow lets the tenant's background work run again.
func (s *TenantSwitch) Allow(org, workspace string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.refused, [2]string{org, workspace})
}

// Runnable implements the gate background workers consult.
func (s *TenantSwitch) Runnable(_ context.Context, org, workspace string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	if code, refused := s.refused[[2]string{org, workspace}]; refused {
		return tenantRefusal(code)
	}
	return nil
}

type tenantRefusal string

func (r tenantRefusal) Error() string       { return "tenant refused: " + string(r) }
func (r tenantRefusal) RefusalCode() string { return string(r) }

// SPDX-License-Identifier: AGPL-3.0-or-later

package tenantgate_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/e6qu/intraktible/platform/tenantgate"
	"github.com/e6qu/intraktible/platform/testutil"
)

type unreadable struct{}

func (unreadable) Runnable(context.Context, string, string) error {
	return errors.New("store is down")
}

type job struct{ org, workspace, name string }

func tenantOf(j job) (string, string) { return j.org, j.workspace }

func TestARefusedTenantsWorkIsSkippedNotFailed(t *testing.T) {
	ctx := context.Background()
	tenants := &testutil.TenantSwitch{}
	checker := tenantgate.NewChecker(tenants, "test")

	if run, err := checker.Run(ctx, "acme", "main"); err != nil || !run {
		t.Fatalf("a runnable tenant: run=%v err=%v", run, err)
	}
	tenants.Refuse("acme", "main", "workspace_suspended")
	if run, err := checker.Run(ctx, "acme", "main"); err != nil || run {
		t.Fatalf("a refused tenant: run=%v err=%v", run, err)
	}
	if run, err := checker.Run(ctx, "acme", "west"); err != nil || !run {
		t.Fatalf("another workspace of the same organization: run=%v err=%v", run, err)
	}
	tenants.Allow("acme", "main")
	if run, err := checker.Run(ctx, "acme", "main"); err != nil || !run {
		t.Fatalf("a resumed tenant: run=%v err=%v", run, err)
	}
}

func TestUnreadableTenantStateIsAnErrorNotAnAnswer(t *testing.T) {
	checker := tenantgate.NewChecker(unreadable{}, "test")
	if run, err := checker.Run(context.Background(), "acme", "main"); err == nil || run {
		t.Fatalf("unreadable state: run=%v err=%v, want an error and no run", run, err)
	}
	if _, err := tenantgate.Filter(context.Background(), checker, []job{{"acme", "main", "a"}}, tenantOf); err == nil {
		t.Fatal("a sweep over unreadable tenant state did not fail")
	}
}

func TestFilterKeepsOnlyRunnableTenantsWorkAndAsksOncePerTenant(t *testing.T) {
	tenants := &testutil.TenantSwitch{}
	tenants.Refuse("acme", "main", "workspace_suspended")
	checker := tenantgate.NewChecker(tenants, "test")
	jobs := []job{
		{"acme", "main", "a"}, {"acme", "west", "b"}, {"acme", "main", "c"}, {"beta", "main", "d"},
	}
	kept, err := tenantgate.Filter(context.Background(), checker, jobs, tenantOf)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(kept); got != "[{acme west b} {beta main d}]" {
		t.Fatalf("kept %s", got)
	}
	if tenants.Asked() != 3 {
		t.Fatalf("asked %d times for 3 tenants", tenants.Asked())
	}
}

func TestOnlyATenantRefusalCarriesACode(t *testing.T) {
	tenants := &testutil.TenantSwitch{}
	tenants.Refuse("acme", "main", "organization_deleted")
	wrapped := fmt.Errorf("worker: %w", tenants.Runnable(context.Background(), "acme", "main"))
	if code, refused := tenantgate.RefusalCode(wrapped); !refused || code != "organization_deleted" {
		t.Fatalf("code=%q refused=%v", code, refused)
	}
	if _, refused := tenantgate.RefusalCode(errors.New("store is down")); refused {
		t.Fatal("an ordinary error was read as a tenant refusal")
	}
	if _, refused := tenantgate.RefusalCode(nil); refused {
		t.Fatal("no error was read as a tenant refusal")
	}
}

func TestAWorkerWithoutAGateIsNotWired(t *testing.T) {
	var none *tenantgate.Checker
	if none.Wired() {
		t.Fatal("a worker with no gate reported itself wired")
	}
	if !tenantgate.NewChecker(&testutil.TenantSwitch{}, "test").Wired() {
		t.Fatal("a worker with a gate reported itself unwired")
	}
}

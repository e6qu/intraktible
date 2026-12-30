// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
)

func setup(t *testing.T) (*Handler, identity.Identity) {
	t.Helper()
	log := eventlog.NewMemory()
	h := NewHandler(log).WithNow(func() time.Time {
		return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	})
	return h, identity.Identity{Org: "demo", Workspace: "main", Actor: "owner"}
}

func manifest(upgradeFrom ...int) domain.Manifest {
	return domain.Manifest{
		Title:       "Credit origination pack",
		Description: "Complete credit origination journey.",
		Signature:   "sig",
		Artifacts: []domain.Artifact{
			{Kind: domain.ArtifactFlow, ID: "credit-stp", Content: map[string]any{"graph": "..."}},
			{Kind: domain.ArtifactPolicy, ID: "credit-policy", Content: map[string]any{"bands": "..."}},
			{Kind: domain.ArtifactCaseType, ID: "aml", Content: map[string]any{"states": "..."}},
		},
		UpgradeFrom: upgradeFrom,
	}
}

func TestPackLifecycleInstallUpgradeRollbackRetire(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, id := setup(t)

	// Define v1 and install it.
	v1, _, err := h.Define(ctx, id, "credit", manifest())
	if err != nil {
		t.Fatal(err)
	}
	if v1 != 1 {
		t.Fatalf("defined version = %d, want 1", v1)
	}
	if _, err := h.Install(ctx, id, "credit", 1); err != nil {
		t.Fatal(err)
	}
	// Re-installing the same version is refused.
	if _, err := h.Install(ctx, id, "credit", 1); err == nil {
		t.Fatal("re-installing the same version must be refused")
	}

	// Define v2 (upgrades from v1) — installing it directly over the installed v1
	// is refused (use upgrade), then upgrade works.
	v2, _, err := h.Define(ctx, id, "credit", manifest(1))
	if err != nil {
		t.Fatal(err)
	}
	if v2 != 2 {
		t.Fatalf("second define = %d, want 2", v2)
	}
	if _, err := h.Install(ctx, id, "credit", 2); err == nil ||
		!strings.Contains(err.Error(), "upgrade or roll back") {
		t.Fatalf("install over an installed version must be refused, got %v", err)
	}
	if _, err := h.Upgrade(ctx, id, "credit", 2); err != nil {
		t.Fatal(err)
	}

	// Roll back to v1.
	if _, err := h.Rollback(ctx, id, "credit", 1); err != nil {
		t.Fatal(err)
	}
	// Rolling back to a non-older version is refused.
	if _, err := h.Rollback(ctx, id, "credit", 2); err == nil {
		t.Fatal("rollback to a newer version must be refused")
	}

	// Retire.
	if _, err := h.Retire(ctx, id, "credit", "sunset"); err != nil {
		t.Fatal(err)
	}
	// Retiring a non-installed pack is refused.
	if _, err := h.Retire(ctx, id, "credit", "sunset"); err == nil {
		t.Fatal("retiring a non-installed pack must be refused")
	}
}

func TestPackDependencyEnforcement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, id := setup(t)

	// Define a base pack and install it.
	if _, _, err := h.Define(ctx, id, "base", manifest()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, id, "base", 1); err != nil {
		t.Fatal(err)
	}

	// A dependent pack requiring base@1 installs.
	dep := manifest()
	dep.Dependencies = []domain.Dependency{{Kind: "pack", Name: "base", Version: 1}}
	if _, _, err := h.Define(ctx, id, "dependent", dep); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, id, "dependent", 1); err != nil {
		t.Fatal(err)
	}

	// A dependent pack requiring base@2 (not installed) is refused.
	dep2 := manifest()
	dep2.Dependencies = []domain.Dependency{{Kind: "pack", Name: "base", Version: 2}}
	if _, _, err := h.Define(ctx, id, "dependent2", dep2); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, id, "dependent2", 1); err == nil ||
		!strings.Contains(err.Error(), "installed at version 2") {
		t.Fatalf("an unsatisfied pack dependency must be refused, got %v", err)
	}
}

func TestPackManifestValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, id := setup(t)

	bad := manifest()
	bad.Signature = ""
	if _, _, err := h.Define(ctx, id, "credit", bad); err == nil {
		t.Fatal("an unsigned manifest must be rejected")
	}
	bad = manifest()
	bad.Artifacts = nil
	if _, _, err := h.Define(ctx, id, "credit", bad); err == nil {
		t.Fatal("an artifact-less manifest must be rejected")
	}
	bad = manifest()
	bad.Artifacts = append(bad.Artifacts, bad.Artifacts[0])
	if _, _, err := h.Define(ctx, id, "credit", bad); err == nil {
		t.Fatal("duplicate artifacts must be rejected")
	}
	bad = manifest()
	bad.Dependencies = []domain.Dependency{{Kind: "weird", Name: "x", Version: 1}}
	if _, _, err := h.Define(ctx, id, "credit", bad); err == nil {
		t.Fatal("an unknown dependency kind must be rejected")
	}
}

func TestPacksAreScopedToTheCallersTenant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, a := setup(t)
	b := identity.Identity{Org: "other", Workspace: "main", Actor: "owner"}
	sameOrg := identity.Identity{Org: a.Org, Workspace: "second", Actor: "owner"}

	if _, _, err := h.Define(ctx, a, "credit", manifest()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Define(ctx, a, "credit", manifest(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, a, "credit", 1); err != nil {
		t.Fatal(err)
	}
	for _, other := range []identity.Identity{b, sameOrg} {
		// No command of another tenant reaches a pack it never defined.
		refused := map[string]struct {
			run  func() error
			want string
		}{
			"install":  {func() error { _, err := h.Install(ctx, other, "credit", 1); return err }, "unknown pack"},
			"upgrade":  {func() error { _, err := h.Upgrade(ctx, other, "credit", 2); return err }, "not installed"},
			"rollback": {func() error { _, err := h.Rollback(ctx, other, "credit", 1); return err }, "not installed"},
			"retire":   {func() error { _, err := h.Retire(ctx, other, "credit", "not mine"); return err }, "not installed"},
		}
		for command, c := range refused {
			if err := c.run(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%s/%s: %s reached another tenant's pack: %v", other.Org, other.Workspace, command, err)
			}
		}
		// Its own pack of the same name starts at version 1 and installs independently.
		version, _, err := h.Define(ctx, other, "credit", manifest())
		if err != nil {
			t.Fatal(err)
		}
		if version != 1 {
			t.Fatalf("%s/%s first define = version %d, want 1", other.Org, other.Workspace, version)
		}
		if _, err := h.Install(ctx, other, "credit", 1); err != nil {
			t.Fatalf("%s/%s could not install its own pack: %v", other.Org, other.Workspace, err)
		}
	}
	// A dependency is satisfied only by the caller's own installed pack.
	dependent := manifest()
	dependent.Dependencies = []domain.Dependency{{Kind: "pack", Name: "base", Version: 1}}
	if _, _, err := h.Define(ctx, a, "base", manifest()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, a, "base", 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Define(ctx, b, "dependent", dependent); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, b, "dependent", 1); err == nil || !strings.Contains(err.Error(), "dependency pack") {
		t.Fatalf("another tenant's installed pack satisfied a dependency: %v", err)
	}
	// Tenant A is untouched by everything the others did.
	if _, err := h.Install(ctx, a, "credit", 1); err == nil || !strings.Contains(err.Error(), "already installed") {
		t.Fatalf("tenant A's pack state changed: %v", err)
	}
}

func TestPackTransitionsCanRepeat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, id := setup(t)
	if _, _, err := h.Define(ctx, id, "credit", manifest()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Define(ctx, id, "credit", manifest(1)); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		name string
		run  func() error
	}{
		{"install v1", func() error { _, err := h.Install(ctx, id, "credit", 1); return err }},
		{"upgrade to v2", func() error { _, err := h.Upgrade(ctx, id, "credit", 2); return err }},
		{"roll back to v1", func() error { _, err := h.Rollback(ctx, id, "credit", 1); return err }},
		{"upgrade to v2 again", func() error { _, err := h.Upgrade(ctx, id, "credit", 2); return err }},
		{"roll back to v1 again", func() error { _, err := h.Rollback(ctx, id, "credit", 1); return err }},
		{"retire", func() error { _, err := h.Retire(ctx, id, "credit", "sunset"); return err }},
		{"reinstall v1", func() error { _, err := h.Install(ctx, id, "credit", 1); return err }},
		{"retire again", func() error { _, err := h.Retire(ctx, id, "credit", "sunset again"); return err }},
		{"reinstall v1 a second time", func() error { _, err := h.Install(ctx, id, "credit", 1); return err }},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}
}

// staleLog answers tenant reads from a snapshot taken earlier, the view a second
// process has when it folds just before another process appends.
type staleLog struct {
	eventlog.Log
	snapshot []eventlog.Envelope
}

func (l staleLog) ReadTenantStream(context.Context, string, string, string, uint64) ([]eventlog.Envelope, error) {
	return l.snapshot, nil
}

func TestRacingPackTransitionsCannotBothBeRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log := eventlog.NewMemory()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "owner"}
	first := NewHandler(log)
	if _, _, err := first.Define(ctx, id, "credit", manifest()); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Install(ctx, id, "credit", 1); err != nil {
		t.Fatal(err)
	}
	installed, err := log.ReadTenantStream(ctx, id.Org, id.Workspace, "packs", 0)
	if err != nil {
		t.Fatal(err)
	}
	// Both processes see the pack installed; both decide to retire it.
	second := NewHandler(staleLog{Log: log, snapshot: installed})
	if _, err := first.Retire(ctx, id, "credit", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Retire(ctx, id, "credit", "second"); err == nil {
		t.Fatal("a retire decided from stale state was recorded")
	}
	after, err := log.ReadTenantStream(ctx, id.Org, id.Workspace, "packs", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(installed)+1 {
		t.Fatalf("the log grew by %d events, want exactly the one retire", len(after)-len(installed))
	}
}

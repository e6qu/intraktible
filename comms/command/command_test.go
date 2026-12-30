// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/comms/domain"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
)

func webhook(name string) domain.Channel {
	return domain.Channel{
		Name: name, Kind: domain.ChannelWebhook, Owner: "ops",
		Config: map[string]any{"url": "https://hooks.example/notify"},
	}
}

func TestChannelsAreScopedToTheCallersTenant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := NewHandler(eventlog.NewMemory()).WithNow(func() time.Time {
		return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	})
	a := identity.Identity{Org: "demo", Workspace: "main", Actor: "owner"}
	others := []identity.Identity{
		{Org: "other", Workspace: "main", Actor: "owner"},
		{Org: a.Org, Workspace: "second", Actor: "owner"},
	}
	if _, err := h.CreateChannel(ctx, a, webhook("alerts")); err != nil {
		t.Fatal(err)
	}
	for _, other := range others {
		// No command of another tenant reaches a channel it never created.
		refused := map[string]struct {
			run  func() error
			want string
		}{
			"update": {func() error {
				_, err := h.UpdateChannel(ctx, other, "alerts", map[string]any{"url": "https://elsewhere.example"})
				return err
			}, "not active"},
			"pause":   {func() error { _, err := h.PauseChannel(ctx, other, "alerts", "not mine"); return err }, "not active"},
			"resume":  {func() error { _, err := h.ResumeChannel(ctx, other, "alerts"); return err }, "not active"},
			"retire":  {func() error { _, err := h.RetireChannel(ctx, other, "alerts", "not mine"); return err }, "not active"},
			"deliver": {func() error { _, err := h.RecordDelivery(ctx, other, "alerts", domain.DeliveryEvidence{}); return err }, "does not exist"},
		}
		for command, c := range refused {
			if err := c.run(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%s/%s: %s reached another tenant's channel: %v", other.Org, other.Workspace, command, err)
			}
		}
		// The name is free in its own workspace.
		if _, err := h.CreateChannel(ctx, other, webhook("alerts")); err != nil {
			t.Fatalf("%s/%s could not create its own channel: %v", other.Org, other.Workspace, err)
		}
	}
	// Pausing tenant A's channel stops A's deliveries and nobody else's.
	if _, err := h.PauseChannel(ctx, a, "alerts", "maintenance"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordDelivery(ctx, a, "alerts", domain.DeliveryEvidence{}); err == nil || !strings.Contains(err.Error(), "is paused") {
		t.Fatalf("a delivery went through tenant A's paused channel: %v", err)
	}
	for _, other := range others {
		if _, err := h.RecordDelivery(ctx, other, "alerts", domain.DeliveryEvidence{}); err != nil {
			t.Fatalf("%s/%s was paused by tenant A: %v", other.Org, other.Workspace, err)
		}
	}
}

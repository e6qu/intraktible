// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !js

package eventlog_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	commscommand "github.com/e6qu/intraktible/comms/command"
	commsdomain "github.com/e6qu/intraktible/comms/domain"
	packscommand "github.com/e6qu/intraktible/packs/command"
	packsdomain "github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	providerscommand "github.com/e6qu/intraktible/providers/command"
	providersdomain "github.com/e6qu/intraktible/providers/domain"
)

// eachBackend runs fn against every event-log backend. The memory, file and
// NATS logs answer a tenant read by scanning; SQLite and Postgres answer it
// with an indexed query, a different code path that only this reaches.
func eachBackend(t *testing.T, fn func(t *testing.T, log eventlog.Log)) {
	t.Helper()
	run := func(name string, open func(t *testing.T) eventlog.Log) {
		t.Run(name, func(t *testing.T) {
			log := open(t)
			defer func() { _ = log.Close() }()
			fn(t, log)
		})
	}
	must := func(t *testing.T, log eventlog.Log, err error) eventlog.Log {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return log
	}
	run("memory", func(*testing.T) eventlog.Log { return eventlog.NewMemory() })
	run("file", func(t *testing.T) eventlog.Log {
		log, err := eventlog.OpenWAL(t.TempDir())
		return must(t, log, err)
	})
	run("sqlite", func(t *testing.T) eventlog.Log {
		log, err := eventlog.OpenSQLiteLog(t.TempDir(), time.Hour)
		return must(t, log, err)
	})
	run("nats", func(t *testing.T) eventlog.Log {
		log, err := eventlog.OpenNATSLog(runNATS(t))
		return must(t, log, err)
	})
	run("postgres", func(t *testing.T) eventlog.Log {
		dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES")
		if dsn == "" {
			t.Skip("set INTRAKTIBLE_TEST_POSTGRES (a pgx DSN) to run the Postgres tenant-isolation test")
		}
		ctx := context.Background()
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `DROP TABLE IF EXISTS events`)
		pool.Close()
		if err != nil {
			t.Fatal(err)
		}
		log, err := eventlog.OpenPostgresLog(ctx, dsn, time.Hour)
		return must(t, log, err)
	})
}

// connectorCatalog is a connector catalogue in which every type is known and
// no definition exists: enough for commands that are refused before they look
// a definition up.
type connectorCatalog struct{}

func (connectorCatalog) KnownType(string) bool { return true }

func (connectorCatalog) Definition(context.Context, identity.Identity, string) (providerscommand.ConnectorDefinition, bool, error) {
	return providerscommand.ConnectorDefinition{}, false, nil
}

func refused(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: got %v, want a refusal containing %q", what, err, want)
	}
}

// TestCommandsAreTenantScopedOnEveryBackend drives the packs, providers and
// channel commands as two organizations, and as two workspaces of one
// organization, over each backend's own tenant read.
func TestCommandsAreTenantScopedOnEveryBackend(t *testing.T) {
	eachBackend(t, func(t *testing.T, log eventlog.Log) {
		ctx := context.Background()
		owner := identity.Identity{Org: "demo", Workspace: "main", Actor: "owner"}
		others := []identity.Identity{
			{Org: "other", Workspace: "main", Actor: "owner"},
			{Org: owner.Org, Workspace: "second", Actor: "owner"},
		}
		packManifest := packsdomain.Manifest{
			Title: "Credit origination pack", Description: "Complete credit origination journey.", Signature: "sig",
			Artifacts: []packsdomain.Artifact{{Kind: packsdomain.ArtifactFlow, ID: "credit-stp", Content: map[string]any{"graph": "..."}}},
		}
		providerManifest := providersdomain.Manifest{
			ConnectorType: "http", Description: "Credit bureau provider",
			Fixture: json.RawMessage(`{}`),
			Conformance: providersdomain.Conformance{
				Schema: json.RawMessage(`{"type":"object"}`), TimeoutSeconds: 10, MaxRetries: 2, CostPerFetchUSD: 0.05,
			},
		}
		channel := commsdomain.Channel{
			Name: "alerts", Kind: commsdomain.ChannelWebhook, Owner: "ops",
			Config: map[string]any{"url": "https://hooks.example/notify"},
		}
		packs, providers, comms := packscommand.NewHandler(log), providerscommand.NewHandler(log, connectorCatalog{}), commscommand.NewHandler(log)

		if _, _, err := packs.Define(ctx, owner, "credit", packManifest); err != nil {
			t.Fatal(err)
		}
		if _, err := packs.Install(ctx, owner, "credit", 1); err != nil {
			t.Fatal(err)
		}
		if _, _, err := providers.Install(ctx, owner, "bureau", providerManifest); err != nil {
			t.Fatal(err)
		}
		if _, err := comms.CreateChannel(ctx, owner, channel); err != nil {
			t.Fatal(err)
		}

		for _, other := range others {
			who := other.Org + "/" + other.Workspace
			_, err := packs.Install(ctx, other, "credit", 1)
			refused(t, who+" installing the owner's pack", err, "unknown pack")
			_, err = providers.Bind(ctx, other, "bureau", 1, providersdomain.EnvProduction, "bureau-prod")
			refused(t, who+" binding the owner's provider", err, "unknown provider")
			_, err = comms.PauseChannel(ctx, other, "alerts", "not mine")
			refused(t, who+" pausing the owner's channel", err, "not active")

			// The same names are free, and numbered from 1, in its own workspace.
			if version, _, err := packs.Define(ctx, other, "credit", packManifest); err != nil || version != 1 {
				t.Fatalf("%s defining its own pack: version %d, %v", who, version, err)
			}
			if version, _, err := providers.Install(ctx, other, "bureau", providerManifest); err != nil || version != 1 {
				t.Fatalf("%s installing its own provider: version %d, %v", who, version, err)
			}
			if _, err := comms.CreateChannel(ctx, other, channel); err != nil {
				t.Fatalf("%s creating its own channel: %v", who, err)
			}
		}

		// The owner's state is exactly what the owner made it.
		_, err := packs.Install(ctx, owner, "credit", 1)
		refused(t, "the owner reinstalling an installed pack", err, "already installed")
		if version, _, err := providers.Install(ctx, owner, "bureau", providerManifest); err != nil || version != 2 {
			t.Fatalf("the owner's second provider install: version %d, %v", version, err)
		}
		if _, err := comms.PauseChannel(ctx, owner, "alerts", "maintenance"); err != nil {
			t.Fatalf("the owner pausing its own channel: %v", err)
		}
	})
}

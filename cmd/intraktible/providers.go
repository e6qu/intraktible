// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/e6qu/intraktible/client"
	"github.com/e6qu/intraktible/providers/domain"
)

type providersConnectionFlags struct {
	serverURL *string
	apiKey    *string
}

func bindProvidersConnection(fs *flag.FlagSet) providersConnectionFlags {
	return providersConnectionFlags{
		serverURL: fs.String("server", "http://localhost:8080", "intraktible server URL"),
		apiKey:    fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key"),
	}
}

func (flags providersConnectionFlags) client() *client.Client {
	return client.New(*flags.serverURL, *flags.apiKey)
}

func providersCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(
			"providers: command required (install|list|get|bind|test|approve|deploy|" +
				"pause|resume|upgrade|retire|health)",
		)
	}
	switch args[0] {
	case "install":
		return providersInstall(args[1:])
	case "list":
		return providersList(args[1:])
	case "get":
		return providersGet(args[1:])
	case "bind", "test", "approve", "deploy", "pause", "resume", "upgrade", "retire":
		return providersAction(args[0], args[1:])
	case "health":
		return providersHealth(args[1:])
	default:
		return fmt.Errorf("providers: unknown command %q", args[0])
	}
}

func providersInstall(args []string) error {
	fs := flag.NewFlagSet("providers install", flag.ContinueOnError)
	connection := bindProvidersConnection(fs)
	name := fs.String("name", "", "provider name (URL-safe slug)")
	connectorType := fs.String("connector-type", "", "type of connector definition the provider binds (http, graphql, ...)")
	description := fs.String("description", "", "provider description")
	schema := fs.String("schema", "", "JSON Schema every response must satisfy")
	fixture := fs.String("fixture", "{}", "params the conformance test sends, as a JSON object")
	timeout := fs.Int("timeout-seconds", 10, "timeout of one attempt (seconds)")
	maxRetries := fs.Int("max-retries", 0, "retries of a transient failure (0 = none)")
	threshold := fs.Int("circuit-threshold", 0, "consecutive failed fetches that open the circuit (0 = no circuit)")
	idempotencyHeader := fs.String("idempotency-header", "", "request header that carries the idempotency key")
	cost := fs.Float64("cost-per-fetch-usd", 0, "declared price of one successful fetch (USD)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" || *connectorType == "" || *description == "" || *schema == "" {
		return errors.New("providers install: --name, --connector-type, --description, and --schema are required")
	}
	if !json.Valid([]byte(*schema)) || !json.Valid([]byte(*fixture)) {
		return errors.New("providers install: --schema and --fixture must be JSON")
	}
	accepted, err := connection.client().InstallProvider(context.Background(), client.ProviderManifest{
		Name: *name, ConnectorType: *connectorType, Description: *description,
		Fixture: json.RawMessage(*fixture),
		Conformance: domain.Conformance{
			Schema: json.RawMessage(*schema), TimeoutSeconds: *timeout, MaxRetries: *maxRetries,
			CircuitBreakerFailureThreshold: *threshold, IdempotencyHeader: *idempotencyHeader,
			CostPerFetchUSD: *cost,
		},
	})
	if err != nil {
		return err
	}
	return printJSON(accepted)
}

func providersList(args []string) error {
	fs := flag.NewFlagSet("providers list", flag.ContinueOnError)
	connection := bindProvidersConnection(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	items, err := connection.client().ListProviders(context.Background())
	if err != nil {
		return err
	}
	return printJSON(items)
}

func providersGet(args []string) error {
	return providersRead(args, "providers get",
		func(c *client.Client, name string, version int) (any, error) {
			return c.GetProvider(context.Background(), name, version)
		})
}

// providersRead implements the shared "--name + --version required, then one client
// read, then print" shape for provider reads.
func providersRead(
	args []string,
	command string,
	read func(c *client.Client, name string, version int) (any, error),
) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	name := fs.String("name", "", "provider name")
	version := fs.Int("version", 0, "provider version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" || *version < 1 {
		return fmt.Errorf("%s: --name and positive --version are required", command)
	}
	connection := bindProvidersConnection(fs)
	item, err := read(connection.client(), *name, *version)
	if err != nil {
		return err
	}
	return printJSON(item)
}

func providersHealth(args []string) error {
	fs := flag.NewFlagSet("providers health", flag.ContinueOnError)
	connection := bindProvidersConnection(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	items, err := connection.client().ProviderHealth(context.Background())
	if err != nil {
		return err
	}
	return printJSON(items)
}

func providersAction(command string, args []string) error {
	fs := flag.NewFlagSet("providers "+command, flag.ContinueOnError)
	connection := bindProvidersConnection(fs)
	name := fs.String("name", "", "provider name")
	version := fs.Int("version", 0, "provider version")
	environment := fs.String("environment", "", "environment (sandbox|staging|production)")
	reason := fs.String("reason", "", "reason (approve/pause/retire)")
	requestID := fs.String("request-id", "", "approval request id (approve)")
	toVersion := fs.Int("to-version", 0, "target version (upgrade)")
	connector := fs.String("connector", "", "connector definition to bind (bind)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("providers %s: --name is required", command)
	}
	env := domain.Environment(*environment)
	c := connection.client()
	ctx := context.Background()
	var result any
	var err error
	switch command {
	case "bind":
		if *version < 1 || !env.Valid() || *connector == "" {
			return errors.New("providers bind: positive --version, --environment, and --connector are required")
		}
		result, err = c.BindProvider(ctx, *name, *version, env, *connector)
	case "test":
		if *version < 1 || !env.Valid() {
			return errors.New("providers test: positive --version and --environment are required")
		}
		tested, testErr := c.TestProvider(ctx, *name, *version, env)
		if testErr != nil {
			return testErr
		}
		if err := printJSON(tested); err != nil {
			return err
		}
		if !tested.Evidence.Passed {
			return fmt.Errorf("providers test: the conformance test failed: %s", tested.Evidence.Details)
		}
		return nil
	case "approve":
		if *version < 1 || *requestID == "" || *reason == "" {
			return errors.New("providers approve: positive --version, --request-id, and --reason are required")
		}
		result, err = c.ApproveProvider(ctx, *name, *version, *requestID, *reason)
	case "deploy":
		if *version < 1 || !env.Valid() {
			return errors.New("providers deploy: positive --version and --environment are required")
		}
		result, err = c.DeployProvider(ctx, *name, *version, env)
	case "pause":
		if *version < 1 || !env.Valid() || *reason == "" {
			return errors.New("providers pause: positive --version, --environment, and --reason are required")
		}
		result, err = c.PauseProvider(ctx, *name, *version, env, *reason)
	case "resume":
		if *version < 1 || !env.Valid() {
			return errors.New("providers resume: positive --version and --environment are required")
		}
		result, err = c.ResumeProvider(ctx, *name, *version, env)
	case "upgrade":
		if *toVersion < 1 || !env.Valid() {
			return errors.New("providers upgrade: positive --to-version and --environment are required")
		}
		result, err = c.UpgradeProvider(ctx, *name, *toVersion, env)
	case "retire":
		if *version < 1 || !env.Valid() || *reason == "" {
			return errors.New("providers retire: positive --version, --environment, and --reason are required")
		}
		result, err = c.RetireProvider(ctx, *name, *version, env, *reason)
	default:
		return fmt.Errorf("providers: unknown action %q", command)
	}
	if err != nil {
		return err
	}
	return printJSON(result)
}

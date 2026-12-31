// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/e6qu/intraktible/context-layer/connectors"
	"github.com/e6qu/intraktible/platform/identity"
)

// extensionCmd is the extension author's side of the extension contract: it
// prints the contract and runs the conformance fixtures against an endpoint.
// Neither needs a running server.
func extensionCmd(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("extension: command required (contract|conformance)")
	}
	switch args[0] {
	case "contract":
		return writeIndented(out, connectors.ExtensionContractDocument())
	case "conformance":
		return extensionConformance(args[1:], out)
	default:
		return fmt.Errorf("extension: unknown command %q", args[0])
	}
}

// headerFlags collects repeated --header 'Name: value' flags.
type headerFlags map[string]string

func (h headerFlags) String() string { return fmt.Sprint(len(h), " headers") }

func (h headerFlags) Set(value string) error {
	name, content, ok := strings.Cut(value, ":")
	name = strings.TrimSpace(name)
	if !ok || name == "" {
		return fmt.Errorf("header %q is not 'Name: value'", value)
	}
	h[name] = strings.TrimSpace(content)
	return nil
}

func extensionConformance(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("extension conformance", flag.ContinueOnError)
	url := fs.String("url", "", "the extension endpoint")
	fixtures := fs.String("fixtures", "", "the fixture file (see docs/EXTENSIONS.md)")
	org := fs.String("org", "conformance", "organization sent in each request")
	workspace := fs.String("workspace", "conformance", "workspace sent in each request")
	timeout := fs.Int("timeout-seconds", 10, "time allowed for one check")
	allowPrivate := fs.Bool("allow-private", false, "permit a loopback or private address")
	headers := headerFlags{}
	fs.Var(headers, "header", "a header to send, as 'Name: value' (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *url == "" || *fixtures == "" {
		return errors.New("extension conformance: --url and --fixtures are required")
	}
	if *timeout <= 0 {
		return errors.New("extension conformance: --timeout-seconds must be positive")
	}
	raw, err := os.ReadFile(*fixtures) // #nosec G304 -- the operator names their own fixture file
	if err != nil {
		return fmt.Errorf("extension conformance: %w", err)
	}
	set, err := connectors.ParseExtensionFixtures(raw)
	if err != nil {
		return err
	}
	config, err := json.Marshal(map[string]any{"url": *url, "headers": headers})
	if err != nil {
		return fmt.Errorf("extension conformance: %w", err)
	}
	id := identity.Identity{Org: *org, Workspace: *workspace, Actor: "extension-conformance"}
	report, err := connectors.ExtensionConformance(
		context.Background(), id, config, connectors.EgressPolicy{AllowPrivate: *allowPrivate},
		time.Duration(*timeout)*time.Second, set,
	)
	if err != nil {
		return err
	}
	failed := 0
	for _, check := range report.Checks {
		verdict := "PASS"
		if !check.Passed {
			verdict = "FAIL"
			failed++
		}
		if _, err := fmt.Fprintf(out, "%s  %-8s  %s (%d ms)\n", verdict, check.Origin, check.Name, check.LatencyMs); err != nil {
			return err
		}
		if !check.Passed {
			if _, err := fmt.Fprintf(out, "      %s\n", check.Detail); err != nil {
				return err
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("extension conformance: %d of %d checks failed against contract version %d", failed, len(report.Checks), report.ContractVersion)
	}
	_, err = fmt.Fprintf(out, "all %d checks passed against contract version %d\n", len(report.Checks), report.ContractVersion)
	return err
}

func writeIndented(out io.Writer, value any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

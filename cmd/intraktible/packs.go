// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/e6qu/intraktible/client"
	"github.com/e6qu/intraktible/packs/command"
	"github.com/e6qu/intraktible/packs/domain"
)

type packsConnectionFlags struct {
	serverURL *string
	apiKey    *string
}

func bindPacksConnection(fs *flag.FlagSet) packsConnectionFlags {
	return packsConnectionFlags{
		serverURL: fs.String("server", "http://localhost:8080", "intraktible server URL"),
		apiKey:    fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key"),
	}
}

func (flags packsConnectionFlags) client() *client.Client {
	return client.New(*flags.serverURL, *flags.apiKey)
}

// packsCmd is both sides of a solution pack: the publisher's (keygen, sign,
// which need no server) and the workspace's (everything else).
func packsCmd(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(
			"packs: command required (keygen|sign|catalog|publishers|register|define|list|get|plan|install|upgrade|rollback|retire)",
		)
	}
	switch args[0] {
	case "keygen":
		return packsKeygen(args[1:], out)
	case "sign":
		return packsSign(args[1:], out)
	case "catalog", "publishers", "list":
		return packsRead(args[0], args[1:], out)
	case "define":
		return packsDefine(args[1:], out)
	case "register", "get", "plan", "install", "upgrade", "rollback", "retire":
		return packsAction(args[0], args[1:], out)
	default:
		return fmt.Errorf("packs: unknown command %q", args[0])
	}
}

// packsKeygen creates a publisher key pair. The private key is written to a
// file only its owner can read; the public half is printed in the form the
// operator of a server adds to INTRAKTIBLE_PACK_PUBLISHER_KEYS.
func packsKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("packs keygen", flag.ContinueOnError)
	publisher := fs.String("publisher", "", "publisher name (lowercase letters, digits, dashes)")
	keyFile := fs.String("out", "", "file to write the private key to; must not exist")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *publisher == "" || *keyFile == "" {
		return errors.New("packs keygen: --publisher and --out are required")
	}
	if err := domain.CheckPublisher(*publisher); err != nil {
		return err
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(*keyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the operator names the file
	if err != nil {
		return fmt.Errorf("packs keygen: %w", err)
	}
	if _, err := file.WriteString(base64.StdEncoding.EncodeToString(private.Seed()) + "\n"); err != nil {
		_ = file.Close()
		return fmt.Errorf("packs keygen: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("packs keygen: %w", err)
	}
	_, err = fmt.Fprintf(out, "%s=%s\n", *publisher, base64.StdEncoding.EncodeToString(public))
	return err
}

func readPrivateKey(path string) (ed25519.PrivateKey, error) {
	encoded, err := os.ReadFile(path) // #nosec G304 -- the operator names the file
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s does not hold a base64 Ed25519 private key written by packs keygen", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// packsSign signs a manifest and prints the signed document a workspace
// registers with packs define.
func packsSign(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("packs sign", flag.ContinueOnError)
	publisher := fs.String("publisher", "", "publisher name the key is trusted under")
	keyFile := fs.String("key", "", "private key file written by packs keygen")
	manifestFile := fs.String("manifest", "", "pack manifest JSON file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *publisher == "" || *keyFile == "" || *manifestFile == "" {
		return errors.New("packs sign: --publisher, --key, and --manifest are required")
	}
	key, err := readPrivateKey(*keyFile)
	if err != nil {
		return fmt.Errorf("packs sign: %w", err)
	}
	document, err := os.ReadFile(*manifestFile) // #nosec G304 -- the operator names the file
	if err != nil {
		return fmt.Errorf("packs sign: %w", err)
	}
	manifest, err := domain.DecodeManifest(document)
	if err != nil {
		return err
	}
	// A manifest whose flows would not import is refused here, before anyone
	// is asked to trust it.
	if _, err := command.FlowsOf(manifest); err != nil {
		return err
	}
	signed, err := domain.Sign(manifest, *publisher, key)
	if err != nil {
		return err
	}
	return writeIndented(out, signed)
}

func packsRead(what string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("packs "+what, flag.ContinueOnError)
	connection := bindPacksConnection(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, ctx := connection.client(), context.Background()
	var result any
	var err error
	switch what {
	case "catalog":
		result, err = c.PackCatalog(ctx)
	case "publishers":
		result, err = c.PackPublishers(ctx)
	default:
		result, err = c.ListPacks(ctx)
	}
	if err != nil {
		return err
	}
	return writeIndented(out, result)
}

// packsDefine registers a signed pack document in the workspace.
func packsDefine(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("packs define", flag.ContinueOnError)
	connection := bindPacksConnection(fs)
	signedFile := fs.String("file", "", "signed pack document written by packs sign")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *signedFile == "" {
		return errors.New("packs define: --file is required")
	}
	document, err := os.ReadFile(*signedFile) // #nosec G304 -- the operator names the file
	if err != nil {
		return fmt.Errorf("packs define: %w", err)
	}
	var signed domain.Signed
	if err := json.Unmarshal(document, &signed); err != nil {
		return fmt.Errorf("packs define: %s is not a signed pack document: %w", *signedFile, err)
	}
	registered, err := connection.client().DefinePack(context.Background(), signed)
	if err != nil {
		return err
	}
	return writeIndented(out, registered)
}

func packsAction(action string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("packs "+action, flag.ContinueOnError)
	connection := bindPacksConnection(fs)
	name := fs.String("name", "", "pack name")
	version := fs.Int("version", 0, "pack version")
	reason := fs.String("reason", "", "reason (retire)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("packs %s: --name is required", action)
	}
	needsVersion := action == "plan" || action == "install" || action == "upgrade" || action == "rollback"
	if needsVersion && *version < 1 {
		return fmt.Errorf("packs %s: a positive --version is required", action)
	}
	c, ctx := connection.client(), context.Background()
	var result any
	var err error
	switch action {
	case "register":
		result, err = c.RegisterFirstPartyPack(ctx, *name)
	case "get":
		result, err = c.GetPack(ctx, *name)
	case "plan":
		result, err = c.PlanPack(ctx, *name, *version)
	case "install":
		result, err = c.InstallPack(ctx, *name, *version)
	case "upgrade":
		result, err = c.UpgradePack(ctx, *name, *version)
	case "rollback":
		result, err = c.RollbackPack(ctx, *name, *version)
	default:
		if *reason == "" {
			return errors.New("packs retire: --reason is required")
		}
		result, err = c.RetirePack(ctx, *name, *reason)
	}
	if err != nil {
		return err
	}
	return writeIndented(out, result)
}

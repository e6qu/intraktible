// SPDX-License-Identifier: AGPL-3.0-or-later

package command_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/decision-engine/authoring"
	enginecmd "github.com/e6qu/intraktible/decision-engine/command"
	enginedomain "github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/packs/catalog"
	"github.com/e6qu/intraktible/packs/command"
	"github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/packs/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
)

var (
	maker   = identity.Identity{Org: "demo", Workspace: "main", Actor: "maker"}
	checker = identity.Identity{Org: "demo", Workspace: "main", Actor: "checker"}
)

// workspace is a real decision engine with governed authoring and packs over
// one log, so a test can follow a pack from registration to a decision.
type workspace struct {
	t         *testing.T
	ctx       context.Context
	log       *eventlog.MemoryLog
	store     store.Store
	runtime   *projection.Runtime
	engine    *enginecmd.Handler
	authoring *authoring.Handler
	packs     *command.Handler
	decider   *enginecmd.DecideHandler
}

func newWorkspace(t *testing.T, trust domain.TrustStore) *workspace {
	t.Helper()
	w := &workspace{t: t, ctx: context.Background(), log: eventlog.NewMemory(), store: store.NewMemory()}
	w.runtime = projection.New(w.log, w.store, flows.Projector{}, authoring.Projector{})
	if err := w.runtime.Start(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.engine = enginecmd.NewHandler(w.log)
	w.authoring = authoring.NewHandler(w.log, w.store, w.engine)
	w.packs = w.packsOver(w.authoring, trust)
	w.decider = enginecmd.NewDecideHandler(w.log, w.store)
	return w
}

func (w *workspace) packsOver(through command.Authoring, trust domain.TrustStore) *command.Handler {
	w.t.Helper()
	firstParty, err := catalog.Load()
	if err != nil {
		w.t.Fatal(err)
	}
	return command.NewHandler(w.log, through, trust, firstParty)
}

// settle waits until the read models reflect everything appended so far.
func (w *workspace) settle() {
	w.t.Helper()
	head := w.log.Head()
	if !testutil.Eventually(w.t, func() bool { return w.runtime.Applied() >= head }) {
		w.t.Fatalf("the projection did not reach seq %d", head)
	}
}

func (w *workspace) changeSet(id string) authoring.ChangeSetView {
	w.t.Helper()
	w.settle()
	view, found, err := authoring.ReadChangeSet(w.ctx, w.store, maker, id)
	if err != nil || !found {
		w.t.Fatalf("changeset %q: found=%v err=%v", id, found, err)
	}
	return view
}

// accept reviews and publishes every proposal an application made, as someone
// other than the installer.
func (w *workspace) accept(applied command.Applied) {
	w.t.Helper()
	for _, change := range applied.Changes {
		if change.Action != events.ChangeProposed {
			continue
		}
		if _, err := w.authoring.ReviewChangeSet(w.ctx, checker, change.ChangeSetID, authoring.ReviewInput{Decision: authoring.ReviewApprove, Reason: "reviewed"}); err != nil {
			w.t.Fatal(err)
		}
		if _, _, _, err := w.authoring.PublishChangeSet(w.ctx, checker, change.ChangeSetID); err != nil {
			w.t.Fatal(err)
		}
	}
	w.settle()
}

func (w *workspace) decide(slug string, input map[string]any) (enginecmd.DecideResult, error) {
	w.t.Helper()
	w.settle()
	return w.decider.Decide(w.ctx, maker, slug, string(enginedomain.EnvSandbox), input, enginecmd.EntityRef{})
}

func (w *workspace) packEvents() int {
	w.t.Helper()
	envelopes, err := w.log.ReadTenantStream(w.ctx, maker.Org, maker.Workspace, events.StreamPacks, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	return len(envelopes)
}

// scoreFlow is a canonical flow that outputs score = points when amount is
// above threshold, else 0.
func scoreFlow(slug string, threshold, points int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{
		"format_version": "intraktible.authoring/v1", "kind": "flow", "slug": %q, "name": "Score %s",
		"graph": {
			"nodes": [
				{"id": "in", "type": "input"},
				{"id": "score", "type": "scorecard", "config": {"output": "score", "factors": [{"when": "amount > %d", "weight": %d}]}},
				{"id": "out", "type": "output", "config": {"fields": ["score"]}}
			],
			"edges": [{"from": "in", "to": "score"}, {"from": "score", "to": "out"}]
		}
	}`, slug, slug, threshold, points))
}

func manifestOf(name string, version int, sources map[string]json.RawMessage, change func(*domain.Manifest)) domain.Manifest {
	manifest := domain.Manifest{
		FormatVersion: domain.FormatV1, Name: name, Version: version,
		Title: "Pack " + name, Description: "A test pack.",
	}
	for _, slug := range sortedKeys(sources) {
		manifest.Artifacts = append(manifest.Artifacts, domain.Artifact{Kind: domain.ArtifactFlow, ID: slug, Content: sources[slug]})
	}
	if change != nil {
		change(&manifest)
	}
	return manifest
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// publisher is a pack publisher's key pair and the trust store that trusts it.
type publisher struct {
	name    string
	private ed25519.PrivateKey
	trust   domain.TrustStore
}

func newPublisher(t *testing.T, name string) publisher {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	trust, err := domain.ParseTrustStore(name + "=" + base64.StdEncoding.EncodeToString(public))
	if err != nil {
		t.Fatal(err)
	}
	return publisher{name: name, private: private, trust: trust}
}

func (p publisher) sign(t *testing.T, manifest domain.Manifest) domain.Signed {
	t.Helper()
	signed, err := domain.Sign(manifest, p.name, p.private)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (w *workspace) define(p publisher, manifest domain.Manifest) {
	w.t.Helper()
	if _, _, err := w.packs.DefineSigned(w.ctx, maker, p.sign(w.t, manifest)); err != nil {
		w.t.Fatal(err)
	}
}

func refused(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: err = %v, want one containing %q", what, err, want)
	}
}

// The reference pack ships in the binary. Installing it into an empty
// workspace publishes nothing: it opens a changeset someone else must review.
// Once that is approved and published, the pack's flow decides.
func TestTheReferencePackInstallsThroughChangesetsAndItsFlowDecides(t *testing.T) {
	w := newWorkspace(t, domain.TrustStore{})
	const pack, slug = "credit-policy-starter", "credit-policy-starter"
	// Numbers as a JSON request body carries them.
	application := map[string]any{
		"income": 52000.0, "debt": 14000.0, "revolving_balance": 4200.0, "credit_limit": 12000.0,
		"fico_score": 735.0, "delinquencies_24m": 0.0,
	}

	_, err := w.packs.Install(w.ctx, maker, pack, 1)
	refused(t, "installing a pack the workspace has not registered", err, "unknown pack")
	version, _, err := w.packs.DefineBuiltin(w.ctx, maker, pack)
	if err != nil || version != 1 {
		t.Fatalf("registering the reference pack: version %d, %v", version, err)
	}
	if _, err := w.decide(slug, application); err == nil {
		t.Fatal("the flow decided before the pack was installed")
	}

	applied, err := w.packs.Install(w.ctx, maker, pack, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied.Changes) != 1 {
		t.Fatalf("changes = %+v, want one flow", applied.Changes)
	}
	change := applied.Changes[0]
	if change.Action != events.ChangeProposed || !change.CreatedFlow || change.Slug != slug || change.DraftID == "" || change.ChangeSetID == "" {
		t.Fatalf("change = %+v", change)
	}
	proposal := w.changeSet(change.ChangeSetID)
	if proposal.State != authoring.ChangeSetInReview || proposal.CreatedBy != maker.Actor || proposal.FlowID != change.FlowID ||
		!strings.Contains(proposal.Rationale, "builtin solution pack") {
		t.Fatalf("the proposal: %+v", proposal)
	}

	// Installed is not live: nothing is published, so nothing decides, and the
	// installer cannot approve their own proposal.
	if _, err := w.decide(slug, application); err == nil {
		t.Fatal("the flow decided before its changeset was reviewed")
	}
	_, err = w.authoring.ReviewChangeSet(w.ctx, maker, change.ChangeSetID, authoring.ReviewInput{Decision: authoring.ReviewApprove, Reason: "mine"})
	refused(t, "the installer approving their own proposal", err, "different reviewer")
	if _, _, _, err := w.authoring.PublishChangeSet(w.ctx, maker, change.ChangeSetID); err == nil {
		t.Fatal("an unreviewed proposal was published")
	}

	w.accept(applied)
	result, err := w.decide(slug, application)
	if err != nil {
		t.Fatal(err)
	}
	// dti 0.27 (+30), utilisation 0.35 (+0), FICO 735 (+25), no delinquency (+20).
	if result.Status != enginedomain.StatusCompleted || fmt.Sprint(result.Output["score"]) != "75" || fmt.Sprint(result.Output["offered_limit"]) != "5200" {
		t.Fatalf("decision: status %s, output %v, error %s", result.Status, result.Output, result.Error)
	}

	_, err = w.packs.Install(w.ctx, maker, pack, 1)
	refused(t, "installing an installed pack", err, "is installed at version 1")
}

// Every first-party pack registers and installs: its flows import as drafts
// and compile, which is what makes the catalog more than a list of names.
func TestEveryFirstPartyPackInstalls(t *testing.T) {
	firstParty, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(firstParty.All()) < 2 {
		t.Fatalf("the catalog holds %d packs", len(firstParty.All()))
	}
	for _, manifest := range firstParty.All() {
		t.Run(manifest.Name, func(t *testing.T) {
			w := newWorkspace(t, domain.TrustStore{})
			if _, _, err := w.packs.DefineBuiltin(w.ctx, maker, manifest.Name); err != nil {
				t.Fatal(err)
			}
			applied, err := w.packs.Install(w.ctx, maker, manifest.Name, manifest.Version)
			if err != nil {
				t.Fatal(err)
			}
			if len(applied.Changes) != len(manifest.Artifacts) {
				t.Fatalf("changes = %+v", applied.Changes)
			}
			for _, change := range applied.Changes {
				if w.changeSet(change.ChangeSetID).State != authoring.ChangeSetInReview {
					t.Fatalf("%s was not submitted for review", change.Slug)
				}
			}
			w.accept(applied)
		})
	}
}

// A published pack is registered only when its signature verifies against a
// key the operator configured. Anything else records nothing.
func TestAPackSignedByAnUntrustedKeyIsRefused(t *testing.T) {
	acme := newPublisher(t, "acme")
	mallory := newPublisher(t, "mallory")
	w := newWorkspace(t, acme.trust)
	manifest := manifestOf("scoring", 1, map[string]json.RawMessage{"score-a": scoreFlow("score-a", 100, 10)}, nil)

	untrusted := func(what string, signed domain.Signed) {
		t.Helper()
		_, _, err := w.packs.DefineSigned(w.ctx, maker, signed)
		if !errors.Is(err, domain.ErrUntrusted) {
			t.Fatalf("%s: err = %v, want ErrUntrusted", what, err)
		}
	}
	untrusted("a publisher the operator did not configure", mallory.sign(t, manifest))
	forged := mallory.sign(t, manifest)
	forged.Publisher = "acme"
	untrusted("another key's signature under a trusted name", forged)
	tampered := acme.sign(t, manifest)
	altered := manifestOf("scoring", 1, map[string]json.RawMessage{"score-a": scoreFlow("score-a", 1, 10)}, nil)
	if tampered.Manifest, _ = altered.CanonicalBytes(); tampered.Manifest == nil {
		t.Fatal("no canonical bytes")
	}
	untrusted("a manifest changed after it was signed", tampered)
	unsigned := acme.sign(t, manifest)
	unsigned.Signature = ""
	untrusted("a document with no signature", unsigned)
	if n := w.packEvents(); n != 0 {
		t.Fatalf("%d pack events were recorded for refused documents", n)
	}

	// The same manifest, signed by the trusted key, registers; key order and
	// whitespace are not part of what was signed.
	signed := acme.sign(t, manifest)
	var loose any
	if err := json.Unmarshal(signed.Manifest, &loose); err != nil {
		t.Fatal(err)
	}
	respaced, err := json.MarshalIndent(loose, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	signed.Manifest = respaced
	if _, _, err := w.packs.DefineSigned(w.ctx, maker, signed); err != nil {
		t.Fatalf("a trusted, reformatted document: %v", err)
	}
	if _, err := w.packs.Install(w.ctx, maker, "scoring", 1); err != nil {
		t.Fatal(err)
	}

	// The operator withdraws the key: the registered version is no longer applied.
	withdrawn := w.packsOver(w.authoring, domain.TrustStore{})
	if _, err := withdrawn.Retire(w.ctx, maker, "scoring", "key withdrawn"); err != nil {
		t.Fatal(err)
	}
	_, err = withdrawn.Install(w.ctx, maker, "scoring", 1)
	if !errors.Is(err, domain.ErrUntrusted) {
		t.Fatalf("installing under a withdrawn key: %v", err)
	}
}

// What a manifest cannot install it cannot register.
func TestDefineRefusesWhatItCannotInstall(t *testing.T) {
	acme := newPublisher(t, "acme")
	w := newWorkspace(t, acme.trust)
	sources := map[string]json.RawMessage{"score-a": scoreFlow("score-a", 100, 10)}
	define := func(change func(*domain.Manifest)) error {
		manifest := manifestOf("scoring", 1, sources, nil)
		change(&manifest)
		// Signed here without domain.Sign's own validation, as a hostile
		// publisher's tooling would.
		canonical, err := manifest.CanonicalBytes()
		if err != nil {
			t.Fatal(err)
		}
		message, err := manifest.SigningMessage()
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = w.packs.DefineSigned(w.ctx, maker, domain.Signed{
			Manifest: canonical, Publisher: acme.name,
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(acme.private, message)),
		})
		return err
	}
	refused(t, "a kind with no import path", define(func(m *domain.Manifest) {
		m.Artifacts = append(m.Artifacts, domain.Artifact{Kind: "policy", ID: "bands", Content: json.RawMessage(`{"rules":[]}`)})
	}), `artifact kind "policy" cannot be installed`)
	refused(t, "an artifact that is not the flow it names", define(func(m *domain.Manifest) {
		m.Artifacts[0].ID = "score-b"
	}), `holds the flow "score-a"`)
	refused(t, "a flow document the importer cannot read", define(func(m *domain.Manifest) {
		m.Artifacts[0].Content = json.RawMessage(`{"format_version":"intraktible.authoring/v1","kind":"flow","slug":"score-a","name":"Typo","grahp":{}}`)
	}), `artifact "score-a"`)
	refused(t, "a first-party pack's name", define(func(m *domain.Manifest) {
		m.Name = "credit-policy-starter"
	}), "belongs to a first-party pack")
	refused(t, "an unknown manifest format", define(func(m *domain.Manifest) { m.FormatVersion = "2" }), "unsupported manifest format")
	if n := w.packEvents(); n != 0 {
		t.Fatalf("%d pack events were recorded for refused manifests", n)
	}

	// A version's content never changes: the same content is the same
	// registration, other content under the same version is refused.
	w.define(acme, manifestOf("scoring", 1, sources, nil))
	w.define(acme, manifestOf("scoring", 1, sources, nil))
	if n := w.packEvents(); n != 1 {
		t.Fatalf("registering the same version twice recorded %d events", n)
	}
	_, _, err := w.packs.DefineSigned(w.ctx, maker, acme.sign(t,
		manifestOf("scoring", 1, map[string]json.RawMessage{"score-a": scoreFlow("score-a", 5, 10)}, nil)))
	refused(t, "other content under a registered version", err, "already registered with different content")
}

// An upgrade is a proposal like any other. Its plan shows what it would
// change and what was changed in the workspace since the pack shipped the
// flow; a flow the new version drops is left as it is.
func TestAnUpgradeProposesTheDifferenceAndShowsWorkspaceEdits(t *testing.T) {
	acme := newPublisher(t, "acme")
	w := newWorkspace(t, acme.trust)
	w.define(acme, manifestOf("scoring", 1, map[string]json.RawMessage{
		"score-a": scoreFlow("score-a", 100, 10), "score-old": scoreFlow("score-old", 1, 1),
	}, nil))
	w.define(acme, manifestOf("scoring", 2, map[string]json.RawMessage{
		"score-a": scoreFlow("score-a", 100, 30), "score-b": scoreFlow("score-b", 50, 5),
	}, func(m *domain.Manifest) { m.UpgradeFrom = []int{1} }))
	w.define(acme, manifestOf("scoring", 3, map[string]json.RawMessage{"score-a": scoreFlow("score-a", 100, 30)},
		func(m *domain.Manifest) { m.UpgradeFrom = []int{1} }))

	_, err := w.packs.Upgrade(w.ctx, maker, "scoring", 2)
	refused(t, "upgrading a pack that is not installed", err, "not installed")
	installed, err := w.packs.Install(w.ctx, maker, "scoring", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.accept(installed)
	score := func(slug string) string {
		t.Helper()
		result, err := w.decide(slug, map[string]any{"amount": 500.0})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(result.Output["score"])
	}
	if got := score("score-a"); got != "10" {
		t.Fatalf("v1 score = %s", got)
	}

	// Someone edits the installed flow in the workspace: the threshold moves.
	var edited authoring.CanonicalFlow
	if err := json.Unmarshal(scoreFlow("score-a", 900, 10), &edited); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := w.engine.PublishVersion(w.ctx, maker, enginedomain.PublishVersion{FlowID: installed.Changes[0].FlowID, Graph: edited.Graph}); err != nil {
		t.Fatal(err)
	}
	if got := score("score-a"); got != "0" {
		t.Fatalf("score after the workspace edit = %s", got)
	}

	plan, err := w.packs.Plan(w.ctx, maker, "scoring", 2)
	if err != nil {
		t.Fatal(err)
	}
	if plan.InstalledVersion != 1 || len(plan.Flows) != 2 || len(plan.Dropped) != 1 || plan.Dropped[0] != "score-old" {
		t.Fatalf("plan = %+v", plan)
	}
	a, b := plan.Flows[0], plan.Flows[1]
	if a.Slug != "score-a" || a.Action != events.ChangeProposed || a.BaseVersion != 2 ||
		len(a.Proposed) != 1 || a.Proposed[0].Kind != "node_changed" || a.Proposed[0].Object != "score" ||
		len(a.Drift) != 1 || a.Drift[0].Kind != "node_changed" || a.Drift[0].Object != "score" {
		t.Fatalf("the plan for the edited flow: %+v", a)
	}
	if b.Slug != "score-b" || b.Exists || b.Action != events.ChangeProposed || len(b.Proposed) == 0 || len(b.Drift) != 0 {
		t.Fatalf("the plan for the new flow: %+v", b)
	}
	if n := w.packEvents(); n != 4 {
		t.Fatalf("planning recorded events: %d", n)
	}

	_, err = w.packs.Upgrade(w.ctx, maker, "scoring", 1)
	refused(t, "upgrading to the installed version", err, "must be newer")
	upgraded, err := w.packs.Upgrade(w.ctx, maker, "scoring", 2)
	if err != nil {
		t.Fatal(err)
	}
	// Until the upgrade's proposals are reviewed the workspace runs what it ran.
	if got := score("score-a"); got != "0" {
		t.Fatalf("score before the upgrade was reviewed = %s", got)
	}
	w.accept(upgraded)
	if a, b, old := score("score-a"), score("score-b"), score("score-old"); a != "30" || b != "5" || old != "1" {
		t.Fatalf("after the upgrade: score-a %s, score-b %s, score-old %s", a, b, old)
	}
	after, err := w.packs.Plan(w.ctx, maker, "scoring", 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, flow := range after.Flows {
		if flow.Action != events.ChangeUnchanged || len(flow.Proposed) != 0 || len(flow.Drift) != 0 {
			t.Fatalf("after the upgrade the plan still proposes: %+v", flow)
		}
	}

	_, err = w.packs.Upgrade(w.ctx, maker, "scoring", 3)
	refused(t, "an upgrade path the target does not declare", err, "does not upgrade from version 2")

	// A rollback proposes the older content, and leaves what it does not ship.
	_, err = w.packs.Rollback(w.ctx, maker, "scoring", 2)
	refused(t, "rolling back to the installed version", err, "must be older")
	rolledBack, err := w.packs.Rollback(w.ctx, maker, "scoring", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.accept(rolledBack)
	if a, b := score("score-a"), score("score-b"); a != "10" || b != "5" {
		t.Fatalf("after the rollback: score-a %s, score-b %s", a, b)
	}

	// Retiring leaves every flow and its history in place; a reinstall of
	// content the workspace already runs proposes nothing.
	_, err = w.packs.Retire(w.ctx, maker, "scoring", "")
	refused(t, "retiring without a reason", err, "reason is required")
	if _, err := w.packs.Retire(w.ctx, maker, "scoring", "no longer tracked"); err != nil {
		t.Fatal(err)
	}
	if a := score("score-a"); a != "10" {
		t.Fatalf("after retiring the pack: score-a %s", a)
	}
	_, err = w.packs.Retire(w.ctx, maker, "scoring", "again")
	refused(t, "retiring a pack that is not installed", err, "not installed")
	reinstalled, err := w.packs.Install(w.ctx, maker, "scoring", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range reinstalled.Changes {
		if change.Action != events.ChangeUnchanged || change.ChangeSetID != "" {
			t.Fatalf("reinstalling unchanged content proposed: %+v", change)
		}
	}
}

// A dependency pins another pack at a version, and holds it there.
func TestAPackDependencyPinsAnInstalledVersion(t *testing.T) {
	acme := newPublisher(t, "acme")
	w := newWorkspace(t, acme.trust)
	w.define(acme, manifestOf("base", 1, map[string]json.RawMessage{"base-flow": scoreFlow("base-flow", 1, 1)}, nil))
	w.define(acme, manifestOf("base", 2, map[string]json.RawMessage{"base-flow": scoreFlow("base-flow", 2, 2)}, nil))
	w.define(acme, manifestOf("addon", 1, map[string]json.RawMessage{"addon-flow": scoreFlow("addon-flow", 1, 1)},
		func(m *domain.Manifest) { m.Dependencies = []domain.Dependency{{Name: "base", Version: 1}} }))

	_, err := w.packs.Install(w.ctx, maker, "addon", 1)
	refused(t, "installing before its dependency", err, `pack "base" version 1 must be installed first`)
	if _, err := w.packs.Install(w.ctx, maker, "base", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := w.packs.Install(w.ctx, maker, "addon", 1); err != nil {
		t.Fatal(err)
	}
	_, err = w.packs.Upgrade(w.ctx, maker, "base", 2)
	refused(t, "moving a pinned pack", err, `installed pack "addon" requires "base" at version 1`)
	_, err = w.packs.Retire(w.ctx, maker, "base", "done")
	refused(t, "retiring a pinned pack", err, `installed pack "addon" requires "base" at version 1`)
	if _, err := w.packs.Retire(w.ctx, maker, "addon", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.packs.Upgrade(w.ctx, maker, "base", 2); err != nil {
		t.Fatalf("upgrading once nothing pins it: %v", err)
	}
}

// failingSubmit is governed authoring whose first changeset submission fails
// after the import and the changeset were written.
type failingSubmit struct {
	command.Authoring
	failed bool
}

func (f *failingSubmit) SubmitChangeSet(ctx context.Context, id identity.Identity, changeSetID string) (eventlog.Envelope, error) {
	if !f.failed {
		f.failed = true
		return eventlog.Envelope{}, errors.New("the log is unavailable")
	}
	return f.Authoring.SubmitChangeSet(ctx, id, changeSetID)
}

// An install that fails part way is not recorded as installed, and running it
// again finishes the same drafts and changesets instead of making new ones.
func TestAFailedInstallIsResumedNotRepeated(t *testing.T) {
	acme := newPublisher(t, "acme")
	w := newWorkspace(t, acme.trust)
	w.packs = w.packsOver(&failingSubmit{Authoring: w.authoring}, acme.trust)
	w.define(acme, manifestOf("scoring", 1, map[string]json.RawMessage{
		"score-a": scoreFlow("score-a", 100, 10), "score-b": scoreFlow("score-b", 50, 5),
	}, nil))

	_, err := w.packs.Install(w.ctx, maker, "scoring", 1)
	refused(t, "the interrupted install", err, "the log is unavailable")
	if n := w.packEvents(); n != 1 {
		t.Fatalf("an interrupted install was recorded: %d pack events", n)
	}
	applied, err := w.packs.Install(w.ctx, maker, "scoring", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	for _, change := range applied.Changes {
		drafts, err := authoring.ListDrafts(w.ctx, w.store, maker, change.FlowID)
		if err != nil {
			t.Fatal(err)
		}
		changeSets, err := authoring.ListChangeSets(w.ctx, w.store, maker, change.FlowID)
		if err != nil {
			t.Fatal(err)
		}
		if len(drafts) != 1 || len(changeSets) != 1 || changeSets[0].State != authoring.ChangeSetInReview {
			t.Fatalf("%s: %d drafts, %d changesets %+v", change.Slug, len(drafts), len(changeSets), changeSets)
		}
	}
	w.accept(applied)
	if result, err := w.decide("score-b", map[string]any{"amount": 500.0}); err != nil || fmt.Sprint(result.Output["score"]) != "5" {
		t.Fatalf("after the resumed install: %v, %v", result.Output, err)
	}
}

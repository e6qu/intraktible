// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gateway is the one path a connector fetch takes: a flow's Connect
// node, an agent's tool call, an operator's manual fetch, and a provider's
// conformance test all go through it. It resolves who governs the reference in
// the environment, refuses a fetch governance does not allow, runs an allowed
// one under the provider's declared contract, checks the response against the
// declared schema, and records the outcome of every fetch it is asked for.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/e6qu/intraktible/context-layer/connectors"
	ctxdomain "github.com/e6qu/intraktible/context-layer/domain"
	"github.com/e6qu/intraktible/platform/effect"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/schema"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/providers/command"
	"github.com/e6qu/intraktible/providers/domain"
	"github.com/e6qu/intraktible/providers/events"
	"github.com/e6qu/intraktible/providers/projection"
)

// Catalog adapts the connector layer to the catalogue provider bindings are
// checked against.
type Catalog struct {
	Connectors connectors.Provider
}

// KnownType reports whether connectorType is a connector type.
func (Catalog) KnownType(connectorType string) bool {
	return ctxdomain.ConnectorType(connectorType).Valid()
}

// Definition returns the tenant's connector definition of that name.
func (c Catalog) Definition(ctx context.Context, id identity.Identity, name string) (command.ConnectorDefinition, bool, error) {
	definition, ok, err := c.Connectors.Definition(ctx, id, name)
	if err != nil || !ok {
		return command.ConnectorDefinition{}, ok, err
	}
	return command.ConnectorDefinition{
		Type: string(definition.Type), Revision: definition.Revision,
		SendsIdempotencyKey: definition.SendsIdempotencyKey,
	}, true, nil
}

// Gateway is the governed fetch path.
type Gateway struct {
	store      store.Store
	connectors connectors.Provider
	cmd        *command.Handler
	now        func() time.Time
}

// New constructs the gateway over the connector layer, the provider read
// model in st, and the command handler that records outcomes.
func New(st store.Store, conn connectors.Provider, cmd *command.Handler) *Gateway {
	if cmd == nil {
		panic("providers: the gateway needs a command handler to record fetches")
	}
	return &Gateway{store: st, connectors: conn, cmd: cmd, now: func() time.Time { return time.Now().UTC() }}
}

// Wire builds the provider command handler and the gateway over one connector
// layer, sharing a clock.
func Wire(log eventlog.Log, st store.Store, conn connectors.Provider, now func() time.Time) (*command.Handler, *Gateway) {
	cmd := command.NewHandler(log, Catalog{Connectors: conn}).WithNow(now)
	return cmd, New(st, conn, cmd).WithNow(now)
}

// WithNow overrides the clock latency is measured with.
func (g *Gateway) WithNow(now func() time.Time) *Gateway {
	g.now = now
	return g
}

// unknownReference is the error of a reference that names nothing. Callers
// recognise it structurally and report a caller error, not a server fault.
type unknownReference interface{ BadProviderRef() bool }

func isUnknownReference(err error) bool {
	var unknown unknownReference
	return errors.As(err, &unknown) && unknown.BadProviderRef()
}

// policyOf is the fetch policy a provider version's contract declares.
func policyOf(manifest domain.Manifest, environment domain.Environment) connectors.Policy {
	contract := manifest.Conformance
	return connectors.Policy{
		Timeout:           time.Duration(contract.TimeoutSeconds) * time.Second,
		MaxAttempts:       1 + contract.MaxRetries,
		BreakerThreshold:  contract.CircuitBreakerFailureThreshold,
		IdempotencyHeader: contract.IdempotencyHeader,
		Scope:             fmt.Sprintf("%s/%d/%s", manifest.Name, manifest.Version, environment),
	}
}

// Fetch serves one fetch of reference in environment, or refuses it, and
// records the outcome either way. A reference that names neither a provider
// nor a connector is a caller error and is not a fetch.
func (g *Gateway) Fetch(
	ctx context.Context,
	id identity.Identity,
	environment string,
	reference string,
	params json.RawMessage,
	source domain.Source,
) (json.RawMessage, error) {
	env := domain.Environment(environment)
	outcome := events.FetchRecorded{Reference: reference, Environment: env, Source: source}
	resolution, err := projection.Resolve(ctx, g.store, id, reference, env)
	var refused domain.RefusedError
	if errors.As(err, &refused) {
		if refused.Refusal == domain.RefusalUnbound {
			// Outside the sandbox a bare name is refused whether or not it
			// names a connector; one that names nothing is the caller's error.
			if _, ok, lookupErr := g.connectors.Definition(ctx, id, reference); lookupErr != nil {
				return nil, lookupErr
			} else if !ok {
				return nil, unknownConnector(reference)
			}
		}
		outcome.Provider, outcome.Version = refused.Provider, refused.Version
		outcome.Result, outcome.Failure, outcome.Detail = domain.ResultRefused, string(refused.Refusal), refused.Error()
		if _, recordErr := g.cmd.RecordFetch(ctx, id, outcome); recordErr != nil {
			return nil, recordErr
		}
		return nil, refused
	}
	if err != nil {
		return nil, err
	}

	connector, policy := reference, connectors.DefaultPolicy()
	if resolution.Governed {
		connector, policy = resolution.Binding.Connector, policyOf(resolution.Manifest, env)
		outcome.Provider, outcome.Version = resolution.Provider, resolution.Version
	}
	outcome.Connector = connector

	started := g.now()
	result, err := g.connectors.FetchUnder(ctx, id, connector, params, policy)
	if err != nil && !resolution.Governed && isUnknownReference(err) {
		return nil, err
	}
	if err == nil && resolution.Governed {
		err = conforms(resolution.Manifest.Conformance.Schema, result.Response)
	}
	outcome.Attempts = result.Attempts
	outcome.LatencyMs = g.now().Sub(started).Milliseconds()
	if err != nil {
		outcome.Result, outcome.Failure, outcome.Detail = domain.ResultFailed, failureClass(err), detail(err)
		if _, recordErr := g.cmd.RecordFetch(ctx, id, outcome); recordErr != nil {
			return nil, errors.Join(err, recordErr)
		}
		return nil, err
	}
	outcome.Result = domain.ResultOK
	if resolution.Governed {
		outcome.CostUSD = resolution.Manifest.Conformance.CostPerFetchUSD
	}
	if _, err := g.cmd.RecordFetch(ctx, id, outcome); err != nil {
		return nil, err
	}
	return result.Response, nil
}

// SchemaError is a response that does not satisfy the provider's declared schema.
type SchemaError struct{ err error }

func (e SchemaError) Error() string {
	return "providers: the response does not satisfy the declared schema: " + e.err.Error()
}
func (e SchemaError) Unwrap() error { return e.err }

// conforms checks a response against a provider's declared schema.
func conforms(declared, response json.RawMessage) error {
	var value any
	if err := json.Unmarshal(response, &value); err != nil {
		return SchemaError{err: fmt.Errorf("the response is not JSON: %w", err)}
	}
	if err := schema.Validate(declared, value); err != nil {
		return SchemaError{err: err}
	}
	return nil
}

func failureClass(err error) string {
	var schemaErr SchemaError
	if errors.As(err, &schemaErr) {
		return "schema"
	}
	return connectors.FailureClass(err)
}

// endpoint matches a URL inside an error message.
var endpoint = regexp.MustCompile(`https?://[^\s"']+`)

// maxDetail bounds the error text an outcome or a piece of evidence carries.
const maxDetail = 400

// detail is the error text recorded with a failed fetch. A transport error
// quotes the URL it called, and a connector's URL can carry a credential in its
// path or query, so every URL is cut down to its scheme and host: the record
// says which host failed and how, and holds no secret.
func detail(err error) string {
	text := endpoint.ReplaceAllStringFunc(err.Error(), func(raw string) string {
		parsed, parseErr := url.Parse(raw)
		if parseErr != nil || parsed.Host == "" {
			return "[url]"
		}
		return parsed.Scheme + "://" + parsed.Host
	})
	if len(text) > maxDetail {
		text = text[:maxDetail] + "…"
	}
	return text
}

type unknownConnectorError struct{ reference string }

func (e unknownConnectorError) Error() string {
	return fmt.Sprintf("providers: %q names neither a provider nor a connector", e.reference)
}
func (unknownConnectorError) BadProviderRef() bool { return true }

func unknownConnector(reference string) error { return unknownConnectorError{reference: reference} }

// EffectDelivery reports the recovery guarantee of a fetch of reference in
// environment before it is made. It fails only for a reference that names
// nothing: a reference governance would refuse still has a delivery, because
// the refusal is the fetch's recorded outcome, not a reason to reject the
// decision that reaches it.
func (g *Gateway) EffectDelivery(
	ctx context.Context,
	id identity.Identity,
	environment string,
	reference string,
) (effect.Delivery, error) {
	env := domain.Environment(environment)
	resolution, err := projection.Resolve(ctx, g.store, id, reference, env)
	var refused domain.RefusedError
	if errors.As(err, &refused) {
		if refused.Refusal == domain.RefusalUnbound {
			if _, ok, lookupErr := g.connectors.Definition(ctx, id, reference); lookupErr != nil {
				return "", lookupErr
			} else if !ok {
				return "", unknownConnector(reference)
			}
		}
		// The refusal is decided again when the fetch is made, and the
		// provider may have been resumed by then: promise nothing stronger
		// than the weakest guarantee a served fetch could have.
		return effect.AtLeastOnce, nil
	}
	if err != nil {
		return "", err
	}
	if !resolution.Governed {
		return g.connectors.EffectDelivery(ctx, id, reference)
	}
	if resolution.Manifest.Conformance.IdempotencyHeader != "" {
		return effect.ProviderIdempotent, nil
	}
	return g.connectors.EffectDelivery(ctx, id, resolution.Binding.Connector)
}

// Conformance runs a provider version's conformance test in one environment:
// the manifest's fixture, fetched through that environment's binding under the
// version's contract, and the response checked against the declared schema.
// The evidence is recorded whether the test passed or failed, and is returned.
func (g *Gateway) Conformance(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	environment domain.Environment,
) (domain.TestEvidence, eventlog.Envelope, error) {
	if !environment.Valid() {
		return domain.TestEvidence{}, eventlog.Envelope{}, fmt.Errorf("providers: invalid environment %q", environment)
	}
	view, ok, err := projection.Read(ctx, g.store, id, name, version)
	if err != nil {
		return domain.TestEvidence{}, eventlog.Envelope{}, err
	}
	if !ok {
		return domain.TestEvidence{}, eventlog.Envelope{}, fmt.Errorf("providers: unknown provider %q version %d", name, version)
	}
	binding, ok := view.Bindings[environment]
	if !ok {
		return domain.TestEvidence{}, eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q has no binding in %s to test", version, name, environment,
		)
	}
	definition, ok, err := g.connectors.Definition(ctx, id, binding.Connector)
	if err != nil {
		return domain.TestEvidence{}, eventlog.Envelope{}, err
	}
	if !ok {
		return domain.TestEvidence{}, eventlog.Envelope{}, fmt.Errorf(
			"providers: the bound connector %q no longer exists", binding.Connector,
		)
	}
	// The test runs the contract's timeout and retry bound, without the
	// circuit: an open circuit must not refuse a test, and a failing test must
	// not open the circuit of the version that is serving.
	policy := policyOf(view.Manifest, environment)
	policy.BreakerThreshold = 0
	policy.Scope += "/conformance"

	started := g.now()
	result, fetchErr := g.connectors.FetchUnder(ctx, id, binding.Connector, view.Manifest.Fixture, policy)
	if fetchErr == nil {
		fetchErr = conforms(view.Manifest.Conformance.Schema, result.Response)
	}
	latency := g.now().Sub(started).Milliseconds()

	outcome := events.FetchRecorded{
		Reference: name, Environment: environment, Source: domain.SourceConformance,
		Provider: name, Version: version, Connector: binding.Connector,
		Result: domain.ResultOK, Attempts: result.Attempts, LatencyMs: latency,
	}
	evidence := domain.TestEvidence{
		Environment: environment, Passed: fetchErr == nil,
		Connector: binding.Connector, ConnectorRevision: definition.Revision,
		Attempts: result.Attempts, LatencyMs: latency,
		Details: "the fixture fetched and the response satisfies the declared schema",
	}
	if fetchErr != nil {
		outcome.Result, outcome.Failure, outcome.Detail = domain.ResultFailed, failureClass(fetchErr), detail(fetchErr)
		evidence.Details = detail(fetchErr)
	}
	if _, err := g.cmd.RecordFetch(ctx, id, outcome); err != nil {
		return domain.TestEvidence{}, eventlog.Envelope{}, err
	}
	envelope, err := g.cmd.RecordTest(ctx, id, name, version, evidence)
	if err != nil {
		return domain.TestEvidence{}, eventlog.Envelope{}, err
	}
	return evidence, envelope, nil
}

// Manual is the gateway as an operator's manual fetch sees it: the caller
// names the environment.
type Manual struct{ gateway *Gateway }

// Manual returns the gateway for manual fetches.
func (g *Gateway) Manual() Manual { return Manual{gateway: g} }

// Fetch serves one manual fetch of reference in environment.
func (m Manual) Fetch(ctx context.Context, id identity.Identity, environment, reference string, params json.RawMessage) (json.RawMessage, error) {
	return m.gateway.Fetch(ctx, id, environment, reference, params, domain.SourceManual)
}

// Decisions is the gateway as the decision engine sees it. A decision's
// environment travels in the context of every effect it performs; a fetch that
// arrives without one is a wiring fault and fails.
type Decisions struct{ gateway *Gateway }

// Decisions returns the gateway for a flow's Connect nodes.
func (g *Gateway) Decisions() Decisions { return Decisions{gateway: g} }

func decisionEnvironment(ctx context.Context) (string, error) {
	environment, ok := effect.Environment(ctx)
	if !ok {
		return "", errors.New("providers: a decision's fetch carries no environment")
	}
	return environment, nil
}

// Fetch serves one Connect-node fetch in the decision's environment.
func (d Decisions) Fetch(ctx context.Context, id identity.Identity, reference string, params json.RawMessage) (json.RawMessage, error) {
	environment, err := decisionEnvironment(ctx)
	if err != nil {
		return nil, err
	}
	return d.gateway.Fetch(ctx, id, environment, reference, params, domain.SourceDecision)
}

// EffectDelivery reports the recovery guarantee of a Connect-node fetch in the
// decision's environment.
func (d Decisions) EffectDelivery(ctx context.Context, id identity.Identity, reference string) (effect.Delivery, error) {
	environment, err := decisionEnvironment(ctx)
	if err != nil {
		return "", err
	}
	return d.gateway.EffectDelivery(ctx, id, environment, reference)
}

// AgentTools is the gateway as an agent's connector tool sees it. A tool call
// made inside a decision runs in that decision's environment. An agent run
// outside a decision has no environment and is a sandbox run: it reaches a
// provider's sandbox binding and unbound connectors, never a staging or
// production binding.
type AgentTools struct{ gateway *Gateway }

// AgentTools returns the gateway for agent tool calls.
func (g *Gateway) AgentTools() AgentTools { return AgentTools{gateway: g} }

// Fetch serves one agent tool call.
func (a AgentTools) Fetch(ctx context.Context, id identity.Identity, reference string, params json.RawMessage) (json.RawMessage, error) {
	environment, ok := effect.Environment(ctx)
	if !ok {
		environment = string(domain.EnvSandbox)
	}
	return a.gateway.Fetch(ctx, id, environment, reference, params, domain.SourceAgent)
}

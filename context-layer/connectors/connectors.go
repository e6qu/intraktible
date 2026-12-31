// SPDX-License-Identifier: AGPL-3.0-or-later

// Package connectors is the Context Layer's connector subsystem: a projector that
// folds connector definitions + fetch history out of the event stream, the Connect
// interface with reference implementations (an arbitrary-HTTP connector and a
// deterministic mock bureau), and the read-side that invokes a defined connector.
// The invocation is an effect performed by the shell and recorded as an event, so
// the stored response — never a re-fetch — is what replay reads.
package connectors

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/e6qu/intraktible/context-layer/domain"
	"github.com/e6qu/intraktible/context-layer/events"
	"github.com/e6qu/intraktible/platform/effect"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// Collections held by this read model.
const (
	CollectionConnectors = "context_connectors"
	CollectionFetches    = "context_connector_fetches"
)

// fetchTimeout bounds one connector call that runs under no declared policy.
const fetchTimeout = 10 * time.Second

// ConnectorView is the materialized read model for one connector definition.
type ConnectorView struct {
	Org       string               `json:"org"`
	Workspace string               `json:"workspace"`
	Name      string               `json:"name"`
	Type      domain.ConnectorType `json:"type"`
	Config    json.RawMessage      `json:"config,omitempty"`
	// Revision is the log sequence of the event that last defined this connector.
	// It changes on every redefinition, so evidence gathered against one
	// revision can be told apart from the definition serving now.
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
}

// FetchView is one recorded connector invocation.
type FetchView struct {
	Org       string          `json:"org"`
	Workspace string          `json:"workspace"`
	FetchID   string          `json:"fetch_id"`
	Connector string          `json:"connector"`
	Params    json.RawMessage `json:"params,omitempty"`
	Response  json.RawMessage `json:"response"`
	Seq       uint64          `json:"seq"`
	At        time.Time       `json:"at"`
}

// Connector fetches external data for a set of params, returning a JSON document.
type Connector interface {
	Fetch(ctx context.Context, params json.RawMessage) (json.RawMessage, error)
}

// EgressPolicy governs which network targets the HTTP connector may reach. The
// HTTP connector dials an operator-configured URL (the Custom Connect feature),
// so without controls it is a server-side request forgery (SSRF) vector: a
// malicious or mistaken config could make the server fetch internal metadata
// endpoints (169.254.169.254), localhost admin ports, or RFC1918 hosts.
//
// The zero value is fail-safe: it blocks loopback, private, link-local,
// unspecified, and multicast targets. AllowPrivate is the operator's explicit
// opt-in for deployments whose connectors legitimately reach internal hosts.
type EgressPolicy struct {
	// AllowPrivate permits dialing loopback/private/link-local addresses. Default
	// false. Set via INTRAKTIBLE_CONNECTOR_ALLOW_PRIVATE at the composition root.
	// The cloud metadata service stays blocked either way — see control.
	AllowPrivate bool
}

// control is a net.Dialer Control hook: it runs after DNS resolution with the
// concrete IP about to be dialed, so it also defeats DNS-rebinding (a name that
// resolves to a public IP on validation but a private one at connect time).
func (p EgressPolicy) control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("context-layer: http connector egress: parse address %q: %w", address, err)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("context-layer: http connector egress: unresolved address %q", address)
	}
	// The cloud metadata service is never a legitimate connector target, and it
	// hands out the instance's IAM credentials to anyone who asks. AllowPrivate is
	// there so a connector can reach an internal service; it is not a reason to open
	// the one internal address whose whole content is a credential.
	if metadataIP(ip) {
		return fmt.Errorf("context-layer: http connector blocked egress to the cloud metadata service at %s", ip)
	}
	if p.AllowPrivate {
		return nil
	}
	if blockedIP(ip) {
		return fmt.Errorf("context-layer: http connector blocked egress to %s "+
			"(loopback/private/link-local); set INTRAKTIBLE_CONNECTOR_ALLOW_PRIVATE to allow", ip)
	}
	return nil
}

// metadataIPs are the link-local addresses cloud providers serve instance
// credentials from: AWS/GCP/Azure/OpenStack IMDS (and its IPv6 forms).
var metadataIPs = []net.IP{
	net.ParseIP("169.254.169.254"),
	net.ParseIP("169.254.170.2"),   // ECS task metadata
	net.ParseIP("fd00:ec2::254"),   // AWS IMDS over IPv6
	net.ParseIP("fe80::a9fe:a9fe"), // GCP/Azure IMDS over IPv6
}

func metadataIP(ip net.IP) bool {
	for _, m := range metadataIPs {
		if m.Equal(ip) {
			return true
		}
	}
	return false
}

// Client builds an http.Client that enforces this egress policy at dial time (so
// it guards every redirect hop and resists DNS rebinding). It is the reusable
// SSRF-safe client for any outbound caller (HTTP connectors, webhook delivery).
func (p EgressPolicy) Client(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, Control: p.control}
	return &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{DialContext: dialer.DialContext},
		// Refuse a redirect that changes host. net/http only strips Authorization/
		// Cookie on a cross-host redirect — a connector's custom credential header
		// (e.g. X-Api-Key) or an OAuth2 bearer would otherwise be replayed to the
		// redirect target, leaking the credential to a different host.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("context-layer: too many redirects")
			}
			if req.URL.Host != via[0].URL.Host {
				return fmt.Errorf("context-layer: refusing cross-host redirect %s → %s (credential leak guard)", via[0].URL.Host, req.URL.Host)
			}
			return nil
		},
	}
}

// extraBlockedRanges are SSRF-relevant ranges the standard net.IP predicates
// miss: carrier-grade NAT (100.64.0.0/10, common for cloud/k8s internal infra)
// and the benchmarking range (198.18.0.0/15).
var extraBlockedRanges = func() []*net.IPNet {
	var nets []*net.IPNet
	for _, cidr := range []string{"100.64.0.0/10", "198.18.0.0/15"} {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			// These are compile-time constants, so a parse failure is a typo in this
			// very list. Skipping it silently would quietly widen what the SSRF guard
			// permits — the failure mode is a connector that can suddenly reach the
			// range someone thought was blocked.
			panic("connectors: unparseable blocked range " + cidr + ": " + err.Error())
		}
		nets = append(nets, n)
	}
	return nets
}()

// blockedIP reports whether ip is in a range the default policy refuses to dial.
func blockedIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	for _, n := range extraBlockedRanges {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Projector folds connector definitions + fetches into read models.
type Projector struct{}

// Name identifies the projector.
func (Projector) Name() string { return "context_connectors" }

// Collections lists the store collections this projector owns.
func (Projector) Collections() []string { return []string{CollectionConnectors, CollectionFetches} }

// Apply maintains the connector definition + fetch-history read models.
func (Projector) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	switch e.Type {
	case events.TypeConnectorDefined:
		return applyDefined(ctx, e, s)
	case events.TypeConnectorFetched:
		return applyFetched(ctx, e, s)
	default:
		return nil
	}
}

func applyDefined(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	var p events.ConnectorDefined
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("context-layer: decode %s seq %d: %w", e.Type, e.Seq, err)
	}
	v := ConnectorView{
		Org: e.Org, Workspace: e.Workspace,
		Name: p.Name, Type: domain.ConnectorType(p.Type), Config: p.Config,
		Revision: e.Seq, UpdatedAt: e.Time,
	}
	return store.PutDoc(ctx, s, CollectionConnectors, store.Key(e.Org, e.Workspace, p.Name), v)
}

func applyFetched(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	var p events.ConnectorFetched
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return fmt.Errorf("context-layer: decode %s seq %d: %w", e.Type, e.Seq, err)
	}
	v := FetchView{
		Org: e.Org, Workspace: e.Workspace,
		FetchID: p.FetchID, Connector: p.Connector, Params: p.Params,
		Response: p.Response, Seq: e.Seq, At: p.At,
	}
	// Key by connector + zero-padded seq so a connector's fetches list in order.
	key := store.Key(e.Org, e.Workspace, fmt.Sprintf("%s/%020d", p.Connector, e.Seq))
	return store.PutDoc(ctx, s, CollectionFetches, key, v)
}

// Read returns one connector definition for id's tenant.
func Read(ctx context.Context, s store.Store, id identity.Identity, name string) (ConnectorView, bool, error) {
	return store.GetDoc[ConnectorView](ctx, s, CollectionConnectors, store.Key(id.Org, id.Workspace, name))
}

// List returns the tenant's connector definitions, optionally filtered by type.
func List(ctx context.Context, s store.Store, id identity.Identity, connType string) ([]ConnectorView, error) {
	return store.QueryDocs(ctx, s, CollectionConnectors, store.Key(id.Org, id.Workspace, ""),
		func(c ConnectorView) bool { return connType == "" || c.Type == domain.ConnectorType(connType) },
		func(a, b ConnectorView) bool { return a.Name < b.Name })
}

// redactKeys are config field names whose values are credentials and must never
// leave the server. The connector fetch path reads the real config via Read; the
// HTTP boundary serves redacted copies (see Redacted), so the UI/API never see
// secrets even though the stored projection keeps them.
var redactKeys = map[string]bool{
	"dsn": true, "password": true, "passwd": true, "pwd": true,
	"secret": true, "secret_key": true, "client_secret": true,
	"token": true, "access_token": true, "refresh_token": true,
	"api_key": true, "apikey": true, "access_key": true, "private_key": true,
	"authorization": true, "auth": true, "credential": true, "credentials": true,
	"signing_key": true, "webhook_secret": true, "passphrase": true,
}

// secretContainers are config fields whose values are ALL credentials, whatever
// the author names them. An HTTP connector's `headers` takes an arbitrary map, so a
// token travels as `X-Api-Key` or `X-Acme-Session` — names no denylist can predict.
// Guessing at field names is why `X-Api-Key: sk-live-…` was stored in cleartext and
// served to every viewer in the tenant; inside a container the key names stay
// visible (they are useful, and not secret) while every value is sealed and masked.
var secretContainers = map[string]bool{"headers": true}

// RedactConfig returns a copy of a connector config JSON with credential values
// masked. Non-object / unparseable config is returned unchanged.
func RedactConfig(config json.RawMessage) json.RawMessage {
	if len(config) == 0 {
		return config
	}
	var v any
	if err := json.Unmarshal(config, &v); err != nil {
		return config
	}
	redacted := redactValue(v)
	out, err := json.Marshal(redacted)
	if err != nil {
		return config
	}
	return out
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			switch {
			case redactKeys[strings.ToLower(k)]:
				t[k] = "[redacted]"
			case secretContainers[strings.ToLower(k)]:
				t[k] = redactContainer(val)
			default:
				t[k] = redactValue(val)
			}
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactValue(t[i])
		}
		return t
	default:
		return v
	}
}

// redactContainer masks every value in a secret container, keeping its keys.
func redactContainer(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return "[redacted]"
	}
	for k := range m {
		m[k] = "[redacted]"
	}
	return m
}

// Redacted returns a copy of the view with its config credentials masked — the
// safe shape to serve over HTTP.
func (c ConnectorView) Redacted() ConnectorView {
	c.Config = RedactConfig(c.Config)
	return c
}

// ListFetches returns a connector's recorded invocations, newest first.
func ListFetches(ctx context.Context, s store.Store, id identity.Identity, name string) ([]FetchView, error) {
	all, err := store.ListDocs[FetchView](ctx, s, CollectionFetches, store.Key(id.Org, id.Workspace, name+"/"))
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Seq > all[j].Seq })
	return all, nil
}

// Invoke looks up a connector definition, builds the connector, and fetches —
// performing the external effect. Recording the result is the caller's job. It
// uses the fail-safe default egress policy; use InvokeWith for a custom one.
func Invoke(ctx context.Context, s store.Store, id identity.Identity, name string, params json.RawMessage) (json.RawMessage, error) {
	return InvokeWith(ctx, s, id, name, params, EgressPolicy{})
}

// InvokeWith is Invoke with an explicit egress policy for the HTTP connector.
func InvokeWith(ctx context.Context, s store.Store, id identity.Identity, name string, params json.RawMessage, egress EgressPolicy) (json.RawMessage, error) {
	return InvokeWithSecrets(ctx, s, id, name, params, egress, nil)
}

// InvokeWithSecrets is Invoke with explicit egress and connector-secret
// decryption. It is used by the HTTP service and composition root when connector
// configs are stored with encrypted credential fields.

// unknownRefError marks a lookup of a name this tenant never defined. The decide
// path recognises it structurally (BadProviderRef) and maps it to a caller error
// — a flow referencing a missing definition is fixable config, not a server fault.
type unknownRefError struct{ msg string }

func (e unknownRefError) Error() string        { return e.msg }
func (e unknownRefError) BadProviderRef() bool { return true }

func InvokeWithSecrets(ctx context.Context, s store.Store, id identity.Identity, name string, params json.RawMessage, egress EgressPolicy, secrets *Keyring) (json.RawMessage, error) {
	result, err := InvokeUnder(ctx, s, id, name, params, egress, secrets, DefaultPolicy())
	return result.Response, err
}

// Policy is the operational contract one fetch runs under: how long an attempt
// may take, how many attempts there are, when repeated failure opens the
// circuit, and which header carries the idempotency key.
type Policy struct {
	// Timeout bounds one attempt.
	Timeout time.Duration
	// MaxAttempts is the total number of attempts, the first included.
	MaxAttempts int
	// BreakerThreshold is the number of consecutive failed fetches that opens
	// the circuit. Zero means the fetch runs without a circuit breaker.
	BreakerThreshold int
	// IdempotencyHeader, when set, replaces the header the definition names.
	IdempotencyHeader string
	// Scope separates this caller's circuit from other callers of the same
	// definition, so one binding's failures do not open another's circuit.
	Scope string
}

// DefaultPolicy is the policy of a fetch that no provider governs.
func DefaultPolicy() Policy {
	return Policy{Timeout: fetchTimeout, MaxAttempts: defaultRetry.maxAttempts, BreakerThreshold: defaultBreakerThreshold}
}

func (p Policy) validate() error {
	if p.Timeout <= 0 {
		return errors.New("context-layer: a fetch policy needs a positive timeout")
	}
	if p.MaxAttempts < 1 {
		return errors.New("context-layer: a fetch policy needs at least one attempt")
	}
	if p.BreakerThreshold < 0 {
		return errors.New("context-layer: a fetch policy's circuit threshold cannot be negative")
	}
	return validateIdempotencyHeader(p.IdempotencyHeader)
}

// Result is a fetch's response and the number of attempts it took.
type Result struct {
	Response json.RawMessage
	Attempts int
}

// InvokeUnder looks up a connector definition, builds the connector, and
// fetches under policy. Recording the result is the caller's job. Result
// carries the attempts made even when the fetch fails.
func InvokeUnder(ctx context.Context, s store.Store, id identity.Identity, name string, params json.RawMessage, egress EgressPolicy, secrets *Keyring, policy Policy) (Result, error) {
	if err := policy.validate(); err != nil {
		return Result{}, err
	}
	def, ok, err := Read(ctx, s, id, name)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, unknownRefError{msg: fmt.Sprintf("context-layer: unknown connector %q", name)}
	}
	def.Config, err = DecryptSecrets(def.Config, secrets, SecretLocation{
		Org: def.Org, Workspace: def.Workspace, Connector: def.Name,
	})
	if err != nil {
		return Result{}, err
	}
	c, err := build(def, egress, buildOptions{timeout: policy.Timeout, idempotencyHeader: policy.IdempotencyHeader})
	if err != nil {
		return Result{}, err
	}
	// The fetch runs as the tenant the definition belongs to, whatever the
	// caller's context carried.
	ctx = identity.With(ctx, id)
	// The retry budget and the circuit breaker make a slow or failing dependency
	// degrade loudly and fast instead of hanging every decision. Both act only on
	// transient failures.
	key := id.Org + "\x00" + id.Workspace + "\x00" + name + "\x00" + policy.Scope
	retry := retryPolicy{
		maxAttempts: policy.MaxAttempts, baseBackoff: defaultRetry.baseBackoff, maxBackoff: defaultRetry.maxBackoff,
		threshold: policy.BreakerThreshold, noBreaker: policy.BreakerThreshold == 0,
	}
	response, attempts, err := resilientFetchCounted(ctx, connectorBreakers, retry, key, func() (json.RawMessage, error) {
		attemptCtx, cancel := context.WithTimeout(ctx, policy.Timeout)
		defer cancel()
		response, err := c.Fetch(attemptCtx, params)
		if err != nil && attemptCtx.Err() != nil && ctx.Err() == nil {
			// The attempt ran out of its own time while the caller is still
			// waiting: a timeout the next attempt may not hit.
			return nil, transient(fmt.Errorf("%w after %s: %w", ErrTimeout, policy.Timeout, err))
		}
		return response, err
	})
	return Result{Response: response, Attempts: attempts}, err
}

// Definition is what a governing layer needs to know about a connector
// definition without reading its configuration.
type Definition struct {
	Name     string
	Type     domain.ConnectorType
	Revision uint64
	// SendsIdempotencyKey reports that this connector type can carry an
	// idempotency key in a request header.
	SendsIdempotencyKey bool
}

// Provider adapts the connector subsystem to a name+params→response lookup,
// suitable as a decision-engine connector source (it satisfies that engine's
// ConnectorProvider port structurally, without this package importing it). The
// fetch is performed but not recorded here — the decision records the response in
// its own event stream (in DecisionStarted's data and the Connect node's output).
type Provider struct {
	Store   store.Store
	Egress  EgressPolicy
	Secrets *Keyring
}

// FetchUnder invokes the named connector with params under policy and the
// provider's egress policy.
func (p Provider) FetchUnder(ctx context.Context, id identity.Identity, connector string, params json.RawMessage, policy Policy) (Result, error) {
	return InvokeUnder(ctx, p.Store, id, connector, params, p.Egress, p.Secrets, policy)
}

// Definition describes the named connector definition, if the tenant has one.
func (p Provider) Definition(ctx context.Context, id identity.Identity, connector string) (Definition, bool, error) {
	def, ok, err := Read(ctx, p.Store, id, connector)
	if err != nil || !ok {
		return Definition{}, ok, err
	}
	return Definition{
		Name: def.Name, Type: def.Type, Revision: def.Revision,
		SendsIdempotencyKey: def.Type == domain.ConnectorHTTP || def.Type == domain.ConnectorGraphQL || def.Type == domain.ConnectorExtension,
	}, true, nil
}

// EffectDelivery reports the recovery guarantee for a connector before it is
// called. Deterministic in-process connectors are replay-safe. Custom HTTP and
// GraphQL connectors are provider-idempotent only when their definition names an
// idempotency header; every other external/data-source call is explicitly
// at-least-once.
func (p Provider) EffectDelivery(ctx context.Context, id identity.Identity, connector string) (effect.Delivery, error) {
	def, ok, err := Read(ctx, p.Store, id, connector)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", unknownRefError{msg: fmt.Sprintf("context-layer: unknown connector %q", connector)}
	}
	switch def.Type {
	case domain.ConnectorStatic, domain.ConnectorMockBureau, domain.ConnectorSanctions:
		return effect.ReplaySafe, nil
	case domain.ConnectorHTTP:
		var cfg httpConfig
		if err := json.Unmarshal(def.Config, &cfg); err != nil {
			return "", fmt.Errorf("context-layer: http connector config: %w", err)
		}
		if cfg.IdempotencyHeader != "" {
			return effect.ProviderIdempotent, nil
		}
	case domain.ConnectorGraphQL:
		var cfg graphqlConfig
		if err := json.Unmarshal(def.Config, &cfg); err != nil {
			return "", fmt.Errorf("context-layer: graphql connector config: %w", err)
		}
		if cfg.IdempotencyHeader != "" {
			return effect.ProviderIdempotent, nil
		}
	}
	return effect.AtLeastOnce, nil
}

// ValidateConfig checks a connector's type-specific config by attempting to
// construct it (construction only — no network or database I/O), so a malformed
// definition fails loudly at define time instead of deferring the error to the
// first fetch. It must be called on the plaintext config, before secrets are
// sealed (the constructors read credential values).
func ValidateConfig(connectorType string, config json.RawMessage) error {
	_, err := build(ConnectorView{Type: domain.ConnectorType(connectorType), Config: config}, EgressPolicy{}, buildOptions{timeout: fetchTimeout})
	return err
}

// buildOptions is the part of a fetch policy a connector is constructed with.
type buildOptions struct {
	timeout           time.Duration
	idempotencyHeader string
}

// build constructs a Connector from its definition.
func build(def ConnectorView, egress EgressPolicy, opts buildOptions) (Connector, error) {
	switch def.Type {
	case domain.ConnectorHTTP:
		return newHTTP(def.Config, egress, opts)
	case domain.ConnectorSQL:
		return newSQL(def.Config, opts.timeout)
	case domain.ConnectorGraphQL:
		return newGraphQL(def.Config, egress, opts)
	case domain.ConnectorStatic:
		return newStatic(def.Config)
	case domain.ConnectorPlaid:
		return newPlaid(def.Config, egress, opts.timeout)
	case domain.ConnectorStripe:
		return newStripe(def.Config, egress, opts.timeout)
	case domain.ConnectorCreditBureau:
		return newCreditBureau(def.Config, egress, opts.timeout)
	case domain.ConnectorSanctions:
		return newSanctions(def.Config)
	case domain.ConnectorMockBureau:
		return mockBureau{}, nil
	case domain.ConnectorExtension:
		return newExtension(def.Config, egress, opts)
	default:
		return nil, fmt.Errorf("context-layer: connector %q has unsupported type %q", def.Name, def.Type)
	}
}

// --- HTTP connector ---

type httpConfig struct {
	URL               string            `json:"url"`
	Method            string            `json:"method"`
	Headers           map[string]string `json:"headers,omitempty"`
	Auth              *authConfig       `json:"auth,omitempty"`
	IdempotencyHeader string            `json:"idempotency_header,omitempty"`
}

type httpConnector struct {
	url               string
	method            string
	headers           map[string]string
	auth              *authConfig
	client            *http.Client
	idempotencyHeader string
}

func newHTTP(config json.RawMessage, egress EgressPolicy, opts buildOptions) (httpConnector, error) {
	var cfg httpConfig
	if len(config) > 0 {
		if err := json.Unmarshal(config, &cfg); err != nil {
			return httpConnector{}, fmt.Errorf("context-layer: http connector config: %w", err)
		}
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return httpConnector{}, fmt.Errorf("context-layer: http connector needs an http(s) url, got %q", cfg.URL)
	}
	method := cfg.Method
	if method == "" {
		method = http.MethodGet
	}
	if err := cfg.Auth.validate(); err != nil {
		return httpConnector{}, err
	}
	if opts.idempotencyHeader != "" {
		cfg.IdempotencyHeader = opts.idempotencyHeader
	}
	if err := validateIdempotencyHeader(cfg.IdempotencyHeader); err != nil {
		return httpConnector{}, err
	}
	// The egress policy is enforced at dial time (after DNS resolution) so it
	// guards every redirect hop and resists DNS rebinding.
	return httpConnector{
		url: cfg.URL, method: method, headers: cfg.Headers, auth: cfg.Auth,
		client: egress.Client(opts.timeout), idempotencyHeader: cfg.IdempotencyHeader,
	}, nil
}

// Fetch calls the configured endpoint (sending params as the JSON body for
// non-GET methods) and returns the JSON response, failing loudly on a non-2xx
// status or a non-JSON body.
func (h httpConnector) Fetch(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var body io.Reader
	if h.method != http.MethodGet && len(params) > 0 {
		body = bytes.NewReader(params)
	}
	// The URL is operator-configured per connector; calling it is the feature.
	req, err := http.NewRequestWithContext(ctx, h.method, h.url, body) // #nosec G107
	if err != nil {
		return nil, fmt.Errorf("context-layer: http connector request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	applyHeaders(req, h.headers)
	applyEffectIdempotency(req, h.idempotencyHeader)
	if err := h.auth.authorize(ctx, req, h.client); err != nil {
		return nil, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		// A transport error (timeout, connection refused, reset) is transient — worth
		// a retry — unless the caller's context was cancelled, which a retry can't fix.
		if ctx.Err() != nil {
			return nil, fmt.Errorf("context-layer: http connector fetch: %w", err)
		}
		return nil, transient(fmt.Errorf("context-layer: http connector fetch: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("context-layer: http connector read: %w", err)
		}
		return nil, transient(fmt.Errorf("context-layer: http connector read: %w", err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("context-layer: http connector status %d", resp.StatusCode)
		// 5xx and 429 are the server's problem and may pass on retry; other 4xx are
		// our request's problem and won't.
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return nil, transient(err)
		}
		return nil, err
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("context-layer: http connector returned non-JSON body")
	}
	return json.RawMessage(b), nil
}

// --- GraphQL connector ---

type graphqlConfig struct {
	URL               string            `json:"url"`
	Query             string            `json:"query"`
	Headers           map[string]string `json:"headers,omitempty"`
	Auth              *authConfig       `json:"auth,omitempty"`
	IdempotencyHeader string            `json:"idempotency_header,omitempty"`
}

type graphqlConnector struct {
	url               string
	query             string
	headers           map[string]string
	auth              *authConfig
	client            *http.Client
	idempotencyHeader string
}

func newGraphQL(config json.RawMessage, egress EgressPolicy, opts buildOptions) (graphqlConnector, error) {
	var cfg graphqlConfig
	if len(config) > 0 {
		if err := json.Unmarshal(config, &cfg); err != nil {
			return graphqlConnector{}, fmt.Errorf("context-layer: graphql connector config: %w", err)
		}
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return graphqlConnector{}, fmt.Errorf("context-layer: graphql connector needs an http(s) url, got %q", cfg.URL)
	}
	if cfg.Query == "" {
		return graphqlConnector{}, fmt.Errorf("context-layer: graphql connector needs a query")
	}
	if err := cfg.Auth.validate(); err != nil {
		return graphqlConnector{}, err
	}
	if opts.idempotencyHeader != "" {
		cfg.IdempotencyHeader = opts.idempotencyHeader
	}
	if err := validateIdempotencyHeader(cfg.IdempotencyHeader); err != nil {
		return graphqlConnector{}, err
	}
	return graphqlConnector{
		url: cfg.URL, query: cfg.Query, headers: cfg.Headers, auth: cfg.Auth,
		client: egress.Client(opts.timeout), idempotencyHeader: cfg.IdempotencyHeader,
	}, nil
}

// Fetch POSTs a GraphQL request ({query, variables}) — the decide input becomes the
// query variables — and returns the response, failing loudly on a non-2xx status or
// any GraphQL errors. Egress is dial-time guarded like the HTTP connector.
func (g graphqlConnector) Fetch(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	variables := params
	if len(variables) == 0 {
		variables = json.RawMessage(`{}`)
	}
	reqBody, err := json.Marshal(map[string]json.RawMessage{
		"query":     json.RawMessage(mustJSONString(g.query)),
		"variables": variables,
	})
	if err != nil {
		return nil, fmt.Errorf("context-layer: graphql connector request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.url, bytes.NewReader(reqBody)) // #nosec G107
	if err != nil {
		return nil, fmt.Errorf("context-layer: graphql connector request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	applyHeaders(req, g.headers)
	applyEffectIdempotency(req, g.idempotencyHeader)
	if err := g.auth.authorize(ctx, req, g.client); err != nil {
		return nil, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("context-layer: graphql connector fetch: %w", err)
		}
		return nil, transient(fmt.Errorf("context-layer: graphql connector fetch: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("context-layer: graphql connector read: %w", err)
		}
		return nil, transient(fmt.Errorf("context-layer: graphql connector read: %w", err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("context-layer: graphql connector status %d", resp.StatusCode)
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return nil, transient(err)
		}
		return nil, err
	}
	// A GraphQL response must be a JSON object ({data, errors?}); unmarshaling into a
	// struct also succeeds for a bare array/scalar (it just leaves Errors nil), so
	// require an object explicitly before trusting the no-errors check.
	var envelope struct {
		Data   json.RawMessage   `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(b, &envelope); err != nil {
		return nil, fmt.Errorf("context-layer: graphql connector returned non-JSON body")
	}
	if envelope.Data == nil && envelope.Errors == nil {
		return nil, fmt.Errorf("context-layer: graphql connector response is not a {data,errors} object")
	}
	if len(envelope.Errors) > 0 {
		return nil, fmt.Errorf("context-layer: graphql connector returned %d error(s)", len(envelope.Errors))
	}
	return json.RawMessage(b), nil
}

func applyEffectIdempotency(req *http.Request, header string) {
	if header == "" {
		return
	}
	if invocation, ok := effect.FromContext(req.Context()); ok {
		req.Header.Set(header, invocation.Key)
	}
}

func validateIdempotencyHeader(header string) error {
	if header == "" {
		return nil
	}
	for i := 0; i < len(header); i++ {
		c := header[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			continue
		}
		return fmt.Errorf("context-layer: invalid idempotency_header %q", header)
	}
	return nil
}

// mustJSONString JSON-encodes s as a quoted string (for embedding the query).
func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// --- Static connector ---

type staticConfig struct {
	Data json.RawMessage `json:"data"`
}

type staticConnector struct {
	data json.RawMessage
}

// newStatic returns a connector that serves fixed JSON verbatim — useful for
// constants, feature flags, or stubbing an integration during development. No I/O.
func newStatic(config json.RawMessage) (staticConnector, error) {
	var cfg staticConfig
	if len(config) > 0 {
		if err := json.Unmarshal(config, &cfg); err != nil {
			return staticConnector{}, fmt.Errorf("context-layer: static connector config: %w", err)
		}
	}
	if len(cfg.Data) == 0 {
		return staticConnector{}, fmt.Errorf("context-layer: static connector needs a data value")
	}
	return staticConnector{data: cfg.Data}, nil
}

func (s staticConnector) Fetch(_ context.Context, _ json.RawMessage) (json.RawMessage, error) {
	return s.data, nil
}

// --- SQL connector ---

// mockBureau is a deterministic reference connector: it derives a stable risk
// score (and a sanctioned flag) from the params' "subject" (or the whole params
// blob), so flows can be built and tested without any external dependency.
type mockBureau struct{}

func (mockBureau) Fetch(_ context.Context, params json.RawMessage) (json.RawMessage, error) {
	subject := string(params)
	var p struct {
		Subject string `json:"subject"`
	}
	// Params may legitimately be a bare JSON scalar rather than a {"subject":…}
	// object, so a decode that does not fit the struct is an accepted shape, not an
	// error — the raw text is the subject in that case. Only malformed JSON is a
	// failure, and it is reported rather than quietly hashed into a risk score.
	if err := json.Unmarshal(params, &p); err == nil && p.Subject != "" {
		subject = p.Subject
	} else if !json.Valid(params) {
		return nil, fmt.Errorf("connectors: mock_bureau params are not valid JSON")
	}
	sum := sha256.Sum256([]byte(subject))
	score := int(binary.BigEndian.Uint32(sum[:4]) % 101) // 0..100, deterministic
	out := map[string]any{
		"subject":    subject,
		"risk_score": score,
		"sanctioned": score >= 90,
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("context-layer: mock bureau marshal: %w", err)
	}
	return b, nil
}

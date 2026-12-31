// SPDX-License-Identifier: AGPL-3.0-or-later

package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/e6qu/intraktible/platform/identity"
)

// An extension is a connector implemented outside the platform: an HTTP
// endpoint the adopting organization runs, which the platform calls with the
// tenant and the fetch params and which answers in the contract published
// here. No third-party code runs inside the API or decision process. The
// endpoint owns its own authentication: a definition may name static headers
// to send, sealed at rest like any connector credential, and the platform
// interprets none of them.
//
// The contract is the request and response shapes, the error taxonomy, and
// the fixtures in ExtensionConformance. ExtensionContractDocument publishes
// all of it in machine-readable form, so the prose in the docs and what the
// connector enforces cannot drift apart.

// ExtensionContractVersion is the version of the contract this build speaks.
// It is sent in every request body and in the ExtensionContractHeader.
const ExtensionContractVersion = 1

// ExtensionContractHeader carries the contract version on every request.
const ExtensionContractHeader = "Intraktible-Extension-Contract"

// extensionBodyLimit bounds how much of a response the platform reads.
const extensionBodyLimit = 4 << 20

// ExtensionErrorCode is one entry of the error taxonomy: what an extension
// says went wrong.
type ExtensionErrorCode string

// The error taxonomy.
const (
	ExtensionInvalidRequest     ExtensionErrorCode = "invalid_request"
	ExtensionUnsupportedVersion ExtensionErrorCode = "unsupported_version"
	ExtensionUnauthorized       ExtensionErrorCode = "unauthorized"
	ExtensionNotFound           ExtensionErrorCode = "not_found"
	ExtensionRateLimited        ExtensionErrorCode = "rate_limited"
	ExtensionInternal           ExtensionErrorCode = "internal"
	ExtensionUnavailable        ExtensionErrorCode = "unavailable"
)

// ExtensionErrorRule is how one error code is spoken and what the platform
// does with it.
type ExtensionErrorRule struct {
	Code ExtensionErrorCode `json:"code"`
	// Status is the HTTP status the code is sent with. A code sent with any
	// other status breaks the contract.
	Status int `json:"http_status"`
	// Retried says whether the platform tries again, within the retry bound of
	// the policy the fetch runs under, and counts the failure toward the
	// circuit breaker. A code that is not retried fails the fetch at once.
	Retried bool   `json:"retried"`
	Meaning string `json:"meaning"`
}

// ExtensionErrorTaxonomy is the complete error taxonomy, in the order it is
// published.
func ExtensionErrorTaxonomy() []ExtensionErrorRule {
	return []ExtensionErrorRule{
		{ExtensionInvalidRequest, http.StatusBadRequest, false, "The request body is not the contract's request, or the params are not ones this extension accepts."},
		{ExtensionUnsupportedVersion, http.StatusBadRequest, false, "The extension does not speak the contract version the request names."},
		{ExtensionUnauthorized, http.StatusUnauthorized, false, "The extension refused the caller: a missing or wrong credential header."},
		{ExtensionNotFound, http.StatusNotFound, false, "The extension has no record for the subject the params name."},
		{ExtensionRateLimited, http.StatusTooManyRequests, true, "The extension is shedding load; the same request may succeed shortly."},
		{ExtensionInternal, http.StatusInternalServerError, true, "The extension failed while handling the request."},
		{ExtensionUnavailable, http.StatusServiceUnavailable, true, "The extension, or something it depends on, cannot serve right now."},
	}
}

func extensionRule(code ExtensionErrorCode) (ExtensionErrorRule, bool) {
	for _, rule := range ExtensionErrorTaxonomy() {
		if rule.Code == code {
			return rule, true
		}
	}
	return ExtensionErrorRule{}, false
}

// ExtensionError is an error an extension reported in the contract's terms.
type ExtensionError struct {
	Code    ExtensionErrorCode
	Message string
}

func (e ExtensionError) Error() string {
	return fmt.Sprintf("context-layer: extension reported %s: %s", e.Code, e.Message)
}

// ExtensionContractViolation is an answer that is not the contract's: the
// endpoint is reachable but does not speak the protocol.
type ExtensionContractViolation struct {
	Status int
	Reason string
}

func (e ExtensionContractViolation) Error() string {
	return fmt.Sprintf("context-layer: extension broke the contract (status %d): %s", e.Status, e.Reason)
}

// extensionConfig is the config of an extension definition.
type extensionConfig struct {
	URL string `json:"url"`
	// TimeoutSeconds caps one attempt for this definition. The policy a fetch
	// runs under has its own per-attempt timeout; the shorter of the two
	// applies. Zero leaves the policy's.
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
}

type extensionConnector struct {
	url               string
	headers           map[string]string
	idempotencyHeader string
	client            *http.Client
}

func newExtension(config json.RawMessage, egress EgressPolicy, opts buildOptions) (extensionConnector, error) {
	var cfg extensionConfig
	if err := json.Unmarshal(config, &cfg); err != nil {
		return extensionConnector{}, fmt.Errorf("context-layer: extension connector config: %w", err)
	}
	if cfg.URL == "" {
		return extensionConnector{}, fmt.Errorf("context-layer: extension connector needs a url")
	}
	if cfg.TimeoutSeconds < 0 {
		return extensionConnector{}, fmt.Errorf("context-layer: extension connector timeout_seconds must not be negative")
	}
	for name := range cfg.Headers {
		if http.CanonicalHeaderKey(name) == ExtensionContractHeader {
			return extensionConnector{}, fmt.Errorf("context-layer: extension connector header %s is set by the platform", ExtensionContractHeader)
		}
	}
	timeout := opts.timeout
	if own := time.Duration(cfg.TimeoutSeconds) * time.Second; own > 0 && own < timeout {
		timeout = own
	}
	return extensionConnector{
		url:               cfg.URL,
		headers:           cfg.Headers,
		idempotencyHeader: opts.idempotencyHeader,
		client:            egress.Client(timeout),
	}, nil
}

// ExtensionRequest is the body of every request the platform sends.
type ExtensionRequest struct {
	ContractVersion int             `json:"contract_version"`
	Org             string          `json:"org"`
	Workspace       string          `json:"workspace"`
	Params          json.RawMessage `json:"params"`
}

// extensionSuccess is the body of a 200 answer.
type extensionSuccess struct {
	Data json.RawMessage `json:"data"`
}

// extensionFailure is the body of every other answer.
type extensionFailure struct {
	Error *struct {
		Code    ExtensionErrorCode `json:"code"`
		Message string             `json:"message"`
	} `json:"error"`
}

func (e extensionConnector) Fetch(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	id, ok := identity.From(ctx)
	if !ok {
		return nil, errors.New("context-layer: extension fetch has no tenant identity")
	}
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	body, err := json.Marshal(ExtensionRequest{
		ContractVersion: ExtensionContractVersion,
		Org:             id.Org,
		Workspace:       id.Workspace,
		Params:          params,
	})
	if err != nil {
		return nil, fmt.Errorf("context-layer: extension request: %w", err)
	}
	status, answer, err := e.post(ctx, body)
	if err != nil {
		return nil, err
	}
	return readExtensionAnswer(status, answer)
}

// post sends one request body and returns the status and the bounded body of
// the answer. A transport failure is retryable: the endpoint was not reached.
func (e extensionConnector) post(ctx context.Context, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, fmt.Errorf("context-layer: extension request: %w", err)
	}
	for k, v := range e.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(ExtensionContractHeader, fmt.Sprint(ExtensionContractVersion))
	applyEffectIdempotency(req, e.idempotencyHeader)

	resp, err := e.client.Do(req)
	if err != nil {
		return 0, nil, transient(fmt.Errorf("context-layer: extension fetch: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, extensionBodyLimit+1))
	if err != nil {
		return 0, nil, transient(fmt.Errorf("context-layer: extension response: %w", err))
	}
	if len(answer) > extensionBodyLimit {
		return 0, nil, ExtensionContractViolation{Status: resp.StatusCode, Reason: fmt.Sprintf("the response is larger than %d bytes", extensionBodyLimit)}
	}
	return resp.StatusCode, answer, nil
}

// readExtensionAnswer turns an answer into the data it carries or the error it
// reports, and refuses anything that is neither.
func readExtensionAnswer(status int, answer []byte) (json.RawMessage, error) {
	if status == http.StatusOK {
		var success extensionSuccess
		if err := strictJSON(answer, &success); err != nil {
			return nil, ExtensionContractViolation{Status: status, Reason: fmt.Sprintf(`a 200 answer must be {"data": …} and nothing else: %v`, err)}
		}
		if len(success.Data) == 0 || bytes.Equal(bytes.TrimSpace(success.Data), []byte("null")) {
			return nil, ExtensionContractViolation{Status: status, Reason: `a 200 answer must carry "data"`}
		}
		return success.Data, nil
	}

	violation := func(reason string) error {
		err := ExtensionContractViolation{Status: status, Reason: reason}
		// A 5xx or a 429 that is not in the contract's terms usually comes from
		// something in front of the extension (a proxy, a load balancer). It is
		// still a failure, and one a later attempt may not meet.
		if status >= 500 || status == http.StatusTooManyRequests {
			return transient(err)
		}
		return err
	}
	var failure extensionFailure
	if err := strictJSON(answer, &failure); err != nil {
		return nil, violation(fmt.Sprintf(`an answer other than 200 must be {"error": {"code", "message"}}: %v`, err))
	}
	if failure.Error == nil {
		return nil, violation(`an answer other than 200 must carry "error"`)
	}
	rule, known := extensionRule(failure.Error.Code)
	if !known {
		return nil, violation(fmt.Sprintf("error code %q is not in the taxonomy", failure.Error.Code))
	}
	if rule.Status != status {
		return nil, violation(fmt.Sprintf("error code %s is sent with status %d, not %d", rule.Code, rule.Status, status))
	}
	if failure.Error.Message == "" {
		return nil, violation(fmt.Sprintf("error code %s needs a message", rule.Code))
	}
	reported := ExtensionError{Code: rule.Code, Message: failure.Error.Message}
	if rule.Retried {
		return nil, transient(reported)
	}
	return nil, reported
}

// strictJSON decodes exactly one JSON value with no unknown fields.
func strictJSON(raw []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}

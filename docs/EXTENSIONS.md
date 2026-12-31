# Extension contract

An **extension** is a connector you implement outside intraktible: an HTTP endpoint you run, which
the platform calls with a tenant and the fetch params, and which answers with data or with one
error of a fixed taxonomy. No third-party code runs inside the API or decision process.

This is contract version **1**. The connector enforces everything on this page, and
`intraktible extension contract` prints the same contract as JSON (request, success, and failure
schemas, the error taxonomy, and the fixture-file schema). A test keeps this page and that output
in step.

## Request

The platform sends `POST <url>` with these headers:

| Header | Value |
| --- | --- |
| `Content-Type` | `application/json` |
| `Accept` | `application/json` |
| `Intraktible-Extension-Contract` | `1` |
| headers from the definition's `headers` | as configured; sealed at rest like any connector credential |
| the provider's `idempotency_header`, if it declares one | the key of the recorded effect the fetch belongs to, stable across retries |

and this body:

```json
{
  "contract_version": 1,
  "org": "acme",
  "workspace": "lending",
  "params": { "subject": "applicant/1" }
}
```

`org` and `workspace` are the tenant the connector definition belongs to. `params` is whatever the
caller passed: a Connect node's params, an agent tool's arguments, a manual fetch, or a provider's
conformance fixture. The platform does not follow a redirect to another host.

## Success

Status `200` and exactly this shape:

```json
{ "data": { "score": 712 } }
```

`data` is any JSON value except `null`. No other member is allowed. When a provider governs the
definition, `data` is then validated against the provider's declared schema, like the response of
any other connector.

## Failure

Any other answer must be one of these codes, sent with its status, in exactly this shape:

```json
{ "error": { "code": "not_found", "message": "no record for applicant/404" } }
```

| Code | Status | Retried | Meaning |
| --- | --- | --- | --- |
| `invalid_request` | Bad Request (400) | no | The request body is not the contract's request, or the params are not ones this extension accepts. |
| `unsupported_version` | Bad Request (400) | no | The extension does not speak the contract version the request names. |
| `unauthorized` | Unauthorized (401) | no | The extension refused the caller: a missing or wrong credential header. |
| `not_found` | Not Found (404) | no | The extension has no record for the subject the params name. |
| `rate_limited` | Too Many Requests (429) | yes | The extension is shedding load; the same request may succeed shortly. |
| `internal` | Internal Server Error (500) | yes | The extension failed while handling the request. |
| `unavailable` | Service Unavailable (503) | yes | The extension, or something it depends on, cannot serve right now. |

A retried code is tried again within the retry bound of the policy the fetch runs under (the
governing provider's `max_retries`, or the platform default for an unbound connector in the
sandbox) and counts toward the circuit breaker. A code that is not retried fails the fetch at
once. A message is required.

**Anything else is a contract violation and fails the fetch:** a `200` without `data` or with
extra members, a body that is not JSON, a code outside the table, a code sent with another status,
a bare string in `error`. A violation with a `5xx` or `429` status is retried, because it usually
comes from a proxy in front of the extension; any other violation is not.

## Timeouts

One attempt is bounded by the policy the fetch runs under. A definition may shorten that with
`timeout_seconds` in its config; the shorter of the two applies. A response larger than 4 MiB is
refused.

## Conformance

Run the conformance fixtures against your endpoint before you define it:

```sh
intraktible extension conformance \
  --url https://extension.internal:8443/fetch \
  --fixtures fixtures.json \
  --header 'X-Extension-Key: …'
```

It exits non-zero when any check fails and prints each check with what was wrong. The run has two
parts.

**The platform's fixtures** hold for any extension:

| Check | Sends | Expects |
| --- | --- | --- |
| refuses a body that is not JSON | a body that is not JSON | status 400 with `invalid_request` |
| refuses a contract version it does not speak | a well-formed request whose `contract_version` is `0` | status 400 with `unsupported_version` |

**Your fixtures** are the cases only you can know. Each names params and the answer your extension
must give: data that satisfies a JSON Schema, or one error code. At least one fixture must expect
data.

```json
{
  "fixtures": [
    {
      "name": "a known applicant",
      "params": { "subject": "applicant/1" },
      "expect": { "data_schema": { "type": "object", "required": ["score"] } }
    },
    {
      "name": "an unknown applicant",
      "params": { "subject": "applicant/404" },
      "expect": { "error": "not_found" }
    }
  ]
}
```

Your fixtures are sent through the same connector a decision uses, one attempt each with no retry,
so an endpoint that passes here answers the platform the same way. The run sends real requests:
point it at a test instance if your extension has side effects. `--allow-private` permits a
loopback or private address, which the platform otherwise refuses to dial.

Passing conformance is the author's preflight. Governance is separate: define the connector, bind
it in a provider version, and run the provider's own conformance test per environment before it
can be approved and deployed ([context-layer guide](../context-layer/README.md)).

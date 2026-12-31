// SPDX-License-Identifier: AGPL-3.0-or-later

// The transport every call shares: the recording fetcher, the headers a request
// authenticates with, and the errors a refusal becomes.

import { accessRefusal } from '../access';
import { waitForApplied } from '../poll';
import { record } from '../recorder';

// recordingFetch is the default fetcher for every function in this module: it
// forwards to the global fetch (resolved at call time, so the wasm demo's
// bridged fetch is included) and records the call for the page's "Export for
// AI" document. Tests that inject their own fetcher bypass it, by design.
export const recordingFetch: typeof fetch = async (input, init) => {
  const res = await fetch(input, init);
  const raw = input instanceof Request ? input.url : String(input);
  const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
  // The base is irrelevant — only the pathname is recorded (no host, no query).
  record({ method, path: new URL(raw, 'http://api').pathname, status: res.status });
  // Commands acknowledge their durable event before the projection consumer
  // necessarily exposes it. Most UI actions immediately reload the affected view;
  // when a successful command carries an event sequence, establish that shared
  // read-after-write boundary here so every page observes its own write. Clone the
  // response so the individual API function can still parse the original body.
  if (
    res.ok &&
    method !== 'GET' &&
    method !== 'HEAD' &&
    res.headers.get('content-type')?.includes('application/json')
  ) {
    const body = (await res.clone().json()) as unknown;
    if (
      body !== null &&
      typeof body === 'object' &&
      'seq' in body &&
      typeof (body as { seq?: unknown }).seq === 'number'
    ) {
      await waitForApplied((body as { seq: number }).seq);
    }
  }
  return res;
};

// assertNever flags a missing case in an exhaustive switch at compile time: passing
// a value whose type isn't `never` (i.e. a case the switch failed to narrow away) is
// a type error. At runtime it throws, so an unexpected wire value still fails loudly.
export function assertNever(x: never, context = 'value'): never {
  throw new Error(`unexpected ${context}: ${JSON.stringify(x)}`);
}

// EventAck is what a command that only records an event answers with.
export interface EventAck {
  event_id: string;
  seq: number;
}

// authHeaders adds the API-key header only when a key is given; with an empty key
// the request authenticates via the session cookie (sent automatically same-origin).
export function authHeaders(key: string): Record<string, string> {
  // X-Requested-With satisfies the backend's CSRF check for cookie-authenticated
  // requests — a cross-site form/navigation can't set a custom header. Harmless on
  // API-key requests (which the check exempts) and on the demo's fetch bridge.
  const h: Record<string, string> = { 'X-Requested-With': 'intraktible' };
  if (key) h['X-Api-Key'] = key;
  return h;
}

export function jsonHeaders(key: string): Record<string, string> {
  return { ...authHeaders(key), 'Content-Type': 'application/json' };
}

export function idempotentJSONHeaders(key: string, idempotencyKey: string): Record<string, string> {
  return { ...jsonHeaders(key), 'Idempotency-Key': idempotencyKey };
}

// ApiError carries the HTTP status alongside the backend's message so a caller can
// branch on it (e.g. show a "not found" copy only for a real 404, not any failure).
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    // The backend's machine-readable reason, when it gives one: a tenancy
    // refusal on a 403 (workspace_suspended, membership_revoked, …) or
    // quota_exhausted on a 429.
    readonly code?: string
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

// isRoleForbidden reports a 403 that is about the viewer's role. A 403 that
// carries a code is the tenancy control plane refusing the workspace or the
// membership: that is not "this section is for administrators", and a page
// must not render it as one.
export function isRoleForbidden(e: unknown): boolean {
  return e instanceof ApiError && e.status === 403 && !e.code;
}

// whenPermitted resolves an admin-gated read to `absent` when the caller is not
// allowed to make it, and lets every other failure through.
//
// A 403 is a fact about the viewer's role, not a failure: a page that composes
// several sections of differing sensitivity should render the ones this viewer may
// see rather than collapsing entirely. Nothing else qualifies. Catching everything
// — which these call sites used to do with `.catch(() => [])` — renders a 500, a
// dropped connection, or a bad gateway as an empty section, telling an operator
// "there is nothing here" when the truth is "we could not find out". On a
// compliance surface (pending adverse actions, legal holds, consent records) those
// two readings are not close to equivalent.
export async function whenPermitted<T>(read: Promise<T>, absent: T): Promise<T> {
  try {
    return await read;
  } catch (e) {
    if (isRoleForbidden(e)) return absent;
    throw e;
  }
}

// errorOrStatus throws the backend's error message (or a status fallback).
export async function errorOrStatus(res: Response, label: string): Promise<never> {
  const err = await apiError(res, label);
  if (err.status === 403 && err.code) {
    accessRefusal.set({ code: err.code, message: err.message });
  }
  throw err;
}

// apiError reads a failed response into the error a caller is thrown.
export async function apiError(res: Response, label: string): Promise<ApiError> {
  const body = (await res.json().catch(() => ({}))) as { error?: string; code?: string };
  return new ApiError(body.error ?? `${label}: ${res.status}`, res.status, body.code);
}

export async function modelingJSON<T>(
  key: string,
  path: string,
  method: 'GET' | 'POST',
  body: unknown,
  fetcher: typeof fetch
): Promise<T> {
  const res = await fetcher(path, {
    method,
    headers: body === undefined ? authHeaders(key) : jsonHeaders(key),
    ...(body === undefined ? {} : { body: JSON.stringify(body) })
  });
  if (!res.ok) return errorOrStatus(res, `${method} ${path}`);
  return (await res.json()) as T;
}

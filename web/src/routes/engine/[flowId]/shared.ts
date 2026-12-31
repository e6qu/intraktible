// SPDX-License-Identifier: AGPL-3.0-or-later

// What the flow page and its panels share: small helpers and the shape of a
// node while it is being edited.

import type { NodeType } from '#lib/api';
import type { XY } from '#lib/layout';

// ENVIRONMENTS are the environments a flow is deployed to, in promotion order.
export const ENVIRONMENTS = ['sandbox', 'staging', 'production'];

// msg is the text of whatever was thrown.
export function msg(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

// pct renders a fraction as a whole percentage.
export function pct(n: number): string {
  return `${Math.round(n * 100)}%`;
}

// SchemaProp is what a flow's input schema says about one field.
export type SchemaProp = { type?: string; example?: unknown; default?: unknown; enum?: unknown[] };

// sampleValue prefers a representative value from the schema (example, default,
// enum) so a sample input exercises a real branch instead of zeros: a test run
// that routes and returns a disposition is far more instructive than one that
// fails "no branch matched".
export function sampleValue(p?: SchemaProp): unknown {
  if (p?.example !== undefined) return p.example;
  if (p?.default !== undefined) return p.default;
  if (Array.isArray(p?.enum) && p.enum.length) return p.enum[0];
  switch (p?.type) {
    case 'number':
    case 'integer':
      return 1;
    case 'boolean':
      return false;
    case 'array':
      return [];
    case 'object':
      return {};
    default:
      return '';
  }
}

// EditNode is one node of the graph being edited. Its configuration is kept as
// the JSON text the author sees, so an unfinished edit is never lost to a parse.
export interface EditNode {
  id: string;
  type: NodeType;
  name: string;
  config: string;
  pos?: XY; // saved canvas position; absent → auto-laid-out until placed/dragged
  lane?: string; // swimlane (free-form); absent → "Main"
}

// Node types with a structured panel; the raw-JSON textarea stays available for
// every type as the advanced view.
export const STRUCTURED = [
  'split',
  'connect',
  'ai',
  'predict',
  'subflow',
  'manual_review',
  'output',
  'assignment',
  'code',
  'rule',
  'scorecard',
  'decision_table',
  '2d_matrix',
  'reason'
];

// SPDX-License-Identifier: AGPL-3.0-or-later
import type { Model, ModelArtifact } from '#lib/api';

/** The artifact format whose bytes are a model spec the platform serves itself. */
export const MODEL_SPEC_FORMAT = 'intraktible-model-spec';

/**
 * Where a model's current version came from: a governed training job, a signed
 * artifact the platform read the spec out of, or the caller's own hands.
 */
export type ModelOrigin = 'trained' | 'artifact' | 'authored';

export function modelOrigin(m: Pick<Model, 'lineage' | 'source'>): ModelOrigin {
  if (m.lineage) return 'trained';
  if (m.source) return 'artifact';
  return 'authored';
}

/**
 * A version with no lineage serves the sandbox only: it cannot be requested for
 * approval, and a request left open from before that rule cannot be approved.
 */
export function sandboxOnly(m: Pick<Model, 'lineage' | 'source'>): boolean {
  return modelOrigin(m) === 'authored';
}

/** The artifact a validation of this version must name, when it has one. */
export function validationArtifact(m: Pick<Model, 'lineage' | 'source'>): string {
  return m.lineage?.artifact_id ?? m.source?.artifact_id ?? '';
}

/**
 * Whether the artifact can still define a model: an external artifact holding a
 * model spec, not archived, that has not defined one already.
 */
export function canDefineModel(
  a: Pick<ModelArtifact, 'origin' | 'format' | 'stage' | 'defined_model'>
): boolean {
  return (
    a.origin === 'external' &&
    a.format === MODEL_SPEC_FORMAT &&
    a.stage !== 'archived' &&
    !a.defined_model
  );
}

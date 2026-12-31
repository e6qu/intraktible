// SPDX-License-Identifier: AGPL-3.0-or-later
// A refusal by the tenancy control plane: the credential is valid, and the
// organization, the workspace, or the caller's membership does not admit it.
// The backend marks these with a code on a 403, which a role refusal never
// carries. Any API call can meet one, when an administrator suspends the
// workspace or the membership while the page is open, so the latest is shared
// app-wide and the layout says what happened in place of the page.

import { writable } from 'svelte/store';

export interface AccessRefusal {
  // organization_suspended, workspace_deleted, membership_revoked, …
  code: string;
  message: string;
}

export const accessRefusal = writable<AccessRefusal | null>(null);

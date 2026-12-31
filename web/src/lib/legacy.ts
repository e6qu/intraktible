// SPDX-License-Identifier: AGPL-3.0-or-later
//
// What a workspace still runs on a retired path, arranged for the page that
// shows it to its owners. The backend decides what is listed and writes what
// keeps working, what will be refused, and the step that replaces it; this only
// groups the entries and says where each one leads.

import type { LegacyDependency } from '#lib/api';

export type LegacyKind = LegacyDependency['kind'];

export interface LegacyGroup {
  kind: LegacyKind;
  title: string;
  replacedBy: string;
  items: LegacyDependency[];
}

const GROUPS: { kind: LegacyKind; title: string; replacedBy: string }[] = [
  {
    kind: 'deployment_split',
    title: 'Deployment splits',
    replacedBy: 'Governed experiments replaced a percentage split on a deployment.'
  },
  {
    kind: 'registry_agent',
    title: 'AI nodes running a registry draft',
    replacedBy: 'Governed agent releases replaced registry drafts outside the sandbox.'
  },
  {
    kind: 'model_without_lineage',
    title: 'Models without lineage',
    replacedBy: 'Governed training jobs and signed artifacts replaced models defined by hand.'
  }
];

// legacyGroups arranges the entries by the path they depend on, in a fixed
// order, leaving out a path nothing depends on.
export function legacyGroups(items: LegacyDependency[]): LegacyGroup[] {
  return GROUPS.map((group) => ({
    ...group,
    items: items.filter((item) => item.kind === group.kind)
  })).filter((group) => group.items.length > 0);
}

// legacySubject names the thing an entry is about and the page it lives on.
export function legacySubject(item: LegacyDependency): { label: string; href: string } {
  if (item.kind === 'model_without_lineage') {
    return {
      label: `${item.model} v${item.model_version}`,
      href: `/models?governance=${encodeURIComponent(item.model ?? '')}`
    };
  }
  return {
    label: `${item.flow_name} v${item.version}`,
    href: `/engine/${encodeURIComponent(item.flow_id ?? '')}`
  };
}

// legacyWhere says where the entry is serving, in a few words.
export function legacyWhere(item: LegacyDependency): string {
  switch (item.kind) {
    case 'deployment_split':
      return `${item.environment} · ${item.challenger_pct}% to v${item.challenger_version}`;
    case 'registry_agent': {
      const how =
        item.serving === 'experiment_arm'
          ? 'experiment arm'
          : item.serving === 'live'
            ? 'live'
            : (item.serving ?? '');
      return `${item.environment} · ${how} · node ${item.node_id} runs ${item.agent}`;
    }
    case 'model_without_lineage':
      return item.pending ? 'approval requested' : 'approved';
  }
}

// legacyNext is the page where the entry's step starts.
export function legacyNext(item: LegacyDependency): { label: string; href: string } {
  switch (item.kind) {
    case 'deployment_split':
      return { label: 'Open experiments', href: '/experiments' };
    case 'registry_agent':
      return {
        label: `Release ${item.agent}`,
        href: `/agents/${encodeURIComponent(item.agent ?? '')}`
      };
    case 'model_without_lineage':
      return { label: 'Open modeling', href: '/modeling' };
  }
}

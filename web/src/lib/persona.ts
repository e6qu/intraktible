// SPDX-License-Identifier: AGPL-3.0-or-later
// Persona: who is looking. A persona is a CONFIG-DRIVEN composition over the one
// public API — not a fork and not just a skin. Each persona declares its own
// navigation (an ordered subset of the shared catalog, optionally relabelled), a
// default home, and the primary actions to surface, so the same platform data is
// re-prioritised and re-routed for the viewer. It is persisted in localStorage and
// applied as <html data-persona="…"> so app.css can also swap accent/type/density.
// Persona is orthogonal to light/dark theme — every persona works in both.

import { writable } from 'svelte/store';
import type { CaseStatus, DecisionStatus, Environment, Variant } from './api';

export type Persona =
  | 'builder'
  | 'developer'
  | 'operator'
  | 'manager'
  | 'product'
  | 'modeler'
  | 'validator'
  | 'showcase'
  | 'evaluator';

// NavId names an entry in the shared navigation catalog below.
export type NavId =
  | 'engine'
  | 'components'
  | 'policies'
  | 'preapprovals'
  | 'experiments'
  | 'population'
  | 'decisions'
  | 'data'
  | 'cases'
  | 'agents'
  | 'models'
  | 'observability'
  | 'fairlending'
  | 'compliance'
  | 'legacy'
  | 'keys'
  | 'tenancy'
  | 'providers'
  | 'deliveries'
  | 'packs'
  | 'audit';

// NavGroupId names a job. The header shows a persona's destinations under the
// job each belongs to, so the bar holds a handful of entries however many
// pages a persona works across.
export type NavGroupId = 'build' | 'operate' | 'models' | 'measure' | 'govern' | 'admin';

// within lists other pages that are part of the same destination: the entry
// reads as current on any of them.
export type NavItem = {
  id: NavId;
  href: string;
  label: string;
  icon: string;
  group: NavGroupId;
  within?: string[];
};

export type NavGroup = { id: NavGroupId; label: string; icon: string; items: NavItem[] };

const GROUPS = new Map<NavGroupId, { label: string; icon: string }>([
  ['build', { label: 'Build', icon: 'engine' }],
  ['operate', { label: 'Operate', icon: 'cases' }],
  ['models', { label: 'Models', icon: 'scorecard' }],
  ['measure', { label: 'Measure', icon: 'gauge' }],
  ['govern', { label: 'Govern', icon: 'shield' }],
  ['admin', { label: 'Admin', icon: 'connect' }]
]);

// MODEL_SECTIONS are the pages behind the single Models entry: the registry,
// governed training, and the model-risk inventory.
export const MODEL_SECTIONS: { href: string; label: string; icon: string }[] = [
  { href: '/models', label: 'Registry', icon: 'scorecard' },
  { href: '/modeling', label: 'Modeling', icon: 'database' },
  { href: '/mrm', label: 'Model risk', icon: 'shield' }
];

function entry(
  id: NavId,
  group: NavGroupId,
  label: string,
  icon: string,
  within?: string[]
): [NavId, NavItem] {
  return [id, { id, href: `/${id}`, label, icon, group, ...(within ? { within } : {}) }];
}

// NAV is the full navigation catalog; each persona picks an ordered subset (and may
// relabel an item via PersonaConfig.terms). One source of truth for hrefs/icons. A
// Map (not a plain object) so variable-key lookups don't trip the object-injection lint.
export const NAV = new Map<NavId, NavItem>([
  entry('engine', 'build', 'Flows', 'engine'),
  entry('components', 'build', 'Components', 'subflow'),
  entry('policies', 'build', 'Policies', 'rule'),
  entry('data', 'build', 'Data', 'database'),
  entry('providers', 'build', 'Providers', 'connect'),
  entry('agents', 'build', 'Agents', 'agents'),
  entry('packs', 'build', 'Solution packs', 'subflow'),
  entry('decisions', 'operate', 'Decisions', 'diagram'),
  entry('cases', 'operate', 'Cases', 'cases'),
  entry('preapprovals', 'operate', 'Pre-approvals', 'check'),
  entry('population', 'operate', 'Population jobs', 'gauge'),
  entry('deliveries', 'operate', 'Deliveries', 'bell'),
  entry(
    'models',
    'models',
    'Models',
    'scorecard',
    MODEL_SECTIONS.map((section) => section.href)
  ),
  entry('experiments', 'measure', 'Experiments', 'diagram'),
  entry('observability', 'measure', 'Observability', 'gauge'),
  entry('compliance', 'govern', 'Compliance', 'shield'),
  entry('fairlending', 'govern', 'Fair lending', 'gauge'),
  entry('legacy', 'govern', 'Retired paths', 'rule'),
  entry('audit', 'govern', 'Audit', 'shield'),
  entry('keys', 'admin', 'API keys', 'connect'),
  entry('tenancy', 'admin', 'Tenancy', 'database')
]);

export type Action = { label: string; href: string; icon: string };

// Which home composition a persona lands on. The three original archetypes keep
// their bespoke decks; the role personas use the config-driven PersonaHome.
export type HomeKind = 'builder' | 'operator' | 'showcase' | 'evaluator' | 'persona';

// PersonaLens is a persona's DEFAULT FOCUS on a shared list surface — the slice of
// the same data most relevant to that role, applied as the initial filter when the
// persona lands on the page (the user can still clear/change it). This is data
// re-prioritisation, not a skin or a fork: the page, its data, and its capabilities
// are identical across personas; only the initial lens differs. Surfaces a persona
// has no lens for show the full, unfiltered list.
// CaseSort orders the case queue: 'urgency' surfaces the soonest-due / overdue cases
// first (an operator works the queue top-down), 'recent' is the default store order.
export type CaseSort = 'urgency' | 'recent';

// DecisionColumn names a column of the decisions table. A persona's lens may pick an
// ordered subset (and order) so the same rows lead with what that role debugs by —
// a developer leads with status/duration, product with the experiment variant.
export type DecisionColumn =
  'status' | 'disposition' | 'flow' | 'env' | 'version' | 'variant' | 'duration' | 'when';

// EmptyCopy overrides a list surface's empty state for a persona, so the message
// speaks the role's vocabulary and job (a developer's empty "Traces" reads very
// differently from an operator's empty queue).
export type EmptyCopy = { title: string; hint: string };

export type PersonaLens = {
  // The cases queue: WHICH cases (status) and in WHAT ORDER (sort) — an operator lands
  // on the open review queue, urgency-first.
  cases?: {
    status?: CaseStatus;
    sort?: CaseSort;
    empty?: EmptyCopy; // role-specific empty-queue message
  };
  // The decisions surface filters on several axes; a persona can focus any subset.
  decisions?: {
    status?: DecisionStatus; // e.g. a developer lands on failed traces to debug
    variant?: Variant; // e.g. product lands on the challenger (experiment) arm
    env?: Environment; // e.g. focus on production traffic
    columns?: DecisionColumn[]; // ordered visible columns (unset → the full default set)
    empty?: EmptyCopy; // role-specific empty-list message
  };
};

// HomeStatId names a tile the config-driven PersonaHome can surface, computed from the
// shared dashboard data (see dashboard.ts personaHomeStats). A persona picks the three
// (or so) that match its first question — a manager's "what's pending / who's overloaded"
// vs a developer's "what's failing and how slow" — over the SAME underlying data.
export type HomeStatId =
  | 'decisions'
  | 'completed'
  | 'failed'
  | 'flows'
  | 'p95'
  | 'completion_rate'
  | 'pending_approvals'
  | 'needs_review'
  | 'overdue'
  | 'unassigned'
  | 'challenger';

// HomePanel selects the persona home's right-rail panel — the role's primary live
// surface, not a generic feed: a manager's pending approvals, a developer's failing
// traces, a product owner's champion/challenger split (default → recent decisions).
export type HomePanel = 'recent' | 'approvals' | 'failing' | 'experiment';

export type PersonaConfig = {
  id: Persona;
  label: string;
  blurb: string;
  icon: string; // an Icon name for the avatar/menu
  home: HomeKind; // the landing composition on "/"
  nav: NavId[]; // ordered navigation this persona sees
  actions: Action[]; // primary actions surfaced on the persona home
  terms?: Partial<Record<NavId, string>>; // per-persona nav relabels
  lens?: PersonaLens; // default filter focus on shared list surfaces
  homeStats?: HomeStatId[]; // PersonaHome tiles (unset → the default decisions/completed/flows)
  homePanel?: HomePanel; // PersonaHome right-rail panel (unset → recent decisions)
};

const KEY = 'intraktible-persona';
export const defaultPersona: Persona = 'builder';

// The persona set, in switcher order. Each is a real role over the same API.
export const PERSONAS: PersonaConfig[] = [
  {
    id: 'builder',
    label: 'Workflow Designer',
    blurb: 'Author and version decision flows',
    icon: 'builder',
    home: 'builder',
    nav: [
      'engine',
      'components',
      'policies',
      'experiments',
      'population',
      'data',
      'providers',
      'packs',
      'models',
      'decisions',
      'agents',
      'legacy'
    ],
    actions: [
      { label: 'Open the flow builder', href: '/engine', icon: 'engine' },
      { label: 'Author policy bands', href: '/policies', icon: 'rule' },
      { label: 'Define context data', href: '/data', icon: 'database' }
    ]
  },
  {
    id: 'developer',
    label: 'Developer / Integrator',
    blurb: 'Integrate the decision API and debug traces',
    icon: 'agents',
    home: 'persona',
    nav: [
      'decisions',
      'engine',
      'components',
      'population',
      'keys',
      'tenancy',
      'agents',
      'data',
      'providers',
      'deliveries',
      'packs',
      'observability',
      'audit'
    ],
    actions: [
      { label: 'Inspect decision traces', href: '/decisions', icon: 'diagram' },
      { label: 'Manage API keys', href: '/keys', icon: 'connect' },
      {
        label: 'API reference & docs',
        href: 'https://github.com/e6qu/intraktible/tree/main/docs',
        icon: 'code'
      },
      { label: 'Manage agents & tools', href: '/agents', icon: 'agents' }
    ],
    terms: { decisions: 'Traces' },
    // Land on failing traces, leading with the columns a debugger reads first
    // (status → duration → env), dropping the experiment variant.
    lens: {
      decisions: {
        status: 'failed',
        columns: ['status', 'flow', 'duration', 'env', 'version', 'when'],
        empty: {
          title: 'No failing traces',
          hint: 'Your integration is clean — nothing failed. Clear the status filter to see all traces.'
        }
      }
    },
    homeStats: ['failed', 'p95', 'completion_rate'],
    homePanel: 'failing'
  },
  {
    id: 'operator',
    label: 'Risk Operator',
    blurb: 'Work the queues, SLAs, and monitors',
    icon: 'operator',
    home: 'operator',
    nav: [
      'cases',
      'population',
      'decisions',
      'preapprovals',
      'policies',
      'compliance',
      'deliveries',
      'observability',
      'audit'
    ],
    actions: [
      { label: 'Work the case queue', href: '/cases', icon: 'cases' },
      { label: 'Review pre-approvals', href: '/preapprovals', icon: 'check' },
      { label: 'Scan recent decisions', href: '/decisions', icon: 'diagram' }
    ],
    lens: {
      // The open queue, most-urgent first, with a queue-cleared message in the
      // operator's own terms.
      cases: {
        status: 'needs_review',
        sort: 'urgency',
        empty: {
          title: 'The review queue is clear',
          hint: 'No cases need review — every open case is within SLA. Widen the status filter to see the rest.'
        }
      }
    }
  },
  {
    id: 'manager',
    label: 'Team Manager',
    blurb: 'Approvals, reviewer workload, and SLA health',
    icon: 'check',
    home: 'persona',
    nav: [
      'preapprovals',
      'experiments',
      'population',
      'engine',
      'models',
      'cases',
      'decisions',
      'observability',
      'fairlending',
      'compliance',
      'deliveries',
      'legacy',
      'tenancy',
      'audit'
    ],
    actions: [
      { label: 'Clear pending approvals', href: '/#pending-approvals', icon: 'check' },
      { label: 'Check case load', href: '/cases', icon: 'cases' },
      { label: 'Check model-risk posture', href: '/mrm', icon: 'shield' },
      { label: 'Check fair-lending impact', href: '/fairlending', icon: 'gauge' },
      { label: 'Review the audit trail', href: '/audit', icon: 'shield' }
    ],
    homeStats: ['pending_approvals', 'needs_review', 'overdue'],
    homePanel: 'approvals'
  },
  {
    id: 'product',
    label: 'Product / Experimentation',
    blurb: 'A/B, backtests, and policy impact',
    icon: 'diagram',
    home: 'persona',
    nav: [
      'experiments',
      'population',
      'engine',
      'policies',
      'models',
      'decisions',
      'data',
      'observability'
    ],
    actions: [
      { label: 'Manage experiments', href: '/experiments', icon: 'diagram' },
      { label: 'Run a population backtest', href: '/population', icon: 'gauge' },
      { label: 'Tune policy impact', href: '/policies', icon: 'rule' },
      { label: 'Manage models', href: '/models', icon: 'scorecard' },
      { label: 'Build governed model data', href: '/modeling', icon: 'database' },
      { label: 'Analyse decisions', href: '/decisions', icon: 'diagram' }
    ],
    // Land on the experiment arm, leading with the variant column.
    lens: {
      decisions: {
        variant: 'challenger',
        columns: ['variant', 'status', 'flow', 'env', 'duration', 'when']
      }
    },
    homeStats: ['challenger', 'decisions', 'completion_rate'],
    homePanel: 'experiment'
  },
  {
    id: 'modeler',
    label: 'Data Scientist / Modeler',
    blurb: 'Build governed datasets, models, and evidence',
    icon: 'database',
    home: 'persona',
    nav: ['models', 'data', 'population', 'decisions', 'fairlending', 'observability', 'legacy'],
    actions: [
      { label: 'Open the modeling cockpit', href: '/modeling', icon: 'database' },
      { label: 'Inspect model inventory', href: '/models', icon: 'scorecard' },
      { label: 'Inspect source context', href: '/data', icon: 'database' },
      { label: 'Review model-risk evidence', href: '/mrm', icon: 'shield' }
    ],
    homeStats: ['decisions', 'challenger', 'completion_rate'],
    homePanel: 'experiment'
  },
  {
    id: 'validator',
    label: 'Independent Model Validator',
    blurb: 'Reproduce evaluation and challenge model evidence',
    icon: 'shield',
    home: 'persona',
    nav: ['models', 'fairlending', 'decisions', 'observability', 'legacy', 'audit'],
    actions: [
      { label: 'Run independent evaluation', href: '/modeling', icon: 'gauge' },
      { label: 'Trace model lineage', href: '/modeling', icon: 'diagram' },
      { label: 'Review model-risk inventory', href: '/mrm', icon: 'shield' },
      { label: 'Review fair-lending evidence', href: '/fairlending', icon: 'gauge' }
    ],
    homeStats: ['pending_approvals', 'challenger', 'decisions'],
    homePanel: 'approvals'
  },
  {
    id: 'showcase',
    label: 'Executive',
    blurb: 'KPIs, trends, and governance posture',
    icon: 'showcase',
    home: 'showcase',
    nav: [
      'experiments',
      'decisions',
      'cases',
      'observability',
      'models',
      'fairlending',
      'compliance',
      'tenancy',
      'audit'
    ],
    actions: [{ label: 'View decision volume', href: '/decisions', icon: 'diagram' }]
  },
  {
    id: 'evaluator',
    label: 'Evaluator / Guest',
    blurb: 'A guided look at the platform',
    icon: 'search',
    home: 'evaluator',
    nav: ['engine', 'experiments', 'decisions', 'cases'],
    actions: [
      { label: 'Explore the flow builder', href: '/engine', icon: 'engine' },
      { label: 'See decisions in action', href: '/decisions', icon: 'diagram' }
    ]
  }
];

const byID = new Map<Persona, PersonaConfig>(PERSONAS.map((p) => [p.id, p]));
const fallbackConfig = PERSONAS[0]; // defaultPersona is the first entry

// personaConfig returns the config for a persona (always defined for a valid id).
export function personaConfig(p: Persona): PersonaConfig {
  return byID.get(p) ?? fallbackConfig;
}

// navFor returns a persona's ordered, relabelled navigation items.
// adminOnlyNav lists nav targets whose page is admin-gated at the API (model risk,
// audit log, and API-key management). They're hidden from a non-admin caller's nav +
// home so a manager/executive/developer doesn't land on a 403 dead-end (the pages
// themselves also gate gracefully, as defense in depth).
const adminOnlyNav = new Set<NavId>(['fairlending', 'audit', 'keys', 'tenancy']);

// navFor resolves a persona's ordered nav subset (with term relabels). When role is
// given and is not "admin", admin-only items are dropped — so admin surfaces only
// show to callers who can actually use them. Omitting role (or passing it before
// /v1/me resolves) shows the full persona set, matching prior behavior.
// adminOnlyHrefs is the set of hrefs behind adminOnlyNav, so non-nav surfaces (the
// persona-home actions) can gate by role with the same source of truth.
const adminOnlyHrefs = new Set<string>([
  '/mrm',
  ...[...adminOnlyNav].map((id) => NAV.get(id)?.href).filter((h): h is string => h !== undefined)
]);

// isAdminOnlyRoute reports whether an app route is admin-gated (model risk, audit,
// API keys) — used to keep the command palette + keyboard shortcuts from offering a
// non-admin a page they can't use.
export function isAdminOnlyRoute(href: string): boolean {
  return adminOnlyHrefs.has(href);
}

// actionsFor resolves a persona's primary home actions, dropping admin-only targets
// for a non-admin caller — so the persona home doesn't surface a shortcut to a page
// the viewer's role can't use (mirrors navFor; the nav and the home stay consistent).
export function actionsFor(p: Persona, role?: string): Action[] {
  const isAdmin = role === 'admin' || role === undefined;
  return personaConfig(p).actions.filter((a) => isAdmin || !adminOnlyHrefs.has(a.href));
}

export function navFor(p: Persona, role?: string): NavItem[] {
  const cfg = personaConfig(p);
  const terms = new Map(Object.entries(cfg.terms ?? {}));
  const isAdmin = role === 'admin' || role === undefined;
  return cfg.nav
    .filter((id) => isAdmin || !adminOnlyNav.has(id))
    .map((id) => NAV.get(id))
    .filter((item): item is NavItem => item !== undefined)
    .map((item) => {
      const label = terms.get(item.id);
      return label ? { ...item, label } : item;
    });
}

// navGroupsFor arranges a persona's navigation by job. A job appears where the
// persona's first destination in it does, and keeps the persona's order within.
export function navGroupsFor(p: Persona, role?: string): NavGroup[] {
  const groups = new Map<NavGroupId, NavGroup>();
  for (const item of navFor(p, role)) {
    const meta = GROUPS.get(item.group);
    if (!meta) throw new Error(`navigation entry ${item.id} names an unknown group ${item.group}`);
    const group = groups.get(item.group) ?? { id: item.group, ...meta, items: [] };
    group.items.push(item);
    groups.set(item.group, group);
  }
  return [...groups.values()];
}

// modelSectionsFor is the pages behind the Models entry that a role can open.
export function modelSectionsFor(role?: string): typeof MODEL_SECTIONS {
  const isAdmin = role === 'admin' || role === undefined;
  return MODEL_SECTIONS.filter((section) => isAdmin || !adminOnlyHrefs.has(section.href));
}

// personaLens returns a persona's default-focus filters for the shared list surfaces
// (empty for personas with no lens → the full, unfiltered list). A list page reads
// this for its INITIAL filter only; the user can change or clear it freely.
export function personaLens(p: Persona): PersonaLens {
  return personaConfig(p).lens ?? {};
}

// persona is the reactive current persona (kept in sync by initPersona/setPersona).
export const persona = writable<Persona>(defaultPersona);

function isPersona(v: string | null): v is Persona {
  return v != null && byID.has(v as Persona);
}

// resolvePersona is the stored choice, defaulting to the Workflow Designer.
export function resolvePersona(): Persona {
  if (typeof localStorage !== 'undefined') {
    const stored = localStorage.getItem(KEY);
    if (isPersona(stored)) return stored;
  }
  return defaultPersona;
}

function applyPersona(p: Persona): void {
  if (typeof document !== 'undefined') {
    document.documentElement.setAttribute('data-persona', p);
  }
}

// setPersona persists, applies, and publishes a persona.
export function setPersona(p: Persona): void {
  if (typeof localStorage !== 'undefined') {
    localStorage.setItem(KEY, p);
  }
  applyPersona(p);
  persona.set(p);
}

// initPersona resolves and publishes the active persona (call once on mount).
export function initPersona(): Persona {
  const p = resolvePersona();
  applyPersona(p);
  persona.set(p);
  return p;
}

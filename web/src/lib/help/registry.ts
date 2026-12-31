// SPDX-License-Identifier: AGPL-3.0-or-later
// Per-page guide content, keyed by SvelteKit route id ($page.route.id) — the stable,
// base-path-independent key. One entry per page; adding a page = adding one entry.
//
// Style rules (keep the guide scannable + dispassionate):
//  - summary: 1–2 sentences, what the page is FOR (not its features).
//  - capabilities: 3–6 verb-first bullets, one line each, things you do on THIS page.
//  - journeys: one per distinct flow a user performs on the page (≤10), each 3–7
//    steps; a step is one action and its outcome. Every page documents every flow —
//    /login is the sole journey-less exception (a single form, nothing to walk).
//  - present tense, second person, no praise adjectives or marketing.
//  - name real on-screen controls/statuses so the guide maps 1:1 to the UI.
//  - every page also exports itself for AI (Copy for AI in the header / guide
//    panel): the entry here is the export's "what this page is" source of truth.
// A coverage/caps test (help.test.ts) enforces these bounds.
import type { PageHelp } from './types';

const DOCS = 'https://github.com/e6qu/intraktible/tree/main/docs';

export const HELP = new Map<string, PageHelp>([
  [
    '/modeling',
    {
      title: 'Modeling cockpit',
      summary:
        'Govern the complete source-to-serving model lifecycle: source contracts, point-in-time data, reproducible jobs, signed artifacts, independent evaluation, and lineage.',
      capabilities: [
        'Define immutable source schemas and route them through independent approval.',
        'Resolve record-quality and source-freshness incidents from one queue.',
        'Create bitemporal dataset snapshots and durable feature backfills.',
        'Run deterministic training, or define a model from a signed spec artifact, and verify artifact signatures.',
        'Execute independent evaluations and compare champion/challenger evidence.',
        'Trace a production model back through artifact, snapshot, dataset, feature, and schema versions.'
      ],
      journeys: [
        {
          name: 'Govern a source contract',
          steps: [
            'Define a schema version with ownership, purpose, classification, compatibility, and quality policy.',
            'Click Request review for the immutable version.',
            'As a different approver, approve or reject the pending contract.',
            'Watch admitted source records update the watermark and quality queue.'
          ]
        },
        {
          name: 'Build reproducible model data',
          steps: [
            'Define a dataset with pinned features, label horizon, segments, partitions, purpose, and retention.',
            'Choose observation and knowledge cutoffs, then queue a point-in-time snapshot.',
            'Watch the leased job publish a verified content hash.',
            'Use Feature backfill when an event-time materialization must be rebuilt.'
          ]
        },
        {
          name: 'Train and validate a governed model',
          steps: [
            'Choose a published snapshot, model name, and exact code revision.',
            'Pick the Method: logistic regression or gradient-boosted trees, each with its own controls.',
            'Tick Calibrate on the validation partition to fit probabilities to observed rates, and Report a score in points to set base points, base odds, and the points that double the odds.',
            'Queue deterministic training and wait for the signed artifact; open What the fit reported on its card.',
            'Verify the stored artifact bytes and signature.',
            'Queue an independent evaluation over an exact artifact and snapshot.',
            'Use Lineage or Champion / challenger to review evidence before model approval.'
          ]
        }
      ]
    }
  ],
  [
    '/',
    {
      title: 'Home',
      summary:
        'Your starting point. The dashboard composes the same platform data for the persona you are viewing as — switch persona from the account menu to re-prioritise it.',
      capabilities: [
        'See at-a-glance health: decisions, cases needing review, agent runs, live flows.',
        'Jump to the surfaces that matter to your role.',
        'Switch persona (the whole UI re-prioritises) from the account menu.',
        'Export any page for AI — Copy for AI in the header (or the page guide) produces a machine-readable summary: what the page is, its underlying API calls, and its current content.'
      ],
      journeys: [
        {
          name: 'View the platform as a different role',
          steps: [
            'Open the account menu in the header (your avatar and persona name).',
            'Under View as, pick a persona — a check marks the active one.',
            'Return here: the dashboard now leads with that persona’s tiles, queues, and shortcuts.'
          ]
        },
        {
          name: 'Jump into today’s work',
          steps: [
            'Scan the readout tiles for anything failing, pending, or overdue.',
            'Open a queue panel (for example needs review) to land on the underlying page.',
            'Use Search (⌘K) in the header when the surface you want is not on this deck.'
          ]
        }
      ]
    }
  ],
  [
    '/experiments',
    {
      title: 'Experiments',
      summary:
        'Set up governed champion/challenger cohorts over immutable flow versions. Assignment is stable by subject and only reached treatments count as exposures.',
      capabilities: [
        'Create a draft with a hypothesis, owner, stable-subject expression, allocation, KPI, power, and confidence contract.',
        'Choose exact published versions for champion and challenger arms.',
        'Open a cohort to launch, monitor, analyse, stop, and promote it.',
        'Find experiments by name, owner, or hypothesis through Search (⌘K).'
      ],
      journeys: [
        {
          name: 'Create an experiment cohort',
          steps: [
            'Click New experiment.',
            'Choose the flow, environment, exact champion/challenger versions, and allocation.',
            'Define the stable subject expression, hypothesis, primary KPI, minimum sample, effect, and confidence.',
            'Click Create draft and review the complete cohort configuration before launch.'
          ]
        },
        {
          name: 'Review experiment health',
          steps: [
            'Open an experiment row.',
            'Read its lifecycle state, exposure counts, and current analysis status.',
            'Use the reached-treatment rows to drill into the decisions behind the cohort.'
          ]
        }
      ]
    }
  ],
  [
    '/experiments/[experimentId]',
    {
      title: 'Experiment cohort',
      summary:
        'Operate one governed cohort from setup through attributable outcomes and statistically gated promotion.',
      capabilities: [
        'Edit a draft as a new cohort namespace and launch it with production maker-checker review.',
        'Pause, resume, complete, or cancel traffic assignment.',
        'Record decision-linked business outcomes and append auditable corrections.',
        'Inspect sample size, intervals, effect size, SRM, guardrails, assumptions, and exact exposures.',
        'Open a deployment request only when a completed analysis has a valid winner.'
      ],
      journeys: [
        {
          name: 'Launch a cohort',
          steps: [
            'Review the pinned versions, allocation, KPI, and stable-subject configuration.',
            'Click Start; sandbox/staging starts directly, while production becomes pending launch.',
            'For production, a different approver enters a reason and clicks Approve launch.',
            'Confirm the state is running before sending eligible traffic.'
          ]
        },
        {
          name: 'Attribute an observed outcome',
          steps: [
            'Under Outcome attribution, choose a reached decision.',
            'Enter the KPI value, event time, source system/record, and label version.',
            'Click Record outcome; treatment and model lineage are derived from immutable decision evidence.',
            'Use Correct to append a changed fact without deleting its earlier revisions.'
          ]
        },
        {
          name: 'Stop and promote a winner',
          steps: [
            'Click Stop & analyse when the observation period is complete.',
            'Read the status and reason; invalid, underpowered, inconclusive, or failed-guardrail cohorts show No winner can be called.',
            'When the completed report says Winner, click Open governed winner deployment.',
            'A separate deployment request carries the winning exact version into the normal approval journey.'
          ]
        }
      ]
    }
  ],
  [
    '/population',
    {
      title: 'Population jobs',
      summary:
        'Create durable bulk decisions or record-free backtests whose inputs, exact versions, cohort assignments, progress, and results survive worker restarts.',
      capabilities: [
        'Create a job from JSON rows with bounded concurrency, retries, and retention.',
        'Choose recorded decisions or record-free backtests explicitly.',
        'Track queued, running, paused, completed, failed, and cancelled jobs.',
        'Open a job to inspect every pinned item and attempt.'
      ],
      journeys: [
        {
          name: 'Run a durable population',
          steps: [
            'Click New population job and choose Backtest or Decision.',
            'Choose the flow/environment and set concurrency, attempts, and result retention.',
            'Paste a JSON array of raw data rows or full item objects.',
            'Click Create durable job; the server snapshots exact versions and cohort arms before work begins.'
          ]
        }
      ]
    }
  ],
  [
    '/population/[jobId]',
    {
      title: 'Population job',
      summary:
        'Operate and audit one durable population manifest, including worker leases, attempts, partial failures, and retained results.',
      capabilities: [
        'Watch live per-item and aggregate progress.',
        'Pause, resume, or cancel non-terminal work.',
        'Retry exhausted failed items after reviewing their errors.',
        'Download the terminal NDJSON result manifest before its retention deadline.',
        'Drill from recorded result rows into their decision traces.'
      ],
      journeys: [
        {
          name: 'Control active work',
          steps: [
            'Watch succeeded, failed, running, and pending counts update.',
            'Enter an operational reason and click Pause or Cancel.',
            'Click Resume on a paused job; workers continue uncompleted items from durable claims.'
          ]
        },
        {
          name: 'Recover partial failure',
          steps: [
            'Open a completed with errors job and inspect each terminal error.',
            'Click Retry failed items to requeue only the failed logical rows.',
            'After completion, click Download NDJSON results for the final manifest.'
          ]
        }
      ]
    }
  ],
  [
    '/components',
    {
      title: 'Reusable components',
      summary:
        'Publish immutable decision subflows and understand every direct or transitive consumer before changing shared logic.',
      capabilities: [
        'Create a named reusable component identity.',
        'Publish exact source, input schema, output schema, and recursively expanded dependency versions.',
        'Inspect every flow or component consumer of each immutable version.',
        'Retire a component without breaking existing exact-version pins.'
      ],
      journeys: [
        {
          name: 'Publish reusable decision logic',
          steps: [
            'Enter the component slug, name, and description, then click Create component.',
            'Choose the component in Registry.',
            'Edit its source graph and typed input/output schemas.',
            'Click Publish vN — invalid topology, missing pins, cycles, and excessive expansion are rejected.'
          ]
        },
        {
          name: 'Assess impact before retirement',
          steps: [
            'Open the component in Registry.',
            'Read each version’s direct and transitive consumer count and identities.',
            'Click Retire and confirm; existing pins remain executable while new versions are blocked.'
          ]
        }
      ]
    }
  ],
  [
    '/engine',
    {
      title: 'Flows',
      summary:
        'The catalogue of decision flows. Each flow is versioned and deployed per environment.',
      capabilities: [
        'Create a flow from scratch, from a solution pack, from an AI draft, or import one as code.',
        'See each flow’s latest version, its description, and what is deployed to sandbox and production.',
        'Open a flow to build a shared draft, request review, and deploy approved versions.',
        'Open the reusable-component registry and inspect dependency impact.'
      ],
      journeys: [
        {
          name: 'Start a flow from scratch',
          steps: [
            'Enter a Slug (for example loan-origination), a Name, and an optional Description — it shows under the name in the list and in the builder.',
            'Click Create flow.',
            'You land in the builder — add nodes from the left rail and wire them input → output.',
            'Wait for Saved, then click Request review to create the pinned review artifact.'
          ]
        },
        {
          name: 'Draft a flow with AI',
          steps: [
            'Open Draft a flow with AI.',
            'Describe the decision logic you want, or click an example prompt.',
            'Click Generate flow and review the drafted nodes.',
            'Click Open in builder → to load the draft on the canvas, or Discard it.'
          ]
        },
        {
          name: 'Start from a solution pack',
          steps: [
            'Click Install a solution pack.',
            'Click Install on a first-party pack.',
            'Click the pack’s flow to open its draft in the builder; it is already in review.'
          ]
        },
        {
          name: 'Import a flow as code',
          steps: [
            'Open Import flow (as code).',
            'Paste flow JSON (the builder’s Export → JSON) or choose a .json file — a bundle of flows also works.',
            'Click Import — the toast reports what was created or updated and at which version.'
          ]
        },
        {
          name: 'Check what is live where',
          steps: [
            'Search flows by name or slug.',
            'Read the Latest, Sandbox, and Production columns — not deployed and the ↑ vN ready pill flag gaps.',
            'Click a flow’s Name to open the builder and deploy from there.'
          ]
        }
      ]
    }
  ],
  [
    '/engine/[flowId]',
    {
      title: 'Flow builder',
      summary:
        'Build a decision flow in a recoverable shared draft, then review, publish, deploy, and monitor it. The active deployed version is what the decision API runs.',
      capabilities: [
        'Compose the graph on the shared canvas; every accepted revision autosaves, collaborators stay visible, and optimistic conflicts preserve both versions.',
        'Test-run, backtest, what-if, assert, and batch-decide from the Test & analyze tab.',
        'Submit one pinned changeset with server validation for independent review and publication.',
        'Deploy per environment, promote to production with four-eyes review, or roll back.',
        'Watch the flow with monitors and webhooks; draft logic with the copilot.',
        'Edit the flow description inline (the ✎ under the title); click the circled robot for Analyze this flow with AI.'
      ],
      journeys: [
        {
          name: 'Author a flow from a blank board',
          steps: [
            'Click a node type on the left rail — or drag it onto the board — starting with Input.',
            'Add the logic nodes (Rule, Split, Scorecard, Decision table…) and finish with an Output node.',
            'Wire nodes by dragging between their handles; label a split’s outgoing edges via the edge inspector’s branch field.',
            'Select a node to open the node inspector and edit its name, lane, and type-specific config — edits apply to the draft as you type.',
            'Click Auto-layout to tidy the board.',
            'Wait for Saved, then click Request review — the exact revision enters the review queue.'
          ]
        },
        {
          name: 'Test-run and read the verdict',
          steps: [
            'Open the Test & analyze tab.',
            'Pick an environment; tick Preview (don’t record) for a dry run that records nothing.',
            'Click Sample input to prefill from the input schema, or edit the input JSON yourself.',
            'Click Run and read the verdict card: disposition, status, reason codes, and duration.',
            'For a recorded run, follow View the recorded decision → to its full trace.'
          ]
        },
        {
          name: 'Backtest and what-if a change',
          steps: [
            'In Backtest, click Sample dataset for a varied 8-row set from the input schema, or paste your own JSON array.',
            'Optionally set compare version to diff the draft against a published version.',
            'Click Run backtest — read the completed, failed, and changed counts and the per-row Baseline vs Candidate table; nothing is recorded.',
            'For one input, use What-if: click Sample sweep (or name a field and list values yourself), then Run what-if to see where the outcome flips.'
          ]
        },
        {
          name: 'Guard the flow with assertions',
          steps: [
            'In Assertions, write cases as a JSON array of {name, input, expect}.',
            'Click Save tests, then Run tests.',
            'Read the pass/fail table — failing assertions block a promote unless you force it.'
          ]
        },
        {
          name: 'Decide a batch',
          steps: [
            'In Batch decide, click Sample dataset or paste a JSON array of input rows (up to 500).',
            'Click Run batch — every row records a real decision on the environment chosen in Test run.',
            'Read the decided, completed, failed, and rejected counts; open any row’s view link for its trace.',
            'Optionally promote outcomes to standing grants: set Entity type, Key field, and Grant on under Promote to pre-approvals, then click Promote.'
          ]
        },
        {
          name: 'Deploy and promote across environments',
          steps: [
            'Open Deploy & versions — the Live strip shows what each environment runs.',
            'Pick a version and an environment, then click Deploy; sandbox and staging apply immediately.',
            'Or use the Promote row to carry a version from one environment to the next.',
            'Click rollback next to an environment to revert it to its previous live version.'
          ]
        },
        {
          name: 'Ship to production with four-eyes',
          steps: [
            'Choose production (four-eyes) as the target and click Propose for review — a pending request appears under Deployment requests.',
            'A different user with the approver role opens the request and clicks Approve or Reject — the proposer cannot approve their own request.',
            'They record a decision reason and click Confirm approve — the version goes live in production.'
          ]
        },
        {
          name: 'Watch the flow with monitors',
          steps: [
            'Open the Monitors tab and click Capture baseline to snapshot the current output distribution.',
            'Pick a Metric (failure_rate, refer_rate, distribution_drift_psi…), a When and a Threshold, then click Add monitor.',
            'Click Check & notify — each monitor reads firing, ok, or no data with its current value.',
            'Add an endpoint under Notification webhooks to push alerts when a monitor fires.'
          ]
        },
        {
          name: 'Draft logic with the copilot',
          steps: [
            'For a one-click readout, click the circled robot button by the flow title — Analyze this flow with AI — and read the panel that opens under the header.',
            'For more, open the Copilot tab.',
            'Click Explain this flow for a plain-language readout, or describe the logic you want in the prompt.',
            'Click Suggest logic for advice, or Generate & apply a flow to load a server-validated graph onto the canvas.',
            'Review the generated draft, wait for autosave, then click Request review.'
          ]
        },
        {
          name: 'Work the canvas faster',
          steps: [
            'Press v for the Select tool (drag to marquee-select; middle/right-drag pans) or h for Pan.',
            'Press f to toggle Focus — the board takes over the viewport; Esc exits.',
            'Press t to toggle the Tools panel for list-based node and edge editing.',
            'Click Collapse to shrink the board to a summary bar; click the bar to expand it again.'
          ]
        }
      ],
      links: [{ label: 'Decision API & expressions', href: DOCS }]
    }
  ],
  [
    '/decisions',
    {
      title: 'Decisions',
      summary:
        'Every decision the engine has run, event-sourced and replayable. Filter to find a run; open one to see its full trace.',
      capabilities: [
        'Filter by flow, environment, status (including suspended), variant, or decision id.',
        'See status, disposition, and latency per run.',
        'Open a decision to read its node-by-node trace.'
      ],
      journeys: [
        {
          name: 'Find a run',
          steps: [
            'Set Flow (slug), Env, Status, or Variant — or paste an id fragment into Filter by ID.',
            'Click Apply — the match count updates.',
            'Page with ← Prev / Next → (25 per page) and click a row’s flow link to open its trace.'
          ]
        },
        {
          name: 'Triage suspended decisions',
          steps: [
            'Set Status to suspended and click Apply.',
            'Open a run — suspended means it is paused at a human task, durable in the event log.',
            'Resume it from the trace page with Approve, Decline, or Refer.'
          ]
        }
      ]
    }
  ],
  [
    '/decisions/[decisionId]',
    {
      title: 'Decision trace',
      summary:
        'One decision’s replayable trace: the verdict, the path it took, and the inputs and outputs at each node.',
      capabilities: [
        'See the disposition and the reasons behind it.',
        'Follow the node-by-node path and the branch taken at each split.',
        'Resume a suspended decision; ask what single change would flip a decline.',
        'Inspect the input and output payloads, and export the trace.',
        'Open the case it opened, if it routed to manual review.'
      ],
      journeys: [
        {
          name: 'Read a trace',
          steps: [
            'Read the verdict card: the disposition, its reason, and a pre-approval tag when a stored grant was honoured.',
            'Check Reason codes for the adverse-action detail.',
            'Follow the Node trace timeline — each step is a node, its output, and at a split the branch taken.',
            'Under a Predict step, read why the model scored as it did: what it gave a reference applicant, what it gave this one, the points where the model has a scale, and a bar for each input (right raised the probability, left lowered it).',
            'Compare the Input and Output panels; the fields list links to the flow, the policy, and the opened case.'
          ]
        },
        {
          name: 'Resume a suspended decision',
          steps: [
            'A suspended run shows the Paused for human review panel.',
            'Click Approve, Decline, or Refer to record the outcome.',
            'The same decision resumes and completes — the toast reads Resumed with your outcome.'
          ]
        },
        {
          name: 'Ask what would change it',
          steps: [
            'On a declined or referred decision, find What would change this?.',
            'Click Find what would flip it.',
            'Read the flip rows — each is the smallest single-field change that flips the outcome, all else held equal.'
          ]
        },
        {
          name: 'Export the trace',
          steps: [
            'Scroll to Export trace.',
            'Pick a format: Sequence (Mermaid), DOT (Graphviz), or JSON.',
            'Click the format to download it, or its copy button to copy to the clipboard.'
          ]
        }
      ]
    }
  ],
  [
    '/policies',
    {
      title: 'Policies',
      summary:
        'The disposition layer over a flow’s output: ordered bands that map a decision to approve, decline, or refer. Versioned, like flows.',
      capabilities: [
        'Create a policy bound to a flow.',
        'Author ordered bands (condition → disposition) and publish a version.',
        'Preview a draft’s impact by backtesting it against a dataset of input rows before publishing.'
      ],
      journeys: [
        {
          name: 'Create a policy',
          steps: [
            'Enter a policy name and pick the flow it governs.',
            'Click Create policy — it appears in the table without a version.',
            'Click Edit bands on its row to open the band editor.'
          ]
        },
        {
          name: 'Edit bands and preview the impact',
          steps: [
            'Click Add band and fill each rule: a when expression over the flow’s output, a disposition (approve, decline, or refer), and a code + description.',
            'Order matters — the first matching band wins; set the default disposition for when nothing matches.',
            'Click Sample dataset (rows that exercise every band) or paste your own JSON array, then Preview impact — nothing is recorded.',
            'Read the draft vs published table: the approve / decline / refer / failed mix and how many rows would change disposition.'
          ]
        },
        {
          name: 'Publish a version',
          steps: [
            'Check the band preview — “This policy reads, in order:” lists exactly what will apply.',
            'Click Publish version — subsequent decisions on the flow use it.',
            'Open History on the row to see published versions with their disposition mix and author.'
          ]
        }
      ]
    }
  ],
  [
    '/preapprovals',
    {
      title: 'Pre-approvals',
      summary:
        'Standing decisions for known entities: a granted pre-approval is honoured instantly instead of running the flow, until it expires or is revoked.',
      capabilities: [
        'Grant a pre-approval for an entity, optionally bound to a flow, with terms and an expiry.',
        'See active, expired, and revoked grants and how often each has been honoured.',
        'Revoke a grant with a reason.'
      ],
      journeys: [
        {
          name: 'Grant a pre-approval',
          steps: [
            'Under Grant, set the Entity type and Entity ID and pick the Disposition (approve or decline).',
            'Optionally bind it to a flow and set Valid for (days).',
            'Edit Terms — the JSON returned as the decision output when the grant is honoured.',
            'Click Grant pre-approval — it appears under Existing with status active.'
          ]
        },
        {
          name: 'Watch grants being honoured',
          steps: [
            'Read the Honored column — how many decide calls each grant answered without running the flow.',
            'Check Expires and Status: active, expired, or revoked.',
            'A decision honoured this way carries a pre-approval tag on its trace.'
          ]
        },
        {
          name: 'Revoke a grant',
          steps: [
            'Click Revoke on an active row.',
            'Type a Revoke reason.',
            'Click Confirm revoke — the status flips to revoked and the engine stops honouring it.'
          ]
        }
      ]
    }
  ],
  [
    '/data',
    {
      title: 'Context data',
      summary:
        'The data a decision sees: connectors that fetch external signals, features computed from event history, and the entities those describe.',
      capabilities: [
        'Define a connector to an external source.',
        'Define a feature (an aggregation over an entity’s events).',
        'Browse entities as decisions and events reference them; open one to see its computed features.'
      ],
      journeys: [
        {
          name: 'Define a connector',
          steps: [
            'Optionally click a template chip under Start from a template to prefill the form.',
            'Enter a name, pick a type (http, graphql, sql, plaid, stripe…), and set the config JSON.',
            'Click Define connector — a flow’s Connect node now calls it by name.'
          ]
        },
        {
          name: 'Define a feature',
          steps: [
            'Set Name, Entity, and Event, then pick an Aggregation — count, or sum with its Field.',
            'Set Window (hours) and read the plain-language preview line under the form.',
            'Click Define feature — Rule and Split nodes can read it as features.<name>.'
          ]
        },
        {
          name: 'Browse an entity',
          steps: [
            'Find it under Entities — entities appear when a decision references one, an event records one, or you create one via the API.',
            'Click its ID to open the entity page.',
            'Read its attributes, computed features, and event timeline there.'
          ]
        }
      ]
    }
  ],
  [
    '/data/[type]/[id]',
    {
      title: 'Entity',
      summary:
        'One entity’s attributes, its event history, and the feature values computed from it.',
      capabilities: [
        'See the entity’s attributes.',
        'Review its recorded events.',
        'See the current value of each feature for this entity.',
        'Discuss the entity’s data with the team — @mentions notify.'
      ],
      journeys: [
        {
          name: 'Inspect what a decision sees',
          steps: [
            'Read Attributes — stored key/values that accrue as decisions and events reference the entity.',
            'Check Computed features — the current value of each defined feature for this entity.',
            'Walk the Event timeline to see the raw events those features aggregate.',
            'Raise anything odd in Discussion — @mention a teammate to notify them.'
          ]
        }
      ]
    }
  ],
  [
    '/cases',
    {
      title: 'Case queue',
      summary:
        'The work queue for decisions that need a human. A case opens here when a flow escalates to manual review or an agent run is escalated.',
      capabilities: [
        'Filter by status; the queue orders by urgency (soonest-due and overdue first).',
        'Select rows to bulk-assign or bulk-complete.',
        'Open a case to see its decision context and history, or open one by hand.',
        'Run an SLA sweep to flag cases past their due time.'
      ],
      journeys: [
        {
          name: 'Work the open queue',
          steps: [
            'Set status to needs_review — the summary bar shows Due soon and Overdue counts.',
            'Open the top case via its Company link and read its context.',
            'Click Assign to me on the case if it is unassigned.',
            'Record notes, set the status, and resolve it — the case leaves the open queue.'
          ]
        },
        {
          name: 'Bulk-assign or close cases',
          steps: [
            'Tick the checkbox on each row, or the header checkbox to select all.',
            'In the bulk bar, type an assignee and click Assign.',
            'Or click Mark completed to resolve the whole selection after the confirm.',
            'Click clear to drop the selection.'
          ]
        },
        {
          name: 'Sweep SLAs',
          steps: [
            'Click Run SLA sweep (operator role).',
            'Overdue open cases are flagged as SLA-breached; the toast counts them.',
            'Watch the Overdue and Due soon tiles and the Days left column to catch the next breaches early.'
          ]
        },
        {
          name: 'Open a case by hand',
          steps: [
            'Enter Company, Type, and SLA days.',
            'Click Open case — it joins the queue as needs_review.',
            'Assign and work it like any escalated case.'
          ]
        }
      ]
    }
  ],
  [
    '/cases/[caseId]',
    {
      title: 'Case',
      summary:
        'One case for review: its decision context, SLA, notes, and an immutable activity trail.',
      capabilities: [
        'Read the decision context and open the source decision.',
        'Assign the case and record notes.',
        'Set the status; resolve it when the review is done.',
        'Discuss the case with the team — @mentions notify; Notes stay the immutable work record.'
      ],
      journeys: [
        {
          name: 'Review and resolve',
          steps: [
            'Read the header badges (status, SLA urgency) and the Context facts; follow source decision for the full trace.',
            'Click Assign to me, or type an assignee and click Assign.',
            'Add notes as you investigate — each lands in the Notes list with its author.',
            'Set status to in_progress while working, then click ✓ Resolve case — the outcome is recorded.'
          ]
        },
        {
          name: 'Audit the trail',
          steps: [
            'Read Notes for the reviewer commentary, with authors and times.',
            'Read Activity — an immutable timeline of every action on the case with its actor.',
            'Follow source decision to replay the run that opened the case.',
            'Use Discussion under Activity to collaborate — @mention a teammate to notify them.'
          ]
        }
      ]
    }
  ],
  [
    '/agents',
    {
      title: 'Agent Manager',
      summary:
        'Draft and run LLM task-agents — a prompt, a model, tools, and an optional structured-output schema — and watch their usage and cost. A draft serves the sandbox only.',
      capabilities: [
        'Define a draft agent (prompt, model, tools, output schema).',
        'See run volume, token usage, and cost across agents.',
        'Open an agent to run it, version it, check it against its cases, and release a version into governance.'
      ],
      journeys: [
        {
          name: 'Define an agent',
          steps: [
            'Open + Define agent.',
            'Set the Name; optionally pin a Provider and Model.',
            'Write the System prompt, list Tools comma-separated, and paste an Output schema (JSON Schema) for structured output.',
            'Click Define agent — a flow’s AI node can now run it in the sandbox; release it to run anywhere else.'
          ]
        },
        {
          name: 'Watch usage and cost',
          steps: [
            'Read the summary chips: Runs, Completed, Failed, Tokens, and Cost when pricing is configured.',
            'Scan the table’s Runs column for volume per agent.',
            'Click an agent’s Name to drill into its runs, versions, and evals.'
          ]
        }
      ]
    }
  ],
  [
    '/agents/governance',
    {
      title: 'Governed agent operations',
      summary:
        'Register reusable agent tasks, publish immutable evaluation suites, and operate exact-release deployments, safety incidents, tool approvals, and measured reviewer outcomes.',
      capabilities: [
        'Register a governed task template and publish an immutable evaluation suite.',
        'Inspect exact environment bindings and pause, activate, or roll back a deployment.',
        'Open and resolve safety incidents without storing raw sensitive content.',
        'Approve or reject human-gated tool calls.',
        'Compare adoption, quality, latency, cost, and time-saved metrics.'
      ],
      journeys: [
        {
          name: 'Start a governed specialist',
          steps: [
            'Open + Register template and describe the reusable task, its risk level, and human accountability boundary.',
            'Open + Publish suite and define immutable repeated and adversarial evaluation cases.',
            'Click the template card to create, evaluate, independently review, and deploy an exact release.'
          ]
        },
        {
          name: 'Contain and recover an incident',
          steps: [
            'Find the exact environment binding and click Report critical incident.',
            'Record a non-sensitive incident kind and summary; the scheduler contains the affected release.',
            'Resolve the incident with containment evidence.',
            'Open the template release and explicitly resume the paused deployment with a fresh circuit window.'
          ]
        },
        {
          name: 'Decide a gated tool call',
          steps: [
            'Find the pending call under Human tool approvals and inspect its task, purpose, and argument hash.',
            'Click Approve or Reject and record an accountable reason.',
            'If approved, the durable worker resumes the exact assist; if rejected, it stops the assist.'
          ]
        }
      ]
    }
  ],
  [
    '/agents/governance/[templateId]',
    {
      title: 'Governed agent template',
      summary:
        'Operate one specialist agent through immutable releases, repeated evaluations, maker-checker review, exact deployment, comparison, and incident recovery.',
      capabilities: [
        'Create an immutable release with provider, schema, tools, budgets, dependencies, and safety controls.',
        'Run repeated and adversarial evaluation campaigns and adjudicate individual trials.',
        'Compare baseline and challenger evidence or export a campaign.',
        'Request independent review and approve or reject as a different actor.',
        'Deploy an exact release to each environment its flows and case assists run in; pause, resume, or retire it.',
        'See the decision calls each deployment has served: count, failures, and cost at the reviewed prices.'
      ],
      journeys: [
        {
          name: 'Approve and deploy an exact release',
          steps: [
            'Open + Create draft release and review its immutable JSON specification.',
            'Choose an Evaluation suite and click Run evaluation; inspect repeated trial evidence and blocking status.',
            'Click Request independent review and assign a different reviewer.',
            'As the assigned approver, record an approval or rejection reason.',
            'Choose the environment, record the deployment reason, and click Deploy exact release. Repeat for each environment a flow runs this agent in: a flow version goes live only where a release is active.'
          ]
        },
        {
          name: 'Compare or adjudicate evidence',
          steps: [
            'Inspect a campaign’s trials, grader evidence, citations, cost, and latency.',
            'For an independently reviewed exception, click Adjudicate pass or fail and record the rationale; the original trial remains unchanged.',
            'Choose baseline and challenger campaigns and click Compare.',
            'Read confidence, regressions, improvements, cost, and latency before requesting review.'
          ]
        },
        {
          name: 'Resume after containment',
          steps: [
            'Confirm the affected environment binding reads paused.',
            'Open Governed agent operations and resolve every critical incident for this exact release.',
            'Return to the release and click Resume after incident resolution.',
            'Record why restart is safe; the deployment returns active with a fresh circuit window.'
          ]
        }
      ]
    }
  ],
  [
    '/agents/[name]',
    {
      title: 'Agent',
      summary:
        'One draft agent: run it, review its runs and versions, check it against its cases, and release a version into governance. A draft serves the sandbox only.',
      capabilities: [
        'Run the agent (request/response or streamed) and see the output.',
        'Review past runs and escalate one to a case for human review.',
        'See the version history and how the draft does against its cases.',
        'Release a version as a governed release; its cases become the suite the release is evaluated on.',
        'Discuss prompt, tool, and case changes in the Discussion thread — @mentions notify.'
      ],
      journeys: [
        {
          name: 'Run the agent',
          steps: [
            'Type a prompt and click Run (operator role).',
            'Read the output panel: the status badge, the run id, and the response text.',
            'For token-by-token output, use Stream a run: type the prompt, pick SSE or WebSocket, and click Stream.'
          ]
        },
        {
          name: 'Check it against its cases',
          steps: [
            'Under Draft cases, edit the JSON array of cases ({name, prompt, mode, expect}).',
            'Click Save cases, then Run cases — a check while drafting, which records nothing.',
            'Read the pass-rate: passed/total, the percentage badge, and the per-case ✓/✗ list with failure detail.'
          ]
        },
        {
          name: 'Release a version into governance',
          steps: [
            'Under Release this draft, pick the version and describe the task (needed the first time).',
            'State what a draft does not carry: the input schema, data purposes, an approval mode for each tool, the budget with its reviewed prices, and how the cases are judged.',
            'Click Release draft version, then follow the link to the governed template to run its evaluation, request review, and deploy it.'
          ]
        },
        {
          name: 'Escalate a run to a human',
          steps: [
            'Find the run under Runs.',
            'Click Escalate and confirm — a review case opens.',
            'Follow → Open case to work it in the Cases queue.'
          ]
        }
      ]
    }
  ],
  [
    '/models',
    {
      title: 'Models',
      summary:
        'Predictive models hosted as data (logistic, GBM, expression, or an external endpoint), referenced from a flow’s Predict node.',
      capabilities: [
        'Define a model from a spec to try it in the sandbox.',
        'Validate and approve a model that has lineage; one written by hand serves the sandbox only.',
        'See each model’s owner and drift status at a glance.',
        'Capture a baseline and set a drift (PSI) monitor per model.',
        'Reconcile realized outcomes to immutable decision predictions.',
        'Open Discuss on a model’s row to coordinate changes — @mentions notify.'
      ],
      journeys: [
        {
          name: 'Define a model',
          steps: [
            'Enter a Name and click a starter (logistic, gbm, expression, external) to load a spec.',
            'Edit the Spec (JSON) — the kind and its parameters live in the spec.',
            'Click Define model — a flow’s Predict node can reference it by name, in the sandbox.',
            'The model shows as sandbox only: nothing records where it came from, so it cannot be approved.'
          ]
        },
        {
          name: 'Take a model beyond the sandbox',
          steps: [
            'Give it lineage on Modeling: train it with a governed training job, or register its spec as a signed artifact and click Define model from spec.',
            'On Models, click Governance on its row; the panel names the job or artifact the version came from.',
            'An approver other than the author records independent validation, citing the artifact shown.',
            'The author clicks Request approval; the approver approves with a reason once the artifact is at the production stage.'
          ]
        },
        {
          name: 'Baseline the model and watch drift',
          steps: [
            'Click Drift on the model’s row to expand its drift panel.',
            'Once predictions exist, click Capture baseline — PSI compares later traffic against it.',
            'Set alert PSI > and click Set monitor to alert when drift crosses the threshold.',
            'Read the panel: the PSI value and its label (stable, moderate shift, significant drift), the decile histogram, and ⚠ firing when over threshold.',
            'A label of within sampling noise or too few observations to judge means the PSI is no larger than chance would make it for that many predictions; neither fires an alert.',
            'Under the histogram, Input stability lists each input with its own PSI, the one that has moved furthest first. Hover a pair of bars for that group’s share of applicants at the baseline and now.'
          ]
        },
        {
          name: 'Reconcile ground truth',
          steps: [
            'Click Drift on the model’s row and find Reconcile a realized outcome.',
            'Paste the completed Decision ID and choose the realized binary outcome.',
            'If that decision used this model more than once, enter the Predict node ID shown in its trace; otherwise leave it blank.',
            'Click Record actual — the backend derives the exact probability and model version, then refreshes current-version AUC, accuracy, and Brier score.'
          ]
        }
      ]
    }
  ],
  [
    '/observability',
    {
      title: 'Observability',
      summary:
        'The operational view across flows: service-level objectives and attainment, AI usage and cost, and request tracing.',
      capabilities: [
        'Set a success and latency objective (SLO) per flow and see attainment.',
        'See AI usage and cost by model.',
        'Read how distributed tracing is emitted.'
      ],
      journeys: [
        {
          name: 'Set an objective for a flow',
          steps: [
            'Find the flow’s card under Service-level objectives.',
            'Click Set objective (or Edit objective on a tracked flow).',
            'Enter Success target % and Latency target ms, then click Set objective.'
          ]
        },
        {
          name: 'Read attainment',
          steps: [
            'Each card’s badge reads meeting or breaching.',
            'Compare Success against its target and check how much Error budget is left.',
            'Check Latency against the ≤ ms target; Clear objective stops tracking a flow.'
          ]
        },
        {
          name: 'Track AI spend',
          steps: [
            'Read the AI usage summary: Runs, Prompt tokens, Completion tokens, and Cost.',
            'Scan the per-model table to see which model drives the usage.',
            'If Cost is missing, set INTRAKTIBLE_AI_PRICES to attribute dollar cost — tokens show regardless.'
          ]
        }
      ]
    }
  ],
  [
    '/mrm',
    {
      title: 'Model risk',
      summary:
        'The SR 11-7 / SS1/23 model inventory: every flow, predictive model, and agent with its validation evidence, live monitoring, and open governance gaps. Admin only.',
      capabilities: [
        'See the full inventory of flows, models, and agents in one register.',
        'Review each entry’s validation coverage, drift, and firing monitors.',
        'Identify open governance gaps per entry.',
        'Export the report (CSV or Markdown) for stakeholders.'
      ],
      journeys: [
        {
          name: 'Review governance posture',
          steps: [
            'Read the summary strip: models by kind, Deployed, Unvalidated, and Open issues.',
            'Scan the Issues column — red entries are open gaps; a green ✓ means none.',
            'Check Validation (assertion, eval, and shadow coverage) and Monitoring (PSI, firing monitors, SLO met or breach) per row.',
            'Click an entry’s Model name to open the underlying flow, agent, or model and close the gap.'
          ]
        },
        {
          name: 'Export the report',
          steps: [
            'Click Export CSV for a spreadsheet, or Export Markdown for a document.',
            'The file reflects the inventory at the As of timestamp shown.',
            'Attach it to your validation pack or circulate it to stakeholders.'
          ]
        }
      ]
    }
  ],
  [
    '/fairlending',
    {
      title: 'Fair lending',
      summary:
        'A disparate-impact report over a flow’s recorded decisions: the adverse-impact ratio (the four-fifths rule of the US Equal Credit Opportunity Act, Regulation B) of favorable-outcome rates across a protected-class attribute you name. A screen over real decisions, not a legal conclusion. Admin only.',
      capabilities: [
        'Pick a flow and the input field that encodes the protected class.',
        'Compute each group’s favorable rate and its ratio to the reference group.',
        'See which groups fall below the 0.80 four-fifths threshold, and which are small samples.',
        'Read what was excluded (referred, no disposition, or attribute absent).',
        'Export the report (CSV or Markdown).'
      ],
      journeys: [
        {
          name: 'Screen a flow for disparate impact',
          steps: [
            'Choose the flow and enter the protected-class attribute path (e.g. applicant.gender).',
            'Set the favorable outcome (usually approve) and, optionally, an environment.',
            'Click Run analysis.',
            'Read the verdict: passes, flagged, or insufficient groups.',
            'Scan the table (ordered most-impacted first) for groups with an AIR below 0.80.',
            'Note the Excluded count — it states what the ratio left out.'
          ]
        }
      ]
    }
  ],
  [
    '/compliance',
    {
      title: 'Compliance',
      summary:
        'The compliance officer’s home: the tenant’s regulatory work in one view — the adverse-action 30-day queue, the human-review audit trail (Article 22 of the EU General Data Protection Regulation), the lawful-basis overview, and, for admins, data-governance holds and retention. Cards degrade per role.',
      capabilities: [
        'See declined decisions awaiting their notice under the US Equal Credit Opportunity Act (Regulation B), with the 30-day clock and overdue rows flagged.',
        'Read the audit trail of automated declines a person reviewed — upheld or overturned.',
        'Review the lawful basis recorded across subjects, broken down by basis, with withdrawn and expiring counts.',
        'For admins: the retention window, active legal holds, and count of crypto-shredded subjects.'
      ],
      journeys: [
        {
          name: 'Work the 30-day adverse-action queue',
          steps: [
            'Open Compliance and read the Notices pending tile — the count and how many are past 30 days.',
            'Scan the Adverse-action queue card; a row with a red age is past the 30-day clock.',
            'Follow a decision link to its page and record the notice as issued.',
            'Return; the queue shrinks as notices are served.'
          ]
        }
      ]
    }
  ],
  [
    '/keys',
    {
      title: 'API keys',
      summary:
        'Issue and manage the API keys that authenticate calls to the decision API. Admin only.',
      capabilities: [
        'Create a key scoped to an environment (sandbox, staging, production, or any) and a role, for an actor who is a member of the workspace.',
        'Rotate a key (the old secret keeps working for an hour) or revoke it.',
        'See each key’s scope, role, and status.',
        'Copy a ready-made curl command for the decision API.'
      ],
      journeys: [
        {
          name: 'Mint a key and call the API',
          steps: [
            'Set Name and Actor, pick a Role and Scope, and optionally an expiry. The actor must hold a membership of this workspace at or above the role (grant one under Tenancy).',
            'Click Create key — the secret is shown once.',
            'Click Copy in the revealed-secret box; the secret is stored hashed and cannot be retrieved again.',
            'Use the curl command shown (also under How you’ll call the decision API): X-Api-Key against /v1/flows/{slug}/{env}/decide.'
          ]
        },
        {
          name: 'Rotate a key',
          steps: [
            'Click Rotate on the key’s row.',
            'Copy the new secret from the one-time box.',
            'Swap it into callers — the previous secret keeps working until the timestamp shown (a one-hour grace).'
          ]
        },
        {
          name: 'Revoke a key',
          steps: [
            'Click Revoke on the key’s row.',
            'Its Status flips to revoked and calls with it fail immediately.',
            'Mint a replacement if a service still needs access.'
          ]
        }
      ]
    }
  ],
  [
    '/providers',
    {
      title: 'Providers',
      summary:
        'A provider is the governed name a flow or an agent fetches through. Each version binds one connector definition per environment. An environment is served only by a version that is bound, tested there, independently approved, and deployed.',
      capabilities: [
        'Install a provider version with a response schema, a conformance fixture, and a timeout, retry, circuit-breaker, and cost contract.',
        'Bind a connector definition per environment and run the conformance test against it.',
        'Approve a tested version as an independent checker (four-eyes).',
        'Deploy, pause, resume, and retire per environment; a paused or retired provider refuses the next fetch.',
        'Read fetch health: served, failed, and refused counts, latency, and cost for every reference.'
      ],
      journeys: [
        {
          name: 'Install and deploy a provider',
          steps: [
            'Fill Name, Connector type, Description, Response schema, and Conformance fixture under Install a provider version, then click Install version.',
            'In the environment’s row click Bind, choose the connector definition, and confirm.',
            'Click Test; the row shows whether the response satisfied the schema.',
            'A different user clicks Approve this version and gives a reason.',
            'Click Deploy in the environment’s row. Flows and agents fetching the provider’s name are now served there.'
          ]
        },
        {
          name: 'Pause, move, and retire',
          steps: [
            'Click Pause in an environment’s row and give a reason; the next fetch there is refused and counted under Refused in Fetch health.',
            'Click Resume to serve again.',
            'Install, bind, test, and approve a newer version, then click Move … here to serve the environment from it.',
            'Click Retire to take a version out of an environment for good.'
          ]
        }
      ]
    }
  ],
  [
    '/deliveries',
    {
      title: 'Deliveries',
      summary:
        'A channel is an endpoint the platform sends to. Alerts are broadcast to active channels; a named channel also takes durable deliveries, which are retried, dead-lettered at the attempt limit, and marked delivered only by a signed provider receipt.',
      capabilities: [
        'Add a channel with a name, an endpoint, an optional receipt key, and an attempt limit.',
        'Pause and resume a channel, or retire it for good.',
        'Follow each delivery: every attempt, the endpoint’s answer, and the provider’s signed receipt.',
        'Redrive a delivery that was dead-lettered or that its provider reported failed.'
      ],
      journeys: [
        {
          name: 'Send an adverse-action notice through a channel',
          steps: [
            'Under Add a channel, fill Name and Endpoint URL (and the provider’s Receipt key, if it signs receipts), then click Add channel.',
            'Open a declined decision, choose “send through a channel” and the channel, then click Issue and send.',
            'Back on Deliveries, the notice shows as accepted once the endpoint answers, and delivered once the provider’s receipt verifies.'
          ]
        },
        {
          name: 'Handle an endpoint that is down',
          steps: [
            'A delivery stays pending while its attempts fail; each attempt and its error is listed on the delivery.',
            'Click Pause on the channel to hold its deliveries during maintenance, then Resume.',
            'A delivery that used all its attempts is dead-lettered with the reason. Click Redrive to open a new delivery of the same bytes.'
          ]
        }
      ]
    }
  ],
  [
    '/packs',
    {
      title: 'Solution packs',
      summary:
        'Versioned bundles of flows. Installing one publishes nothing: each flow arrives as a draft with a changeset in review, and goes live when someone else approves and publishes it.',
      capabilities: [
        'Install a first-party pack that ships with the server.',
        'Register a published pack; it is accepted only when its signature verifies against a publisher key the operator configured.',
        'Preview an upgrade or rollback: what it would change, and what was edited in the workspace since the pack shipped the flow.',
        'See where each proposed flow stands: in review, approved, or published.',
        'Retire a pack to stop tracking it; its flows and their history are left as they are.'
      ],
      journeys: [
        {
          name: 'Install a first-party pack',
          steps: [
            'Under First-party packs, click Install on a pack.',
            'The card lists each flow with its changeset state; click a flow to open it in the builder.',
            'A different user approves the changeset and clicks Publish reviewed version.',
            'Back here, the flow shows as published.'
          ]
        },
        {
          name: 'Register and upgrade a published pack',
          steps: [
            'Check the publisher is listed under Register a published pack.',
            'Paste the signed pack document and click Register pack.',
            'Click Install, Upgrade to, or Roll back to on a version to see its plan.',
            'Read the proposed changes and any workspace edits it would replace, then confirm.'
          ]
        }
      ]
    }
  ],
  [
    '/tenancy',
    {
      title: 'Tenant administration',
      summary:
        'Organizations, their workspaces, and who may act in each. It is enforced: a suspended organization, workspace or membership is refused on its next request, and a quota at its limit refuses the metered work. The operator sees every organization; administrators see their own.',
      capabilities: [
        'Create an organization; its first administrator key is shown exactly once.',
        'Suspend, resume, or delete an organization or a workspace. A suspended one refuses every request and holds its queued work; a deleted one’s keys and sessions stop, and its key is never reused.',
        'Set quotas for workspaces, decisions per UTC month, and model artifacts, and read usage against them.',
        'Grant, suspend, resume, re-role, and revoke memberships. A credential acts with the lower of its own role and its membership’s; the last active administrator is protected.',
        'Bind a sign-on provider’s email domain to a workspace, so a first sign-on grants the membership.'
      ],
      journeys: [
        {
          name: 'Create an organization',
          steps: [
            'As the deployment’s operator, fill Key, Display name, and First administrator under Create organization.',
            'Click Create & mint admin key.',
            'Copy the revealed admin key id and secret — they are shown once and cannot be retrieved again.',
            'Use that key to manage the new organization’s workspaces and memberships.'
          ]
        },
        {
          name: 'Suspend and resume a workspace',
          steps: [
            'Click Suspend on an active workspace and give the reason.',
            'Every request from that workspace’s keys and sessions is now refused with workspace_suspended, and its scheduled and queued work does not run.',
            'Click Resume to admit it again; held work continues.'
          ]
        },
        {
          name: 'Set a quota and read usage',
          steps: [
            'Select the organization or workspace and enter its limits; 0 is no limit.',
            'Click Set quotas. A workspace is held to its own limit and to its organization’s.',
            'The meters show the current UTC month’s decisions and the artifacts that exist. A quota at its limit answers 429 quota_exhausted, and the first refusal at each limit is recorded.'
          ]
        },
        {
          name: 'Manage a membership',
          steps: [
            'Select an organization, then a workspace.',
            'Under Grant membership, enter the actor and pick a role, then Grant. An API key can only be minted for a member, at or below the membership’s role.',
            'Change a member’s role in the table, or Suspend and Resume them. A suspended member’s sessions and keys are refused until resumed.',
            'Revoke ends the membership; the last active administrator cannot be revoked (grant another first). A member the identity provider deprovisioned is re-admitted by an administrator, not by signing on again.'
          ]
        },
        {
          name: 'Bind a sign-on domain',
          steps: [
            'As the operator, select the organization and open Sign-on bindings.',
            'Enter the provider’s configured name and an email domain, and choose the workspace and default role.',
            'Click Bind. A user of that provider with a verified address in the domain lands in that workspace, and their first sign-on grants the membership.'
          ]
        }
      ]
    }
  ],
  [
    '/audit',
    {
      title: 'Audit log',
      summary:
        'The immutable event trail for the workspace — who did what, when. Filters are shareable via the URL. Admin only.',
      capabilities: [
        'Filter by stream, type, actor, resource, and time; the filter lives in the URL.',
        'Expand any event to its JSON payload; include or hide per-node decision steps.',
        'Export the matching rows to CSV.',
        'Manage API tokens and PII masking from the same page.'
      ],
      journeys: [
        {
          name: 'Filter the trail',
          steps: [
            'Set any of stream, actor, event type, resource id, and a from / to time.',
            'Node steps are hidden by default; untick Hide node steps to include per-node decision.run.node_evaluated events.',
            'Click Apply — the filter is written to the URL, so the view is shareable and bookmarkable.',
            'Page through the matches with ← Prev / Next →.'
          ]
        },
        {
          name: 'Inspect an event',
          steps: [
            'Find the row: When, Actor, Stream, Event.',
            'Click view under Details to expand the JSON payload.',
            'Untick Hide node steps (hidden by default) to see a decision’s node-by-node evaluation as individual events.'
          ]
        },
        {
          name: 'Export to CSV',
          steps: [
            'Apply the filter you want to export.',
            'Click CSV — the download matches the applied filter, not just the visible page.',
            'Open audit.csv — one row per event with its payload.'
          ]
        },
        {
          name: 'Manage API tokens here',
          steps: [
            'Open the API tokens panel.',
            'Set name, actor, role, scope, and an optional expiry, then click Create token; copy the one-time secret.',
            'Rotate or Revoke a token from its row; its Audit link filters the trail to that token’s actor.'
          ]
        }
      ]
    }
  ],
  [
    '/me',
    {
      title: 'My account',
      summary:
        'Review the identity and access role assigned to this browser session, then sign out when you are finished.',
      capabilities: [
        'See the current identity, role, organization, and workspace.',
        'End this application session and return to sign in.'
      ],
      journeys: [
        {
          name: 'Review your access',
          steps: [
            'Open My account from the account menu in the header.',
            'Review the identity, role, organization, and workspace shown for this session.',
            'Click Sign out to end the application session.'
          ]
        }
      ]
    }
  ],
  [
    '/legacy',
    {
      title: 'Retired paths',
      summary:
        'What this workspace still runs on a path that has been replaced. Nothing listed has stopped; the stricter rule applies the next time it is deployed or approved.',
      capabilities: [
        'See each deployment split, live AI node on a registry draft, and model without lineage, with its owner.',
        'Read what keeps working, what the next deployment or approval will be refused, and the step that replaces it.',
        'Follow the link to where the step starts; an entry leaves the list when the step is taken.'
      ],
      journeys: [
        {
          name: 'Clear an entry',
          steps: [
            'Find your entries by the owner shown on each.',
            'Read What to do, then follow the link beside it: experiments for a split, the agent for a registry draft, modeling for a model.',
            'Take the step there, then return and click Reload — the entry is gone.'
          ]
        }
      ]
    }
  ],
  [
    '/login',
    {
      title: 'Sign in',
      summary:
        'Exchange an API key for a session cookie; the rest of the UI authenticates with that cookie.',
      capabilities: [
        'Enter an API key and click Sign in — you land on the dashboard.',
        'Sign in with a configured SSO provider from the buttons below the form.'
      ]
    }
  ]
]);

// helpFor resolves the guide content for a route id (or undefined when none).
export function helpFor(routeId: string | null | undefined): PageHelp | undefined {
  return routeId ? HELP.get(routeId) : undefined;
}

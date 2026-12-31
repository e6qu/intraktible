<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
  import MonitorPanel from './MonitorPanel.svelte';
  import TestBench from './TestBench.svelte';
  import DeployPanel from './DeployPanel.svelte';
  import NodeConfig from './NodeConfig.svelte';
  import CopilotPanel from './CopilotPanel.svelte';
  import { page } from '$app/state';
  import { beforeNavigate } from '$app/navigation';
  import {
    SvelteFlow,
    Background,
    Controls,
    MiniMap,
    SelectionMode,
    type Node,
    type Edge,
    type Connection
  } from '@xyflow/svelte';
  import '@xyflow/svelte/dist/style.css';
  import {
    getFlow,
    getDecision,
    listDecisions,
    flowNodeStats,
    flowCoverage,
    type Coverage,
    createDraft,
    listDrafts,
    getDraft,
    saveDraft,
    rebaseDraft,
    listDraftRevisions,
    archiveDraft,
    renewDraftPresence,
    listDraftPresence,
    createChangeSet,
    listChangeSets,
    getChangeSetDiff,
    checkChangeSet,
    submitChangeSet,
    reviewChangeSet,
    publishChangeSet,
    listReusableComponents,
    updateFlow,
    copilotExplain,
    decide,
    exportFlow,
    exportAuthoringDraft,
    exportDecision,
    getFlowMetrics,
    listSchedules,
    type ScheduledDeploy,
    type ExportFormat,
    type DecideResult,
    type Flow,
    type FlowMetrics,
    type GraphNode,
    type GraphEdge,
    type AuthoringDraft,
    type DraftRevision,
    type DraftPresence,
    type ChangeSet,
    type SemanticDifference,
    type ReusableComponent,
    type Environment,
    ApiError,
    DraftConflictError
  } from '#lib/api';
  import { toast } from '#lib/toast';
  import { appHref } from '#lib/paths';
  import { diffGraphs, diffIsEmpty } from '#lib/diff';
  import { layoutLanes, type XY } from '#lib/layout';
  import { theme } from '#lib/theme';
  import Icon from '#lib/Icon.svelte';
  import Skeleton from '#lib/Skeleton.svelte';
  import FlowBridge from '#lib/FlowBridge.svelte';
  import Badge from '#lib/Badge.svelte';
  import Hint from '#lib/Hint.svelte';
  import CodeSnippet from '#lib/CodeSnippet.svelte';
  import { statusTone, dispositionTone } from '#lib/badge';
  import CommentThread from '#lib/CommentThread.svelte';
  import RelativeTime from '#lib/RelativeTime.svelte';
  import FlowNode from '#lib/FlowNode.svelte';
  import BpmnNode from '#lib/BpmnNode.svelte';
  import LaneBand from '#lib/LaneBand.svelte';
  import {
    nodeSummary,
    telemetrySummary,
    nodeTypeLabel,
    NODE_TYPES,
    type NodeType
  } from '#lib/nodevis';
  import { cleanConfig, addUniqueEdge } from '#lib/nodeconfig';
  import { roleAtLeast } from '#lib/roles';
  import {
    ENVIRONMENTS,
    STRUCTURED,
    msg,
    sampleValue,
    type EditNode,
    type SchemaProp
  } from './shared';
  import { user } from '#lib/session';

  // API calls authenticate via the session cookie (empty key -> no X-Api-Key header).
  const key = '';
  let flow = $state<Flow | null>(null);
  let error = $state('');
  let loading = $state(true);
  let metrics = $state<FlowMetrics | null>(null);
  let metricsError = $state('');

  // loadMetrics fetches the flow's analytics roll-up. A real empty roll-up is a
  // successful zero-valued response; a failed read must stay visibly distinct.
  async function loadMetrics() {
    const requested = flowId;
    metricsError = '';
    try {
      const m = await getFlowMetrics(key, flowId);
      if (flowId !== requested) return; // dropped: a newer flow loaded mid-request
      metrics = m;
    } catch (e) {
      if (flowId === requested) {
        metrics = null;
        metricsError = msg(e);
      }
    }
  }

  // automation rate from the policy disposition breakdown: auto-handled
  // (approve+decline) over the total dispositioned decisions.
  const automation = $derived.by(() => {
    const d = metrics?.by_disposition;
    if (!d) return null;
    const auto = (d.approve ?? 0) + (d.decline ?? 0);
    const refer = d.refer ?? 0;
    const total = auto + refer;
    return total ? { auto, refer, rate: Math.round((auto / total) * 100) } : null;
  });

  // Engine-level editor model (the source of truth) and its Svelte Flow render.
  let editNodes = $state<EditNode[]>([]);
  let editEdges = $state<GraphEdge[]>([]);
  let draft = $state<AuthoringDraft | null>(null);
  let draftTitle = $state('');
  let draftRevisions = $state<DraftRevision[]>([]);
  let collaborators = $state<DraftPresence[]>([]);
  let presenceError = $state('');
  let saveState = $state<'saved' | 'unsaved' | 'saving' | 'conflict' | 'error'>('saved');
  let saveError = $state('');
  let conflict = $state<{ remote: AuthoringDraft; localRevision: number } | null>(null);
  const conflictComparison = $derived.by(() => {
    const activeConflict = conflict;
    if (!activeConflict) return null;
    const base = draftRevisions.find(
      (revision) => revision.revision === activeConflict.localRevision
    );
    const localGraph = currentGraph();
    return {
      base,
      baseToLocal: base ? diffGraphs(base.graph, localGraph) : null,
      baseToRemote: base ? diffGraphs(base.graph, activeConflict.remote.graph) : null,
      remoteToLocal: diffGraphs(activeConflict.remote.graph, localGraph)
    };
  });
  let changesets = $state<ChangeSet[]>([]);
  let changeSetDiffs = $state(new Map<string, SemanticDifference[]>());
  let reusableComponents = $state<ReusableComponent[]>([]);
  let requestingReview = $state(false);
  let reviewAssignees = $state('');
  let reviewEvidence = $state('');
  let reviewBusy = $state('');
  let reviewReason = $state('');
  let archiveConfirm = $state(false);
  let archiveBusy = $state(false);
  let restoreBusy = $state(0);
  // The version's input schema is preserved across edits and republishes (the
  // builder edits the graph, not the schema) and can be brought in by an import.
  let inputSchema = $state<unknown>(undefined);
  let importText = $state('');
  let counter = $state(0);
  let selectedId = $state<string | null>(null);
  // The selected EDGE, as its index into editEdges (canvas edge ids are `e<i>`).
  // Node and edge selection are mutually exclusive — one inspector at a time.
  let selectedEdgeIdx = $state<number | null>(null);
  function selectNode(id: string | null) {
    selectedId = id;
    selectedEdgeIdx = null;
  }
  function selectEdge(i: number) {
    selectedEdgeIdx = i;
    selectedId = null;
  }
  let nodes = $state.raw<Node[]>([]);
  let edges = $state.raw<Edge[]>([]);
  let canvasView = $state<'cards' | 'bpmn'>('cards');
  // The canvas is the center stage: the node RAIL (left, always visible) is the
  // primary add path — click a type, the node lands by the selection and its
  // inspector opens. The fuller tools panel (typed add, node list, edge editor)
  // stays behind the toolbar toggle so the board starts unobstructed.
  const TOOLS_OPEN_KEY = 'intraktible-tools-open';
  let panelOpen = $state(
    typeof localStorage !== 'undefined' && localStorage.getItem(TOOLS_OPEN_KEY) === '1'
  );
  function togglePanel() {
    panelOpen = !panelOpen;
    if (typeof localStorage !== 'undefined')
      localStorage.setItem(TOOLS_OPEN_KEY, panelOpen ? '1' : '0');
  }
  // The design window has three sizes: board (the default, most of the viewport),
  // focus (a full-viewport takeover for pure design work, Esc exits), and collapsed
  // (a slim bar, so the workflow panels below get the whole page). Persisted so a
  // configure-heavy session stays collapsed across flows.
  type CanvasMode = 'board' | 'focus' | 'collapsed';
  const CANVAS_MODE_KEY = 'intraktible-canvas-mode';
  function storedCanvasMode(): CanvasMode {
    if (typeof localStorage === 'undefined') return 'board';
    const m = localStorage.getItem(CANVAS_MODE_KEY);
    return m === 'collapsed' ? 'collapsed' : 'board'; // focus is per-visit, never restored
  }
  let canvasMode = $state<CanvasMode>(storedCanvasMode());
  function setCanvasMode(m: CanvasMode) {
    canvasMode = m;
    if (typeof localStorage !== 'undefined') localStorage.setItem(CANVAS_MODE_KEY, m);
  }
  // Keyboard: Esc leaves focus mode; f toggles focus; t toggles the tools panel.
  // Window-level (the canvas div only sees keys when focus sits inside it), and
  // inert while the user is typing in any field.
  function typingIn(e: KeyboardEvent): boolean {
    const el = e.target as HTMLElement | null;
    return Boolean(
      el && (el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName))
    );
  }
  function onCanvasKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && canvasMode === 'focus') {
      e.preventDefault();
      setCanvasMode('board');
      return;
    }
    // Escape closes an open node/edge inspector (clearing the selection) even when a
    // field inside it holds focus — otherwise a mouse is the only way to dismiss it.
    // Checked before the typing guard for that reason.
    if (e.key === 'Escape' && (selectedId !== null || selectedEdgeIdx !== null)) {
      e.preventDefault();
      selectNode(null);
      return;
    }
    if (typingIn(e) || e.metaKey || e.ctrlKey || e.altKey || !flow) return;
    // The tool/mode shortcuts (f/t/v/h) fire only when the canvas surface is the
    // active area — otherwise reading the Deploy/Monitor panel and pressing 'f'
    // would yank the user into a full-viewport canvas takeover. The canvas pane
    // isn't focusable, so a click on it lands focus on the neutral page landmark
    // (#main, tabindex=-1); treat that — like the body or the canvas subtree — as
    // on-canvas. Focus on an actual control inside a panel is what we suppress.
    const active = document.activeElement;
    const onCanvas =
      active === null ||
      active === document.body ||
      active.id === 'main' ||
      active.closest('[data-testid="flow-canvas"]') !== null;
    if (!onCanvas) return;
    if (e.key === 'f') {
      e.preventDefault();
      setCanvasMode(canvasMode === 'focus' ? 'board' : 'focus');
    } else if (e.key === 't' && canvasMode !== 'collapsed') {
      e.preventDefault();
      togglePanel();
    } else if (e.key === 'v') {
      e.preventDefault();
      tool = 'select';
    } else if (e.key === 'h') {
      e.preventDefault();
      tool = 'pan';
    }
  }
  // The active pointer tool, Miro-style: SELECT (left-drag marquee-selects;
  // middle/right-drag pans) or PAN (left-drag moves the board). v / h switch.
  let tool = $state<'select' | 'pan'>('select');
  // The SvelteFlow instance API, registered by the FlowBridge child — the drop
  // handler needs screenToFlowPosition to land a dragged type under the cursor.
  let flowApi = $state<{
    screenToFlowPosition: (p: { x: number; y: number }) => { x: number; y: number };
  } | null>(null);
  function onRailDragStart(e: DragEvent, t: NodeType) {
    e.dataTransfer?.setData('application/x-intraktible-node-type', t);
    if (e.dataTransfer) e.dataTransfer.effectAllowed = 'copy';
  }
  function onCanvasDrop(e: DragEvent) {
    const t = e.dataTransfer?.getData('application/x-intraktible-node-type') as NodeType | '';
    if (!t || !flowApi) return;
    e.preventDefault();
    foldPositions();
    const id = `n${++counter}`;
    const pos = flowApi.screenToFlowPosition({ x: e.clientX, y: e.clientY });
    editNodes = [...editNodes, { id, type: t, name: '', config: '', pos }];
    selectNode(id);
    clearTelemetry();
    syncCanvas();
  }
  // The canvas is the always-visible primary surface (floated to the top via CSS
  // order); the operational panels live behind tabs so the page is no longer one
  // endless scroll. Default to Test — the most common post-edit action.
  type Tab = 'test' | 'deploy' | 'monitor' | 'discuss' | 'copilot';
  const TAB_IDS: Tab[] = ['test', 'deploy', 'monitor', 'discuss', 'copilot'];
  // Honour a ?tab= deep link (e.g. an approver following a "review this deploy" link
  // lands directly on the Deploy tab), falling back to Test.
  function tabFromUrl(): Tab {
    const t = page.url.searchParams.get('tab') as Tab | null;
    return t && TAB_IDS.includes(t) ? t : 'test';
  }
  let tab = $state<Tab>(tabFromUrl());
  let tabbarEl = $state<HTMLElement | null>(null);
  // Switching panels scrolls the tabbar to the top of the view: with a tall board
  // above, the freshly opened panel was otherwise below the fold and a click
  // appeared to do nothing.
  function selectTab(t: Tab) {
    tab = t;
    // The error banner is a page-load failure; a stale one must not bleed across tabs.
    error = '';
    tabbarEl?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }
  const TABS: { id: Tab; label: string; hint: string }[] = [
    {
      id: 'test',
      label: 'Test & analyze',
      hint: 'Test runs, backtests, what-if, assertions, coverage, batch decide'
    },
    {
      id: 'deploy',
      label: 'Deploy & versions',
      hint: 'Deployments per environment, four-eyes requests, schedules, version diff, grants'
    },
    {
      id: 'monitor',
      label: 'Monitors',
      hint: 'Thresholds over live metrics + drift, with webhook alerts'
    },
    { id: 'discuss', label: 'Discussion', hint: 'Comment thread on this flow' },
    { id: 'copilot', label: 'Copilot', hint: 'Explain, improve, or generate the flow with AI' }
  ];
  // Typed cards and BPMN notation are alternate skins over the same flow model;
  // labelled backdrops still render as swimlanes.
  const nodeTypes = { flow: FlowNode, bpmn: BpmnNode, lane: LaneBand };
  // node id → last test-run output summary, shown on the card; cleared on edits
  // (a structure/config change makes the prior run's per-node output stale).
  let nodeTelemetry = $state(new Map<string, string>());
  // Bumped on every edit (clearTelemetry runs on edit): the loadTelemetry retry loop
  // spans ~1s, and an edit during that window changes the graph, so a late retry
  // would repaint the previous run's outputs onto the now-changed canvas.
  // loadTelemetry captures this and abandons if it changed — the flowId guard, for edits.
  let telemetryGen = 0;
  function clearTelemetry() {
    telemetryGen++;
    if (nodeTelemetry.size > 0) nodeTelemetry = new Map();
  }

  // --- Decision intelligence: heatmap, replay, coverage ---
  // Heatmap: node id -> traversal stats over recorded decisions.
  let nodeHeat = $state(new Map<string, { count: number; pct: number }>());
  let heatOn = $state(false);
  let heatBusy = $state(false);
  let heatTotal = $state(0);
  // Replay: node id -> its role on the decision path currently being stepped through.
  let replayState = $state(new Map<string, 'head' | 'trail'>());
  let replaying = $state(false);
  // Coverage / red-team report for the published graph.
  let coverageReport = $state<Coverage | null>(null);
  let coverageBusy = $state(false);

  async function toggleHeat() {
    if (heatOn) {
      heatOn = false;
      syncCanvas();
      return;
    }
    heatBusy = true;
    try {
      const s = await flowNodeStats(key, flowId);
      nodeHeat = new Map(s.nodes.map((n) => [n.node_id, { count: n.count, pct: n.pct }]));
      heatTotal = s.total;
      heatOn = true;
      syncCanvas();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      heatBusy = false;
    }
  }

  const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
  // Replay the most recent recorded decision for this flow by lighting its node path,
  // one step at a time, so the decision's route is visible on the canvas.
  async function replayLatest() {
    if (replaying) return;
    const requested = flowId; // abandon the animation if sibling navigation swaps the flow
    replaying = true;
    try {
      const recent = (await listDecisions(key)).filter(
        (d) => d.flow_id === requested && (d.nodes?.length ?? 0) > 0
      );
      if (flowId !== requested) return;
      const d = recent[0];
      if (!d) {
        toast.error('No recorded decisions to replay for this flow yet.');
        return;
      }
      const path = (d.nodes ?? []).map((n) => n.node_id);
      for (let i = 0; i < path.length; i++) {
        if (flowId !== requested) return;
        const m = new Map<string, 'head' | 'trail'>();
        for (const nodeId of path.slice(0, i)) m.set(nodeId, 'trail');
        const head = path.at(i);
        if (head === undefined) throw new Error('replay path changed during playback');
        m.set(head, 'head');
        replayState = m;
        syncCanvas();
        await sleep(480);
      }
      await sleep(900);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      replayState = new Map();
      replaying = false;
      syncCanvas();
    }
  }

  async function runCoverage() {
    if (coverageBusy) return;
    coverageBusy = true;
    try {
      if (!previewMocksValid) throw new Error('Dependency mocks must be a valid JSON object.');
      coverageReport = await flowCoverage(key, flowId, {
        runs: 300,
        mock_data: JSON.parse(previewMocks) as Record<string, unknown>
      });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e));
    } finally {
      coverageBusy = false;
    }
  }

  let newType = $state<NodeType>('input');
  let edgeFrom = $state('');
  let edgeTo = $state('');
  let edgeBranch = $state('');

  // Default the test run to sandbox — you'd never test directly against production,
  // and it keeps experimental runs out of the production decisions/cases surfaces.
  let env = $state<Environment>('sandbox');
  const testVersion = $derived.by(() => {
    if (!flow || flow.versions.length === 0) return 0;
    const deployed =
      Object.entries(flow.deployments ?? {}).find(([environment]) => environment === env)?.[1]
        .version ?? 0;
    return deployed || (env === 'sandbox' ? flow.latest : 0);
  });
  let dataText = $state('{}');
  let previewMocks = $state('{}');
  let decisionIdempotencyKey = $state('');
  let decisionBusinessReference = $state('');
  let decisionCorrelationID = $state('');
  let decisionMetadata = $state('{}');
  let decisionTimeoutMS = $state(5_000);
  // Live JSON validity for the test-run input, and a one-click skeleton built from
  // the flow's input schema so you don't have to hand-write the shape.
  const dataValid = $derived.by(() => {
    try {
      JSON.parse(dataText);
      return true;
    } catch (_parseError) {
      return false;
    }
  });
  const previewMocksValid = $derived.by(() => {
    try {
      const parsed: unknown = JSON.parse(previewMocks);
      return typeof parsed === 'object' && parsed !== null && !Array.isArray(parsed);
    } catch (_parseError) {
      return false;
    }
  });
  const decisionMetadataValid = $derived.by(() => {
    try {
      const parsed: unknown = JSON.parse(decisionMetadata);
      return typeof parsed === 'object' && parsed !== null && !Array.isArray(parsed);
    } catch (_parseError) {
      return false;
    }
  });
  const decisionTimeoutValid = $derived(
    Number.isInteger(decisionTimeoutMS) && decisionTimeoutMS >= 0 && decisionTimeoutMS <= 120_000
  );
  const hasInputSchema = $derived(
    Boolean((inputSchema as { properties?: Record<string, SchemaProp> } | undefined)?.properties)
  );
  function sampleFromSchema() {
    const props = (inputSchema as { properties?: Record<string, SchemaProp> } | undefined)
      ?.properties;
    if (!props) return; // unreachable: the button is disabled without a schema
    // Build via fromEntries (no dynamic-key writes — keeps the security lint clean).
    const obj = Object.fromEntries(Object.entries(props).map(([k, p]) => [k, sampleValue(p)]));
    dataText = JSON.stringify(obj, null, 2);
  }
  let entityType = $state('');
  let entityID = $state('');
  // The exact API call this test run is — so a developer can copy/paste the same
  // decision against the deployed flow (the "API-first" claim, shown not just stated).
  const apiSnippet = $derived.by(() => {
    try {
      const body = JSON.stringify({ data: JSON.parse(dataText) });
      return [
        `curl -X POST https://YOUR_HOST/v1/flows/${flow?.slug ?? flowId}/${env}/decide \\`,
        `  -H "X-Api-Key: YOUR_API_KEY" \\`,
        `  -H "Content-Type: application/json" \\`,
        `  -d '${body}'`
      ].join('\n');
    } catch (_parseError) {
      return '# Fix the invalid JSON in Test input before copying this API request.';
    }
  });
  let result = $state('');

  // Derive from the route param so navigating between sibling flows reloads.
  const flowId = $derived(page.params.flowId ?? '');
  const selected = $derived(editNodes.find((n) => n.id === selectedId) ?? null);
  // Existing lane names, for the lane-input autocomplete.
  const laneNames = $derived([
    ...new Set(editNodes.map((n) => n.lane).filter(Boolean))
  ] as string[]);

  // Canvas sync is explicit, not a reactive $effect over editNodes: a reactive
  // rebuild re-ran auto-layout on every edit, so adding/editing a node shoved the
  // others around. Instead each node keeps its own saved position (pos), drags are
  // folded back before any rebuild, and auto-layout only fills nodes that have no
  // position yet (a freshly loaded positionless graph) or runs on explicit Relax.
  function foldPositions() {
    const live = new Map(nodes.map((n) => [n.id, n.position]));
    editNodes = editNodes.map((n) => {
      const p = live.get(n.id);
      return p ? { ...n, pos: { x: p.x, y: p.y } } : n;
    });
  }
  // cardSummary is nodeSummary for most nodes, but a split's branch count lives in
  // its outgoing edges (the builder models branches as labelled edges, not a config
  // key), so it is computed here rather than from the node config.
  function cardSummary(n: { id: string; type: string; config: string }): string {
    if (n.type === 'split') {
      const count = editEdges.filter((e) => e.from === n.id).length;
      return count ? `${count} branch${count === 1 ? '' : 'es'}` : 'branch';
    }
    return nodeSummary(n.type, n.config);
  }

  function syncCanvas() {
    foldPositions();
    const { pos: auto } = layoutLanes(editNodes, editEdges);
    const flowNodeType = canvasView === 'bpmn' ? 'bpmn' : 'flow';
    const flowNodes = editNodes.map((n) => ({
      id: n.id,
      type: flowNodeType,
      position: n.pos ?? auto.get(n.id) ?? { x: 0, y: 0 },
      data: {
        type: n.type,
        name: n.name || n.id,
        summary: cardSummary(n),
        telemetry: nodeTelemetry.get(n.id),
        heat: heatOn ? (nodeHeat.get(n.id) ?? { count: 0, pct: 0 }) : undefined,
        replay: replayState.get(n.id)
      }
    }));
    // Lane backdrops are drawn (behind the cards) only when more than one lane is
    // in use, sized to the actual positions so they hold even after free dragging.
    nodes = [...laneBackdrops(flowNodes), ...flowNodes];
    edges = editEdges.map((e, i) => ({
      id: `e${i}`,
      source: e.from,
      target: e.to,
      label: e.branch
    }));
  }
  const LANE_NODE_W = 180;
  const LANE_NODE_H = 70;
  const LANE_INSET = 18;
  function laneBackdrops(flowNodes: Node[]): Node[] {
    const laneOf = new Map(editNodes.map((n) => [n.id, n.lane || 'Main']));
    if (new Set(laneOf.values()).size < 2) return []; // no lanes in use → no clutter
    const order: string[] = [];
    const box = new Map<string, { x0: number; y0: number; x1: number; y1: number }>();
    for (const fn of flowNodes) {
      const lane = laneOf.get(fn.id) ?? 'Main';
      const { x, y } = fn.position;
      const b = box.get(lane);
      if (!b) {
        box.set(lane, { x0: x, y0: y, x1: x + LANE_NODE_W, y1: y + LANE_NODE_H });
        order.push(lane);
      } else {
        b.x0 = Math.min(b.x0, x);
        b.y0 = Math.min(b.y0, y);
        b.x1 = Math.max(b.x1, x + LANE_NODE_W);
        b.y1 = Math.max(b.y1, y + LANE_NODE_H);
      }
    }
    return order.map((lane) => {
      const b = box.get(lane) as { x0: number; y0: number; x1: number; y1: number };
      const width = b.x1 - b.x0 + LANE_INSET * 2;
      const height = b.y1 - b.y0 + LANE_INSET * 2 + 8;
      return {
        id: `lane:${lane}`,
        type: 'lane',
        position: { x: b.x0 - LANE_INSET, y: b.y0 - LANE_INSET - 8 },
        draggable: false,
        selectable: false,
        connectable: false,
        zIndex: -1,
        data: { label: lane, width, height }
      };
    });
  }
  // Relax: adopt the lane-aware auto-layout for every node (the only thing that
  // moves nodes the user already placed — and only when they ask for it).
  function relax() {
    const { pos } = layoutLanes(editNodes, editEdges);
    editNodes = editNodes.map((n) => ({ ...n, pos: pos.get(n.id) ?? n.pos }));
    syncCanvas();
  }
  function setCanvasView(view: 'cards' | 'bpmn') {
    if (canvasView === view) return;
    canvasView = view;
    syncCanvas();
  }

  function useAuthoringGraph(graph: { nodes: GraphNode[]; edges: GraphEdge[] }, schema?: unknown) {
    editNodes = graph.nodes.map((n) => ({
      id: n.id,
      type: n.type as NodeType,
      name: n.name ?? '',
      config: n.config === undefined ? '' : JSON.stringify(n.config),
      pos: n.position,
      lane: n.lane
    }));
    editEdges = graph.edges.map((e) => ({ from: e.from, to: e.to, branch: e.branch }));
    inputSchema = schema;
    counter = editNodes.length;
    syncCanvas();
  }

  async function load() {
    error = '';
    loading = true;
    // Capture the flow this load is for; sibling navigation changes flowId while a
    // request is in flight, and a stale response must not clobber the new flow's
    // editor/canvas state (last-write-wins race).
    const requested = flowId;
    try {
      const loaded = await getFlow(key, flowId);
      if (flowId !== requested) return;
      // Do not expose the editor yet. Flow metadata and its active draft are one
      // readiness boundary: rendering after only this request would let a user
      // edit an empty canvas that the later draft response then overwrites.
      // Seed the editor from the flow's declared latest version, not the last
      // array element — the API does not guarantee versions are returned ordered.
      const byVersion = [...loaded.versions].sort((a, b) => a.version - b.version);
      const version = loaded.versions.find((v) => v.version === loaded.latest) ?? byVersion.at(-1);
      const existingDrafts = await listDrafts(key, flowId);
      if (flowId !== requested) return;
      let activeDraft = existingDrafts.find((item) => item.state === 'active') ?? null;
      if (!activeDraft && roleAtLeast($user?.role, 'editor')) {
        const created = await createDraft(key, {
          flow_id: flowId,
          base_version: loaded.latest,
          title: `${loaded.name} working draft`,
          graph: version?.graph ?? { nodes: [], edges: [] },
          input_schema: version?.input_schema
        });
        activeDraft = await getDraft(key, created.draft_id);
      }
      if (flowId !== requested) return;
      draft = activeDraft;
      if (activeDraft) {
        draftTitle = activeDraft.title;
        useAuthoringGraph(activeDraft.graph, activeDraft.input_schema);
        draftRevisions = await listDraftRevisions(key, activeDraft.draft_id);
      } else if (version) {
        draftTitle = `${loaded.name} working draft`;
        useAuthoringGraph(version.graph, version.input_schema);
        draftRevisions = [];
      } else {
        draftTitle = `${loaded.name} working draft`;
        useAuthoringGraph({ nodes: [], edges: [] });
        draftRevisions = [];
      }
      changesets = await listChangeSets(key, flowId);
      changeSetDiffs = new Map(
        await Promise.all(
          changesets.map(
            async (change) =>
              [change.changeset_id, await getChangeSetDiff(key, change.changeset_id)] as const
          )
        )
      );
      reusableComponents = await listReusableComponents(key);
      if (version) {
        // Prefill the test input from the schema so the FIRST Run routes a real branch
        // and returns a disposition, rather than failing "no branch matched" on {}.
        if (dataText === '{}') sampleFromSchema();
      }
      // Commit metadata last so the UI becomes interactive only after its exact
      // draft, history, review state, and component catalog are ready.
      flow = loaded;
      // Snapshot the just-loaded graph as the saved baseline, so an author's later
      // edits register as unsaved and the leave-guard can warn before they're lost.
      savedFingerprint = graphFingerprint();
      saveState = 'saved';
      saveError = '';
      conflict = null;
    } catch (e) {
      // Page-level load failure renders in the banner (the whole panel is unusable).
      error = msg(e);
    } finally {
      if (flowId === requested) loading = false;
    }
  }

  function addNodeOfType(t: NodeType) {
    newType = t;
    addNode();
  }
  function addNode() {
    foldPositions(); // capture any drags so they survive the rebuild
    const id = `n${++counter}`;
    editNodes = [...editNodes, { id, type: newType, name: '', config: '', pos: nextNodePos() }];
    selectedId = id;
    clearTelemetry();
    syncCanvas();
  }
  // nextNodePos drops a new node just below-right of the selected one (or the last
  // placed node), so it lands in free space without nudging anything already there.
  function nextNodePos(): XY {
    const anchor = editNodes.find((n) => n.id === selectedId)?.pos ?? editNodes.at(-1)?.pos;
    if (anchor) return { x: anchor.x + 40, y: anchor.y + 90 };
    return { x: 60, y: 60 };
  }
  function deleteNode(id: string) {
    foldPositions();
    editNodes = editNodes.filter((n) => n.id !== id);
    editEdges = editEdges.filter((e) => e.from !== id && e.to !== id);
    if (selectedId === id) selectedId = null;
    clearTelemetry();
    syncCanvas();
  }
  // Canvas Backspace/Delete removes elements from SvelteFlow's bound nodes/edges only;
  // without this the deletion is NOT folded back into editNodes/editEdges (the publish
  // source of truth), so the element reappears on the next syncCanvas() and — worse —
  // gets re-published. Reconcile the model with what the canvas deleted (the inverse of
  // onConnect's add-reconciliation).
  function onCanvasDelete(detail: {
    nodes: { id: string }[];
    edges: { source: string; target: string }[];
  }) {
    foldPositions();
    const delIds = new Set(detail.nodes.map((n) => n.id));
    if (delIds.size > 0) {
      editNodes = editNodes.filter((n) => !delIds.has(n.id));
      editEdges = editEdges.filter((e) => !delIds.has(e.from) && !delIds.has(e.to));
      if (selectedId && delIds.has(selectedId)) selectedId = null;
    }
    for (const e of detail.edges) {
      editEdges = editEdges.filter((ed) => !(ed.from === e.source && ed.to === e.target));
    }
    // Removing edges shifts their indices; the edge inspector binds by POSITION
    // (selectedEdge = editEdges[selectedEdgeIdx]), so clear it rather than let it
    // silently rebind to a different edge that slid into that slot (matches deleteEdge).
    if (selectedEdgeIdx !== null && (delIds.size > 0 || detail.edges.length > 0)) {
      selectedEdgeIdx = null;
    }
    clearTelemetry();
    syncCanvas();
  }
  function updateSelected(patch: Partial<EditNode>) {
    editNodes = editNodes.map((n) => (n.id === selectedId ? { ...n, ...patch } : n));
    clearTelemetry();
    syncCanvas();
  }

  // The selected node's config as an object for read-only structured rendering.
  // Invalid JSON stays visibly invalid on the card; patchCfg refuses to replace it.
  function nodeCfg(): Record<string, unknown> {
    if (!selected || !selected.config.trim()) return {};
    try {
      const parsed = JSON.parse(selected.config) as unknown;
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
        ? (parsed as Record<string, unknown>)
        : {};
    } catch (_parseError) {
      return {};
    }
  }
  // Merge a patch into the config and write it back (empty fields are dropped).
  function patchCfg(patch: Record<string, unknown>) {
    if (!selected) return;
    let current: Record<string, unknown> = {};
    if (selected.config.trim()) {
      try {
        const parsed = JSON.parse(selected.config) as unknown;
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error('config must be a JSON object');
        }
        current = parsed as Record<string, unknown>;
      } catch (e) {
        toast.error(
          `Fix this node’s raw JSON config before using the structured editor: ${msg(e)}`
        );
        return;
      }
    }
    updateSelected({ config: JSON.stringify(cleanConfig({ ...current, ...patch })) });
  }
  function addEdge() {
    if (!edgeFrom || !edgeTo) {
      toast.error('Pick both a from and a to node.');
      return;
    }
    if (edgeFrom === edgeTo) {
      toast.error('An edge must connect two different nodes.');
      return;
    }
    const branch = edgeBranch.trim();
    // A branched edge is distinct per branch; an unbranched one dedupes through the
    // same path as drag-connect so the manual form can't add a duplicate either.
    if (branch) {
      if (editEdges.some((e) => e.from === edgeFrom && e.to === edgeTo && e.branch === branch)) {
        toast.error('That branch edge already exists.');
        return;
      }
      editEdges = [...editEdges, { from: edgeFrom, to: edgeTo, branch }];
    } else {
      const next = addUniqueEdge(editEdges, edgeFrom, edgeTo);
      if (next === editEdges) {
        toast.error('That edge already exists.');
        return;
      }
      editEdges = next;
    }
    edgeFrom = edgeTo = edgeBranch = '';
    clearTelemetry();
    syncCanvas();
  }
  // Drag-to-connect on the canvas: dragging from a node's handle to another adds
  // an (unbranched) edge, deduplicated against the existing ones.
  function onConnect(conn: Connection) {
    editEdges = addUniqueEdge(editEdges, conn.source, conn.target);
    clearTelemetry();
    syncCanvas();
  }
  function deleteEdge(i: number) {
    editEdges = editEdges.filter((_, j) => j !== i);
    if (selectedEdgeIdx !== null) selectedEdgeIdx = null; // indices shifted
    clearTelemetry();
    syncCanvas();
  }
  const selectedEdge = $derived(
    selectedEdgeIdx !== null ? (editEdges.at(selectedEdgeIdx) ?? null) : null
  );
  function updateSelectedEdgeBranch(branch: string) {
    const i = selectedEdgeIdx;
    if (i === null) return;
    editEdges = editEdges.map((e, j) => (j === i ? { ...e, branch: branch || undefined } : e));
    clearTelemetry();
    syncCanvas();
  }
  // duplicateSelected clones the selected node (config, lane, name) next to the
  // original and moves selection to the copy — the fastest way to stamp out a
  // variant of an already-configured node.
  function duplicateSelected() {
    const src = editNodes.find((n) => n.id === selectedId);
    if (!src) throw new Error(`duplicate: selected node ${selectedId} is not in the draft`);
    foldPositions();
    const id = `n${++counter}`;
    editNodes = [
      ...editNodes,
      {
        ...src,
        id,
        name: src.name ? `${src.name} copy` : '',
        pos: src.pos ? { x: src.pos.x + 40, y: src.pos.y + 90 } : undefined
      }
    ];
    selectNode(id);
    clearTelemetry();
    syncCanvas();
  }

  // currentGraph maps the editor state to the {nodes, edges} graph shape — shared by
  // publish and the copilot (which explains the live, unpublished graph).
  function currentGraph(): { nodes: GraphNode[]; edges: typeof editEdges } {
    const nodes: GraphNode[] = editNodes.map((n) => {
      let config: unknown;
      if (n.config.trim()) {
        try {
          config = JSON.parse(n.config);
        } catch (parseError) {
          // Name the offending node so the author can fix it, instead of a bare
          // "Unexpected token" with no clue which card is broken.
          throw new Error(`Node "${n.name || n.id}" has invalid JSON config`, {
            cause: parseError
          });
        }
        // A node config must be a JSON object — a bare number/array/string/null
        // parses fine but the engine drops it, silently losing the node's logic.
        if (typeof config !== 'object' || config === null || Array.isArray(config)) {
          throw new Error(`Node "${n.name || n.id}" config must be a JSON object`);
        }
      }
      return {
        id: n.id,
        type: n.type,
        name: n.name || undefined,
        config,
        position: n.pos,
        lane: n.lane || undefined
      };
    });
    return { nodes, edges: editEdges };
  }

  // The fingerprint includes layout and schema because a durable draft promises
  // to reopen the exact accepted editor state, not only its executable logic.
  let savedFingerprint = $state('');
  function graphFingerprint(): string {
    return JSON.stringify({
      nodes: editNodes.map((n) => ({
        id: n.id,
        type: n.type,
        name: n.name,
        config: n.config,
        lane: n.lane,
        position: n.pos
      })),
      edges: editEdges.map((e) => ({ from: e.from, to: e.to, branch: e.branch })),
      input_schema: inputSchema,
      title: draftTitle
    });
  }
  const dirty = $derived(flow !== null && !loading && graphFingerprint() !== savedFingerprint);

  let saveInFlight: Promise<number> | null = null;
  async function saveCurrentDraft(): Promise<number> {
    if (!draft) throw new Error('This flow has no editable draft');
    if (conflict) throw new Error('Resolve the competing draft revision before saving');
    // An older fingerprint may already be saving when a review/publish action
    // requires the latest editor state. Drain it first, then re-evaluate dirty:
    // if the canvas changed during that request, recurse once more and persist
    // the newer fingerprint before returning a revision to pin.
    if (saveInFlight) {
      await saveInFlight;
      return saveCurrentDraft();
    }
    if (!dirty) return draft.revision;
    const expected = draft.revision;
    const acceptedFingerprint = graphFingerprint();
    const graph = currentGraph();
    saveState = 'saving';
    saveError = '';
    saveInFlight = (async () => {
      try {
        const result = await saveDraft(key, draft.draft_id, {
          expected_revision: expected,
          title: draftTitle,
          graph,
          input_schema: inputSchema
        });
        if (!draft) throw new Error('Draft disappeared while its save was in flight');
        draft = {
          ...draft,
          revision: result.revision,
          title: draftTitle,
          graph,
          input_schema: inputSchema,
          updated_by: $user?.actor ?? draft.updated_by,
          updated_at: new Date().toISOString()
        };
        draftRevisions = await listDraftRevisions(key, draft.draft_id);
        if (graphFingerprint() === acceptedFingerprint) {
          savedFingerprint = acceptedFingerprint;
          saveState = 'saved';
        } else {
          saveState = 'unsaved';
        }
        return result.revision;
      } catch (e) {
        if (e instanceof DraftConflictError) {
          conflict = { remote: e.current, localRevision: expected };
          saveState = 'conflict';
          saveError = e.message;
        } else {
          saveState = 'error';
          saveError = msg(e);
        }
        throw e;
      } finally {
        saveInFlight = null;
      }
    })();
    return saveInFlight;
  }

  // Autosave is deliberately debounced. Every request carries the accepted
  // revision; a competing browser gets a visible three-way resolution instead
  // of an automatic last-write-wins retry.
  $effect(() => {
    const fingerprint = graphFingerprint();
    const active = draft?.state === 'active';
    const canEdit = roleAtLeast($user?.role, 'editor');
    if (!active || !canEdit || loading || conflict || fingerprint === savedFingerprint) return;
    saveState = 'unsaved';
    const timer = window.setTimeout(() => {
      void saveCurrentDraft().catch((e) => {
        if (!(e instanceof DraftConflictError)) saveError = msg(e);
      });
    }, 800);
    return () => window.clearTimeout(timer);
  });

  function acceptRemoteRevision() {
    if (!conflict) return;
    const remote = conflict.remote;
    draft = remote;
    draftTitle = remote.title;
    useAuthoringGraph(remote.graph, remote.input_schema);
    conflict = null;
    savedFingerprint = graphFingerprint();
    saveState = 'saved';
    saveError = '';
    toast.success(`Loaded ${remote.updated_by}'s revision ${remote.revision}`);
  }

  function keepLocalAsNextRevision() {
    if (!conflict || !draft) return;
    draft = conflict.remote;
    conflict = null;
    savedFingerprint = `remote-revision:${draft.revision}`;
    saveState = 'unsaved';
    saveError = '';
  }

  $effect(() => {
    const draftId = draft?.draft_id;
    const revision = draft?.revision;
    const actor = $user?.actor;
    const selected = selectedId ?? undefined;
    if (!draftId || !actor || revision === undefined) {
      collaborators = [];
      return;
    }
    let cancelled = false;
    const refreshPresence = async () => {
      try {
        await renewDraftPresence(key, draftId, {
          display_name: actor,
          revision,
          selected_id: selected,
          ttl_seconds: 45
        });
        const active = await listDraftPresence(key, draftId);
        if (!cancelled) {
          collaborators = active;
          presenceError = '';
        }
      } catch (e) {
        if (!cancelled) presenceError = msg(e);
      }
    };
    void refreshPresence();
    const timer = window.setInterval(() => void refreshPresence(), 15_000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  });

  // Warn only while the debounce/save/conflict has not made the draft durable.
  beforeNavigate((nav) => {
    if (
      dirty &&
      !confirm('This draft still has unsaved changes. Leave before autosave completes?')
    ) {
      nav.cancel();
    }
  });
  // Warn before a browser-level reload/close too. Registered only while dirty.
  $effect(() => {
    if (!dirty) return;
    const handler = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener('beforeunload', handler);
    return () => window.removeEventListener('beforeunload', handler);
  });

  async function requestReview() {
    if (!draft || requestingReview) return;
    requestingReview = true;
    try {
      foldPositions();
      const revision = await saveCurrentDraft();
      const reviewers = [
        ...new Set(
          reviewAssignees
            .split(',')
            .map((reviewer) => reviewer.trim())
            .filter(Boolean)
        )
      ];
      const evidence = reviewEvidence
        .split('\n')
        .map((line) => line.trim())
        .filter(Boolean)
        .map((line) => {
          const separator = line.indexOf('=');
          if (separator < 1 || separator === line.length - 1) {
            throw new Error(
              'Each evidence line must use “check-name = immutable result or reference”'
            );
          }
          return {
            name: line.slice(0, separator).trim(),
            evidence: line.slice(separator + 1).trim()
          };
        });
      if (new Set(evidence.map((item) => item.name)).size !== evidence.length) {
        throw new Error('Evidence check names must be unique');
      }
      if (evidence.some((item) => item.name === 'flow-validation')) {
        throw new Error('flow-validation is server-owned and must not be supplied as evidence');
      }
      const created = await createChangeSet(key, {
        draft_id: draft.draft_id,
        draft_revision: revision,
        title: draftTitle,
        rationale: `Review revision ${revision} against flow version ${draft.base_version}.`,
        required_checks: ['flow-validation', ...evidence.map((item) => item.name)],
        reviewers: reviewers.length ? reviewers : undefined
      });
      await checkChangeSet(key, created.changeset_id);
      for (const item of evidence) {
        await checkChangeSet(key, created.changeset_id, item.name, 'passed', item.evidence);
      }
      await submitChangeSet(key, created.changeset_id);
      changesets = await listChangeSets(key, flowId);
      toast.success(`Revision ${revision} sent for independent review`);
    } catch (e) {
      toast.error(msg(e));
    } finally {
      requestingReview = false;
    }
  }

  async function rebaseCurrentDraft() {
    if (!draft || !flow || requestingReview || draft.base_version === flow.latest) return;
    requestingReview = true;
    try {
      foldPositions();
      if (dirty) await saveCurrentDraft();
      const graph = currentGraph();
      const result = await rebaseDraft(key, draft.draft_id, {
        expected_revision: draft.revision,
        base_version: flow.latest,
        title: draftTitle,
        graph,
        input_schema: inputSchema
      });
      draft = { ...draft, revision: result.revision, base_version: flow.latest, graph };
      draftRevisions = await listDraftRevisions(key, draft.draft_id);
      savedFingerprint = graphFingerprint();
      saveState = 'saved';
      toast.success(`Rebased draft onto v${flow.latest}`);
    } catch (e) {
      if (e instanceof DraftConflictError) {
        conflict = { remote: e.current, localRevision: draft.revision };
        saveState = 'conflict';
      }
      toast.error(msg(e));
    } finally {
      requestingReview = false;
    }
  }

  async function restoreDraftRevision(revision: DraftRevision) {
    if (!draft || restoreBusy) return;
    restoreBusy = revision.revision;
    try {
      useAuthoringGraph(revision.graph, revision.input_schema);
      draftTitle = revision.title;
      const accepted = await saveCurrentDraft();
      toast.success(`Restored r${revision.revision} as new revision r${accepted}`);
    } catch (e) {
      toast.error(msg(e));
    } finally {
      restoreBusy = 0;
    }
  }

  async function archiveCurrentDraft() {
    if (!draft || archiveBusy) return;
    archiveBusy = true;
    try {
      await archiveDraft(key, draft.draft_id);
      archiveConfirm = false;
      toast.success('Draft archived · opened a fresh working draft');
      await load();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      archiveBusy = false;
    }
  }

  async function decideChangeSet(changeSetId: string, decision: 'approve' | 'request_changes') {
    reviewBusy = changeSetId;
    try {
      await reviewChangeSet(key, changeSetId, decision, reviewReason.trim());
      changesets = await listChangeSets(key, flowId);
      reviewReason = '';
      toast.success(decision === 'approve' ? 'Changeset approved' : 'Changes requested');
    } catch (e) {
      toast.error(msg(e));
    } finally {
      reviewBusy = '';
    }
  }

  async function releaseChangeSet(changeSetId: string) {
    reviewBusy = changeSetId;
    try {
      const result = await publishChangeSet(key, changeSetId);
      toast.success(`Published reviewed version ${result.version}`);
      await load();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      reviewBusy = '';
    }
  }

  function differencesFor(changeSetId: string): SemanticDifference[] {
    return changeSetDiffs.get(changeSetId) ?? [];
  }

  function environmentImpact(change: ChangeSet): { environment: string; summary: string }[] {
    const proposedVersion = change.published_version ?? change.base_version + 1;
    return ENVIRONMENTS.map((environment) => {
      const deployment = Object.entries(flow?.deployments ?? {}).find(
        ([name]) => name === environment
      )?.[1];
      const pending = schedules
        .filter((schedule) => schedule.environment === environment && schedule.status === 'pending')
        .map((schedule) => `scheduled v${schedule.version} at ${schedule.at}`)
        .join(', ');
      let summary: string;
      if (environment === 'sandbox' && !deployment) {
        summary =
          change.state === 'published'
            ? `now resolves latest v${proposedVersion}`
            : `will resolve v${proposedVersion} when this review is published`;
      } else if (deployment) {
        summary = `remains pinned to v${deployment.version} until a governed promotion`;
      } else {
        summary = 'remains undeployed until a governed promotion';
      }
      if (pending) summary += `; existing ${pending}`;
      return { environment, summary };
    });
  }

  // Inline description edit: pencil → textarea → save via PATCH. The save failure
  // surfaces loudly in the edit block (the draft is kept so nothing is lost).
  let descEditing = $state(false);
  let descDraft = $state('');
  let descSaving = $state(false);
  let descError = $state('');
  function startDescEdit() {
    descDraft = flow?.description ?? '';
    descError = '';
    descEditing = true;
  }
  async function saveDescription() {
    if (descSaving) return;
    descSaving = true;
    descError = '';
    try {
      await updateFlow(key, flowId, { description: descDraft.trim() });
      descEditing = false;
      toast.success('Description saved');
      await load();
    } catch (e) {
      descError = msg(e);
      toast.error(msg(e));
    } finally {
      descSaving = false;
    }
  }

  // "Analyze with AI": the header robot button runs the same copilot explain the
  // Copilot tab offers, but surfaces the readout in a panel right by the header —
  // no tab switch needed. State is separate from the tab's so neither clobbers
  // the other.
  let analyzeOpen = $state(false);
  let analyzeBusy = $state(false);
  let analyzeOut = $state('');
  let analyzeError = $state('');
  async function analyzeFlow() {
    analyzeOpen = true;
    analyzeBusy = true;
    analyzeOut = '';
    analyzeError = '';
    try {
      analyzeOut = await copilotExplain(key, currentGraph());
    } catch (e) {
      analyzeError = msg(e);
    } finally {
      analyzeBusy = false;
    }
  }

  // importJSON loads a flow export (or a bare {graph} / {nodes,edges} object) onto
  // the canvas so it can be reviewed and published — the inverse of JSON export.
  function importJSON(text: string): void {
    error = '';
    if (!text.trim()) {
      toast.error('Import failed: paste a flow export or a graph object first');
      return;
    }
    try {
      const raw = JSON.parse(text) as Record<string, unknown>;
      const g = (raw.graph ?? raw) as { nodes?: unknown; edges?: unknown };
      if (!Array.isArray(g.nodes)) {
        throw new Error(
          'expected a "nodes" array (a flow export, or a {graph}/{nodes,edges} object)'
        );
      }
      type N = {
        id?: string;
        type?: string;
        name?: string;
        config?: unknown;
        position?: XY;
        lane?: string;
      };
      type E = { from?: string; to?: string; branch?: string };
      editNodes = (g.nodes as N[]).map((n) => ({
        id: String(n.id ?? ''),
        type: String(n.type ?? '') as NodeType, // wire boundary: imported graph type is free-form
        name: n.name ?? '',
        config: n.config !== undefined ? JSON.stringify(n.config) : '',
        pos: n.position,
        lane: n.lane
      }));
      editEdges = Array.isArray(g.edges)
        ? (g.edges as E[]).map((e) => ({
            from: String(e.from ?? ''),
            to: String(e.to ?? ''),
            branch: e.branch
          }))
        : [];
      inputSchema = 'input_schema' in raw ? raw.input_schema : undefined;
      counter = editNodes.length;
      selectedId = null; // null is the "nothing selected" sentinel; '' would match an empty-id node
      importText = '';
      syncCanvas();
      toast.success(
        `Imported ${editNodes.length} node${editNodes.length === 1 ? '' : 's'} — review, then Publish`
      );
    } catch (e) {
      toast.error('Import failed: ' + msg(e));
    }
  }

  async function importFile(ev: Event): Promise<void> {
    const input = ev.currentTarget as HTMLInputElement;
    const file = input.files?.item(0);
    if (!file) return;
    importJSON(await file.text());
    input.value = '';
  }

  let lastDecisionId = $state('');
  let running = $state(false);
  // The parsed last run (for the verdict card) and the wall-clock round-trip, kept
  // alongside the raw `result` JSON (which still backs the data-testid="run-result"
  // <pre> behind the details). null until the first run / cleared on an error.
  let runResult = $state<DecideResult | null>(null);
  let runError = $state('');
  let runMs = $state<number | null>(null);
  // Preview = a dry run that records nothing (no decision/audit/metrics); off by
  // default, so an ordinary test records a sandbox decision you can inspect.
  let preview = $state(false);
  // The decide result's primary output fields (the `data` map) for the card — at
  // most a handful, the rest collapse into the raw JSON. Fields the flow PRODUCED
  // sort before fields that merely echo the submitted input, so the run's actual
  // contribution (a derived score, granted terms) isn't pushed out of the visible
  // slots by the echo; reason_codes render as badges above, not as a field.
  const runOutputFields = $derived.by(() => {
    const d = runResult?.data;
    if (!d || typeof d !== 'object' || Array.isArray(d)) return [];
    const echoed = new Set(dataValid ? Object.keys(JSON.parse(dataText)) : []);
    return Object.entries(d as Record<string, unknown>)
      .filter(([k]) => k !== 'reason_codes')
      .sort(([a], [b]) => Number(echoed.has(a)) - Number(echoed.has(b)));
  });
  // The run's reason codes ({code, description}[]) for the verdict badges.
  const runReasonCodes = $derived.by(() => {
    const d = runResult?.data;
    const codes = d && typeof d === 'object' ? (d as Record<string, unknown>).reason_codes : null;
    return Array.isArray(codes)
      ? codes.filter((c): c is { code: string; description?: string } =>
          Boolean(c && typeof c === 'object' && 'code' in c)
        )
      : [];
  });
  function fieldText(v: unknown): string {
    return typeof v === 'object' && v !== null ? JSON.stringify(v) : String(v);
  }
  async function run() {
    result = '';
    runResult = null;
    runError = '';
    runMs = null;
    lastDecisionId = '';
    if (!flow) return;
    running = true;
    const startedAt = performance.now();
    try {
      const entity = entityType && entityID ? { type: entityType, id: entityID } : undefined;
      const res = await decide(key, flow.slug, env, JSON.parse(dataText), entity, fetch, preview, {
        mockData: preview ? JSON.parse(previewMocks) : undefined,
        idempotencyKey:
          !preview && decisionIdempotencyKey.trim() ? decisionIdempotencyKey.trim() : undefined,
        businessReference:
          !preview && decisionBusinessReference.trim()
            ? decisionBusinessReference.trim()
            : undefined,
        correlationId:
          !preview && decisionCorrelationID.trim() ? decisionCorrelationID.trim() : undefined,
        metadata: !preview ? JSON.parse(decisionMetadata) : undefined,
        control: !preview ? { timeout_ms: decisionTimeoutMS } : undefined
      });
      runMs = Math.round(performance.now() - startedAt);
      runResult = res;
      lastDecisionId = res.decision_id ?? '';
      result = JSON.stringify(res, null, 2);
      // A preview records nothing, so there are no metrics to refresh and no recorded
      // decision to fetch a node trace from — the verdict card alone reflects the run.
      if (!preview) {
        void loadMetrics();
        void loadTelemetry(lastDecisionId);
      }
    } catch (e) {
      runError = msg(e);
      result = `Error: ${msg(e)}`;
    } finally {
      running = false;
    }
  }
  // After a test run, paint each node's last output onto its card from the
  // recorded decision's node trace (retries while the history projection catches up).
  async function loadTelemetry(decisionId: string) {
    if (!decisionId) return;
    // Capture the flow this telemetry belongs to: the retry loop spans ~1s, and
    // sibling navigation would otherwise paint THIS flow's node outputs onto the new
    // flow's canvas (stale async closure writing shared $state after navigation).
    const requested = flowId;
    const gen = telemetryGen;
    // The history projection can lag the just-appended decision, so retry only a
    // genuine 404. Any other read failure is immediately actionable.
    let lastNotFound = '';
    for (let attempt = 0; attempt < 5; attempt++) {
      if (flowId !== requested || telemetryGen !== gen) return; // navigated away or edited — abandon
      try {
        const d = await getDecision(key, decisionId);
        if (flowId !== requested || telemetryGen !== gen) return;
        const nodes = d.nodes ?? [];
        if (nodes.length > 0) {
          const t = new Map<string, string>();
          for (const n of nodes) t.set(n.node_id, telemetrySummary(n.output));
          nodeTelemetry = t;
          syncCanvas();
          return;
        }
      } catch (e) {
        if (!(e instanceof ApiError) || e.status !== 404) {
          toast.error(`Node trace unavailable: ${msg(e)}`);
          return;
        }
        lastNotFound = msg(e);
      }
      await new Promise((r) => setTimeout(r, 200));
    }
    toast.error(`Node trace did not become available: ${lastNotFound || 'not found'}`);
  }
  async function downloadTrace() {
    try {
      const text = await exportDecision(key, lastDecisionId);
      const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }));
      const a = document.createElement('a');
      a.href = url;
      a.download = `${lastDecisionId}-trace.mmd`;
      a.click();
      // Revoke on a later tick — a synchronous revoke can race the browser's blob
      // fetch and abort the download.
      setTimeout(() => URL.revokeObjectURL(url), 0);
      toast.success('Downloaded run trace');
    } catch (e) {
      toast.error(msg(e));
    }
  }
  async function copyTrace() {
    try {
      await navigator.clipboard.writeText(await exportDecision(key, lastDecisionId));
      toast.success('Copied run trace to clipboard');
    } catch (e) {
      toast.error(msg(e));
    }
  }

  function exportFilename(format: ExportFormat): string {
    const base = flow?.slug ?? flowId;
    if (format === 'bpmn') return `${base}.bpmn`;
    if (format === 'dot') return `${base}.dot`;
    if (format === 'json') return `${base}.json`;
    return format === 'mermaid-state' ? `${base}-state.mmd` : `${base}.mmd`;
  }
  async function downloadExport(format: ExportFormat) {
    try {
      const text =
        format === 'json' && draft
          ? await exportAuthoringDraft(key, draft.draft_id)
          : await exportFlow(key, flowId, format);
      const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }));
      const a = document.createElement('a');
      a.href = url;
      a.download = exportFilename(format);
      a.click();
      // Revoke on a later tick — a synchronous revoke can race the browser's blob
      // fetch and abort the download (esp. a larger BPMN/JSON export).
      setTimeout(() => URL.revokeObjectURL(url), 0);
      toast.success(`Downloaded ${exportFilename(format)}`);
    } catch (e) {
      toast.error(msg(e));
    }
  }
  async function copyExport(format: ExportFormat) {
    try {
      const text =
        format === 'json' && draft
          ? await exportAuthoringDraft(key, draft.draft_id)
          : await exportFlow(key, flowId, format);
      await navigator.clipboard.writeText(text);
      toast.success(`Copied ${format} to clipboard`);
    } catch (e) {
      toast.error(msg(e));
    }
  }

  // Scheduled / time-boxed deploys.
  let schedules = $state<ScheduledDeploy[]>([]);
  async function loadSchedules() {
    const requested = flowId;
    try {
      const s = await listSchedules(key, flowId);
      if (flowId !== requested) return; // dropped: a newer flow loaded mid-request
      schedules = s;
    } catch (e) {
      // Surface a load failure (a toast) rather than showing an empty list that reads
      // as "none configured" — an operator could otherwise re-create existing schedules.
      if (flowId === requested) {
        schedules = [];
        toast.error(msg(e));
      }
    }
  }

  // All per-flow UI state that must not leak across sibling navigation: run
  // output, node overlays and one-shot reports all describe the previous flow.
  function resetFlowScopedState() {
    flow = null;
    draft = null;
    draftTitle = '';
    draftRevisions = [];
    collaborators = [];
    presenceError = '';
    saveState = 'saved';
    saveError = '';
    conflict = null;
    changesets = [];
    changeSetDiffs = new Map();
    reusableComponents = [];
    savedFingerprint = '';
    nodeTelemetry = new Map();
    heatOn = false;
    nodeHeat = new Map();
    heatTotal = 0;
    coverageReport = null;
    result = '';
    runResult = null;
    runMs = null;
    lastDecisionId = '';
  }

  $effect(() => {
    void flowId; // reload every panel when the route flow changes (covers mount + sibling nav)
    // A notification can deep-link to #changeset-review while this exact flow page
    // is already mounted. Treat that same-route navigation as a refresh boundary so
    // newly approved or published review state is visible without a manual reload.
    void page.url.hash;
    void $user?.actor; // demo/user switches must see that actor's grants and collaboration state
    resetFlowScopedState();
    void load();
    void loadMetrics();
    void loadSchedules();
  });
</script>

<svelte:window onkeydown={onCanvasKeydown} />

<main>
  {#if loading && !flow}
    <p><a href={appHref('/engine')}>← all flows</a></p>
    <Skeleton rows={6} />
  {:else if !flow}
    <p><a href={appHref('/engine')}>← all flows</a></p>
    <h1>{flowId}</h1>
    <p class="err">
      {error || "This flow couldn't be loaded — it may not exist or the link is stale."}
    </p>
    <p><button onclick={load}><Icon name="reload" size={15} /> Retry</button></p>
  {:else}
    <div class="flowhead">
      <a href={appHref('/engine')} class="backlink" title="All flows">←</a>
      <h1>{flow.name}</h1>
      {#if draft}
        <span
          class={['draft-state', { unsaved: saveState !== 'saved' }]}
          title={`Draft ${draft.draft_id}, revision ${draft.revision}`}
          data-testid="draft-save-state"
        >
          {#if saveState === 'saving'}Saving…
          {:else if saveState === 'saved'}Saved · r{draft.revision}
          {:else if saveState === 'conflict'}Conflict · remote r{conflict?.remote.revision}
          {:else if saveState === 'error'}Save failed
          {:else}Unsaved edits{/if}
        </span>
      {/if}
      {#if collaborators.length}
        <span class="collaborators" data-testid="draft-presence">
          {collaborators.map((person) => person.display_name || person.actor).join(', ')}
        </span>
      {/if}
      <div class="head-actions">
        <button
          class="iconbtn"
          onclick={analyzeFlow}
          disabled={analyzeBusy}
          title="Analyze this flow with AI"
          aria-label="Analyze this flow with AI"
          data-testid="analyze-flow"
        >
          <Icon name="robot" size={17} />
        </button>
        <button onclick={load} title="Re-fetch this flow and its versions">
          <Icon name="reload" size={15} /> Reload
        </button>
        <button
          class="primary"
          onclick={requestReview}
          disabled={requestingReview ||
            saveState === 'conflict' ||
            !draft ||
            !roleAtLeast($user?.role, 'editor')}
          title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
        >
          <Icon name="check" size={15} />
          {requestingReview ? 'Submitting…' : 'Request review'}
        </button>
      </div>
    </div>
    {#if saveError && saveState !== 'conflict'}
      <p class="err" data-testid="draft-save-error">{saveError}</p>
    {/if}
    {#if presenceError}
      <p class="warn" data-testid="presence-error">
        Collaborator presence is unavailable: {presenceError}. Draft autosave is still active.
      </p>
    {/if}
    {#if conflict}
      <section class="conflict-panel" data-testid="draft-conflict">
        <h2>Competing draft revision</h2>
        <p>
          You edited from revision {conflict.localRevision}, but {conflict.remote.updated_by} saved revision
          {conflict.remote.revision}. Your local canvas is still intact. Choose which meaning
          becomes the next durable revision.
        </p>
        {#if conflictComparison}
          <div class="conflict-compare" data-testid="draft-conflict-comparison">
            <article>
              <b>Common base · r{conflict.localRevision}</b>
              <span>{conflictComparison.base?.title ?? 'checkpoint unavailable'}</span>
            </article>
            <article>
              <b>Your canvas</b>
              <span>{draftTitle}</span>
              {#if conflictComparison.baseToLocal}
                <small>
                  {conflictComparison.baseToLocal.nodesAdded.length} added ·
                  {conflictComparison.baseToLocal.nodesRemoved.length} removed ·
                  {conflictComparison.baseToLocal.nodesChanged.length} changed nodes
                </small>
              {/if}
            </article>
            <article>
              <b>Remote · r{conflict.remote.revision}</b>
              <span>{conflict.remote.title}</span>
              {#if conflictComparison.baseToRemote}
                <small>
                  {conflictComparison.baseToRemote.nodesAdded.length} added ·
                  {conflictComparison.baseToRemote.nodesRemoved.length} removed ·
                  {conflictComparison.baseToRemote.nodesChanged.length} changed nodes
                </small>
              {/if}
            </article>
          </div>
          {#if !diffIsEmpty(conflictComparison.remoteToLocal)}
            <details>
              <summary>Execution differences between local and remote</summary>
              <ul>
                {#each conflictComparison.remoteToLocal.nodesAdded as node (node)}
                  <li>Local adds node <code>{node}</code></li>
                {/each}
                {#each conflictComparison.remoteToLocal.nodesRemoved as node (node)}
                  <li>Local removes node <code>{node}</code></li>
                {/each}
                {#each conflictComparison.remoteToLocal.nodesChanged as node (node)}
                  <li>Local changes node <code>{node}</code></li>
                {/each}
                {#each conflictComparison.remoteToLocal.edgesAdded as edge (edge)}
                  <li>Local adds edge <code>{edge}</code></li>
                {/each}
                {#each conflictComparison.remoteToLocal.edgesRemoved as edge (edge)}
                  <li>Local removes edge <code>{edge}</code></li>
                {/each}
              </ul>
            </details>
          {:else}
            <p class="muted">The graph is identical; only draft metadata differs.</p>
          {/if}
        {/if}
        <div class="row">
          <button class="primary" onclick={keepLocalAsNextRevision}>
            Keep my canvas as next revision
          </button>
          <button onclick={acceptRemoteRevision}>Load remote revision</button>
        </div>
      </section>
    {/if}
    {#if descEditing}
      <div class="flow-desc" data-testid="flow-description">
        <textarea
          bind:value={descDraft}
          rows="2"
          aria-label="flow description"
          placeholder="What this flow decides and for whom."></textarea>
        <div class="desc-actions">
          <button class="primary" onclick={saveDescription} disabled={descSaving}>
            {descSaving ? 'Saving…' : 'Save description'}
          </button>
          <button onclick={() => (descEditing = false)} disabled={descSaving}>Cancel</button>
        </div>
        {#if descError}<p class="err">{descError}</p>{/if}
      </div>
    {:else if flow.description || roleAtLeast($user?.role, 'editor')}
      <p class="flow-desc muted" data-testid="flow-description">
        {flow.description || 'No description yet.'}
        {#if roleAtLeast($user?.role, 'editor')}
          <button
            class="pencil"
            onclick={startDescEdit}
            title="Edit description"
            aria-label="Edit description"
          >
            ✎
          </button>
        {/if}
      </p>
    {/if}
    <section class="authoring-status" id="changeset-review" aria-label="Draft and review status">
      <div>
        <h2>Shared draft</h2>
        {#if draft}
          <label>
            Review title
            <input bind:value={draftTitle} disabled={!roleAtLeast($user?.role, 'editor')} />
          </label>
          <label>
            Assigned reviewers
            <input
              bind:value={reviewAssignees}
              disabled={!roleAtLeast($user?.role, 'editor')}
              placeholder="actor names, comma-separated; blank allows any independent approver"
            />
          </label>
          <label>
            Required evidence
            <textarea
              bind:value={reviewEvidence}
              disabled={!roleAtLeast($user?.role, 'editor')}
              rows="2"
              placeholder="assertion-suite = run/result id or immutable reference"></textarea>
          </label>
          <p class="muted">
            Link immutable evidence records here. Do not paste customer data, credentials, or raw
            sensitive fixtures into evidence or discussion text.
          </p>
          <p class="muted">
            Based on v{draft.base_version} · {draftRevisions.length} durable checkpoint{draftRevisions.length ===
            1
              ? ''
              : 's'} · last accepted by {draft.updated_by}
          </p>
          <details class="revision-history" data-testid="draft-revision-history">
            <summary>Revision history ({draftRevisions.length})</summary>
            <ol>
              {#each [...draftRevisions].reverse() as revision (revision.revision)}
                <li>
                  <span>
                    <b>r{revision.revision}</b> · v{revision.base_version} base · {revision.actor} ·
                    <RelativeTime value={revision.at} />
                    {revision.rebased ? ' · rebased' : ''}
                  </span>
                  <span>{revision.title}</span>
                  {#if revision.revision !== draft.revision && roleAtLeast($user?.role, 'editor')}
                    <button
                      onclick={() => restoreDraftRevision(revision)}
                      disabled={restoreBusy !== 0 || saveState === 'conflict'}
                      aria-label={`Restore draft revision ${revision.revision} as a new revision`}
                    >
                      {restoreBusy === revision.revision
                        ? 'Restoring…'
                        : 'Restore as next revision'}
                    </button>
                  {/if}
                </li>
              {/each}
            </ol>
          </details>
          {#if flow.latest > draft.base_version}
            <p class="warn">
              Published flow v{flow.latest} moved beyond this draft's v{draft.base_version} base.
            </p>
            <button
              onclick={rebaseCurrentDraft}
              disabled={requestingReview || saveState === 'conflict'}
            >
              Rebase current canvas onto v{flow.latest}
            </button>
          {/if}
          {#if roleAtLeast($user?.role, 'editor')}
            {#if archiveConfirm}
              <div class="archive-confirm" role="group" aria-label="Confirm archive draft">
                <span>
                  Archive this working draft and start a fresh one from the published flow?
                </span>
                <button
                  class="danger"
                  onclick={archiveCurrentDraft}
                  disabled={archiveBusy || saveState === 'conflict'}
                >
                  {archiveBusy ? 'Archiving…' : 'Confirm archive'}
                </button>
                <button onclick={() => (archiveConfirm = false)} disabled={archiveBusy}>
                  Cancel
                </button>
              </div>
            {:else}
              <button onclick={() => (archiveConfirm = true)}>Archive draft</button>
            {/if}
          {/if}
        {:else}
          <p class="muted">Read-only published view. An editor can open a shared draft.</p>
        {/if}
      </div>
      <div>
        <h2>Review queue</h2>
        {#if changesets.length === 0}
          <p class="muted">No proposed changes yet.</p>
        {:else}
          <div class="changesets">
            {#each changesets as change (change.changeset_id)}
              <article data-testid={`changeset-${change.state}`}>
                <div class="changeset-head">
                  <b>{change.title}</b>
                  <span class={`changeset-state ${change.state}`}>
                    {change.state.replace('_', ' ')}
                  </span>
                </div>
                <p class="muted">
                  Revision {change.draft_revision} from v{change.base_version} · proposed by
                  {change.created_by}
                  {#if change.dependencies?.length}
                    · {change.dependencies.length} pinned component{change.dependencies.length === 1
                      ? ''
                      : 's'}
                  {/if}
                </p>
                <div class="changeset-impact" data-testid="changeset-environment-impact">
                  <b>Environment impact</b>
                  <ul>
                    {#each environmentImpact(change) as impact (impact.environment)}
                      <li><code>{impact.environment}</code> — {impact.summary}</li>
                    {/each}
                  </ul>
                </div>
                {#if change.reviewers?.length || change.required_checks?.length}
                  <p class="muted">
                    {#if change.reviewers?.length}
                      Assigned reviewer{change.reviewers.length === 1 ? '' : 's'}:
                      {change.reviewers.join(', ')}
                    {:else}
                      Any independent approver may review
                    {/if}
                    {#if change.required_checks?.length}
                      · Required evidence: {change.required_checks.join(', ')}
                    {/if}
                  </p>
                {/if}
                {#if differencesFor(change.changeset_id).length}
                  <details class="semantic-diff">
                    <summary>
                      {differencesFor(change.changeset_id).length} semantic change{differencesFor(
                        change.changeset_id
                      ).length === 1
                        ? ''
                        : 's'}
                    </summary>
                    <ul>
                      {#each differencesFor(change.changeset_id) as difference (`${difference.kind}:${difference.object}`)}
                        <li>
                          <div>
                            <code>{difference.kind.replaceAll('_', ' ')}</code>
                            <span>{difference.object.replaceAll('\u0000', ' → ')}</span>
                            <CommentThread
                              subjectType="changeset_object"
                              subjectId={`${flowId}:${change.changeset_id}:${difference.kind}:${difference.object}`}
                              title="Object discussion"
                            />
                          </div>
                        </li>
                      {/each}
                    </ul>
                  </details>
                {:else}
                  <p class="muted">No execution-relevant semantic differences.</p>
                {/if}
                {#if change.checks}
                  <ul class="checks">
                    {#each Object.values(change.checks) as check (check.name)}
                      <li>
                        <b>{check.name}: {check.status}</b>
                        {#if check.evidence}<span>{check.evidence}</span>{/if}
                        <small>recorded by {check.recorded_by}</small>
                      </li>
                    {/each}
                  </ul>
                {/if}
                {#if change.review}
                  <p>
                    {change.review.decision === 'approve' ? 'Approved' : 'Changes requested'} by
                    {change.review.actor}{change.review.reason ? ` — ${change.review.reason}` : ''}
                  </p>
                {/if}
                <CommentThread
                  subjectType="changeset"
                  subjectId={`${flowId}:${change.changeset_id}`}
                  title="Changeset discussion"
                />
                {#if change.state === 'in_review' && roleAtLeast($user?.role, 'approver') && change.created_by !== $user?.actor && change.submitted_by !== $user?.actor}
                  <label>
                    Review note
                    <input bind:value={reviewReason} placeholder="Evidence or requested change" />
                  </label>
                  <div class="row">
                    <button
                      class="primary"
                      onclick={() => decideChangeSet(change.changeset_id, 'approve')}
                      disabled={reviewBusy === change.changeset_id}
                    >
                      Approve
                    </button>
                    <button
                      onclick={() => decideChangeSet(change.changeset_id, 'request_changes')}
                      disabled={reviewBusy === change.changeset_id || !reviewReason.trim()}
                    >
                      Request changes
                    </button>
                  </div>
                {:else if change.state === 'approved' && roleAtLeast($user?.role, 'approver')}
                  <button
                    class="primary"
                    onclick={() => releaseChangeSet(change.changeset_id)}
                    disabled={reviewBusy === change.changeset_id}
                  >
                    {reviewBusy === change.changeset_id
                      ? 'Publishing…'
                      : 'Publish reviewed version'}
                  </button>
                {/if}
              </article>
            {/each}
          </div>
        {/if}
      </div>
    </section>
    {#if analyzeOpen}
      <section class="analyze" data-testid="analyze-panel">
        <div class="analyze-head">
          <b><Icon name="robot" size={15} /> AI analysis</b>
          <button class="linkbtn" onclick={() => (analyzeOpen = false)} aria-label="Close analysis">
            Close
          </button>
        </div>
        {#if analyzeBusy}
          <p class="muted" aria-busy="true">Analyzing the flow…</p>
        {:else if analyzeError}
          <p class="err">{analyzeError}</p>
        {:else}
          <pre class="analyze-out" data-testid="analyze-output">{analyzeOut}</pre>
        {/if}
      </section>
    {/if}
    <details class="sharebar" data-testid="share-menu">
      <summary><Icon name="diagram" size={14} /> Export / Import</summary>
      <div class="row export">
        <span class="exportlabel"><Icon name="diagram" size={15} /> Export</span>
        <div class="grp">
          <button onclick={() => downloadExport('mermaid')} title="Download Mermaid flowchart">
            <Icon name="download" size={14} /> Mermaid
          </button>
          <button
            class="icon"
            aria-label="Copy Mermaid"
            title="Copy Mermaid"
            onclick={() => copyExport('mermaid')}
          >
            <Icon name="copy" size={14} />
          </button>
        </div>
        <button
          onclick={() => downloadExport('mermaid-state')}
          title="Download Mermaid state diagram"
        >
          <Icon name="download" size={14} /> State
        </button>
        <div class="grp">
          <button onclick={() => downloadExport('bpmn')} title="Download BPMN 2.0 XML">
            <Icon name="download" size={14} /> BPMN XML
          </button>
          <button
            class="icon"
            aria-label="Copy BPMN"
            title="Copy BPMN"
            onclick={() => copyExport('bpmn')}
          >
            <Icon name="copy" size={14} />
          </button>
        </div>
        <div class="grp">
          <button onclick={() => downloadExport('dot')} title="Download Graphviz DOT">
            <Icon name="download" size={14} /> DOT
          </button>
          <button
            class="icon"
            aria-label="Copy DOT"
            title="Copy DOT"
            onclick={() => copyExport('dot')}
          >
            <Icon name="copy" size={14} />
          </button>
        </div>
        <div class="grp">
          <button onclick={() => downloadExport('json')} title="Download flow JSON (re-importable)">
            <Icon name="download" size={14} /> JSON
          </button>
          <button
            class="icon"
            aria-label="Copy JSON"
            title="Copy JSON"
            onclick={() => copyExport('json')}
          >
            <Icon name="copy" size={14} />
          </button>
        </div>
      </div>
      <details class="importflow">
        <summary><Icon name="download" size={15} /> Import JSON</summary>
        <p class="importhint">
          Load a flow export (or a bare <code>graph</code> / <code>{'{nodes, edges}'}</code> object)
          onto the canvas, then <b>Request review</b> — the inverse of canonical JSON export.
        </p>
        <div class="row">
          <input
            type="file"
            accept="application/json,.json"
            aria-label="import flow file"
            onchange={importFile}
          />
        </div>
        <textarea
          class="importbox"
          bind:value={importText}
          placeholder={'{"graph":{"nodes":[…],"edges":[…]}}'}
          aria-label="import flow json"
          rows="4"></textarea>
        <div class="row">
          <button onclick={() => importJSON(importText)} data-testid="import-load">
            <Icon name="download" size={14} /> Load into editor
          </button>
        </div>
      </details>
    </details>
    {#if metricsError}
      <div class="metrics err" data-testid="metrics-error">
        Analytics unavailable: {metricsError}
        <button class="linkbtn" onclick={loadMetrics}>Retry</button>
      </div>
    {:else if metrics && metrics.total > 0}
      <div class="metrics">
        <span class="exportlabel"><Icon name="diagram" size={15} /> Analytics</span>
        <span><b>{metrics.total}</b> decision{metrics.total === 1 ? '' : 's'}</span>
        <span class="ok">{metrics.completed} completed</span>
        <span class="err">{metrics.failed} failed</span>
        <span class="muted">avg {metrics.avg_duration_ms} ms</span>
        {#if automation}
          <span class="ok" data-testid="automation-rate">{automation.rate}% automated</span>
          <span class="muted">{automation.refer} referred</span>
        {/if}
        {#each Object.entries(metrics.by_variant ?? {}) as [variant, v] (variant)}
          <span class="muted">{variant}: {v.completed}/{v.started}</span>
        {/each}
        <a href={appHref('/decisions')}>view runs →</a>
      </div>
    {/if}

    <MonitorPanel {flowId} active={tab === 'monitor'} onaction={() => (error = '')} />

    <DeployPanel
      {flow}
      {flowId}
      {schedules}
      active={tab === 'deploy'}
      onaction={() => (error = '')}
      onreload={load}
      onpolicy={(policy) => {
        if (flow) flow = { ...flow, promotion_policy: policy };
      }}
      onschedules={loadSchedules}
    />

    {#if error}<p class="err">{error}</p>{/if}

    <div class="grid">
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <div
        class={['canvas', { focus: canvasMode === 'focus', collapsed: canvasMode === 'collapsed' }]}
        data-testid="flow-canvas"
        aria-label="design window"
        ondragover={(e) => e.preventDefault()}
        ondrop={onCanvasDrop}
      >
        {#if canvasMode === 'collapsed'}
          <button
            class="canvas-expand"
            onclick={() => setCanvasMode('board')}
            data-testid="canvas-mode-board"
            title="Show the design window"
          >
            <Icon name="diagram" size={15} /> Design window — {editNodes.length} node{editNodes.length ===
            1
              ? ''
              : 's'}, {editEdges.length} edge{editEdges.length === 1 ? '' : 's'} · click to expand
          </button>
        {:else}
          <div class="canvas-tools">
            <div class="view-toggle" aria-label="canvas view">
              <button
                class={{ active: canvasView === 'cards' }}
                aria-pressed={canvasView === 'cards'}
                onclick={() => setCanvasView('cards')}
                title="Show detailed node cards"
                data-testid="canvas-view-cards"
              >
                <Icon name="clipboard" size={14} /> Cards
              </button>
              <button
                class={{ active: canvasView === 'bpmn' }}
                aria-pressed={canvasView === 'bpmn'}
                onclick={() => setCanvasView('bpmn')}
                title="Render the canvas in BPMN process notation"
                aria-label="Process view (BPMN notation)"
                data-testid="canvas-view-bpmn"
              >
                <Icon name="diagram" size={14} /> Process
              </button>
            </div>
            <div class="view-toggle" role="group" aria-label="pointer tool">
              <button
                class={{ active: tool === 'select' }}
                aria-pressed={tool === 'select'}
                onclick={() => (tool = 'select')}
                title="Select (V) — drag to marquee-select nodes and edges; middle/right-drag pans"
                data-testid="tool-select"
              >
                <Icon name="cursor" size={14} /> Select
              </button>
              <button
                class={{ active: tool === 'pan' }}
                aria-pressed={tool === 'pan'}
                onclick={() => (tool = 'pan')}
                title="Pan (H) — drag anywhere to move the board"
                data-testid="tool-pan"
              >
                <Icon name="hand" size={14} /> Pan
              </button>
            </div>
            <button
              class="relax-btn"
              onclick={relax}
              title="Auto-arrange every node by flow order (the only thing that moves nodes you've placed)"
              data-testid="relax-layout"
            >
              <Icon name="diagram" size={14} /> Auto-layout
            </button>
            <button
              class="relax-btn"
              onclick={togglePanel}
              aria-pressed={panelOpen}
              title={panelOpen ? 'Hide the tools panel for a full canvas' : 'Show the tools panel'}
              data-testid="toggle-panel"
            >
              <Icon name={panelOpen ? 'chevron-right' : 'plus'} size={14} />
              {panelOpen ? 'Hide panel' : 'Tools'}
            </button>
            <button
              class={['relax-btn', { active: heatOn }]}
              aria-pressed={heatOn}
              onclick={toggleHeat}
              disabled={heatBusy}
              title="Tint each node by how often it's traversed across this flow's recorded decisions"
              data-testid="heatmap-toggle"
            >
              <Icon name="gauge" size={14} />
              {heatBusy ? 'Loading…' : 'Heatmap'}
            </button>
            <button
              class="relax-btn"
              onclick={replayLatest}
              disabled={replaying}
              title="Animate a recent decision's path through the canvas, node by node"
              data-testid="replay-decision"
            >
              <Icon name="play" size={14} />
              {replaying ? 'Replaying…' : 'Replay'}
            </button>
            {#if heatOn}<span class="heat-legend" data-testid="heat-legend">
                {heatTotal} decision{heatTotal === 1 ? '' : 's'} · count = traversals
              </span>{/if}
            <div class="view-toggle mode-toggle" aria-label="design window size">
              {#if canvasMode === 'focus'}
                <button
                  onclick={() => setCanvasMode('board')}
                  data-testid="canvas-mode-board"
                  title="Exit focus (Esc)"
                >
                  <Icon name="chevron-down" size={14} /> Exit focus
                </button>
              {:else}
                <button
                  onclick={() => setCanvasMode('focus')}
                  data-testid="canvas-mode-focus"
                  title="Take over the whole viewport for design work (Esc exits)"
                >
                  <Icon name="diagram" size={14} /> Focus
                </button>
                <button
                  onclick={() => setCanvasMode('collapsed')}
                  data-testid="canvas-mode-collapsed"
                  title="Collapse the design window to configure the workflow panels below"
                >
                  <Icon name="chevron-down" size={14} /> Collapse
                </button>
              {/if}
            </div>
          </div>
          <div class="node-rail" role="toolbar" aria-label="add node" data-testid="node-rail">
            {#each NODE_TYPES as t (t)}
              <button
                title={`Insert ${nodeTypeLabel(t)} node — click, or drag onto the board`}
                aria-label={`insert ${t} node`}
                draggable="true"
                ondragstart={(e) => onRailDragStart(e, t)}
                onclick={() => addNodeOfType(t)}
              >
                <Icon name={t} size={17} />
              </button>
            {/each}
          </div>
          <SvelteFlow
            bind:nodes
            bind:edges
            {nodeTypes}
            onconnect={onConnect}
            ondelete={onCanvasDelete}
            onnodeclick={({ node }) => selectNode(node.id)}
            onnodedragstop={foldPositions}
            onedgeclick={({ edge }) => selectEdge(Number(edge.id.slice(1)))}
            onpaneclick={() => selectNode(null)}
            panOnDrag={tool === 'pan' ? true : [1, 2]}
            selectionOnDrag={tool === 'select'}
            selectionMode={SelectionMode.Partial}
            forceColorMode={$theme}
            proOptions={{ hideAttribution: true }}
            fitView
            fitViewOptions={{ padding: 0.15, maxZoom: 1 }}
          >
            <Background />
            <Controls position="bottom-right" />
            <MiniMap position="bottom-right" zoomable pannable ariaLabel="board overview map" />
            <FlowBridge register={(api) => (flowApi = api)} />
          </SvelteFlow>
          {#if editNodes.length === 0}
            <div class="board-empty" data-testid="board-empty">
              <p>
                <b>Blank board.</b> Click a type on the left rail — or drag one here — to place your first
                node, then wire nodes by dragging between their handles.
              </p>
              <p class="muted">Start from <b>input</b>; every flow ends at an <b>output</b>.</p>
            </div>
          {/if}
          {#if panelOpen}
            <aside class="tools" aria-label="canvas tools">
              <h2>Add node</h2>
              <div class="row">
                <select bind:value={newType} aria-label="new node type">
                  {#each NODE_TYPES as t (t)}<option value={t}>{nodeTypeLabel(t)}</option>{/each}
                </select>
                <button onclick={addNode}>Add</button>
              </div>
              {#if editNodes.length <= 1}
                <p class="blank-hint">
                  New flow: pick a node (e.g. a <b>Scorecard</b> or <b>Decision table</b>) and
                  <b>Add</b>
                  it, then connect it from <code>input</code> on the canvas. <b>Auto-layout</b> arranges
                  them.
                </p>
              {/if}

              <h2>Nodes</h2>
              <ul class="nodes">
                {#each editNodes as n (n.id)}
                  <li class={{ sel: n.id === selectedId }}>
                    <button class="link" onclick={() => (selectedId = n.id)}>
                      <span class="nodeicon" title={n.type}><Icon name={n.type} size={15} /></span>
                      <span>{n.name || n.id}</span>
                      <span class="nodetype">{n.type}</span>
                    </button>
                    <button
                      class="x"
                      aria-label={`delete ${n.id}`}
                      onclick={() => deleteNode(n.id)}
                    >
                      <Icon name="trash" size={14} />
                    </button>
                  </li>
                {/each}
              </ul>

              <h2>Add edge</h2>
              <div class="row">
                <select bind:value={edgeFrom} aria-label="edge from">
                  <option value="">from…</option>
                  {#each editNodes as n (n.id)}<option value={n.id}>{n.id}</option>{/each}
                </select>
                <select bind:value={edgeTo} aria-label="edge to">
                  <option value="">to…</option>
                  {#each editNodes as n (n.id)}<option value={n.id}>{n.id}</option>{/each}
                </select>
                <input
                  bind:value={edgeBranch}
                  placeholder="branch"
                  aria-label="edge branch"
                  size="6"
                />
                <button onclick={addEdge}>Add edge</button>
              </div>
              <ul class="edges">
                {#each editEdges as e, i (i)}
                  <li>
                    {e.from} → {e.to}{e.branch ? ` (${e.branch})` : ''}
                    <button class="x" aria-label={`delete edge ${i}`} onclick={() => deleteEdge(i)}>
                      ✕
                    </button>
                  </li>
                {/each}
              </ul>
            </aside>
          {/if}

          {#if selectedEdge && selectedEdgeIdx !== null}
            <aside class="inspector" data-testid="edge-inspector" aria-label="edge inspector">
              <div class="insp-head">
                <span class="nodeicon"><Icon name="split" size={16} /></span>
                <b class="insp-title">{selectedEdge.from} → {selectedEdge.to}</b>
                <span class="nodetype">edge</span>
                <button
                  class="x"
                  aria-label="close inspector"
                  onclick={() => (selectedEdgeIdx = null)}
                  title="Close (the edge stays)"
                >
                  ✕
                </button>
              </div>
              <label>
                branch <input
                  value={selectedEdge.branch ?? ''}
                  oninput={(e) => updateSelectedEdgeBranch(e.currentTarget.value)}
                  placeholder="e.g. yes / no — empty for an unconditional edge"
                  aria-label="edge branch label"
                />
              </label>
              <p class="muted">
                A split takes the edge whose branch matches its recorded choice; other node types
                follow their single unlabelled edge.
              </p>
              <div class="row insp-foot">
                <button
                  class="insp-delete"
                  onclick={() => selectedEdgeIdx !== null && deleteEdge(selectedEdgeIdx)}
                  title="Remove this edge from the draft"
                >
                  <Icon name="trash" size={14} /> Delete edge
                </button>
              </div>
            </aside>
          {/if}

          {#if selected}
            <aside class="inspector" data-testid="node-inspector" aria-label="node inspector">
              <div class="insp-head">
                <span class="nodeicon" title={selected.type}>
                  <Icon name={selected.type} size={16} />
                </span>
                <b class="insp-title">{selected.name || selected.id}</b>
                <span class="nodetype">{selected.type}</span>
                <button
                  class="x"
                  aria-label="close inspector"
                  onclick={() => (selectedId = null)}
                  title="Close (the node stays)"
                >
                  ✕
                </button>
              </div>
              <label>
                name <input
                  value={selected.name}
                  oninput={(e) => updateSelected({ name: e.currentTarget.value })}
                  aria-label="node name"
                />
              </label>
              <label>
                type
                <select
                  value={selected.type}
                  onchange={(e) => updateSelected({ type: e.currentTarget.value as NodeType })}
                  aria-label="selected node type"
                >
                  {#each NODE_TYPES as t (t)}<option value={t}>{nodeTypeLabel(t)}</option>{/each}
                </select>
              </label>
              <label>
                lane <input
                  value={selected.lane ?? ''}
                  oninput={(e) => updateSelected({ lane: e.currentTarget.value || undefined })}
                  placeholder="Main"
                  aria-label="node lane"
                  list="lane-suggestions"
                />
              </label>
              <datalist id="lane-suggestions">
                {#each laneNames as l (l)}<option value={l}></option>{/each}
              </datalist>
              <NodeConfig {selected} {reusableComponents} {nodeCfg} {patchCfg} />
              <label>
                {STRUCTURED.includes(selected.type) ? 'config (JSON, advanced)' : 'config (JSON)'}
                <textarea
                  value={selected.config}
                  oninput={(e) => updateSelected({ config: e.currentTarget.value })}
                  aria-label="node config"
                  rows="4"></textarea>
              </label>
              <div class="row insp-foot">
                <button
                  onclick={duplicateSelected}
                  title="Clone this node (config and lane) next to it"
                >
                  <Icon name="copy" size={14} /> Duplicate
                </button>
                <button
                  class="insp-delete"
                  onclick={() => selectedId && deleteNode(selectedId)}
                  title="Remove this node and its edges from the draft"
                >
                  <Icon name="trash" size={14} /> Delete node
                </button>
              </div>
            </aside>
          {/if}
        {/if}
      </div>
    </div>

    <nav class="tabbar" aria-label="builder panels" bind:this={tabbarEl}>
      {#each TABS as t (t.id)}
        <button
          class={{ active: tab === t.id }}
          aria-pressed={tab === t.id}
          onclick={() => selectTab(t.id)}
          title={t.hint}
          data-testid={`tab-${t.id}`}
        >
          {t.label}
        </button>
      {/each}
    </nav>

    {#if tab === 'test'}
      <section data-testid="coverage-panel">
        <h2>
          Coverage / red-team
          <Hint label="Coverage">
            Fuzzes hundreds of synthetic inputs through the published graph and reports which nodes
            and branches were exercised — surfacing branches the fuzz never reached and the
            disposition spread. A red-team for your policy.
          </Hint>
        </h2>
        <button
          onclick={runCoverage}
          disabled={coverageBusy || !previewMocksValid}
          data-testid="run-coverage"
        >
          {coverageBusy ? 'Fuzzing…' : 'Run coverage'}
        </button>
        <p class="muted">
          Effectful graphs use the explicit dependency mocks in the Test decision section below.
          Missing reached dependencies fail loudly; untaken mocks are ignored.
        </p>
        {#if coverageReport}
          <div class="coverage" data-testid="coverage-report">
            <p class="muted">
              {coverageReport.runs} synthetic runs over {coverageReport.fields.length} input field{coverageReport
                .fields.length === 1
                ? ''
                : 's'}{coverageReport.fields.length
                ? ` (${coverageReport.fields.join(', ')})`
                : ''}.
            </p>
            {#if coverageReport.failed_runs > 0}
              <p class="err">
                {coverageReport.failed_runs} synthetic run{coverageReport.failed_runs === 1
                  ? ''
                  : 's'} failed in flow logic; inspect the graph before treating uncovered paths as dead.
              </p>
            {/if}
            {#if coverageReport.dispositions.approve + coverageReport.dispositions.refer + coverageReport.dispositions.decline > 0}
              <div class="cov-dispo">
                <Badge tone={dispositionTone('approve')}>
                  {coverageReport.dispositions.approve} approve
                </Badge>
                <Badge tone={dispositionTone('refer')}>
                  {coverageReport.dispositions.refer} refer
                </Badge>
                <Badge tone={dispositionTone('decline')}>
                  {coverageReport.dispositions.decline} decline
                </Badge>
              </div>
            {:else}
              <p class="muted">
                No policy is bound to this flow, so the fuzzed inputs produce no disposition spread
                — the node/branch coverage below still applies.
              </p>
            {/if}
            {#if coverageReport.dead_nodes.length || coverageReport.dead_branches.length}
              <div class="cov-dead">
                {#if coverageReport.dead_nodes.length}
                  <p>
                    <b>Not reached</b> in {coverageReport.runs} runs: {coverageReport.dead_nodes.join(
                      ', '
                    )}
                  </p>
                {/if}
                {#if coverageReport.dead_branches.length}
                  <p>
                    <b>Uncovered branches</b> — not taken in {coverageReport.runs} runs (a branch behind
                    a model score or a narrow input band may need targeted inputs to reach):
                  </p>
                  <ul>
                    {#each coverageReport.dead_branches as b (b.from + b.to + b.branch)}
                      <li><code>{b.from} → {b.to}</code> when <code>{b.branch}</code></li>
                    {/each}
                  </ul>
                {/if}
              </div>
            {:else}
              <p class="cov-clean">
                {coverageReport.branches.length
                  ? 'Full coverage — every node and branch was exercised.'
                  : 'Every node was exercised — this flow has no branches to cover.'}
              </p>
            {/if}
          </div>
        {/if}
      </section>

      <section>
        <h2>
          Test run
          <Hint label="Test run">
            Executes the version published/deployed in the selected environment on the same engine
            production uses. Shared draft edits autosave, then move through independent review
            before publication. The result links to the recorded trace (or tick Preview to record
            nothing).
          </Hint>
        </h2>
        {#if dirty}
          <p class="warn" data-testid="published-test-warning">
            Draft changes are durable but are not part of this run. Request review and publish the
            approved changeset first; this panel always exercises the selected environment's
            published/deployed version.
          </p>
        {/if}
        <div class="row">
          <select bind:value={env} aria-label="environment">
            {#each ENVIRONMENTS as e (e)}<option value={e}>{e}</option>{/each}
          </select>
          <button
            onclick={run}
            disabled={!flow ||
              running ||
              !dataValid ||
              (preview && !previewMocksValid) ||
              (!preview && (!decisionMetadataValid || !decisionTimeoutValid)) ||
              testVersion === 0}
            title={testVersion === 0
              ? env === 'sandbox'
                ? 'Publish a version before running it'
                : `Deploy a version to ${env} before running it`
              : `Runs v${testVersion} in ${env}`}
          >
            {running ? 'Running…' : 'Run published version'}
          </button>
          <button
            type="button"
            class="link"
            onclick={sampleFromSchema}
            disabled={!hasInputSchema}
            title={hasInputSchema
              ? 'Prefill the input from the published input schema'
              : 'This version has no input schema — publish one to generate a sample'}
          >
            Sample input
          </button>
          {#if testVersion > 0}
            <span class="muted" data-testid="test-target">v{testVersion} in {env}</span>
          {:else}
            <span class="warn" data-testid="test-target">
              {env === 'sandbox' ? 'Publish first' : `No ${env} deployment`}
            </span>
          {/if}
          <label
            class="preview-toggle"
            title="Run without recording a decision or consent assertion; consent-gated connectors require standing consent"
          >
            <input type="checkbox" bind:checked={preview} aria-label="preview (don't record)" />
            Preview (don't record)
          </label>
        </div>
        <div class="row">
          <input
            bind:value={entityType}
            placeholder="entity type (optional)"
            aria-label="entity type"
            size="16"
          />
          <input
            bind:value={entityID}
            placeholder="entity id (optional)"
            aria-label="entity id"
            size="16"
          />
        </div>
        {#if !preview}
          <details class="invocation-controls">
            <summary>Invocation and tracking</summary>
            <div class="invocation-grid">
              <label>
                Idempotency key
                <input
                  bind:value={decisionIdempotencyKey}
                  maxlength="256"
                  placeholder="application-decision-42"
                />
              </label>
              <label>
                Business reference
                <input
                  bind:value={decisionBusinessReference}
                  maxlength="256"
                  placeholder="application-42"
                />
              </label>
              <label>
                Correlation ID
                <input bind:value={decisionCorrelationID} maxlength="256" placeholder="trace-42" />
              </label>
              <label>
                Timeout (ms)
                <input type="number" min="0" max="120000" bind:value={decisionTimeoutMS} />
              </label>
            </div>
            <label class="metadata-label">
              Caller metadata
              <textarea
                bind:value={decisionMetadata}
                aria-label="decision caller metadata"
                rows="3"
                class={{ invalid: !decisionMetadataValid }}></textarea>
            </label>
            {#if !decisionMetadataValid}
              <p class="json-err">Caller metadata must be a valid JSON object.</p>
            {/if}
            {#if !decisionTimeoutValid}
              <p class="json-err">Timeout must be a whole number from 0 to 120000 ms.</p>
            {/if}
            <p class="muted">
              Reusing an idempotency key with the same payload returns the original decision;
              conflicting reuse is rejected. References and scalar metadata are searchable in
              decision history.
            </p>
          </details>
        {/if}
        <textarea
          bind:value={dataText}
          aria-label="input data"
          rows="3"
          class={{ invalid: !dataValid }}></textarea>
        {#if !dataValid}<p class="json-err">Not valid JSON — fix it before running.</p>{/if}
        <details class="preview-mocks">
          <summary>Preview dependency mocks</summary>
          <p class="muted">
            Supply deterministic outputs for reached connector, agent, model, or feature
            dependencies during record-free Preview and Coverage. Unreached mocks are ignored;
            missing reached dependencies fail loudly. Live decisions always use real providers.
          </p>
          <textarea
            bind:value={previewMocks}
            aria-label="preview dependency mocks"
            rows="5"
            class={{ invalid: !previewMocksValid }}></textarea>
          {#if !previewMocksValid}
            <p class="json-err">Mocks must be a valid JSON object.</p>
          {/if}
        </details>
        {#if runError}<p class="err" data-testid="run-error">{runError}</p>{/if}
        {#if runResult}
          <div
            class="verdict-card {dispositionTone(runResult.disposition)}"
            data-testid="run-verdict"
          >
            <div class="verdict-top">
              {#if runResult.disposition}
                <Badge tone={dispositionTone(runResult.disposition)}>{runResult.disposition}</Badge>
              {/if}
              <Badge tone={statusTone(runResult.status)}>{runResult.status}</Badge>
              {#if runResult.preapproval_id}
                <Badge tone="ok">pre-approved</Badge>
                <span
                  class="dur"
                  title="Served instantly from grant {runResult.preapproval_id} — the flow did not run"
                >
                  honored · flow skipped
                </span>
              {/if}
              {#each runReasonCodes as rc (rc.code)}
                <span class="rcode" title={rc.description}>{rc.code}</span>
              {/each}
              {#if runMs != null}<span class="dur">{runMs} ms</span>{/if}
              {#if !lastDecisionId}
                <span class="dur" title="Preview run — no decision was recorded">
                  preview · not recorded
                </span>
              {/if}
            </div>
            {#if runResult.error}
              <p class="verdict-err">{runResult.error}</p>
            {:else if runOutputFields.length}
              <dl class="verdict-out">
                {#each runOutputFields.slice(0, 6) as [k, v] (k)}
                  <dt>{k}</dt>
                  <dd>{fieldText(v)}</dd>
                {/each}
              </dl>
            {/if}
          </div>
        {/if}
        {#if result}
          <details class="raw-result">
            <summary>Raw result</summary>
            <pre data-testid="run-result">{result}</pre>
          </details>
        {:else}
          <pre data-testid="run-result" hidden>{result}</pre>
        {/if}
        {#if lastDecisionId}
          <div class="row">
            <a class="view-decision" href={appHref(`/decisions/${lastDecisionId}`)}>
              View the recorded decision →
            </a>
          </div>
          <div class="row">
            <span class="exportlabel"><Icon name="diagram" size={15} /> Run trace</span>
            <button onclick={downloadTrace} title="Download the run as a Mermaid sequence diagram">
              <Icon name="download" size={14} /> Sequence
            </button>
            <button
              class="icon"
              aria-label="Copy run trace"
              title="Copy sequence diagram"
              onclick={copyTrace}
            >
              <Icon name="copy" size={14} />
            </button>
          </div>
        {/if}
        <details class="api-call">
          <summary>Call this via the API</summary>
          <p class="muted">
            The same decision over HTTP — issue a key on the API keys page and swap in your host.
          </p>
          <CodeSnippet code={apiSnippet} label="curl command" />
        </details>
      </section>
    {/if}
    <TestBench
      {flow}
      {flowId}
      {env}
      {inputSchema}
      {hasInputSchema}
      {entityType}
      {entityID}
      active={tab === 'test'}
      onaction={() => (error = '')}
      onrecorded={loadMetrics}
    />

    {#if tab === 'discuss' && flow}
      <section class="discussion" data-testid="flow-discussion">
        <h2>Discussion</h2>
        <CommentThread subjectType="flow" subjectId={flowId} title="Flow discussion" />
      </section>
    {/if}

    <CopilotPanel
      {currentGraph}
      {importJSON}
      active={tab === 'copilot'}
      onaction={() => (error = '')}
    />
  {/if}
</main>

<style>
  main {
    max-width: 72rem;
    margin: 2rem auto;
    padding: 0 1rem;
    font-family: var(--font-ui);
    /* Float the canvas to the top as the primary surface; the operational panels
       sit behind the tab bar below it (CSS order avoids reordering the markup). */
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  main > .grid {
    order: 1;
  }
  main > .tabbar {
    order: 2;
  }
  /* Panels are components; their root sections are still children of main. */
  main > :global(section) {
    order: 3;
  }
  .tabbar {
    display: flex;
    gap: 0.25rem;
    flex-wrap: wrap;
    border-bottom: 1px solid var(--border);
    padding-bottom: 0;
  }
  .tabbar button {
    background: none;
    border: none;
    border-bottom: 2px solid transparent;
    border-radius: 0;
    padding: 0.5rem 0.8rem;
    color: var(--fg-muted);
    cursor: pointer;
    font-weight: 500;
  }
  .tabbar button.active {
    color: var(--fg);
    border-bottom-color: var(--accent);
  }
  button.primary {
    background: var(--accent);
    /* --on-accent is the per-persona contrast-safe ink on the accent fill; --accent-fg
       was never defined, so this fell back to white (2.15:1 on the builder's amber). */
    color: var(--on-accent);
    border: 1px solid var(--accent);
    font-weight: 600;
  }
  button.primary:disabled {
    opacity: 0.6;
  }
  textarea.invalid {
    border-color: var(--danger);
  }
  .json-err {
    margin: 0.2rem 0;
    color: var(--danger);
    font-size: 0.8rem;
  }
  .rcode {
    font-family: var(--font-mono);
    font-weight: 600;
    font-size: 0.78rem;
    color: var(--accent-ink);
    background: var(--surface-2);
    padding: 0.05rem 0.4rem;
    border-radius: 0.3rem;
  }
  .verdict-card {
    --tone: var(--fg-muted);
    margin: 0.5rem 0;
    padding: 0.7rem 0.9rem;
    border: 1px solid var(--tone);
    border-left-width: 4px;
    border-radius: var(--radius);
    background: color-mix(in srgb, var(--tone) 8%, var(--surface));
  }
  .verdict-card.ok {
    --tone: var(--ok);
  }
  .verdict-card.danger {
    --tone: var(--danger);
  }
  .verdict-card.warn {
    --tone: var(--warn);
  }
  .verdict-top {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .verdict-top .dur {
    margin-left: auto;
    font-size: 0.82rem;
    color: var(--fg-subtle);
    font-variant-numeric: tabular-nums;
  }
  .preview-toggle {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 0.85rem;
    color: var(--fg-muted);
    cursor: pointer;
    white-space: nowrap;
  }
  .invocation-controls {
    margin: 0.55rem 0;
  }
  .invocation-controls summary {
    cursor: pointer;
    color: var(--fg-muted);
  }
  .invocation-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr));
    gap: 0.55rem;
    margin: 0.65rem 0;
  }
  .invocation-grid label,
  .metadata-label {
    display: grid;
    gap: 0.2rem;
    color: var(--fg-muted);
    font-size: 0.82rem;
  }
  .verdict-err {
    margin: 0.5rem 0 0;
    color: var(--danger);
    font-size: 0.88rem;
  }
  .verdict-out {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.2rem 0.9rem;
    margin: 0.55rem 0 0;
    font-size: 0.88rem;
  }
  .verdict-out dt {
    color: var(--fg-subtle);
    font-family: var(--font-mono);
    font-size: 0.82rem;
  }
  .verdict-out dd {
    margin: 0;
    font-variant-numeric: tabular-nums;
    word-break: break-word;
  }
  .raw-result {
    margin: 0.3rem 0;
  }
  .raw-result summary {
    cursor: pointer;
    font-size: 0.82rem;
    color: var(--fg-muted);
    width: max-content;
  }
  .raw-result pre {
    margin-top: 0.4rem;
  }
  .api-call {
    margin: 0.8rem 0 0.2rem;
  }
  .api-call summary {
    cursor: pointer;
    font-size: 0.86rem;
    font-weight: 550;
    color: var(--fg);
    width: max-content;
  }
  .api-call .muted {
    margin: 0.4rem 0 0;
    font-size: 0.82rem;
  }
  /* Miro-style board: the canvas is the full center stage; the tools/inspector float
     over it as overlays rather than taking a fixed column. */
  .grid {
    position: relative;
  }
  .row {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
    margin: 0.5rem 0;
    align-items: center;
  }
  .check {
    display: flex;
    align-items: flex-start;
    gap: 0.4rem;
    font-size: 0.82rem;
    color: var(--fg-muted);
  }
  .blank-hint {
    margin: 0.5rem 0 0.2rem;
    padding: 0.5rem 0.7rem;
    font-size: 0.82rem;
    color: var(--fg-muted);
    background: var(--surface-2);
    border-radius: 0.4rem;
  }
  input,
  button,
  select,
  textarea {
    font: inherit;
    padding: 0.3rem 0.5rem;
  }
  textarea {
    width: 100%;
    font-family: var(--font-mono);
  }
  label {
    display: block;
    margin: 0.4rem 0;
    font-size: 0.85rem;
    color: var(--fg-muted);
  }
  .canvas {
    position: relative;
    /* Clip everything to the board: svelte-flow's edge SVGs extend past the pane
       and were widening the page at narrow viewports (21px body h-scroll @390px). */
    overflow: hidden;
    /* Board: the design window is the page's center of gravity — take the viewport
       minus the compact header + tab strip, never less than the old fixed height. */
    height: calc(100vh - 15rem);
    min-height: 520px;
    border: 1px solid var(--border-strong);
    border-radius: 0.5rem;
    background: var(--surface);
  }
  /* Focus: a full-viewport takeover for pure design work (Esc or Exit focus). */
  .canvas.focus {
    position: fixed;
    inset: 0;
    z-index: 40;
    height: 100vh;
    min-height: 0;
    border: none;
    border-radius: 0;
  }
  /* Collapsed: a slim strip that hands the page to the workflow panels below. */
  .canvas.collapsed {
    height: auto;
    min-height: 0;
    border-style: dashed;
  }
  .canvas-expand {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    width: 100%;
    padding: 0.65rem 0.9rem;
    border: none;
    background: transparent;
    color: var(--fg-muted);
    font-size: 0.9rem;
    cursor: pointer;
  }
  .canvas-expand:hover {
    color: var(--fg);
    background: var(--surface-2);
  }
  .mode-toggle {
    margin-left: auto;
  }
  .board-empty {
    position: absolute;
    inset: 0;
    display: grid;
    place-content: center;
    text-align: center;
    pointer-events: none;
    color: var(--fg-muted);
    padding: 0 4rem;
  }
  .board-empty p {
    margin: 0.2rem 0;
    max-width: 34rem;
  }
  /* svelte-flow paints edge labels on its default white background; in dark theme that
     left the light-token label text near-invisible (1.22:1). Bind both to theme tokens
     so branch conditions read in either theme. */
  /* Zoom (+/-/fit/lock) sits at the bottom-right corner, Miro-style; nudge it
     left of the overview map that shares the corner. */
  .canvas :global(.svelte-flow__controls.bottom.right) {
    margin-right: 14.5rem;
  }
  :global(.svelte-flow__edge-label) {
    background: var(--surface);
    color: var(--fg);
    padding: 1px 5px;
    border-radius: 4px;
    /* The label sits on the edge midpoint — the natural click target for
       selecting a branch edge. svelte-flow pins pointer-events: all inline on
       it without wiring label clicks to onedgeclick, so clicks there died;
       force them through to the interaction path beneath instead. */
    pointer-events: none !important;
  }
  .canvas-tools {
    position: absolute;
    top: 0.6rem;
    left: 0.6rem;
    right: 0.6rem;
    z-index: 7;
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
  }
  .view-toggle {
    display: inline-flex;
    border: 1px solid var(--border);
    border-radius: 8px;
    overflow: hidden;
    background: var(--surface-1);
    box-shadow: 0 1px 4px rgb(0 0 0 / 0.12);
  }
  .view-toggle button,
  .relax-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    padding: 0.25rem 0.6rem;
    font-size: 0.8rem;
    background: var(--surface-1);
  }
  .view-toggle button {
    border: 0;
    border-radius: 0;
    color: var(--fg-muted);
    box-shadow: none;
  }
  .view-toggle button + button {
    border-left: 1px solid var(--border);
  }
  .view-toggle button.active {
    color: var(--fg);
    background: color-mix(in srgb, var(--accent) 14%, var(--surface-1));
  }
  .relax-btn.active {
    color: var(--fg);
    background: color-mix(in srgb, var(--accent) 16%, var(--surface-1));
    border-color: var(--accent);
  }
  .heat-legend {
    align-self: center;
    margin-left: 0.2rem;
    font-size: 0.72rem;
    color: var(--fg-muted);
  }
  .coverage {
    margin-top: 0.6rem;
    font-size: 0.84rem;
  }
  .cov-dispo {
    display: flex;
    gap: 0.4rem;
    margin: 0.4rem 0;
  }
  .cov-dead {
    border-left: 3px solid var(--danger);
    padding-left: 0.6rem;
    margin-top: 0.4rem;
  }
  .cov-dead ul {
    margin: 0.2rem 0;
    padding-left: 1.1rem;
  }
  .cov-dead code {
    font-size: 0.78rem;
  }
  .cov-clean {
    color: var(--accent-ink);
    font-weight: 600;
  }
  .relax-btn {
    border: 1px solid var(--border);
    border-radius: 8px;
    box-shadow: 0 1px 4px rgb(0 0 0 / 0.12);
  }
  aside {
    position: absolute;
    top: 3.1rem;
    max-height: calc(100% - 3.7rem);
    overflow-y: auto;
    padding: 0.2rem 0.9rem 0.9rem;
    background: color-mix(in srgb, var(--surface) 92%, transparent);
    backdrop-filter: blur(6px);
    border: 1px solid var(--border);
    border-radius: 0.7rem;
    box-shadow: 0 10px 30px rgb(0 0 0 / 0.18);
    z-index: 6;
    font-size: 0.92rem;
  }
  /* The build palette docks left; the inspector opens right where properties live
     in every design tool — selecting a node never covers what you're wiring. */
  aside.tools {
    left: 3.8rem;
    width: 16rem;
  }
  .node-rail {
    position: absolute;
    top: 3.1rem;
    left: 0.6rem;
    max-height: calc(100% - 3.7rem);
    overflow-y: auto;
    z-index: 6;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
    padding: 0.35rem;
    background: color-mix(in srgb, var(--surface) 92%, transparent);
    backdrop-filter: blur(6px);
    border: 1px solid var(--border);
    border-radius: 0.7rem;
    box-shadow: 0 10px 30px rgb(0 0 0 / 0.18);
  }
  .node-rail button {
    display: grid;
    place-items: center;
    width: 2.1rem;
    height: 2.1rem;
    padding: 0;
    border: none;
    border-radius: 0.5rem;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
  }
  .node-rail button:hover {
    background: var(--surface-2);
    color: var(--fg);
  }
  aside.inspector {
    right: 0.6rem;
    width: 22rem;
  }
  .insp-head {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    position: sticky;
    top: 0;
    padding: 0.65rem 0 0.5rem;
    background: inherit;
    border-bottom: 1px solid var(--border);
    z-index: 1;
  }
  .insp-title {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .insp-head .x {
    margin-left: auto;
  }
  .insp-foot {
    margin-top: 0.8rem;
    padding-top: 0.6rem;
    border-top: 1px solid var(--border);
  }
  .insp-delete {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    color: var(--danger);
  }
  .flowhead {
    display: flex;
    align-items: center;
    gap: 0.7rem;
    margin: 0.4rem 0 0.5rem;
  }
  .flowhead h1 {
    margin: 0;
    font-size: 1.45rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .unsaved {
    flex: none;
    font-size: 0.75rem;
    font-weight: 600;
    color: var(--warn, #b26a00);
    white-space: nowrap;
  }
  .draft-state,
  .collaborators {
    flex: none;
    padding: 0.18rem 0.48rem;
    border: 1px solid var(--border);
    border-radius: 999px;
    color: var(--fg-muted);
    font-size: 0.72rem;
    white-space: nowrap;
  }
  .collaborators {
    max-width: 14rem;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .conflict-panel {
    margin: 0 0 0.7rem;
    padding: 0.75rem 0.9rem;
    border: 1px solid var(--warn);
    border-radius: 10px;
    background: color-mix(in srgb, var(--warn) 8%, var(--surface));
  }
  .conflict-panel h2 {
    margin: 0;
    font-size: 1rem;
  }
  .conflict-panel p {
    margin: 0.45rem 0;
  }
  .conflict-compare {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.65rem;
    margin: 0.75rem 0;
  }
  .conflict-compare article {
    display: grid;
    gap: 0.25rem;
    padding: 0.65rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--surface);
  }
  .conflict-compare span,
  .conflict-compare small {
    overflow-wrap: anywhere;
  }
  @media (max-width: 720px) {
    .conflict-compare {
      grid-template-columns: 1fr;
    }
  }
  .authoring-status {
    display: grid;
    grid-template-columns: minmax(15rem, 0.8fr) minmax(20rem, 1.2fr);
    gap: 0.8rem;
    margin: 0 0 0.7rem;
    padding: 0.75rem;
    border: 1px solid var(--border);
    border-radius: 10px;
    background: var(--surface);
  }
  .authoring-status h2 {
    margin: 0 0 0.45rem;
    font-size: 0.92rem;
  }
  .authoring-status label {
    display: grid;
    gap: 0.25rem;
    color: var(--fg-muted);
    font-size: 0.76rem;
  }
  .authoring-status input,
  .authoring-status textarea {
    width: 100%;
    box-sizing: border-box;
  }
  .revision-history {
    margin: 0.5rem 0;
    font-size: 0.76rem;
  }
  .revision-history summary {
    cursor: pointer;
    color: var(--accent-ink);
  }
  .revision-history ol {
    display: grid;
    gap: 0.35rem;
    max-height: 15rem;
    margin: 0.4rem 0;
    padding-left: 1.4rem;
    overflow: auto;
  }
  .revision-history li {
    display: grid;
    justify-items: start;
    gap: 0.18rem;
  }
  .archive-confirm {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.4rem;
    margin-top: 0.5rem;
  }
  .archive-confirm span {
    flex-basis: 100%;
    color: var(--fg-muted);
    font-size: 0.76rem;
  }
  .changesets {
    display: grid;
    gap: 0.55rem;
  }
  .changesets article {
    padding: 0.55rem 0.65rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-1);
  }
  .changeset-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .changeset-state {
    padding: 0.1rem 0.42rem;
    border-radius: 999px;
    background: var(--surface-2);
    color: var(--fg-muted);
    font-size: 0.7rem;
    text-transform: capitalize;
  }
  .changeset-state.approved,
  .changeset-state.published {
    color: var(--ok);
    background: color-mix(in srgb, var(--ok) 12%, transparent);
  }
  .checks {
    display: grid;
    gap: 0.25rem;
    margin: 0.45rem 0;
    padding: 0;
    list-style: none;
    color: var(--ok);
    font-size: 0.76rem;
  }
  .checks li {
    display: grid;
  }
  .checks span,
  .checks small {
    color: var(--fg-muted);
  }
  .changeset-impact {
    margin: 0.5rem 0;
    padding: 0.5rem 0.6rem;
    border-radius: 7px;
    background: var(--surface-2);
    font-size: 0.76rem;
  }
  .changeset-impact ul {
    margin: 0.3rem 0 0;
    padding-left: 1.1rem;
  }
  .semantic-diff {
    font-size: 0.76rem;
  }
  .semantic-diff summary {
    cursor: pointer;
    color: var(--accent);
  }
  .semantic-diff ul {
    display: grid;
    gap: 0.2rem;
    margin: 0.4rem 0;
    padding-left: 1.1rem;
  }
  .semantic-diff li {
    display: flex;
    gap: 0.45rem;
    align-items: baseline;
  }
  .backlink {
    font-size: 1.2rem;
    text-decoration: none;
    padding: 0.1rem 0.4rem;
    border-radius: 0.4rem;
  }
  .backlink:hover {
    background: var(--surface-2);
  }
  .head-actions {
    margin-left: auto;
    display: flex;
    gap: 0.5rem;
    flex: none;
    align-items: center;
  }
  /* The circled robot — same visual language as the circled "i"/"?" affordances. */
  .iconbtn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 2.1rem;
    height: 2.1rem;
    padding: 0;
    border-radius: 999px;
    border: 1px solid var(--border);
    background: var(--surface-2);
    color: var(--fg-muted);
    cursor: pointer;
  }
  .iconbtn:hover {
    color: var(--fg);
    border-color: color-mix(in srgb, var(--accent) 45%, var(--border));
  }
  .iconbtn:disabled {
    opacity: 0.6;
    cursor: default;
  }
  .flow-desc {
    margin: -0.2rem 0 0.5rem;
    font-size: 0.9rem;
  }
  p.flow-desc {
    display: flex;
    align-items: baseline;
    gap: 0.4rem;
  }
  .flow-desc textarea {
    width: 100%;
    box-sizing: border-box;
    font: inherit;
    font-size: 0.9rem;
    padding: 0.45rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface);
    color: var(--fg);
    resize: vertical;
  }
  .desc-actions {
    display: flex;
    gap: 0.5rem;
    margin-top: 0.4rem;
  }
  .pencil {
    background: none;
    border: none;
    padding: 0 0.2rem;
    font: inherit;
    color: var(--fg-subtle);
    cursor: pointer;
  }
  .pencil:hover {
    color: var(--fg);
  }
  .analyze {
    border: 1px solid color-mix(in srgb, var(--accent) 35%, var(--border));
    border-radius: 10px;
    padding: 0.6rem 0.9rem;
    margin: 0 0 0.5rem;
    background: color-mix(in srgb, var(--accent) 5%, transparent);
    order: 0; /* stays with the header, above the canvas grid */
  }
  .analyze-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
  }
  .analyze-head b {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }
  .analyze-out {
    white-space: pre-wrap;
    word-break: break-word;
    margin: 0.4rem 0 0;
    font-family: var(--font-mono, monospace);
    font-size: 0.85rem;
  }
  .sharebar {
    margin: 0 0 0.5rem;
  }
  .sharebar > summary {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    cursor: pointer;
    font-size: 0.85rem;
    color: var(--fg-muted);
    padding: 0.25rem 0.5rem;
    border-radius: 0.4rem;
  }
  .sharebar > summary:hover {
    background: var(--surface-2);
    color: var(--fg);
  }
  .sharebar[open] {
    padding: 0.4rem 0.7rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 0.6rem;
    background: var(--surface-2);
  }
  @media (max-width: 720px) {
    /* Narrow screens can't fit the floating toolbar and the floating tools panel
       over the canvas without them colliding (both anchored top: 0.6rem). Drop the
       overlay model: stack the toolbar, canvas, and panel in normal flow instead. */
    .grid {
      display: flex;
      flex-direction: column;
      gap: 0.6rem;
    }
    .flowhead {
      flex-wrap: wrap;
    }
    .head-actions {
      width: 100%;
      margin-left: 0;
    }
    .authoring-status {
      grid-template-columns: 1fr;
    }
    .canvas {
      display: flex;
      flex-direction: column;
      height: auto;
      min-height: 0;
    }
    .canvas-tools {
      position: static;
      order: -1;
    }
    .canvas :global(.svelte-flow) {
      height: 60vh;
      min-height: 360px;
    }
    .node-rail {
      position: static;
      order: -1;
      flex-direction: row;
      flex-wrap: wrap;
    }
    aside {
      position: static;
      width: auto;
      max-height: none;
      box-shadow: none;
    }
  }
  h2 {
    font-size: 0.9rem;
    margin: 0.8rem 0 0.3rem;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    color: var(--fg-subtle);
  }
  ul.nodes,
  ul.edges {
    list-style: none;
    padding: 0;
    margin: 0;
  }
  ul li {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 0.15rem 0.3rem;
  }
  li.sel {
    background: #8882;
    border-radius: 0.3rem;
  }
  button.link {
    background: none;
    border: none;
    padding: 0.15rem 0.2rem;
    color: var(--fg);
    cursor: pointer;
    text-align: left;
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    flex: 1;
    min-width: 0;
    justify-content: flex-start;
  }
  button.link:hover {
    color: var(--link);
    background: none;
  }
  .nodeicon {
    display: inline-flex;
    color: var(--accent);
  }
  .nodetype {
    margin-left: auto;
    font-size: 0.7rem;
    color: var(--fg-subtle);
    font-family: var(--font-mono);
  }
  button.x {
    border: none;
    background: none;
    color: var(--fg-subtle);
    cursor: pointer;
    /* ≥24px touch/click target even though the glyph is small (WCAG 2.5.8). */
    min-width: 24px;
    min-height: 24px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 0.15rem;
  }
  button.x:hover {
    color: var(--danger);
    background: none;
  }
  .export {
    align-items: center;
    gap: 0.4rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    padding: 0.35rem 0.6rem;
    background: var(--surface);
  }
  .exportlabel {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 0.8rem;
    color: var(--fg-muted);
    font-weight: 550;
  }
  .metrics {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.9rem;
    margin: 0.5rem 0;
    padding: 0.5rem 0.7rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
    font-size: 0.88rem;
  }
  .metrics .muted {
    color: var(--fg-subtle);
  }
  .drift {
    display: flex;
    flex-wrap: wrap;
    gap: 0.6rem;
    align-items: center;
    margin-top: 0.6rem;
    font-size: 0.82rem;
  }
  .deploy {
    margin: 0.6rem 0;
    padding: 0.7rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
  }
  .linkbtn {
    background: none;
    border: none;
    color: var(--fg-subtle);
    cursor: pointer;
    padding: 0 0 0 0.3rem;
    font-size: 0.78rem;
    text-decoration: underline;
  }
  .linkbtn:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .requests {
    margin-top: 0.8rem;
  }
  .versions {
    margin: 0.6rem 0;
    padding: 0.7rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
  }
  .diff {
    list-style: none;
    padding: 0;
    margin: 0.5rem 0 0;
    font-family: var(--font-mono);
    font-size: 0.85rem;
  }
  .export .grp {
    display: inline-flex;
  }
  .export .grp button:first-child {
    border-top-right-radius: 0;
    border-bottom-right-radius: 0;
  }
  .export .grp button.icon {
    border-top-left-radius: 0;
    border-bottom-left-radius: 0;
    border-left: none;
    padding: 0.4rem 0.5rem;
  }
  .importflow {
    margin: 0.6rem 0;
  }
  .importflow > summary {
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.9rem;
    color: var(--fg-muted);
    width: max-content;
  }
  .importflow > summary:hover {
    color: var(--fg);
  }
  .importhint {
    color: var(--fg-subtle);
    font-size: 0.85rem;
    margin: 0.5rem 0;
  }
  .importbox {
    width: 100%;
    box-sizing: border-box;
    resize: vertical;
  }
  pre {
    background: #8881;
    padding: 0.8rem;
    border-radius: 0.5rem;
    min-height: 2rem;
  }
  .err {
    color: var(--danger);
  }
  .ok {
    color: var(--ok);
  }
  .changed {
    color: var(--accent);
    font-weight: 600;
  }
  .muted {
    font-size: 0.8rem;
    color: var(--fg-subtle);
    margin: 0.5rem 0 0.2rem;
  }
  .band {
    border-left: 2px solid #8883;
    padding-left: 0.5rem;
    margin: 0.35rem 0;
  }
</style>

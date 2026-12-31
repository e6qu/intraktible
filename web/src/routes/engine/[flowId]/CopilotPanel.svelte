<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- The Copilot tab of a flow: explain the graph on the canvas, suggest a node
     breakdown for a described decision, or generate a graph and apply it. -->
<script lang="ts">
  import { copilotExplain, copilotSuggest, copilotGenerate, type FlowGraph } from '#lib/api';
  import { toast } from '#lib/toast';
  import { msg } from './shared';

  // currentGraph is the graph on the canvas; importJSON applies a generated one
  // to it. Both are the page's, which owns the graph. active is whether this tab
  // is showing. onaction tells the page an action started.
  let {
    currentGraph,
    importJSON,
    active,
    onaction
  }: {
    currentGraph: () => FlowGraph;
    importJSON: (text: string) => void;
    active: boolean;
    onaction: () => void;
  } = $props();

  // API calls authenticate via the session cookie (empty key -> no X-Api-Key header).
  const key = '';

  // Authoring copilot: explain the live graph, or suggest logic from a description.
  let copilotPrompt = $state('');
  let copilotOut = $state('');
  let copilotBusy = $state(false);
  async function explainFlow() {
    copilotBusy = true;
    copilotOut = '';
    onaction();
    try {
      copilotOut = await copilotExplain(key, currentGraph());
    } catch (e) {
      toast.error(msg(e));
    } finally {
      copilotBusy = false;
    }
  }
  async function suggestLogic() {
    if (!copilotPrompt.trim() || copilotBusy) return;
    copilotBusy = true;
    copilotOut = '';
    onaction();
    try {
      copilotOut = await copilotSuggest(key, copilotPrompt.trim());
    } catch (e) {
      toast.error(msg(e));
    } finally {
      copilotBusy = false;
    }
  }
  // Generate a server-validated graph and apply it to the canvas (reuses importJSON,
  // so the result is reviewed before publish). A model that can't produce a valid
  // flow surfaces the server's 422 message rather than applying anything.
  async function generateFlow() {
    if (!copilotPrompt.trim() || copilotBusy) return;
    copilotBusy = true;
    copilotOut = '';
    onaction();
    try {
      const graph = await copilotGenerate(key, copilotPrompt.trim());
      importJSON(JSON.stringify(graph));
      copilotOut = 'Generated a flow and applied it to the canvas — review it, then Publish.';
    } catch (e) {
      toast.error(msg(e));
    } finally {
      copilotBusy = false;
    }
  }
</script>

{#if active}
  <section class="copilot" data-testid="copilot">
    <h2>Authoring copilot</h2>
    <p class="muted">
      Ask the AI to explain this flow, or describe the decision logic you want and get a suggested
      node breakdown to build. (Backed by the configured AI provider.)
    </p>
    <div class="copilot-actions">
      <button onclick={explainFlow} disabled={copilotBusy}>Explain this flow</button>
    </div>
    <form
      class="copilot-ask"
      onsubmit={(e) => {
        e.preventDefault();
        suggestLogic();
      }}
    >
      <textarea
        bind:value={copilotPrompt}
        aria-label="copilot prompt"
        rows="3"
        placeholder="e.g. Auto-approve applicants with fico ≥ 720 and income ≥ 50k; refer 640–720; decline below 640."
      ></textarea>
      <div class="copilot-buttons">
        <button type="submit" disabled={copilotBusy || !copilotPrompt.trim()}>
          {copilotBusy ? 'Thinking…' : 'Suggest logic'}
        </button>
        <button
          type="button"
          class="primary"
          onclick={generateFlow}
          disabled={copilotBusy || !copilotPrompt.trim()}
        >
          Generate &amp; apply a flow
        </button>
      </div>
    </form>
    {#if copilotOut}
      <pre class="copilot-out" data-testid="copilot-output">{copilotOut}</pre>
    {/if}
  </section>
{/if}

<style>
  .copilot-actions {
    margin: 0.6rem 0;
  }
  .copilot-ask {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .copilot-ask textarea {
    width: 100%;
    box-sizing: border-box;
    font: inherit;
    padding: 0.5rem 0.6rem;
    resize: vertical;
  }
  .copilot-buttons {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .copilot-out {
    margin-top: 0.8rem;
    padding: 0.8rem 1rem;
    background: var(--surface-2);
    border: 1px solid var(--border);
    border-radius: var(--radius);
    white-space: pre-wrap;
    font-family: var(--font-ui);
    font-size: 0.92rem;
    line-height: 1.45;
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
  button,
  textarea {
    font: inherit;
    padding: 0.3rem 0.5rem;
  }
  textarea {
    width: 100%;
    font-family: var(--font-mono);
  }
  h2 {
    font-size: 0.9rem;
    margin: 0.8rem 0 0.3rem;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    color: var(--fg-subtle);
  }
  pre {
    background: #8881;
    padding: 0.8rem;
    border-radius: 0.5rem;
    min-height: 2rem;
  }
  .muted {
    font-size: 0.8rem;
    color: var(--fg-subtle);
    margin: 0.5rem 0 0.2rem;
  }
</style>

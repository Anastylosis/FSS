<script lang="ts">
  interface Props {
    summary: string;
    /** Log text; shown in a scrollable monospaced block. */
    text: string;
    open?: boolean;
  }
  let { summary, text, open = $bindable(false) }: Props = $props();
</script>

<details bind:open>
  <summary>{summary}</summary>
  <!-- tabindex lets keyboard users scroll the log -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <pre tabindex="0" role="region" aria-label={summary}>{text}</pre>
</details>

<style>
  details { border: 1px solid var(--border); border-radius: var(--radius-md); background: var(--surface-1); }
  summary {
    display: flex; align-items: center; gap: var(--space-2);
    padding: var(--space-3) var(--space-4);
    font-weight: 600; font-size: var(--text-sm);
    cursor: pointer; list-style: none; border-radius: var(--radius-md);
  }
  summary::-webkit-details-marker { display: none; }
  summary::before {
    content: '';
    width: 0.5rem; height: 0.5rem; flex: none;
    border-right: 2px solid var(--text-2); border-bottom: 2px solid var(--text-2);
    transform: rotate(-45deg);
    transition: transform var(--dur-base) var(--ease-out);
  }
  details[open] > summary::before { transform: rotate(45deg); }
  summary:hover { background: var(--surface-2); }
  pre {
    margin: 0; padding: var(--space-3) var(--space-4);
    max-height: 14rem; overflow: auto;
    border-top: 1px solid var(--border);
    background: var(--surface-0);
    border-radius: 0 0 var(--radius-md) var(--radius-md);
    font-family: var(--font-mono); font-size: var(--text-xs); line-height: 1.6;
    color: var(--text-2);
    white-space: pre-wrap; overflow-wrap: anywhere;
  }
</style>

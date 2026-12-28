<script lang="ts">
  import { tick } from 'svelte';
  import { Icon, Spinner } from '../lib';
  import { scrape } from '../lib/scrape.svelte';

  const text = $derived.by(() => {
    const n = scrape.targets.length;
    switch (scrape.phase) {
      case 'starting': return 'Starting…';
      case 'running': return n > 1 ? `Updating ${Math.min(scrape.doneCount + 1, n)} of ${n}` : 'Updating…';
      case 'stopping': return 'Stopping…';
      case 'finished':
        if (scrape.result?.stopped) return 'Update stopped';
        return scrape.errors.length ? 'Update finished, with problems' : 'Update finished';
      default: return '';
    }
  });

  async function open() {
    scrape.openPanel();
    await tick();
    document.getElementById('scrape-panel-title')?.focus();
  }
</script>

{#if scrape.phase !== 'idle'}
  <button type="button" class="ind" onclick={open} aria-expanded={scrape.panelOpen} aria-controls="scrape-panel">
    {#if scrape.active}
      <Spinner size={14} />
    {:else if scrape.errors.length || scrape.result?.stopped}
      <span class="warn"><Icon name="warning" size={14} /></span>
    {:else}
      <span class="ok"><Icon name="check-circle" size={14} /></span>
    {/if}
    <span>{text}</span>
    <span class="more">{scrape.panelOpen ? 'Hide details' : 'Show details'}</span>
  </button>
{/if}

<style>
  .ind { display: inline-flex; align-items: center; gap: var(--space-2); min-height: 1.75rem; padding: 0 var(--space-2); margin-left: calc(var(--space-2) * -1); border: 0; border-radius: var(--radius-sm); background: transparent; color: var(--text); font: inherit; cursor: pointer; min-width: 0; }
  .ind:hover { background: var(--surface-2); }
  .more { color: var(--text-2); text-decoration: underline; text-underline-offset: 2px; white-space: nowrap; }
  .ok { display: grid; color: var(--success); }
  .warn { display: grid; color: var(--warning); }
</style>

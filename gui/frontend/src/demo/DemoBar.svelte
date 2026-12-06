<script lang="ts">
  import { onMount } from 'svelte';
  import { Button, theme } from '../lib';
  import { scrape } from '../lib/scrape.svelte';
  import { DemoDriver, modeFor, targetsFor, type Scenario } from './driver';

  const driver = new DemoDriver();
  scrape.useDriver(driver);

  const params = new URLSearchParams(location.search);
  const buttons: { s: Scenario; label: string }[] = [
    { s: 'running', label: 'Running' },
    { s: 'success', label: 'Success' },
    { s: 'summary', label: 'Problems' },
    { s: 'collapse', label: 'Collapse' },
    { s: 'refusal', label: 'Nothing found' },
    { s: 'stopped', label: 'Stop it' }
  ];

  async function play(s: Scenario) {
    driver.scenario = s;
    try {
      await scrape.start({ targets: targetsFor(s), mode: modeFor(s), label: s === 'summary' || s === 'running' ? 'all studios' : undefined });
    } catch {
      return;
    }
    if (s === 'stop-confirm') setTimeout(() => (scrape.confirmingStop = true), 700);
    if (s === 'stopping' || s === 'stopped') setTimeout(() => void scrape.stop(), 700);
  }

  onMount(() => {
    const t = params.get('theme');
    if (t === 'dark' || t === 'light') theme.set(t);
    const s = params.get('state') as Scenario | null;
    if (s) void play(s);
  });
</script>

<div class="bar" role="group" aria-label="Demo controls">
  <span>Demo</span>
  {#each buttons as b (b.s)}
    <Button size="sm" onclick={() => play(b.s)} disabled={!scrape.canStart}>{b.label}</Button>
  {/each}
</div>

<style>
  .bar { position: fixed; left: calc(var(--sidebar-width) + var(--space-4)); bottom: 3rem; z-index: 5; display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); padding: var(--space-2) var(--space-3); border: 1px dashed var(--border-strong); border-radius: var(--radius-md); background: var(--surface-1); font-size: var(--text-sm); }
  span { color: var(--text-2); font-weight: 600; }
</style>

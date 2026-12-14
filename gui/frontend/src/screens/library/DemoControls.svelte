<script lang="ts">
  import { Button } from '../../lib';
  import { demoState, type Mode } from './demo';

  let { onchange }: { onchange: () => void } = $props();

  let mode = $state<Mode>(demoState.mode);
  let slow = $state(demoState.slow);

  const modes: { m: Mode; label: string }[] = [
    { m: 'normal', label: 'Normal' },
    { m: 'empty', label: 'Empty library' },
    { m: 'nodb', label: 'Library not set up' },
    { m: 'error', label: 'Error' },
    { m: 'hang', label: 'Search stalls' }
  ];

  function pick(m: Mode) {
    demoState.mode = mode = m;
    onchange();
  }
  function toggleSlow() {
    demoState.slow = slow = !slow;
  }
</script>

<div class="bar" role="group" aria-label="Library demo controls">
  <span>Library demo</span>
  {#each modes as o (o.m)}
    <Button size="sm" variant={mode === o.m ? 'primary' : 'secondary'} onclick={() => pick(o.m)}>{o.label}</Button>
  {/each}
  <Button size="sm" variant={slow ? 'primary' : 'secondary'} aria-pressed={slow} onclick={toggleSlow}>Slow answers</Button>
</div>

<style>
  .bar { position: fixed; right: var(--space-4); bottom: 3rem; z-index: 5; display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); padding: var(--space-2) var(--space-3); border: 1px dashed var(--border-strong); border-radius: var(--radius-md); background: var(--surface-1); font-size: var(--text-sm); max-width: 38rem; }
  span { color: var(--text-2); font-weight: 600; }
</style>

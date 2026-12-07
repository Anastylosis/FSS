<script lang="ts">
  import { onMount } from 'svelte';
  import { Button, Switch } from '../../lib';
  import { useChecker } from './checker';
  import { EXAMPLES, demoChecker, demoState } from './demo.svelte';

  let { onpick }: { onpick: (url: string) => void } = $props();

  useChecker(demoChecker);

  onMount(() => {
    const p = new URLSearchParams(location.search);
    if (p.has('slow')) demoState.slow = true;
    const u = p.get('u');
    if (u) onpick(u);
  });
</script>

<div class="bar" role="group" aria-label="Add studio demo">
  <span>Examples</span>
  {#each EXAMPLES as e (e.url)}
    <Button size="sm" onclick={() => onpick(e.url)}>{e.label}</Button>
  {/each}
  <Switch bind:checked={demoState.slow}>Slow first answer</Switch>
</div>

<style>
  .bar { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); margin-top: var(--space-6); padding: var(--space-2) var(--space-3); border: 1px dashed var(--border-strong); border-radius: var(--radius-md); font-size: var(--text-sm); }
  span { color: var(--text-2); font-weight: 600; }
</style>

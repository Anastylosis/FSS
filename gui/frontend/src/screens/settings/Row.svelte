<script lang="ts">
  import type { Snippet } from 'svelte';
  interface Props { label: string; children: Snippet; action?: Snippet }
  let { label, children, action }: Props = $props();
</script>

<div class="row">
  <div class="label">{label}</div>
  <div class="main">
    <div class="value">{@render children()}</div>
    {#if action}<div class="act">{@render action()}</div>{/if}
  </div>
</div>

<style>
  .row { display: grid; grid-template-columns: minmax(0, 8rem) minmax(0, 1fr); gap: var(--space-1) var(--space-4); align-items: baseline; }
  .label { font-size: var(--text-sm); color: var(--text-2); }
  .main { display: flex; flex-direction: column; gap: var(--space-2); min-width: 0; align-items: flex-start; }
  .value { min-width: 0; overflow-wrap: anywhere; text-wrap: pretty; }
  .act { display: flex; gap: var(--space-2); flex-wrap: wrap; }
  @media (max-width: 40rem) { .row { grid-template-columns: minmax(0, 1fr); } }
</style>

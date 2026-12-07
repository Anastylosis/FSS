<script lang="ts">
  import type { Snippet } from 'svelte';
  interface Props { title: string; intro?: string; children: Snippet; id?: string }
  let { title, intro, children, id }: Props = $props();
  const hid = $props.id();
</script>

<section {id} aria-labelledby={hid}>
  <header>
    <h2 id={hid}>{title}</h2>
    {#if intro}<p>{intro}</p>{/if}
  </header>
  <div class="body">{@render children()}</div>
</section>

<style>
  section { padding-top: var(--space-5); border-top: 1px solid var(--border); display: grid; grid-template-columns: minmax(0, 11rem) minmax(0, 1fr); gap: var(--space-3) var(--space-5); }
  header { display: flex; flex-direction: column; gap: var(--space-1); align-self: start; }
  h2 { font-size: var(--text-md); font-weight: 650; }
  p { font-size: var(--text-sm); color: var(--text-2); text-wrap: pretty; }
  .body { display: flex; flex-direction: column; gap: var(--space-4); min-width: 0; }
  @media (max-width: 52rem) { section { grid-template-columns: minmax(0, 1fr); } }
</style>

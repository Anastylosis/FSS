<script lang="ts">
  import Icon from '../icons/Icon.svelte';

  interface Props {
    page: number; // 1-based
    pageSize: number;
    total: number;
    onpage: (page: number) => void;
  }
  let { page, pageSize, total, onpage }: Props = $props();

  const fmt = new Intl.NumberFormat();
  const pageCount = $derived(Math.max(1, Math.ceil(total / pageSize)));
  const from = $derived(total === 0 ? 0 : (page - 1) * pageSize + 1);
  const to = $derived(Math.min(total, page * pageSize));

  // Compact window: first, last, and neighbours of the current page.
  const pages = $derived.by(() => {
    const keep = new Set([1, pageCount, page - 1, page, page + 1]);
    const out: (number | 'gap')[] = [];
    let prev = 0;
    for (const n of [...keep].filter((n) => n >= 1 && n <= pageCount).sort((a, b) => a - b)) {
      if (n - prev > 1) out.push('gap');
      out.push(n);
      prev = n;
    }
    return out;
  });
</script>

<nav class="pager" aria-label="Pagination">
  <p class="range num" aria-live="polite">{fmt.format(from)}&ndash;{fmt.format(to)} of {fmt.format(total)}</p>
  <ul>
    <li>
      <button type="button" class="step" disabled={page <= 1} aria-label="Previous page" onclick={() => onpage(page - 1)}>
        <Icon name="chevron-left" size={18} />
      </button>
    </li>
    {#each pages as p, i (p === 'gap' ? `g${i}` : p)}
      <li>
        {#if p === 'gap'}
          <span class="gap" aria-hidden="true">&hellip;</span>
        {:else}
          <button type="button" class="n num" aria-label="Page {p}" aria-current={p === page ? 'page' : undefined} onclick={() => onpage(p)}>{p}</button>
        {/if}
      </li>
    {/each}
    <li>
      <button type="button" class="step" disabled={page >= pageCount} aria-label="Next page" onclick={() => onpage(page + 1)}>
        <Icon name="chevron-right" size={18} />
      </button>
    </li>
  </ul>
</nav>

<style>
  .pager { display: flex; align-items: center; justify-content: space-between; gap: var(--space-4); flex-wrap: wrap; }
  .range { font-size: var(--text-sm); color: var(--text-2); }
  ul { display: flex; gap: var(--space-1); list-style: none; margin: 0; padding: 0; align-items: center; }
  button {
    min-width: var(--control-sm); height: var(--control-sm); padding: 0 var(--space-2);
    display: inline-grid; place-items: center;
    border: 0; border-radius: var(--radius-md); background: transparent; color: var(--text-2);
    font-size: var(--text-sm); font-weight: 600; cursor: pointer;
  }
  button:hover:not(:disabled) { background: var(--surface-2); color: var(--text); }
  button[aria-current='page'] { background: var(--accent-soft); color: var(--accent-text); }
  button:disabled { opacity: 0.4; cursor: not-allowed; }
  .gap { color: var(--text-3); padding: 0 var(--space-1); }
</style>

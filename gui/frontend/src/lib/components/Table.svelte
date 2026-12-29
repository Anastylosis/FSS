<script lang="ts" module>
  export interface Column {
    key: string;
    label: string;
    sortable?: boolean;
    /** Numbers and dates read better end-aligned. */
    align?: 'start' | 'end';
    width?: string;
    /** Keeps short values, such as dates, on one line. */
    nowrap?: boolean;
  }
  export type SortDir = 'asc' | 'desc';
  export interface Sort { key: string; dir: SortDir }
</script>

<script lang="ts" generics="T">
  import type { Snippet } from 'svelte';
  import Checkbox from './Checkbox.svelte';
  import Icon from '../icons/Icon.svelte';

  interface Props {
    columns: Column[];
    rows: T[];
    rowKey: (row: T) => string;
    /** Accessible name for a row's checkbox, e.g. the studio name. */
    rowLabel?: (row: T) => string;
    caption: string;
    sort?: Sort | null;
    /** Emits only; the backend sorts and re-supplies rows. */
    onsort?: (sort: Sort) => void;
    selectable?: boolean;
    selected?: string[];
    loading?: boolean;
    /** Placeholder rows while loading with no data; keep equal to the page size to avoid layout shift. */
    skeletonRows?: number;
    cell?: Snippet<[T, Column]>;
    actions?: Snippet<[T]>;
    empty?: Snippet;
    /** CSS max-height of the scroll area; the header stays sticky inside it. */
    maxHeight?: string;
  }

  let {
    columns,
    rows,
    rowKey,
    rowLabel,
    caption,
    sort = null,
    onsort,
    selectable = false,
    selected = $bindable([]),
    loading = false,
    skeletonRows = 8,
    cell,
    actions,
    empty,
    maxHeight = '100%'
  }: Props = $props();

  const keys = $derived(rows.map(rowKey));
  const allSelected = $derived(keys.length > 0 && keys.every((k) => selected.includes(k)));
  const someSelected = $derived(!allSelected && keys.some((k) => selected.includes(k)));

  function toggleAll(on: boolean) {
    selected = on ? [...new Set([...selected, ...keys])] : selected.filter((k) => !keys.includes(k));
  }
  function toggleRow(k: string, on: boolean) {
    selected = on ? [...selected, k] : selected.filter((x) => x !== k);
  }
  function clickSort(c: Column) {
    onsort?.({ key: c.key, dir: sort?.key === c.key && sort.dir === 'asc' ? 'desc' : 'asc' });
  }
  const cols = $derived(columns.length + (selectable ? 1 : 0) + (actions ? 1 : 0));
  const showSkeleton = $derived(loading && rows.length === 0);
</script>

<div class="scroll" style:max-height={maxHeight} aria-busy={loading || undefined}>
  <table>
    <caption class="sr-only">{caption}</caption>
    <thead>
      <tr>
        {#if selectable}
          <th class="sel" scope="col">
            <Checkbox checked={allSelected} indeterminate={someSelected} aria-label="Select all on this page" disabled={rows.length === 0} onchange={(e) => toggleAll(e.currentTarget.checked)} />
          </th>
        {/if}
        {#each columns as c (c.key)}
          <th
            scope="col"
            class:end={c.align === 'end'}
            style:width={c.width}
            aria-sort={c.sortable ? (sort?.key === c.key ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none') : undefined}
          >
            {#if c.sortable}
              <button type="button" class="sortbtn" class:active={sort?.key === c.key} onclick={() => clickSort(c)}>
                {c.label}
                <span class="arrow" aria-hidden="true">
                  {#if sort?.key === c.key}
                    <Icon name={sort.dir === 'asc' ? 'chevron-up' : 'chevron-down'} size={14} />
                  {:else}
                    <Icon name="chevron-down" size={14} />
                  {/if}
                </span>
              </button>
            {:else}
              {c.label}
            {/if}
          </th>
        {/each}
        {#if actions}<th scope="col" class="act"><span class="sr-only">Actions</span></th>{/if}
      </tr>
    </thead>
    <tbody class:dim={loading && rows.length > 0}>
      {#if showSkeleton}
        {#each Array(skeletonRows) as _, i (i)}
          <tr class="skeleton" aria-hidden="true">
            <td colspan={cols}><span class="bar" style:width="{40 + ((i * 17) % 45)}%"></span></td>
          </tr>
        {/each}
      {:else if rows.length === 0}
        <tr class="emptyrow"><td colspan={cols}>{#if empty}{@render empty()}{/if}</td></tr>
      {:else}
        {#each rows as row (rowKey(row))}
          {@const k = rowKey(row)}
          <tr class:picked={selected.includes(k)}>
            {#if selectable}
              <td class="sel">
                <Checkbox checked={selected.includes(k)} aria-label={`Select ${rowLabel?.(row) ?? k}`} onchange={(e) => toggleRow(k, e.currentTarget.checked)} />
              </td>
            {/if}
            {#each columns as c (c.key)}
              <td class:end={c.align === 'end'} class:num={c.align === 'end'} class:nowrap={c.nowrap}>
                {#if cell}{@render cell(row, c)}{:else}{(row as Record<string, unknown>)[c.key] ?? ''}{/if}
              </td>
            {/each}
            {#if actions}<td class="act">{@render actions(row)}</td>{/if}
          </tr>
        {/each}
      {/if}
    </tbody>
  </table>
</div>

<style>
  .scroll { overflow: auto; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface-1); }
  table { width: 100%; min-width: 44rem; border-collapse: separate; border-spacing: 0; }
  th {
    position: sticky; top: 0; z-index: 1;
    height: 2.75rem; padding: 0 var(--space-3);
    background: var(--surface-2);
    border-bottom: 1px solid var(--border);
    text-align: start; font-size: var(--text-sm); font-weight: 600; color: var(--text-2);
    white-space: nowrap;
  }
  td { height: var(--row-height); padding: 0 var(--space-3); border-bottom: 1px solid var(--border); vertical-align: middle; overflow-wrap: break-word; }
  tbody tr:last-child td { border-bottom: 0; }
  .end { text-align: end; }
  .nowrap { white-space: nowrap; }
  .sel { width: 3rem; padding-inline: var(--space-4) 0; }
  th:first-child:not(.sel), td:first-child:not(.sel) { padding-inline-start: var(--space-4); }
  th:last-child, td:last-child { padding-inline-end: var(--space-4); }
  .act { width: 1%; white-space: nowrap; text-align: end; }
  th:first-child { border-top-left-radius: calc(var(--radius-lg) - 1px); }
  th:last-child { border-top-right-radius: calc(var(--radius-lg) - 1px); }

  .sortbtn {
    display: inline-flex; align-items: center; gap: var(--space-1);
    margin: 0 calc(var(--space-2) * -1); padding: var(--space-1) var(--space-2);
    border: 0; border-radius: var(--radius-sm); background: transparent;
    font: inherit; color: inherit; cursor: pointer;
  }
  .sortbtn:hover { background: var(--surface-3); color: var(--text); }
  .sortbtn.active { color: var(--text); }
  .arrow { display: grid; opacity: 0.45; }
  .active .arrow { opacity: 1; color: var(--accent-text); }

  tbody tr:hover td { background: var(--surface-0); }
  /* the "bookmark": selected rows get an accent edge */
  tr.picked td { background: var(--accent-soft); }
  tr.picked td:first-child { box-shadow: inset 3px 0 0 var(--accent); }
  tbody.dim { opacity: 0.55; transition: opacity var(--dur-base); }

  .skeleton td { height: var(--row-height); }
  .bar { display: block; height: 0.75rem; border-radius: var(--radius-pill); background: var(--surface-2); animation: pulse 1.6s ease-in-out infinite; }
  @keyframes pulse { 50% { opacity: 0.5; } }
  .emptyrow td, .emptyrow:hover td { height: auto; background: var(--surface-1); border: 0; }
</style>

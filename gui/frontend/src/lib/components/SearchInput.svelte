<script lang="ts">
  import Icon from '../icons/Icon.svelte';
  import { modLabel } from '../shortcuts';

  interface Props {
    value?: string;
    label?: string;
    placeholder?: string;
    /** Fires on Enter, and after the user pauses typing. The backend does the searching. */
    onsearch?: (value: string) => void;
    debounce?: number;
    showShortcut?: boolean;
  }

  let { value = $bindable(''), label = 'Search', placeholder = 'Search', onsearch, debounce = 300, showShortcut = true }: Props = $props();
  let timer: ReturnType<typeof setTimeout> | undefined;

  function schedule() {
    clearTimeout(timer);
    timer = setTimeout(() => onsearch?.(value), debounce);
  }
  function clear() {
    clearTimeout(timer);
    value = '';
    onsearch?.('');
  }
  function onkeydown(e: KeyboardEvent) {
    if (e.key === 'Enter') {
      clearTimeout(timer);
      onsearch?.(value);
    } else if (e.key === 'Escape' && value) {
      e.preventDefault();
      clear();
    }
  }
</script>

<div class="search" role="search">
  <span class="lead"><Icon name="search" size={18} /></span>
  <input type="search" data-search-input aria-label={label} {placeholder} bind:value oninput={schedule} {onkeydown} />
  {#if value}
    <button type="button" class="clear" aria-label="Clear search" onclick={clear}><Icon name="x" size={16} /></button>
  {:else if showShortcut}
    <span class="hint" aria-hidden="true"><kbd>{modLabel}</kbd> <kbd>K</kbd></span>
  {/if}
</div>

<style>
  .search { position: relative; display: flex; align-items: center; min-width: 0; }
  .lead { position: absolute; left: var(--space-3); color: var(--text-3); display: grid; pointer-events: none; }
  input {
    width: 100%;
    min-height: var(--control-md);
    padding: 0 3.75rem 0 2.5rem;
    background: var(--surface-1);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-pill);
    -webkit-appearance: none;
    appearance: none;
  }
  input::-webkit-search-cancel-button { -webkit-appearance: none; display: none; }
  input::placeholder { color: var(--text-3); }
  input:hover { border-color: var(--text-2); }
  input:focus-visible { outline-offset: 0; border-color: var(--focus); }
  .hint { position: absolute; right: var(--space-3); display: flex; gap: 2px; pointer-events: none; }
  .clear {
    position: absolute; right: var(--space-1);
    display: grid; place-items: center; width: var(--control-sm); height: var(--control-sm);
    border: 0; border-radius: var(--radius-pill); background: transparent; color: var(--text-2); cursor: pointer;
  }
  .clear:hover { background: var(--surface-2); color: var(--text); }
</style>

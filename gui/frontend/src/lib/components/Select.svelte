<script lang="ts">
  import type { HTMLSelectAttributes } from 'svelte/elements';
  import Icon from '../icons/Icon.svelte';

  interface Option { value: string; label: string; disabled?: boolean }
  interface Props extends Omit<HTMLSelectAttributes, 'value'> {
    value?: string;
    label: string;
    options: Option[];
    hideLabel?: boolean;
    hint?: string;
  }

  let { value = $bindable(''), label, options, hideLabel = false, hint, class: cls = '', ...rest }: Props = $props();
  const id = $props.id();
</script>

<div class="field {cls}">
  <label for={id} class:sr-only={hideLabel}>{label}</label>
  <div class="wrap">
    <select {...rest} {id} bind:value aria-describedby={hint ? `${id}-d` : undefined}>
      {#each options as o (o.value)}<option value={o.value} disabled={o.disabled}>{o.label}</option>{/each}
    </select>
    <span class="chev"><Icon name="chevron-down" size={16} /></span>
  </div>
  {#if hint}<p id="{id}-d" class="note">{hint}</p>{/if}
</div>

<style>
  .field { display: flex; flex-direction: column; gap: var(--space-1); min-width: 0; }
  label { font-size: var(--text-sm); font-weight: 600; }
  .wrap { position: relative; display: flex; }
  select {
    width: 100%;
    min-height: var(--control-md);
    padding: 0 2.25rem 0 var(--space-3);
    background: var(--surface-1);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    -webkit-appearance: none;
    appearance: none;
    cursor: pointer;
    text-overflow: ellipsis;
  }
  select:hover:not(:disabled) { border-color: var(--text-2); }
  select:focus-visible { outline-offset: 0; border-color: var(--focus); }
  select:disabled { background: var(--surface-2); color: var(--text-3); cursor: not-allowed; }
  .chev { position: absolute; right: var(--space-3); top: 0; bottom: 0; display: grid; place-items: center; pointer-events: none; color: var(--text-2); }
  .note { font-size: var(--text-sm); color: var(--text-2); }
</style>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { HTMLInputAttributes } from 'svelte/elements';

  interface Props extends Omit<HTMLInputAttributes, 'checked' | 'children'> {
    checked?: boolean;
    indeterminate?: boolean;
    /** Visible label. Omit and pass aria-label for table cells. */
    children?: Snippet;
    hint?: string;
  }

  let { checked = $bindable(false), indeterminate = $bindable(false), children, hint, class: cls = '', ...rest }: Props = $props();
  const id = $props.id();
</script>

<span class="check {cls}">
  <input {...rest} {id} type="checkbox" bind:checked bind:indeterminate aria-describedby={hint ? `${id}-d` : undefined} />
  {#if children}
    <label for={id}>
      {@render children()}
      {#if hint}<span id="{id}-d" class="hint">{hint}</span>{/if}
    </label>
  {/if}
</span>

<style>
  .check { display: inline-flex; align-items: flex-start; gap: var(--space-3); }
  input {
    flex: none;
    position: relative;
    width: 1.25rem;
    height: 1.25rem;
    margin: 0.125rem 0;
    border: 1.5px solid var(--border-strong);
    border-radius: var(--radius-sm);
    background: var(--surface-1);
    -webkit-appearance: none;
    appearance: none;
    cursor: pointer;
    transition: background-color var(--dur-fast), border-color var(--dur-fast);
  }
  input:hover:not(:disabled) { border-color: var(--text-2); }
  input:checked, input:indeterminate { background: var(--accent); border-color: var(--accent); }
  input::after {
    content: '';
    position: absolute;
    inset: 0;
    background: var(--accent-on);
    opacity: 0;
    -webkit-mask: var(--glyph) center / 100% 100% no-repeat;
    mask: var(--glyph) center / 100% 100% no-repeat;
    --glyph: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 20 20' fill='none' stroke='black' stroke-width='2.2' stroke-linecap='round' stroke-linejoin='round'%3E%3Cpath d='M5 10.5l3.2 3.2L15 6.8'/%3E%3C/svg%3E");
  }
  input:indeterminate::after {
    --glyph: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 20 20' fill='none' stroke='black' stroke-width='2.2' stroke-linecap='round'%3E%3Cpath d='M5.5 10h9'/%3E%3C/svg%3E");
  }
  input:checked::after, input:indeterminate::after { opacity: 1; }
  input:disabled { opacity: 0.5; cursor: not-allowed; }
  label { cursor: pointer; display: flex; flex-direction: column; }
  .hint { font-size: var(--text-sm); color: var(--text-2); }
  input:disabled + label { color: var(--text-3); cursor: not-allowed; }
</style>

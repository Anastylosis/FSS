<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { HTMLInputAttributes } from 'svelte/elements';

  interface Props extends Omit<HTMLInputAttributes, 'checked' | 'children'> {
    checked?: boolean;
    children?: Snippet;
    hint?: string;
  }

  let { checked = $bindable(false), children, hint, class: cls = '', ...rest }: Props = $props();
  const id = $props.id();
</script>

<span class="switch {cls}">
  <input {...rest} {id} type="checkbox" role="switch" bind:checked aria-describedby={hint ? `${id}-d` : undefined} />
  <label for={id}>
    {@render children?.()}
    {#if hint}<span id="{id}-d" class="hint">{hint}</span>{/if}
  </label>
</span>

<style>
  .switch { display: inline-flex; align-items: flex-start; gap: var(--space-3); }
  input {
    flex: none;
    position: relative;
    width: 2.5rem;
    height: 1.5rem;
    margin: 0;
    border: 1.5px solid var(--border-strong);
    border-radius: var(--radius-pill);
    background: var(--surface-2);
    -webkit-appearance: none;
    appearance: none;
    cursor: pointer;
    transition: background-color var(--dur-base), border-color var(--dur-base);
  }
  input::after {
    content: '';
    position: absolute;
    top: 50%;
    left: 3px;
    width: 1rem;
    height: 1rem;
    margin-top: -0.5rem;
    border-radius: 50%;
    background: var(--text-2);
    transition: transform var(--dur-base) var(--ease-out), background-color var(--dur-base);
  }
  input:checked { background: var(--accent); border-color: var(--accent); }
  input:checked::after { background: var(--accent-on); transform: translateX(1rem); }
  input:hover:not(:disabled):not(:checked) { border-color: var(--text-2); }
  input:disabled { opacity: 0.5; cursor: not-allowed; }
  label { cursor: pointer; display: flex; flex-direction: column; padding-top: 0.125rem; }
  .hint { font-size: var(--text-sm); color: var(--text-2); }
  input:disabled + label { color: var(--text-3); cursor: not-allowed; }
</style>

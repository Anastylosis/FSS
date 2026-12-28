<script lang="ts">
  import type { HTMLInputAttributes } from 'svelte/elements';

  interface Props extends Omit<HTMLInputAttributes, 'value'> {
    value?: string;
    label: string;
    hideLabel?: boolean;
    hint?: string;
    error?: string;
  }

  let { value = $bindable(''), label, hideLabel = false, hint, error, type = 'text', class: cls = '', ...rest }: Props = $props();
  const id = $props.id();
</script>

<div class="field {cls}">
  <label for={id} class:sr-only={hideLabel}>{label}</label>
  <input
    {...rest}
    {id}
    {type}
    bind:value
    aria-invalid={error ? 'true' : undefined}
    aria-describedby={error || hint ? `${id}-d` : undefined}
  />
  <!-- reserved line height only when text exists; callers that need none leave hint/error unset -->
  {#if error || hint}
    <p id="{id}-d" class="note" class:err={!!error}>{error ?? hint}</p>
  {/if}
</div>

<style>
  .field { display: flex; flex-direction: column; gap: var(--space-1); min-width: 0; }
  label { font-size: var(--text-sm); font-weight: 600; color: var(--text); }
  input {
    min-height: var(--control-md);
    padding: 0 var(--space-3);
    background: var(--surface-1);
    border: 1px solid var(--border-strong);
    border-radius: var(--radius-md);
    min-width: 0;
    transition: border-color var(--dur-fast);
  }
  input::placeholder { color: var(--text-3); }
  input:hover:not(:disabled) { border-color: var(--text-2); }
  input:focus-visible { outline-offset: 0; border-color: var(--focus); }
  input:disabled { background: var(--surface-2); color: var(--text-3); cursor: not-allowed; }
  input[aria-invalid='true'] { border-color: var(--danger); }
  .note { font-size: var(--text-sm); color: var(--text-2); }
  .note.err { color: var(--danger); }
</style>

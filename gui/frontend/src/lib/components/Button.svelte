<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { HTMLButtonAttributes } from 'svelte/elements';
  import Spinner from './Spinner.svelte';

  interface Props extends HTMLButtonAttributes {
    variant?: 'primary' | 'secondary' | 'quiet' | 'danger';
    size?: 'sm' | 'md' | 'lg';
    loading?: boolean;
    icon?: Snippet;
    children?: Snippet;
  }

  let {
    variant = 'secondary',
    size = 'md',
    loading = false,
    disabled = false,
    type = 'button',
    icon,
    children,
    class: cls = '',
    onclick,
    ...rest
  }: Props = $props();
</script>

<!-- loading keeps the button focusable (aria-disabled) so focus is not lost mid-action -->
<button
  {...rest}
  {type}
  class="btn {variant} {size} {cls}"
  class:loading
  disabled={disabled}
  aria-busy={loading || undefined}
  aria-disabled={loading || undefined}
  onclick={(e) => (loading ? e.preventDefault() : onclick?.(e))}
>
  <span class="content">
    {#if icon}{@render icon()}{/if}
    {@render children?.()}
  </span>
  {#if loading}<span class="spin"><Spinner size={size === 'sm' ? 14 : 18} /></span>{/if}
</button>

<style>
  .btn {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--space-2);
    min-width: 0;
    border: 1px solid transparent;
    border-radius: var(--radius-md);
    font-weight: 600;
    line-height: 1.2;
    white-space: nowrap;
    cursor: pointer;
    transition: background-color var(--dur-fast), border-color var(--dur-fast), color var(--dur-fast);
  }
  .content { display: inline-flex; align-items: center; gap: var(--space-2); }
  .spin { position: absolute; inset: 0; display: grid; place-items: center; }
  .loading .content { visibility: hidden; }
  .loading { cursor: progress; }

  .sm { min-height: var(--control-sm); padding: 0 var(--space-3); font-size: var(--text-sm); }
  .md { min-height: var(--control-md); padding: 0 var(--space-4); font-size: var(--text-base); }
  .lg { min-height: var(--control-lg); padding: 0 var(--space-5); font-size: var(--text-md); }

  .primary { background: var(--accent); color: var(--accent-on); }
  .primary:hover:not(:disabled) { background: var(--accent-hover); }
  .primary:active:not(:disabled) { background: var(--accent-press); }

  .secondary { background: var(--surface-1); color: var(--text); border-color: var(--border-strong); }
  .secondary:hover:not(:disabled) { background: var(--surface-2); }
  .secondary:active:not(:disabled) { background: var(--surface-3); }

  .quiet { background: transparent; color: var(--accent-text); }
  .quiet:hover:not(:disabled) { background: var(--surface-2); }
  .quiet:active:not(:disabled) { background: var(--surface-3); }

  .danger { background: var(--danger-solid); color: var(--danger-on); }
  .danger:hover:not(:disabled) { background: var(--danger-solid-hover); }

  .btn:disabled {
    cursor: not-allowed;
    background: var(--surface-2);
    color: var(--text-3);
    border-color: var(--border);
    opacity: 0.8;
  }
  .quiet:disabled { background: transparent; border-color: transparent; }
</style>

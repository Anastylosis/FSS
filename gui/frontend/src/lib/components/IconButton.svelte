<script lang="ts">
  import type { HTMLButtonAttributes } from 'svelte/elements';
  import Icon, { type IconName } from '../icons/Icon.svelte';

  interface Props extends HTMLButtonAttributes {
    icon: IconName;
    /** Required: icon-only buttons need an accessible name. */
    label: string;
    size?: 'sm' | 'md';
    pressed?: boolean;
  }

  let { icon, label, size = 'md', pressed, type = 'button', class: cls = '', ...rest }: Props = $props();
</script>

<button {...rest} {type} class="icon-btn {size} {cls}" aria-label={label} title={label} aria-pressed={pressed}>
  <Icon name={icon} size={size === 'sm' ? 16 : 20} />
</button>

<style>
  .icon-btn {
    display: inline-grid;
    place-items: center;
    border: 0;
    border-radius: var(--radius-md);
    background: transparent;
    color: var(--text-2);
    cursor: pointer;
    transition: background-color var(--dur-fast), color var(--dur-fast);
  }
  .md { width: var(--control-md); height: var(--control-md); }
  .sm { width: var(--control-sm); height: var(--control-sm); }
  .icon-btn:hover:not(:disabled) { background: var(--surface-2); color: var(--text); }
  .icon-btn:active:not(:disabled) { background: var(--surface-3); }
  .icon-btn[aria-pressed='true'] { background: var(--accent-soft); color: var(--accent-text); }
  .icon-btn:disabled { color: var(--text-3); opacity: 0.6; cursor: not-allowed; }
</style>

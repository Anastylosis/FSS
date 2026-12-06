<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon, { type IconName } from '../icons/Icon.svelte';

  type Kind = 'info' | 'warning' | 'error';
  interface Props { kind?: Kind; title?: string; children?: Snippet; action?: Snippet; ondismiss?: () => void }
  let { kind = 'info', title, children, action, ondismiss }: Props = $props();
  const icons: Record<Kind, IconName> = { info: 'info', warning: 'warning', error: 'error' };
</script>

<div class="banner {kind}" role={kind === 'error' ? 'alert' : 'status'}>
  <span class="ico"><Icon name={icons[kind]} size={20} /></span>
  <div class="body">
    {#if title}<strong>{title}</strong>{/if}
    {#if children}<div class="text">{@render children()}</div>{/if}
  </div>
  {#if action}<div class="act">{@render action()}</div>{/if}
  {#if ondismiss}
    <button type="button" class="x" aria-label="Dismiss" onclick={ondismiss}><Icon name="x" size={16} /></button>
  {/if}
</div>

<style>
  .banner {
    display: flex;
    align-items: flex-start;
    gap: var(--space-3);
    padding: var(--space-3) var(--space-4);
    border-radius: var(--radius-md);
    border-left: 4px solid currentColor;
  }
  .info { background: var(--info-soft); color: var(--info); }
  .warning { background: var(--warning-soft); color: var(--warning); }
  .error { background: var(--danger-soft); color: var(--danger); }
  .ico { display: grid; padding-top: 1px; }
  .body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
  strong { font-weight: 650; }
  .text { font-size: var(--text-sm); }
  .act { flex: none; align-self: center; display: flex; gap: var(--space-2); flex-wrap: wrap; justify-content: flex-end; }
  .x { flex: none; border: 0; background: transparent; color: inherit; border-radius: var(--radius-sm); width: 1.75rem; height: 1.75rem; display: grid; place-items: center; cursor: pointer; }
  .x:hover { background: rgb(128 128 128 / 0.18); }
</style>

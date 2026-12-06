<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon, { type IconName } from '../icons/Icon.svelte';

  interface Props { title: string; icon?: IconName; children?: Snippet; action?: Snippet }
  let { title, icon, children, action }: Props = $props();
</script>

<div class="empty">
  {#if icon}<span class="mark"><Icon name={icon} size={26} /></span>{/if}
  <h3>{title}</h3>
  {#if children}<p>{@render children()}</p>{/if}
  {#if action}<div class="act">{@render action()}</div>{/if}
</div>

<style>
  .empty { display: flex; flex-direction: column; align-items: center; text-align: center; gap: var(--space-2); padding: var(--space-7) var(--space-5); max-width: 28rem; margin-inline: auto; }
  .mark { display: grid; place-items: center; width: 3.25rem; height: 3.25rem; border-radius: var(--radius-lg); background: var(--accent-soft); color: var(--accent-text); margin-bottom: var(--space-2); }
  h3 { font-size: var(--text-lg); font-weight: 650; }
  p { color: var(--text-2); text-wrap: pretty; }
  .act { margin-top: var(--space-3); }
</style>

<script lang="ts">
  import { theme, type ThemeChoice } from '../theme.svelte';
  import Icon, { type IconName } from '../icons/Icon.svelte';

  const opts: { v: ThemeChoice; label: string; icon: IconName }[] = [
    { v: 'system', label: 'Match system', icon: 'monitor' },
    { v: 'light', label: 'Light', icon: 'sun' },
    { v: 'dark', label: 'Dark', icon: 'moon' }
  ];
</script>

<div class="seg" role="radiogroup" aria-label="Theme">
  {#each opts as o (o.v)}
    <button type="button" role="radio" aria-checked={theme.choice === o.v} aria-label={o.label} title={o.label} onclick={() => theme.set(o.v)}>
      <Icon name={o.icon} size={16} />
    </button>
  {/each}
</div>

<style>
  .seg { display: inline-flex; padding: 2px; gap: 2px; background: var(--surface-2); border-radius: var(--radius-md); }
  button { width: 1.875rem; height: 1.75rem; display: grid; place-items: center; border: 0; border-radius: calc(var(--radius-md) - 2px); background: transparent; color: var(--text-2); cursor: pointer; }
  button:hover { color: var(--text); }
  button[aria-checked='true'] { background: var(--surface-1); color: var(--accent-text); box-shadow: var(--shadow-1); }
</style>

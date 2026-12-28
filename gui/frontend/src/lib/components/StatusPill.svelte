<script lang="ts">
  import Icon, { type IconName } from '../icons/Icon.svelte';

  type Tone = 'neutral' | 'success' | 'warning' | 'danger' | 'info';
  let { tone = 'neutral', label }: { tone?: Tone; label: string } = $props();

  // An icon per tone so status never relies on colour alone.
  const icons: Record<Tone, IconName> = {
    neutral: 'pause',
    success: 'check-circle',
    warning: 'warning',
    danger: 'error',
    info: 'info'
  };
</script>

<span class="pill {tone}"><Icon name={icons[tone]} size={14} />{label}</span>

<style>
  .pill {
    display: inline-flex;
    align-items: center;
    gap: var(--space-1);
    padding: 0.125rem var(--space-2) 0.125rem 0.375rem;
    border-radius: var(--radius-pill);
    font-size: var(--text-sm);
    font-weight: 600;
    white-space: nowrap;
  }
  .neutral { background: var(--surface-2); color: var(--text-2); }
  .success { background: var(--success-soft); color: var(--success); }
  .warning { background: var(--warning-soft); color: var(--warning); }
  .danger { background: var(--danger-soft); color: var(--danger); }
  .info { background: var(--info-soft); color: var(--info); }
</style>

<script lang="ts">
  import { toasts, type ToastItem } from '../toasts.svelte';
  import Button from './Button.svelte';
  import Icon, { type IconName } from '../icons/Icon.svelte';

  const icons: Record<ToastItem['kind'], IconName> = { info: 'info', success: 'check-circle', error: 'error' };

  // Timer pauses while hovered or focused so Undo cannot vanish under the pointer.
  function autoDismiss(node: HTMLElement, t: ToastItem) {
    let timer: ReturnType<typeof setTimeout>;
    const start = () => (timer = setTimeout(() => toasts.dismiss(t.id), t.timeout));
    const stop = () => clearTimeout(timer);
    start();
    for (const ev of ['pointerenter', 'focusin']) node.addEventListener(ev, stop);
    for (const ev of ['pointerleave', 'focusout']) node.addEventListener(ev, () => { stop(); start(); });
    return { destroy: stop };
  }
</script>

<div class="host" role="region" aria-label="Notifications">
  {#each toasts.items as t (t.id)}
    <div class="toast {t.kind}" role={t.kind === 'error' ? 'alert' : 'status'} use:autoDismiss={t}>
      <span class="ico"><Icon name={icons[t.kind]} size={18} /></span>
      <p>{t.message}</p>
      {#if t.action}
        {@const a = t.action}
        <Button variant="quiet" size="sm" onclick={() => { a.run(); toasts.dismiss(t.id); }}>{a.label}</Button>
      {/if}
      <button type="button" class="x" aria-label="Dismiss notification" onclick={() => toasts.dismiss(t.id)}><Icon name="x" size={14} /></button>
    </div>
  {/each}
</div>

<style>
  .host {
    position: fixed; z-index: 50;
    right: var(--space-5); bottom: calc(var(--space-5) + 2.25rem);
    display: flex; flex-direction: column; gap: var(--space-2);
    width: min(24rem, calc(100vw - var(--space-5) * 2));
    pointer-events: none;
  }
  .toast {
    pointer-events: auto;
    display: flex; align-items: center; gap: var(--space-3);
    padding: var(--space-2) var(--space-2) var(--space-2) var(--space-4);
    min-height: 3rem;
    background: var(--surface-1); color: var(--text);
    border: 1px solid var(--border); border-radius: var(--radius-md);
    box-shadow: var(--shadow-2);
    animation: in var(--dur-base) var(--ease-out);
  }
  p { flex: 1; font-size: var(--text-sm); min-width: 0; }
  .ico { display: grid; }
  .info .ico { color: var(--info); }
  .success .ico { color: var(--success); }
  .error .ico { color: var(--danger); }
  .x { flex: none; width: 1.75rem; height: 1.75rem; display: grid; place-items: center; border: 0; background: transparent; color: var(--text-2); border-radius: var(--radius-sm); cursor: pointer; }
  .x:hover { background: var(--surface-2); color: var(--text); }
  @keyframes in { from { opacity: 0; transform: translateY(8px); } }
</style>

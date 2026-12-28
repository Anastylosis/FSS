<script lang="ts">
  import type { Snippet } from 'svelte';
  import IconButton from './IconButton.svelte';
  import { blocksEscape, closeAction, ignoresRepeat } from '../dialogModel';

  interface Props {
    open: boolean;
    title: string;
    /** Called for Esc, the close button and backdrop clicks; the parent flips `open`. */
    onclose: () => void;
    children: Snippet;
    footer?: Snippet;
    size?: 'sm' | 'md' | 'lg';
    /** False for dialogs that must be answered with a button. */
    dismissible?: boolean;
  }

  let { open, title, onclose, children, footer, size = 'md', dismissible = true }: Props = $props();
  let el = $state<HTMLDialogElement>();
  const titleId = $props.id();

  // The native modal dialog traps focus, makes the page inert, and restores focus on close.
  $effect(() => {
    if (!el) return;
    if (open && !el.open) {
      el.showModal();
      el.querySelector<HTMLElement>('[data-autofocus]')?.focus();
    } else if (!open && el.open) el.close();
  });
</script>

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<dialog
  bind:this={el}
  class={size}
  aria-labelledby={titleId}
  oncancel={(e) => {
    e.preventDefault();
    if (dismissible) onclose();
  }}
  onkeydown={(e) => {
    const onButton = e.target instanceof Element && !!e.target.closest('button');
    if (blocksEscape(e.key, dismissible) || ignoresRepeat(e.key, e.repeat, onButton)) e.preventDefault();
  }}
  onclose={() => {
    // The native dialog closes by itself on a second Escape; a dialog that must be
    // answered comes back at once.
    if (!el) return;
    const act = closeAction({ open, dismissible, nativeOpen: el.open });
    if (act === 'notify') onclose();
    else if (act === 'reopen') {
      el.showModal();
      el.querySelector<HTMLElement>('[data-autofocus]')?.focus();
    }
  }}
  onclick={(e) => {
    if (dismissible && e.target === el) onclose();
  }}
>
  {#if open}
    <div class="panel">
      <header>
        <h2 id={titleId}>{title}</h2>
        {#if dismissible}<IconButton icon="x" label="Close" size="sm" onclick={onclose} />{/if}
      </header>
      <div class="body">{@render children()}</div>
      {#if footer}<footer>{@render footer()}</footer>{/if}
    </div>
  {/if}
</dialog>

<style>
  dialog {
    padding: 0;
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    background: var(--surface-1);
    color: var(--text);
    box-shadow: var(--shadow-3);
    width: calc(100vw - var(--space-5) * 2);
    max-height: calc(100vh - var(--space-5) * 2);
    overflow: hidden;
  }
  dialog[open] { animation: rise var(--dur-base) var(--ease-out); }
  dialog::backdrop { background: var(--scrim); }
  .sm { max-width: 24rem; }
  .md { max-width: 30rem; }
  .lg { max-width: 42rem; }
  .panel { display: flex; flex-direction: column; max-height: calc(100vh - var(--space-5) * 2); }
  header { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--space-3); padding: var(--space-5) var(--space-5) 0; }
  h2 { font-size: var(--text-lg); font-weight: 650; padding-top: var(--space-1); }
  .body { padding: var(--space-3) var(--space-5) var(--space-5); overflow: auto; color: var(--text-2); display: flex; flex-direction: column; gap: var(--space-3); }
  footer { display: flex; justify-content: flex-end; flex-wrap: wrap; gap: var(--space-2); padding: var(--space-4) var(--space-5); border-top: 1px solid var(--border); background: var(--surface-0); }
  @keyframes rise { from { opacity: 0; transform: translateY(6px); } }
</style>

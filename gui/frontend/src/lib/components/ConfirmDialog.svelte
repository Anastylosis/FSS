<script lang="ts">
  import type { Snippet } from 'svelte';
  import Button from './Button.svelte';
  import Dialog from './Dialog.svelte';
  import TextInput from './TextInput.svelte';

  interface Props {
    open: boolean;
    title: string;
    children: Snippet;
    confirmLabel: string;
    cancelLabel?: string;
    /** Styles the confirm button as destructive. */
    danger?: boolean;
    /** When set, the confirm button stays disabled until the user types this exact word. */
    requireText?: string;
    loading?: boolean;
    onconfirm: () => void;
    oncancel: () => void;
  }

  let { open, title, children, confirmLabel, cancelLabel = 'Cancel', danger = false, requireText, loading = false, onconfirm, oncancel }: Props = $props();
  let typed = $state('');
  const formId = $props.id();
  const ready = $derived(!requireText || typed.trim() === requireText);

  $effect(() => {
    if (!open) typed = '';
  });

  function submit(e: SubmitEvent) {
    e.preventDefault();
    if (ready && !loading) onconfirm();
  }
</script>

<Dialog {open} {title} size="sm" onclose={oncancel} dismissible={!loading}>
  <form id={formId} onsubmit={submit}>
    <div class="msg">{@render children()}</div>
    {#if requireText}
      <TextInput label={`Type ${requireText} in capitals to confirm`} bind:value={typed} autocomplete="off" autocapitalize="off" spellcheck={false} />
    {/if}
  </form>
  {#snippet footer()}
    <!-- default focus goes to the safe button, so a stray Enter cancels -->
    <Button data-autofocus onclick={oncancel} disabled={loading}>{cancelLabel}</Button>
    <Button variant={danger ? 'danger' : 'primary'} type="submit" form={formId} disabled={!ready} {loading}>{confirmLabel}</Button>
  {/snippet}
</Dialog>

<style>
  form { display: flex; flex-direction: column; gap: var(--space-4); }
  .msg { display: flex; flex-direction: column; gap: var(--space-2); }
</style>

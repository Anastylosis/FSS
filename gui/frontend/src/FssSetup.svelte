<script lang="ts">
  import { Banner, Button, Details, EmptyState } from './lib';
  import { RELEASES_URL, openExternal, type BridgeError, type Status } from './lib/api';

  interface Props {
    status: Status;
    busy: boolean;
    notice: string;
    onchoose: () => void;
    onretry: () => void;
    onupdate: () => void;
    updating: boolean;
  }
  let { status, busy, notice, onchoose, onretry, onupdate, updating }: Props = $props();

  const fss = $derived(status.fss);
  const levels = $derived(
    status.minFormatVersion === status.maxFormatVersion
      ? `level ${status.maxFormatVersion}`
      : `levels ${status.minFormatVersion} to ${status.maxFormatVersion}`
  );

  function errorText(e: BridgeError | null): string {
    if (!e) return 'No further details are available.';
    return [e.message, e.detail].filter(Boolean).join('\n\n');
  }
</script>

<div class="setup">
  {#if notice}
    <Banner kind="error">{notice}</Banner>
  {/if}

  {#if status.state === 'fss_not_found'}
    <EmptyState title="FSS needs the fss program" icon="folder">
      This app does its work through a small program called fss, and it could not find one on this
      computer. Download it, or point the app to a copy you already have.
      {#if status.configuredPath}
        <span class="path">The one you chose earlier is no longer there: {status.configuredPath}</span>
      {/if}
      {#snippet action()}
        <div class="actions">
          <Button variant="primary" loading={busy} onclick={onchoose}>Choose fss…</Button>
          <Button variant="quiet" onclick={() => openExternal(RELEASES_URL)}>Get fss</Button>
        </div>
      {/snippet}
    </EmptyState>
  {:else if status.state === 'fss_too_old'}
    <EmptyState title="This version of FSS needs a newer fss" icon="download">
      {#if status.needsNewerFss}
        The fss on this computer{fss?.version ? ` (${fss.version})` : ''} works, but it is missing what this app uses to set up and read your library.
      {:else}
        The fss on this computer is too old to work with this app.
        <span class="versions">
          Your fss: {fss?.version ? fss.version : 'an older version'}{fss ? ` (compatibility ${fss.formatVersion === 0 ? 'unknown' : 'level ' + fss.formatVersion})` : ''}.
          This app works with {levels}.
        </span>
      {/if}
      {#snippet action()}
        <div class="actions">
          <Button variant="primary" loading={updating} disabled={busy} onclick={onupdate}>Update fss</Button>
          <Button variant="secondary" loading={busy} disabled={updating} onclick={onchoose}>Choose a different fss…</Button>
        </div>
        {#if updating}<p class="hint">Updating fss. This can take a minute.</p>{/if}
      {/snippet}
    </EmptyState>
  {:else if status.state === 'fss_too_new'}
    <EmptyState title="This app is older than your fss" icon="info">
      The fss on this computer{fss?.version ? ` (${fss.version})` : ''} is newer than this app understands.
      Please update the app to carry on.
      {#snippet action()}
        <div class="actions">
          <Button variant="primary" onclick={() => openExternal(RELEASES_URL)}>Get the latest app</Button>
          <Button variant="quiet" loading={busy} onclick={onchoose}>Choose a different fss…</Button>
        </div>
      {/snippet}
    </EmptyState>
  {:else}
    <EmptyState title="fss did not start properly" icon="warning">
      The program was found, but it did not answer the way the app expected. You can try again, or
      choose a different copy.
      {#snippet action()}
        <div class="actions">
          <Button variant="primary" loading={busy} onclick={onretry}>Retry</Button>
          <Button variant="quiet" disabled={busy} onclick={onchoose}>Choose a different fss…</Button>
        </div>
        <div class="details">
          <Details summary="Details" text={errorText(status.error)} />
        </div>
      {/snippet}
    </EmptyState>
  {/if}
</div>

<style>
  .setup { display: flex; flex-direction: column; gap: var(--space-4); max-width: 34rem; margin-inline: auto; padding-top: var(--space-6); }
  .actions { display: flex; flex-wrap: wrap; justify-content: center; gap: var(--space-3); }
  .path, .versions { display: block; margin-top: var(--space-3); font-size: var(--text-sm); overflow-wrap: anywhere; }
  .hint { margin-top: var(--space-3); font-size: var(--text-sm); color: var(--text-2); }
  .details { margin-top: var(--space-4); width: min(28rem, 100%); text-align: start; }
</style>

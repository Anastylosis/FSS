<script lang="ts">
  import { Banner, Button, Details, EmptyState } from './lib';
  import { FSS_LATEST_URL, RELEASES_URL, copyText, openExternal, type BridgeError, type Status } from './lib/api';
  import { downloadHint, installCommands } from './lib/installHelp';
  import { toasts } from './lib';

  interface Props {
    status: Status;
    busy: boolean;
    notice: string;
    onchoose: () => void;
    onretry: () => void;
    /** Forget the chosen copy and look for one again. */
    onauto: () => void;
    onupdate: () => void;
    updating: boolean;
  }
  let { status, busy, notice, onchoose, onretry, onauto, onupdate, updating }: Props = $props();

  const fss = $derived(status.fss);
  const have = $derived(fss?.version ? fss.version.replace(/^v/, '') : 'an older version');

  function errorText(e: BridgeError | null): string {
    if (!e) return 'No further details are available.';
    return [e.message, e.detail].filter(Boolean).join('\n\n');
  }

  async function copy(command: string) {
    if (await copyText(command)) toasts.push('Command copied.', { kind: 'success' });
    else toasts.push('Could not copy. Select the command and copy it by hand.', { kind: 'error' });
  }
</script>

<div class="setup">
  {#if notice}
    <Banner kind="error">{notice}</Banner>
  {/if}

  {#if status.state === 'fss_not_found'}
    <EmptyState title="FSS needs the fss program" icon="folder">
      This app does its work through a small program called fss, and it could not find one on this
      computer. Install it, then check again.
      {#if status.configuredPath}
        <span class="path">The one you chose earlier is no longer there: {status.configuredPath}</span>
      {/if}
      {#snippet action()}
        <div class="actions">
          <Button variant="primary" loading={busy} onclick={status.configuredPath ? onauto : onretry}>Check again</Button>
          <Button variant="secondary" disabled={busy} onclick={onchoose}>Choose fss…</Button>
        </div>
      {/snippet}
    </EmptyState>
    <section class="install" aria-labelledby="install-title">
      <h3 id="install-title">How to install fss</h3>
      {#each installCommands(status.os) as c (c.command)}
        <div class="way">
          <span class="label">{c.label}</span>
          <code>{c.command}</code>
          <Button size="sm" aria-label={`Copy the command for ${c.label}`} onclick={() => copy(c.command)}>Copy</Button>
        </div>
      {/each}
      <div class="way">
        <span class="label">Download</span>
        <span class="text">{downloadHint(status.os)}</span>
        <Button size="sm" onclick={() => openExternal(FSS_LATEST_URL)}>Get fss</Button>
      </div>
    </section>
  {:else if status.state === 'fss_too_old'}
    <EmptyState title="FSS needs a newer fss" icon="download">
      This app needs fss {status.minFssVersion} or newer. You have {have}.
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
  .setup { display: flex; flex-direction: column; gap: var(--space-4); max-width: 34rem; margin-inline: auto; padding-top: var(--space-4); }
  .setup :global(.empty) { padding-block: var(--space-4); }
  .actions { display: flex; flex-wrap: wrap; justify-content: center; gap: var(--space-3); }
  .path { display: block; margin-top: var(--space-3); font-size: var(--text-sm); overflow-wrap: anywhere; }
  .install { display: flex; flex-direction: column; gap: var(--space-3); padding: var(--space-4); border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface-1); }
  .install h3 { font-size: var(--text-md, 1rem); font-weight: 650; }
  .way { display: grid; grid-template-columns: 6.5rem 1fr auto; align-items: center; gap: var(--space-3); font-size: var(--text-sm); }
  .label { color: var(--text-2); }
  .way code { font-family: var(--font-mono, ui-monospace, monospace); overflow-wrap: anywhere; user-select: text; }
  .hint { margin-top: var(--space-3); font-size: var(--text-sm); color: var(--text-2); }
  .details { margin-top: var(--space-4); width: min(28rem, 100%); text-align: start; }
</style>

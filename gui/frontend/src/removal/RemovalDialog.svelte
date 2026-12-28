<script lang="ts">
  import { tick } from 'svelte';
  import { Banner, Button, Checkbox, Details, Dialog, Icon, Spinner, StatusPill, TextInput } from '../lib';
  import { removal } from '../lib/removal.svelte';
  import { setup } from '../lib/setup.svelte';
  import { FILES_HELD } from '../lib/exportFolderModel';
  import { confirmText, DELETE_WORD, FILES_WARNING, formatBytes, plural, TRASH_DAYS, undoOffer, type Row } from '../lib/removalModel';

  const c = $derived(removal.confirmation);
  const result = $derived(removal.result);
  const undoResult = $derived(removal.undoResult);
  const undoing = $derived(removal.phase === 'undoing' || removal.phase === 'undone');
  const title = $derived(undoing ? 'Undo removal' : removal.all ? 'Clear entire library' : 'Remove from library');
  const trashName = $derived(removal.outcome?.trashName ?? '');
  let box = $state<HTMLElement>();

  // Each step swaps the buttons; keep focus inside the dialog, on the safe choice.
  $effect(() => {
    void removal.phase;
    void tick().then(() => box?.closest('dialog')?.querySelector<HTMLElement>('[data-autofocus]')?.focus());
  });

  const nameOf = (r: Row) => removal.nameOf(r.url) || r.name;
</script>

{#snippet rows(list: Row[], scenesShown: boolean)}
  <ul class="rows">
    {#each list as r (r.url)}
      <li>
        <div class="line">
          <span class="name" title={r.url}>{nameOf(r)}</span>
          {#if scenesShown}<span class="num muted">{r.label}</span>{:else}<StatusPill tone={r.tone} label={r.label} />{/if}
        </div>
        {#if r.note}<p class="note">{r.note}</p>{/if}
        {#if r.detail}<div class="rowdetail"><Details summary="Details" text={r.detail} /></div>{/if}
      </li>
    {/each}
  </ul>
{/snippet}

{#snippet failure()}
  {#if removal.failure}
    <Banner kind={removal.phase === 'confirm' ? 'error' : 'warning'} title={removal.failure.title}>{removal.failure.text}</Banner>
    {#if removal.failureDetail}<Details summary="Details" text={removal.failureDetail} />{/if}
  {/if}
{/snippet}

<Dialog open={removal.open} {title} size="md" dismissible={!removal.busy} onclose={() => removal.close()}>
  <div class="body" bind:this={box} aria-busy={removal.phase === 'checking' || removal.busy}>
    {#if removal.phase === 'checking'}
      <div class="wait"><Spinner size={20} /><span>Checking what will be removed…</span></div>
    {:else if removal.phase === 'confirm' || removal.phase === 'removing'}
      {@render failure()}
      {#if c}
        <p class="lead">{confirmText(c)}</p>
        {#if !c.all && c.rows.length}{@render rows(c.rows, true)}{/if}
        {#if !c.nothing}
          {#if c.all && c.copyBytes !== null}
            <p>A backup copy of your library is made first. It needs about {formatBytes(c.copyBytes)} of disk space{c.freeBytes !== null ? `, and ${formatBytes(c.freeBytes)} is free` : ''}.</p>
            {#if c.freeBytes !== null && c.freeBytes < c.copyBytes}
              <Banner kind="warning">That is more than is free now. If it still does not fit, nothing is removed.</Banner>
            {/if}
          {/if}
          {#if c.studios > 0}<p>You can undo this for {TRASH_DAYS} days.</p>{/if}
          <Checkbox
            checked={removal.files}
            disabled={removal.busy || setup.folderPrompt}
            onchange={(e) => removal.setFiles(e.currentTarget.checked)}
            hint={setup.folderPrompt ? FILES_HELD : undefined}
          >Also delete exported JSON/CSV files</Checkbox>
          {#if removal.files && !setup.folderPrompt}
            <Banner kind="warning">{FILES_WARNING}</Banner>
            <p class="muted" aria-live="polite">{removal.rechecking ? 'Counting exported files…' : c.exports ? `${plural(c.exports, 'exported file', 'exported files')} will be deleted.` : 'There are no exported files to delete.'}</p>
          {/if}
          {#if c.all}
            <TextInput label={`Type ${DELETE_WORD} in capitals to confirm`} bind:value={removal.typed} autocomplete="off" autocapitalize="off" spellcheck={false} disabled={removal.busy} />
          {/if}
          {#if removal.lockReason && !removal.busy}<p class="muted">{removal.lockReason}</p>{/if}
        {/if}
      {/if}
      {#if removal.busy}
        <div class="wait" role="status"><Spinner size={20} /><span>{c?.all ? 'Clearing your library… This can take a while.' : 'Removing…'}</span></div>
      {/if}
    {:else if removal.phase === 'removed'}
      <div class="result" data-autofocus tabindex="-1">
        {@render failure()}
        {#if result}
          <div class="outcome" role="status">
            <p class="lead">{result.headline}</p>
            {#each result.notes as n (n)}<p>{n}</p>{/each}
          </div>
          {#if result.rows.length && (!removal.all || result.failed || result.notFound || result.extra)}{@render rows(result.rows, false)}{/if}
          {#if trashName}<p>{undoOffer({ all: removal.all, removed: result.removed, exportsRemoved: result.exportsRemoved })}</p>{/if}
          {#if result.details}<Details summary="Details" text={result.details} />{/if}
        {/if}
      </div>
    {:else if removal.phase === 'undoing'}
      <div class="wait" role="status"><Spinner size={20} /><span>Bringing studios back…</span></div>
    {:else if removal.phase === 'undone'}
      <div class="result" data-autofocus tabindex="-1">
        {@render failure()}
        {#if undoResult}
          <div class="outcome" role="status">
            <p class="lead">{undoResult.headline}</p>
            {#each undoResult.notes as n (n)}<p>{n}</p>{/each}
          </div>
          {#if undoResult.rows.length}{@render rows(undoResult.rows, false)}{/if}
        {/if}
      </div>
    {/if}
  </div>
  {#snippet footer()}
    {#if removal.phase === 'checking' || removal.phase === 'confirm' || removal.phase === 'removing'}
      <Button data-autofocus onclick={() => removal.close()} disabled={removal.busy}>Cancel</Button>
      {#if c && !c.nothing}
        <Button variant="danger" disabled={!removal.canConfirm} onclick={() => void removal.confirm()}>
          {#snippet icon()}{#if removal.busy}<Spinner size={18} />{:else}<Icon name="trash" size={18} />{/if}{/snippet}
          {#if removal.busy}{c.all ? 'Clearing…' : 'Removing…'}{:else if c.studios === 0}Clear {plural(c.marks, 'marker', 'markers')}{:else}{c.all ? `Clear library (${plural(c.studios, 'studio', 'studios')})` : `Remove ${plural(c.studios, 'studio', 'studios')}`}{/if}
        </Button>
      {/if}
    {:else if removal.phase === 'removed'}
      {#if trashName}
        <Button disabled={!!removal.lockReason} onclick={() => void removal.undo(trashName)}>
          {#snippet icon()}<Icon name="undo" size={18} />{/snippet}
          Undo removal
        </Button>
      {/if}
      <Button variant="primary" onclick={() => removal.close()}>Close</Button>
    {:else}
      <Button variant="primary" disabled={removal.busy} onclick={() => removal.close()}>Close</Button>
    {/if}
  {/snippet}
</Dialog>

<style>
  .body { display: flex; flex-direction: column; gap: var(--space-3); }
  .wait { display: flex; align-items: center; gap: var(--space-2); color: var(--text-2); }
  .lead { color: var(--text); font-weight: 600; }
  .outcome { display: flex; flex-direction: column; gap: var(--space-1); }
  .muted { color: var(--text-2); font-size: var(--text-sm); }
  .rows { list-style: none; margin: 0; padding: 0; max-height: 16rem; overflow: auto; border: 1px solid var(--border); border-radius: var(--radius-md); }
  .rows li { padding: var(--space-2) var(--space-3); border-top: 1px solid var(--border); }
  .rows li:first-child { border-top: 0; }
  .line { display: flex; align-items: center; justify-content: space-between; gap: var(--space-3); }
  .name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--text); }
  .result { display: flex; flex-direction: column; gap: var(--space-3); outline: none; }
  .rowdetail { margin-top: var(--space-2); }
  .note { margin-top: var(--space-1); font-size: var(--text-xs); color: var(--text-2); overflow-wrap: anywhere; }
</style>

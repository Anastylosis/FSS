<script lang="ts">
  import { Banner, Button, ConfirmDialog, Details, IconButton, ProgressBar, Spinner, StatusPill, toasts } from '../lib';
  import { copyText } from '../lib/api';
  import { scrape } from '../lib/scrape.svelte';
  import { collectedText, formatDuration, stoppedText, type ErrorGroup, type TargetRow } from '../lib/scrapeModel';

  const run = $derived(scrape.run);
  const n = $derived(scrape.targets.length);
  const result = $derived(scrape.result);
  const saved = $derived(scrape.targets.filter((t) => t.state === 'done').length);

  const title = $derived.by(() => {
    if (scrape.phase === 'stopping') return 'Stopping…';
    if (scrape.phase === 'finished') {
      if (result?.stopped) return 'Update stopped';
      return scrape.errors.length ? 'Update finished, with problems' : 'Update finished';
    }
    if (scrape.label) return `Updating ${scrape.label}`;
    return n > 1 ? `Updating ${n} studios` : `Updating ${scrape.targets[0]?.name ?? ''}`;
  });

  const banner = $derived.by((): { kind: 'info' | 'warning' | 'error'; text: string } | null => {
    if (!result) return null;
    const added = scrape.counts.added;
    const news = added === 1 ? '1 new scene' : `${added} new scenes`;
    if (result.stopped) return { kind: 'warning', text: stoppedText(result) };
    const open = scrape.targets.filter((t) => t.state !== 'done');
    if (saved === 0 && open.length && open.every((t) => t.state === 'refused')) return { kind: 'warning', text: 'Nothing was changed. Your saved data was kept.' };
    if (saved === 0 && scrape.errors.length) return { kind: 'error', text: 'Nothing was updated.' };
    if (scrape.errors.length) return { kind: 'warning', text: `${saved} of ${n} studios updated (${news}). The rest need attention.` };
    return { kind: 'info', text: n === 1 ? `Updated. ${news}.` : `All ${n} studios updated. ${news}.` };
  });

  const pills: Record<TargetRow['state'], { tone: 'neutral' | 'info' | 'success' | 'warning' | 'danger'; label: string }> = {
    queued: { tone: 'neutral', label: 'Waiting' },
    running: { tone: 'info', label: 'Updating' },
    done: { tone: 'success', label: 'Done' },
    failed: { tone: 'danger', label: 'Failed' },
    refused: { tone: 'warning', label: 'Kept your data' },
    skipped: { tone: 'neutral', label: 'Not started' },
    interrupted: { tone: 'warning', label: 'Stopped' }
  };
  const pill = (t: TargetRow) => (t.state === 'done' && t.incomplete ? { tone: 'warning' as const, label: 'Saved, some missed' } : pills[t.state]);

  const logText = $derived(scrape.log.join('\n') || 'Nothing yet.');
  let host = $state<HTMLElement>();
  let logOpen = $state(false);
  // Newest last: keep the log scrolled to the end while it is open.
  $effect(() => {
    void logText;
    if (!logOpen) return;
    const pre = host?.querySelector('details pre');
    if (pre) pre.scrollTop = pre.scrollHeight;
  });

  async function copy(g: ErrorGroup) {
    const ok = await copyText(g.details || g.title);
    toasts.push(ok ? 'Details copied.' : 'Could not copy. Open Details and copy from there.', { kind: ok ? 'success' : 'error' });
  }
  // lets long addresses wrap after a slash instead of mid-word
  const soft = (s: string) => s.replaceAll('/', '/\u200b');
  const list = (names: string[]) => (names.length > 4 ? `${names.slice(0, 4).join(', ')} and ${names.length - 4} more` : names.join(', '));
  const pages = (k: number) => (k === 1 ? '1 page' : `${k} pages`);
</script>

{#if scrape.panelOpen && run}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <aside id="scrape-panel" bind:this={host} aria-labelledby="scrape-panel-title" onkeydown={(e) => e.key === 'Escape' && !e.defaultPrevented && scrape.closePanel()}>
    <header>
      <h2 id="scrape-panel-title" tabindex="-1">{title}</h2>
      <IconButton icon="x" label="Close" size="sm" onclick={() => scrape.closePanel()} />
    </header>

    <div class="scroll">
      {#if scrape.active}
        <div class="now">
          {#if scrape.phase === 'stopping'}
            <p class="line"><Spinner size={16} /> {scrape.stopSaves ? 'Saving what this studio found so far. This can take a few moments.' : 'This can take a few moments. The studio being updated will not be saved.'}</p>
          {:else}
            <p class="line">Now: <strong>{scrape.current?.name ?? '…'}</strong></p>
            {#if collectedText(scrape.current)}<p class="elapsed num">{collectedText(scrape.current)}</p>{/if}
          {/if}
          <ProgressBar
            label="Update progress"
            value={scrape.fraction === undefined ? undefined : scrape.fraction * 100}
            detail={`${scrape.doneCount} of ${n} ${n === 1 ? 'studio' : 'studios'} done`}
          />
          <p class="elapsed num">Time so far: {formatDuration(scrape.elapsedSeconds)}</p>
          {#if scrape.fraction === undefined && scrape.phase === 'running'}
            <p class="hint">Large studios can take a long time. You can keep using the app.</p>
          {/if}
        </div>
      {:else if banner}
        <Banner kind={banner.kind}>{banner.text}</Banner>
        <p class="elapsed num">Took {formatDuration(scrape.elapsedSeconds)}</p>
      {/if}

      {#if result && scrape.errors.length}
        <section aria-label="What needs attention" class="groups">
          {#each scrape.errors as g (g.kind)}
            <div class="group">
              <p class="gt">{g.title}</p>
              <p class="gh">{g.hint}</p>
              {#if g.studios.length}<p class="gs">{list(g.studios)}{g.pages ? ` (${pages(g.pages)})` : ''}</p>{/if}
              {#if g.copyable}<Button size="sm" onclick={() => copy(g)}>Copy details</Button>{/if}
            </div>
          {/each}
        </section>
      {/if}

      <dl class="counts">
        <div><dt>New</dt><dd class="num">{scrape.counts.added}</dd></div>
        <div><dt>Checked again</dt><dd class="num">{scrape.counts.rechecked}</dd></div>
        {#if run.mode !== 'incremental'}<div><dt>Removed</dt><dd class="num">{scrape.counts.removed}</dd></div>{/if}
      </dl>

      <ul class="targets" aria-label="Studios in this update">
        {#each scrape.targets as t (t.key + t.url)}
          {@const p = pill(t)}
          <li>
            <span class="name" title={t.url}>{soft(t.name)}</span>
            <StatusPill tone={p.tone} label={p.label} />
            {#if t.state === 'done'}<span class="meta num">{t.scenesSaved} scenes in total</span>{/if}
          </li>
        {/each}
      </ul>

      <Details summary="Details" text={logText} bind:open={logOpen} />
    </div>

    {#if scrape.active}
      <footer>
        <Button variant="secondary" disabled={scrape.phase !== 'running'} onclick={() => (scrape.confirmingStop = true)}>
          {scrape.phase === 'stopping' ? 'Stopping…' : 'Stop'}
        </Button>
      </footer>
    {/if}
  </aside>
{/if}

<ConfirmDialog
  open={scrape.confirmingStop && scrape.phase === 'running'}
  title="Stop this update?"
  cancelLabel="Keep going"
  confirmLabel="Stop update"
  danger
  oncancel={() => (scrape.confirmingStop = false)}
  onconfirm={() => void scrape.stop()}
>
  {#if scrape.stopSaves}
    <p>The studio being updated right now keeps what this run has found so far. Nothing it already had is removed.</p>
    <p>Studios that already finished are saved. Studios not started yet are skipped.</p>
    <p>An update does not carry on from where it stopped. The next one starts again from the beginning.</p>
  {:else}
    <p>The studio being updated right now will lose what this run found so far. Studios that already finished in this run are saved.</p>
    <p>Stopping can take a few seconds. You can run the update again later.</p>
  {/if}
</ConfirmDialog>

<style>
  aside {
    position: fixed; top: 0; right: 0; bottom: 2.25rem; z-index: 20;
    width: min(26rem, calc(100vw - var(--sidebar-rail)));
    display: flex; flex-direction: column;
    background: var(--surface-1); border-left: 1px solid var(--border); box-shadow: var(--shadow-3);
  }
  header { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--space-3); padding: var(--space-5) var(--space-5) var(--space-3); }
  h2 { font-size: var(--text-lg); font-weight: 650; padding-top: var(--space-1); text-wrap: balance; }
  h2:focus { outline: none; }
  h2:focus-visible { outline: 2px solid var(--focus); outline-offset: 2px; border-radius: var(--radius-sm); }
  .scroll { flex: 1; min-height: 0; overflow: auto; padding: 0 var(--space-5) var(--space-5); display: flex; flex-direction: column; gap: var(--space-4); }
  .now { display: flex; flex-direction: column; gap: var(--space-3); }
  .line { display: flex; align-items: center; gap: var(--space-2); overflow-wrap: anywhere; }
  .elapsed { color: var(--text-2); font-size: var(--text-sm); }
  .hint { color: var(--text-3); font-size: var(--text-sm); }
  .counts { display: grid; grid-auto-flow: column; grid-auto-columns: 1fr; gap: var(--space-2); margin: 0; }
  .counts div { padding: var(--space-3); border-radius: var(--radius-md); background: var(--surface-0); border: 1px solid var(--border); min-width: 0; }
  dt { font-size: var(--text-xs); color: var(--text-2); }
  dd { margin: 0; font-size: var(--text-lg); font-weight: 650; }
  .targets { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; border: 1px solid var(--border); border-radius: var(--radius-md); }
  .targets li { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-1) var(--space-3); padding: var(--space-2) var(--space-3); }
  .targets li + li { border-top: 1px solid var(--border); }
  .name { flex: 1 1 10rem; min-width: 0; overflow-wrap: break-word; font-weight: 550; }
  .meta { flex-basis: 100%; color: var(--text-2); font-size: var(--text-sm); }
  .groups { display: flex; flex-direction: column; gap: var(--space-3); }
  .group { display: flex; flex-direction: column; align-items: flex-start; gap: var(--space-1); padding: var(--space-3) var(--space-4); border-radius: var(--radius-md); background: var(--surface-0); border: 1px solid var(--border); }
  .group p { margin: 0; }
  .gt { font-weight: 650; }
  .gh { color: var(--text-2); }
  .gs { color: var(--text-2); font-size: var(--text-sm); overflow-wrap: anywhere; margin-bottom: var(--space-1) !important; }
  footer { display: flex; justify-content: flex-end; padding: var(--space-4) var(--space-5); border-top: 1px solid var(--border); background: var(--surface-0); }
  p { text-wrap: pretty; }
</style>

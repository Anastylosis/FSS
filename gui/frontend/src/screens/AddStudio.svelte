<script lang="ts">
  import { onMount } from 'svelte';
  import { Banner, Button, Details, Icon, Spinner, TextInput } from '../lib';
  import { copyText, errorDetail, errorText, toBridgeError, type BridgeError } from '../lib/api';
  import { router } from '../lib/router.svelte';
  import { scrape } from '../lib/scrape.svelte';
  import { setup } from '../lib/setup.svelte';
  import { checker } from './add/checker';
  import { isDemo, loadDemo } from '../demo/registry';
  type AddDemoModule = typeof import('./add/add.demo');
  import {
    humanPattern, looksLikeAddress, prettyDate, problemDetails, problemText, reportText, studioLabel, verdictOf,
    type Verdict
  } from './add/model';

  // Dev only: ?demo=add shows an examples bar. Dead code in production builds.
  const demoModule = isDemo('add') ? (loadDemo() as Promise<AddDemoModule | null>) : undefined;

  const DEBOUNCE_MS = 350;

  let value = $state('');
  let verdict = $state<Verdict>({ kind: 'idle' });
  let starting = $state(false);
  let startError = $state<BridgeError | null>(null);
  let started = $state<string | null>(null);
  let copied = $state(false);
  let root: HTMLElement;
  let seq = 0;

  // Every edit takes a new number; an answer only counts if it still holds the latest one.
  async function lookup(input: string, id: number) {
    try {
      const c = checker();
      const res = await c.check(input);
      const tracked = res.supported && !res.retired ? await c.tracked(res.url) : null;
      if (id === seq) verdict = verdictOf(res, tracked);
    } catch (e) {
      if (id === seq) verdict = { kind: 'error', error: toBridgeError(e), input };
    }
  }

  $effect(() => {
    const input = value.trim();
    const id = ++seq;
    startError = null;
    copied = false;
    if (!input) {
      verdict = { kind: 'idle' };
      return;
    }
    started = null;
    if (!looksLikeAddress(input)) {
      verdict = { kind: 'typing' };
      return;
    }
    verdict = { kind: 'checking' };
    const timer = setTimeout(() => void lookup(input, id), DEBOUNCE_MS);
    return () => clearTimeout(timer);
  });

  function retry() {
    if (verdict.kind !== 'error') return;
    const input = verdict.input;
    verdict = { kind: 'checking' };
    void lookup(input, ++seq);
  }

  const busy = $derived(!scrape.canStart || starting);
  const target = $derived(
    verdict.kind === 'supported' || verdict.kind === 'partial' || verdict.kind === 'tracked' ? verdict : null
  );

  async function begin(url: string, label: string) {
    if (busy) return;
    starting = true;
    startError = null;
    try {
      await scrape.start({ targets: [url], mode: 'incremental', label });
      started = label;
      value = '';
    } catch (e) {
      startError = toBridgeError(e);
    } finally {
      starting = false;
    }
  }

  function addNow() {
    if (!target) return;
    void begin(target.url, target.kind === 'tracked' ? studioLabel(target.studio) : target.url.replace(/^https?:\/\//, ''));
  }

  function onkeydown(e: KeyboardEvent) {
    if (e.isComposing) return;
    if (e.key === 'Enter' && target) {
      e.preventDefault();
      addNow();
    } else if (e.key === 'Escape' && (value || started)) {
      e.preventDefault();
      value = '';
      started = null;
    }
  }

  async function copyDetails() {
    if (verdict.kind !== 'unsupported') return;
    copied = await copyText(reportText(verdict.url, await checker().version()));
  }

  function lastUpdated(iso: string | null): string {
    if (!iso) return 'It has not been updated yet.';
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? '' : `It was last updated on ${d.toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: 'numeric' })}.`;
  }

  const sentence = (s: string) => (/[.!?]$/.test(s) ? s : `${s}.`);

  onMount(() => root.querySelector('input')?.focus());
</script>

<section class="add" bind:this={root}>
  <header>
    <h1>Add studio</h1>
    <p>Paste the address of a studio or creator page. We check it as you type.</p>
  </header>

  {#if setup.notSetUp}
    <Banner kind="info" title="Your library is not set up yet">
      A studio added now is saved as a file only, and the Library cannot list it until the database is on.
      {#snippet action()}<Button size="sm" onclick={() => setup.open('choose')}>Set up the database…</Button>{/snippet}
    </Banner>
  {/if}

  <TextInput
    label="Studio address"
    bind:value
    {onkeydown}
    placeholder="example.com/studio-name"
    hint="Enter adds it. Esc clears the field."
    autocomplete="off"
    spellcheck={false}
    autocapitalize="off"
  />

  <div class="card" aria-live="polite">
    {#if verdict.kind === 'idle' && started}
      <div class="head ok"><Icon name="check-circle" size={22} /><h2>Update started</h2></div>
      <p class="body">{started} is being updated now. You can follow it in the progress panel, and it keeps going if you leave this page.</p>
      <div class="actions"><Button variant="secondary" onclick={() => router.go({ name: 'library' })}>Open the Library</Button></div>
    {:else if verdict.kind === 'idle'}
      <div class="quiet"><Icon name="plus" size={22} /><p>Paste an address above and we will tell you right away whether it works.</p></div>
    {:else if verdict.kind === 'typing'}
      <div class="quiet"><Icon name="link" size={22} /><p>Keep going. Paste the full address, for example example.com/studio-name.</p></div>
    {:else if verdict.kind === 'checking'}
      <div class="quiet"><Spinner size={22} /><p>Checking this address…</p></div>
    {:else if verdict.kind === 'error'}
      <Banner kind="error" title="Could not check this address">
        {problemText(verdict.error)} Please try again.
        {#snippet action()}<Button size="sm" onclick={retry}>Retry</Button>{/snippet}
      </Banner>
      <Details summary="Details" text={problemDetails(verdict.error)} />
    {:else if verdict.kind === 'unsupported'}
      <div class="head"><span class="note"><Icon name="info" size={22} /></span><h2>This site is not supported yet</h2></div>
      <p class="body">Addresses that work belong to one studio or creator, such as the page that lists all of their videos. A site's front page or a search page usually does not.</p>
      <p class="body">If the address is right, copy the details and report it so support can be added.</p>
      <div class="actions">
        <Button onclick={copyDetails}>{copied ? 'Copied' : 'Copy details'}</Button>
      </div>
    {:else if verdict.kind === 'retired'}
      <div class="head warn"><Icon name="warning" size={22} /><h2>This site is no longer supported</h2></div>
      <p class="body">FSS used to support {verdict.name}, but stopped on {prettyDate(verdict.date)} because {sentence(verdict.reason)}</p>
      <p class="body muted">There is nothing to add for this address.</p>
    {:else if verdict.kind === 'tracked'}
      <div class="head"><span class="note"><Icon name="info" size={22} /></span><h2>Already in your library</h2></div>
      <p class="body"><strong>{studioLabel(verdict.studio)}</strong> is already here. {lastUpdated(verdict.studio.lastScrapedAt)}</p>
      <div class="actions">
        <Button variant="primary" size="lg" disabled={busy} onclick={addNow}>Update now</Button>
        <Button size="lg" onclick={() => router.go({ name: 'scenes', studio: verdict.kind === 'tracked' ? verdict.studio.url : '' })}>Open it</Button>
        {#if busy}<span class="hint">{scrape.blockedBy || 'An update is in progress. You can start another when it ends.'}</span>{/if}
      </div>
    {:else}
      {#if verdict.kind === 'partial'}
        <div class="head warn"><Icon name="warning" size={22} /><h2>Supported by {verdict.scraper}, but check this address</h2></div>
        <p class="body">This address looks like a part of a site rather than a whole studio. Only some of it may be picked up. You can still add it.</p>
        {#if verdict.patterns.length}
          <details>
            <summary>Examples</summary>
            <ul>{#each verdict.patterns as p (p)}<li>{humanPattern(p)}</li>{/each}</ul>
          </details>
        {/if}
      {:else}
        <div class="head ok"><Icon name="check-circle" size={22} /><h2>Supported by {verdict.scraper}</h2></div>
        <p class="body">This address works. It will be added to your library and updated right away.</p>
      {/if}
      <p class="body muted">The first update of a large studio can take a long time. It is best left to finish.</p>
      <div class="actions">
        <Button variant="primary" size="lg" disabled={busy} loading={starting} onclick={addNow}>{verdict.kind === 'partial' ? 'Add anyway' : 'Add and update now'}</Button>
        {#if busy && !starting}<span class="hint">{scrape.blockedBy || 'An update is in progress. You can add this when it ends.'}</span>{/if}
      </div>
    {/if}
  </div>

  {#if startError}
    <Banner kind="error" title="Could not start the update">
      {errorText(startError)}
      {#snippet action()}<Button size="sm" onclick={addNow} disabled={busy}>Try again</Button>{/snippet}
    </Banner>
    <Details summary="Details" text={errorDetail(startError)} />
  {/if}

  {#if demoModule}{#await demoModule then m}{#if m}<m.Inline onpick={(u: string) => (value = u)} />{/if}{/await}{/if}
</section>

<style>
  .add { max-width: 40rem; margin-inline: auto; display: flex; flex-direction: column; gap: var(--space-4); }
  header { display: flex; flex-direction: column; gap: var(--space-1); }
  h1 { font-size: var(--text-xl); }
  header p { color: var(--text-2); }
  .card {
    min-height: 13rem; display: flex; flex-direction: column; gap: var(--space-3);
    padding: var(--space-5); background: var(--surface-1);
    border: 1px solid var(--border); border-radius: var(--radius-lg);
  }
  .head { display: flex; align-items: center; gap: var(--space-3); }
  .head h2 { font-size: var(--text-md); font-weight: 650; overflow-wrap: anywhere; }
  .head :global(svg), .note { flex: none; }
  .ok { color: var(--success); }
  .warn { color: var(--warning); }
  .head h2 { color: var(--text); }
  .note { display: grid; color: var(--info); }
  .body { color: var(--text-2); text-wrap: pretty; }
  .body strong { color: var(--text); }
  .muted { color: var(--text-3); font-size: var(--text-sm); }
  .actions { margin-top: auto; display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-3); }
  .hint { font-size: var(--text-sm); color: var(--text-2); flex: 1 1 14rem; }
  .quiet { margin: auto; display: flex; align-items: center; gap: var(--space-3); color: var(--text-2); text-align: left; max-width: 26rem; }
  .quiet :global(svg) { flex: none; }
  details { border: 1px solid var(--border); border-radius: var(--radius-md); background: var(--surface-0); }
  summary { padding: var(--space-2) var(--space-3); font-weight: 600; font-size: var(--text-sm); cursor: pointer; }
  ul { margin: 0; padding: 0 var(--space-3) var(--space-3) var(--space-5); font-family: var(--font-mono); font-size: var(--text-xs); line-height: 1.8; color: var(--text-2); overflow-wrap: anywhere; }
</style>

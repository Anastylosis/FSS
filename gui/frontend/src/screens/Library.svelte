<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import { Banner, Button, Dialog, EmptyState, Icon, Pagination, SearchInput, Select, StatusPill, Table, TextInput, toasts, type Column, type Sort } from '../lib';
  import { errorText, toBridgeError, type BridgeError, type Studio } from '../lib/api';
  import { ensureSource, isEmptyStore, librarySource, type DemoModule } from '../lib/api/library';
  import { router } from '../lib/router.svelte';
  import { scrape } from '../lib/scrape.svelte';
  import { removal } from '../lib/removal.svelte';
  import { TRASH_DAYS } from '../lib/removalModel';
  import { setup } from '../lib/setup.svelte';
  import ErrorBanner from './library/ErrorBanner.svelte';
  import { exactTime, relativeTime, studioTitle } from './library/format';
  import { latestOnly } from './library/latest';
  import { findDue } from './library/stale';

  const DAY = 86_400_000;
  const PAGE_SIZES = [25, 50, 100];

  type SortKey = 'added' | 'name' | 'scraped';
  const columns: Column[] = [
    { key: 'name', label: 'Studio', sortable: true },
    { key: 'site', label: 'Site', width: '9rem' },
    { key: 'scraped', label: 'Last updated', sortable: true, width: '13rem' }
  ];
  const orders: { value: SortKey; label: string; asc: boolean }[] = [
    { value: 'added', label: 'Recently added', asc: false },
    { value: 'name', label: 'Name', asc: true },
    { value: 'scraped', label: 'Last updated', asc: false }
  ];

  let query = $state('');
  let searchText = $state('');
  let sort = $state<Sort>({ key: 'added', dir: 'desc' });
  let page = $state(1);
  let pageSize = $state(50);
  let rows = $state<Studio[]>([]);
  let total = $state(0);
  let loaded = $state(false);
  let loading = $state(true);
  let error = $state<BridgeError | null>(null);
  let notSetUp = $state(false);
  let selected = $state<string[]>([]);
  let now = $state(Date.now());
  let demo = $state<DemoModule | null>(null);

  const guard = latestOnly();

  async function load() {
    const current = guard.begin();
    loading = true;
    try {
      const r = await librarySource.listStudios({
        DB: '', Filter: query.trim(), Sort: sort.key, Asc: sort.dir === 'asc',
        Limit: pageSize, Offset: (page - 1) * pageSize
      });
      if (!current()) return;
      const list = r.studios ?? [];
      const n = r.total ?? r.count;
      if (list.length === 0 && n > 0 && page > 1) {
        page = Math.ceil(n / pageSize);
        void load();
        return;
      }
      rows = list;
      total = n;
      error = null;
      notSetUp = false;
      now = Date.now();
      loaded = true;
    } catch (e) {
      if (!current()) return;
      const err = toBridgeError(e);
      rows = [];
      total = 0;
      if (isEmptyStore(err)) {
        notSetUp = true;
        error = null;
        loaded = true;
      } else {
        error = err;
      }
    }
    loading = false;
  }

  function restart() {
    page = 1;
    void load();
  }

  const onSearch = (v: string) => {
    if (v.trim() === query.trim() && loaded) return;
    query = v;
    restart();
  };

  function setSort(s: Sort) {
    sort = s;
    restart();
  }

  function pickOrder(key: string) {
    const o = orders.find((x) => x.value === key);
    if (o) setSort({ key: o.value, dir: o.asc ? 'asc' : 'desc' });
  }

  function open(s: Studio) {
    router.go({ name: 'scenes', studio: s.url });
  }

  function onTableClick(e: MouseEvent) {
    const el = e.target as HTMLElement;
    if (el.closest('button, a, input, label, select')) return;
    if (getSelection()?.toString()) return;
    const tr = el.closest<HTMLTableRowElement>('tbody tr');
    const row = tr ? rows[tr.sectionRowIndex] : undefined;
    if (row) open(row);
  }

  const target = (s: Studio) => ({ url: s.url, name: studioTitle(s) });

  async function update(targets: { url: string; name?: string }[], label: string) {
    try {
      await scrape.start({ targets, mode: 'incremental', label });
      selected = [];
    } catch (e) {
      toasts.push(errorText(toBridgeError(e)), { kind: 'error' });
    }
  }

  const selectedTargets = $derived(selected.map((url) => ({ url, name: rows.find((s) => s.url === url)?.name || undefined })));

  // Never-updated is the only mark fss gives today; an interrupted mark would be one more entry here.
  function marks(s: Studio): { tone: 'neutral' | 'warning'; label: string }[] {
    return s.lastScrapedAt ? [] : [{ tone: 'neutral', label: 'Not updated yet' }];
  }

  // After a remove or undo the list changed; the selection may name studios that are gone.
  let lastRevision = removal.revision;
  $effect(() => {
    const r = removal.revision;
    if (r !== lastRevision) untrack(() => {
      selected = [];
      void load();
    });
    lastRevision = r;
  });

  // Refresh when a run ends, not when the screen opens onto an already finished one.
  let lastPhase = scrape.phase;
  $effect(() => {
    const p = scrape.phase;
    if (p === 'finished' && lastPhase !== 'finished') untrack(() => void load());
    lastPhase = p;
  });

  let staleOpen = $state(false);
  let daysText = $state('7');
  let due = $state<Studio[] | null>(null);
  let counting = $state(false);
  let dueError = $state<BridgeError | null>(null);
  const dueGuard = latestOnly();

  const days = $derived.by(() => {
    const n = Number(daysText);
    return daysText.trim() !== '' && Number.isInteger(n) && n >= 1 && n <= 3650 ? n : null;
  });

  async function countDue(n: number) {
    const current = dueGuard.begin();
    counting = true;
    try {
      const r = await findDue(librarySource.listStudios, Date.now() - n * DAY, current);
      if (!current()) return;
      due = r;
      dueError = null;
    } catch (e) {
      if (!current()) return;
      dueError = toBridgeError(e);
    }
    counting = false;
  }

  $effect(() => {
    if (!staleOpen) {
      dueGuard.cancel();
      return;
    }
    due = null;
    dueError = null;
    if (days === null) {
      dueGuard.cancel();
      counting = false;
      return;
    }
    counting = true;
    const n = days;
    const t = setTimeout(() => void countDue(n), 300);
    return () => clearTimeout(t);
  });

  async function confirmStale() {
    if (!due?.length) return;
    const list = due;
    staleOpen = false;
    await update(list.map(target), `${list.length} studios`);
  }

  const dueText = $derived.by(() => {
    if (days === null) return 'Enter a number of days between 1 and 3650.';
    if (dueError) return 'The studios could not be counted. Please try again.';
    if (counting || due === null) return 'Counting studios…';
    if (due.length === 0) return 'Every studio was updated within that time. Nothing to do.';
    const never = due.filter((s) => !s.lastScrapedAt).length;
    const base = `${due.length.toLocaleString()} ${due.length === 1 ? 'studio is' : 'studios are'} due.`;
    return never ? `${base} ${never.toLocaleString()} of them ${never === 1 ? 'has' : 'have'} never been updated.` : base;
  });

  onMount(() => {
    void (async () => {
      demo = await ensureSource();
      if (demo?.initial.search) {
        await load();
        query = searchText = demo.initial.search;
        restart();
      } else {
        await load();
      }
      if (demo?.initial.confirm) staleOpen = true;
    })();
    return () => {
      guard.cancel();
      dueGuard.cancel();
    };
  });
</script>

<section class="screen">
  <header class="head">
    <div class="title">
      <h1>Library</h1>
      {#if loaded && !error && !notSetUp && (total > 0 || query.trim())}
        <p class="count num">{#if query.trim() && loading}Searching…{:else}{total.toLocaleString()} {total === 1 ? 'studio' : 'studios'}{query.trim() ? ' match' : ''}{/if}</p>
      {/if}
    </div>
    <div class="head-actions">
      <span title={scrape.canStart ? '' : scrape.busyHint}>
        <Button onclick={() => (staleOpen = true)} disabled={!scrape.canStart || notSetUp || (loaded && total === 0 && !query.trim())}>
          {#snippet icon()}<Icon name="refresh" size={18} />{/snippet}
          Update older studios…
        </Button>
      </span>
    </div>
  </header>
  {#if !scrape.canStart}<p class="hint">{scrape.blockedBy || 'An update is running. New updates can start when it finishes.'}</p>{/if}

  {#if removal.notice}
    <Banner kind="info" title={removal.notice.headline} ondismiss={() => removal.dismissNotice()}>
      Changed your mind? Undo brings them back. For the next {TRASH_DAYS} days you can also undo this in Settings, under Danger zone.
      {#snippet action()}
        <span title={removal.lockReason}>
          <Button size="sm" disabled={!!removal.lockReason} onclick={() => removal.notice && void removal.undo(removal.notice.trashName)}>
            {#snippet icon()}<Icon name="undo" size={16} />{/snippet}
            Undo
          </Button>
        </span>
      {/snippet}
    </Banner>
  {/if}

  {#if error}
    <ErrorBanner {error} what="The library" onretry={() => void load()} />
  {/if}

  {#if !notSetUp && !(error && !loaded)}
    <div class="toolbar">
      <div class="search"><SearchInput bind:value={searchText} placeholder="Search studios" label="Search studios" onsearch={onSearch} /></div>
      <Select
        label="Order by"
        hideLabel
        value={sort.key}
        options={orders.map((o) => ({ value: o.value, label: o.label }))}
        onchange={(e) => pickOrder(e.currentTarget.value)}
      />
      {#if selected.length}
        <div class="picked" role="group" aria-label="Selected studios">
          <span class="num">{selected.length} selected</span>
          <span title={scrape.canStart ? '' : scrape.busyHint}>
            <Button size="sm" disabled={!scrape.canStart} onclick={() => update(selectedTargets, `${selected.length} ${selected.length === 1 ? 'studio' : 'studios'}`)}>Update selected</Button>
          </span>
          <span title={removal.lockReason}>
            <Button size="sm" disabled={!!removal.lockReason} onclick={() => removal.openSelected(selectedTargets)}>
              {#snippet icon()}<Icon name="trash" size={16} />{/snippet}
              Remove from library…
            </Button>
          </span>
          <Button size="sm" variant="quiet" onclick={() => (selected = [])}>Clear</Button>
        </div>
      {/if}
    </div>
    {#if selected.length && removal.lockReason}<p class="hint">{removal.lockReason}</p>{/if}
  {/if}

  {#if !error || loaded}
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
    <div class="tablebox" onclick={onTableClick}>
      <Table
        caption="Studios in your library"
        {columns}
        {rows}
        rowKey={(s) => s.url}
        rowLabel={studioTitle}
        {sort}
        onsort={setSort}
        selectable
        bind:selected
        {loading}
        skeletonRows={10}
      >
        {#snippet cell(s, col)}
          {#if col.key === 'name'}
            <div class="name">
              <button type="button" class="open" title={studioTitle(s)} onclick={() => open(s)}>{studioTitle(s)}</button>
              <span class="url" title={s.url}>{s.url}</span>
            </div>
          {:else if col.key === 'site'}
            <span class="site" title={s.siteId}>{s.siteId}</span>
          {:else}
            <span class="when">
              {#if s.lastScrapedAt}
                <span class="num" title={exactTime(s.lastScrapedAt)}>{relativeTime(s.lastScrapedAt, now)}</span>
              {/if}
              {#each marks(s) as m (m.label)}<StatusPill tone={m.tone} label={m.label} />{/each}
            </span>
          {/if}
        {/snippet}
        {#snippet actions(s)}
          <span title={scrape.canStart ? '' : scrape.busyHint}>
            <Button size="sm" variant="quiet" aria-label={`Update ${studioTitle(s)}`} disabled={!scrape.canStart} onclick={() => update([target(s)], studioTitle(s))}>Update</Button>
          </span>
        {/snippet}
        {#snippet empty()}
          {#if notSetUp}
            <EmptyState icon="library" title="Your library is not set up yet">
              This app lists and searches your studios from a database, and your fss settings do not use one yet.
              {#snippet action()}<Button variant="primary" onclick={() => setup.open('choose')}>Set up the database…</Button>{/snippet}
            </EmptyState>
          {:else if error}
            <EmptyState icon="warning" title="No studios to show" />
          {:else if query.trim()}
            <EmptyState icon="search" title="No studios match your search">
              Nothing in your library has “{query.trim()}” in its name or address. Check the spelling or try a shorter word.
            </EmptyState>
          {:else}
            <EmptyState icon="library" title="Your library is empty">
              Add a studio and its scenes will be listed here.
              {#snippet action()}
                <div class="empty-actions">
                  <Button variant="primary" onclick={() => router.go({ name: 'add' })}>Add studio</Button>
                  <Button variant="quiet" onclick={() => setup.open('import')}>Import studio files…</Button>
                </div>
              {/snippet}
            </EmptyState>
          {/if}
        {/snippet}
      </Table>
    </div>

    {#if total > 0 && !error}
      <div class="foot">
        <Pagination page={page} {pageSize} {total} onpage={(p) => { page = p; void load(); }} />
        <Select
          label="Studios per page"
          value={String(pageSize)}
          options={PAGE_SIZES.map((n) => ({ value: String(n), label: `${n} per page` }))}
          hideLabel
          onchange={(e) => { pageSize = Number(e.currentTarget.value); restart(); }}
        />
      </div>
    {/if}
  {/if}
</section>

{#if demo && !demo.initial.hideControls}<demo.Controls onchange={() => restart()} />{/if}

<Dialog open={staleOpen} title="Update older studios" onclose={() => (staleOpen = false)} size="sm">
  <div class="stale">
    <p>Studios that have not been updated for this many days, or never, will be updated together in a single run.</p>
    <TextInput label="Days since the last update" type="number" min="1" max="3650" inputmode="numeric" bind:value={daysText} data-autofocus />
    <p class="result" aria-live="polite" class:warn={days === null || !!dueError}>{dueText}</p>
  </div>
  {#snippet footer()}
    <Button variant="quiet" onclick={() => (staleOpen = false)}>Cancel</Button>
    <Button variant="primary" disabled={counting || !due?.length || !scrape.canStart} onclick={confirmStale}>
      {due?.length ? `Update ${due.length.toLocaleString()} ${due.length === 1 ? 'studio' : 'studios'}` : 'Update'}
    </Button>
  {/snippet}
</Dialog>

<style>
  .screen { display: flex; flex-direction: column; gap: var(--space-4); max-width: 72rem; margin-inline: auto; }
  .head { display: flex; align-items: flex-end; justify-content: space-between; gap: var(--space-4); flex-wrap: wrap; }
  .title { display: flex; align-items: baseline; gap: var(--space-3); flex-wrap: wrap; min-width: 0; }
  h1 { font-size: var(--text-xl); }
  .count { color: var(--text-2); font-size: var(--text-sm); }
  .hint { margin-top: calc(var(--space-2) * -1); color: var(--text-2); font-size: var(--text-sm); }
  .toolbar { display: flex; align-items: center; gap: var(--space-3); flex-wrap: wrap; }
  .search { flex: 1 1 16rem; max-width: 26rem; min-width: 0; }
  .picked { display: flex; align-items: center; gap: var(--space-2); margin-inline-start: auto; font-size: var(--text-sm); color: var(--text-2); }
  .tablebox { min-width: 0; }
  .tablebox :global(tbody tr) { cursor: pointer; }
  .tablebox :global(.scroll) { overflow-x: auto; }
  .name { display: flex; flex-direction: column; align-items: flex-start; min-width: 0; max-width: 24rem; padding: var(--space-2) 0; }
  .open { max-width: 100%; padding: 0; border: 0; background: none; font-weight: 600; text-align: start; cursor: pointer; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .open:hover { color: var(--accent-text); text-decoration: underline; }
  .url { max-width: 100%; color: var(--text-3); font-size: var(--text-xs); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .site { display: block; max-width: 8rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--text-2); }
  .when { display: inline-flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; color: var(--text-2); }
  .foot { display: flex; align-items: center; justify-content: space-between; gap: var(--space-4); flex-wrap: wrap; }
  .foot > :global(.field) { min-width: 9rem; }
  .stale { display: flex; flex-direction: column; gap: var(--space-4); }
  .stale :global(input) { max-width: 8rem; }
  .result { min-height: 2.75rem; font-weight: 550; }
  .result.warn { color: var(--danger); }
  .empty-actions { display: flex; flex-wrap: wrap; justify-content: center; gap: var(--space-2); }
</style>

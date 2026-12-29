<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import { Button, EmptyState, Icon, Pagination, SearchInput, Select, Table, toasts, type Column, type Sort } from '../lib';
  import { errorText, toBridgeError, type BridgeError, type Scene, type Studio } from '../lib/api';
  import { ensureSource, isEmptyStore, isNoScenes, librarySource, type DemoModule } from '../lib/api/library';
  import { router } from '../lib/router.svelte';
  import { scrape } from '../lib/scrape.svelte';
  import { removal } from '../lib/removal.svelte';
  import ErrorBanner from './library/ErrorBanner.svelte';
  import { duration, hostOf, money, sceneDate, studioTitle } from './library/format';
  import { latestOnly } from './library/latest';
  import SceneDialog from './scenes/SceneDialog.svelte';

  /** The studio's URL, as stored by fss. */
  let { studio }: { studio: string } = $props();

  const PAGE_SIZES = [25, 50, 100];
  const columns: Column[] = [
    { key: 'title', label: 'Title', sortable: true },
    { key: 'date', label: 'Released', sortable: true, width: '8.5rem', nowrap: true },
    { key: 'performers', label: 'Performers', width: '11rem' },
    { key: 'duration', label: 'Length', align: 'end', width: '5rem' },
    { key: 'price', label: 'Price', align: 'end', width: '5.5rem' }
  ];

  let info = $state<Studio | null>(null);
  let query = $state('');
  let searchText = $state('');
  let sort = $state<Sort>({ key: 'date', dir: 'desc' });
  let page = $state(1);
  let pageSize = $state(50);
  let rows = $state<Scene[]>([]);
  let total = $state(0);
  let loaded = $state(false);
  let loading = $state(true);
  let error = $state<BridgeError | null>(null);
  let nothingStored = $state(false);
  let detail = $state<Scene | null>(null);
  let detailOpen = $state(false);
  let demo = $state<DemoModule | null>(null);

  const guard = latestOnly();
  const infoGuard = latestOnly();

  const name = $derived(info ? studioTitle(info) : hostOf(studio));

  async function loadInfo() {
    const current = infoGuard.begin();
    try {
      await ensureSource();
      const r = await librarySource.listStudios({ DB: '', Filter: studio, Sort: 'name', Asc: true, Limit: 20, Offset: 0 });
      if (!current()) return;
      info = (r.studios ?? []).find((s) => s.url === studio) ?? null;
    } catch {
      if (current()) info = null;
    }
  }

  async function load() {
    const current = guard.begin();
    loading = true;
    try {
      const r = await librarySource.scenes({
        Source: { UseDB: true, DB: '', Dir: '', JSON: null, FromStudio: [studio], FromPerformer: null, FromCreator: null, CreatorsDir: '', IncludeDeleted: false },
        Title: query.trim(), Tags: null, Site: '', Since: '', Until: '', AddedSince: '', RemovedSince: '', OnlyDeleted: false,
        Sort: sort.key, Asc: sort.dir === 'asc', Limit: pageSize, Offset: (page - 1) * pageSize, Brief: false
      });
      if (!current()) return;
      const list = r.scenes ?? [];
      if (list.length === 0 && r.total > 0 && page > 1) {
        page = Math.ceil(r.total / pageSize);
        void load();
        return;
      }
      rows = list;
      total = r.total;
      error = null;
      nothingStored = false;
      loaded = true;
    } catch (e) {
      if (!current()) return;
      const err = toBridgeError(e);
      rows = [];
      total = 0;
      if (isNoScenes(err) || isEmptyStore(err)) {
        nothingStored = true;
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

  function show(s: Scene) {
    detail = s;
    detailOpen = true;
  }

  function onTableClick(e: MouseEvent) {
    const el = e.target as HTMLElement;
    if (el.closest('button, a, input, label, select')) return;
    if (getSelection()?.toString()) return;
    const tr = el.closest<HTMLTableRowElement>('tbody tr');
    const row = tr ? rows[tr.sectionRowIndex] : undefined;
    if (row) show(row);
  }

  async function update() {
    try {
      await scrape.start({ targets: [{ url: studio, name }], mode: 'incremental', label: name });
    } catch (e) {
      toasts.push(errorText(toBridgeError(e)), { kind: 'error' });
    }
  }

  /** The newest known price: the sale price while a sale runs, otherwise the regular one. */
  function priceOf(s: Scene): string {
    const last = s.priceHistory?.length ? s.priceHistory[s.priceHistory.length - 1] : undefined;
    if (last) {
      if (last.isFree) return 'Free';
      return money(last.isOnSale && last.discounted ? last.discounted : last.regular, last.currency);
    }
    return s.lowestPrice ? money(s.lowestPrice) : '';
  }

  let lastPhase = scrape.phase;
  $effect(() => {
    const p = scrape.phase;
    if (p === 'finished' && lastPhase !== 'finished') untrack(() => { void load(); void loadInfo(); });
    lastPhase = p;
  });

  // A remove or undo may have taken this studio away or brought it back.
  let lastRevision = removal.revision;
  $effect(() => {
    const r = removal.revision;
    if (r !== lastRevision) untrack(() => { void load(); void loadInfo(); });
    lastRevision = r;
  });

  // A different studio from the sidebar or a link starts from scratch.
  let seen = '';
  $effect(() => {
    const s = studio;
    if (s === seen) return;
    seen = s;
    untrack(() => {
      info = null;
      query = searchText = '';
      page = 1;
      rows = [];
      total = 0;
      loaded = false;
      error = null;
      nothingStored = false;
      detailOpen = false;
      void loadInfo();
      if (demoReady) void load();
    });
  });

  let demoReady = false;
  onMount(() => {
    void (async () => {
      demo = await ensureSource();
      demoReady = true;
      await load();
      if (demo?.initial.search) {
        query = searchText = demo.initial.search;
        restart();
      }
      if (demo?.initial.open) {
        const s = rows[demo.initial.open - 1];
        if (s) show(s);
      }
    })();
    return () => {
      guard.cancel();
      infoGuard.cancel();
    };
  });
</script>

<section class="screen">
  <div class="back">
    <Button variant="quiet" size="sm" onclick={() => router.go({ name: 'library' })}>
      {#snippet icon()}<Icon name="chevron-left" size={16} />{/snippet}
      Library
    </Button>
  </div>
  <header class="head">
    <div class="title">
      <h1 title={name}>{name}</h1>
      <p class="meta">
        {#if info?.siteId}<span class="site">{info.siteId}</span>{/if}
        <span class="url" title={studio}>{studio}</span>
      </p>
      {#if loaded && !error && !nothingStored}
        <p class="count num">{#if query.trim() && loading}Searching…{:else}{total.toLocaleString()} {total === 1 ? 'scene' : 'scenes'}{query.trim() ? ' match' : ''}{/if}</p>
      {/if}
    </div>
    <div class="head-actions">
      <span title={scrape.canStart ? '' : scrape.busyHint}>
        <Button disabled={!scrape.canStart} onclick={update}>
          {#snippet icon()}<Icon name="refresh" size={18} />{/snippet}
          Update this studio
        </Button>
      </span>
    </div>
  </header>
  {#if !scrape.canStart}<p class="hint">{scrape.why || 'An update is running. New updates can start when it finishes.'}</p>{/if}

  {#if error}
    <ErrorBanner {error} what="The scenes" onretry={() => void load()} />
  {/if}

  {#if !nothingStored && !(error && !loaded)}
    <div class="toolbar">
      <div class="search"><SearchInput bind:value={searchText} placeholder="Search titles" label="Search titles" onsearch={onSearch} /></div>
    </div>
  {/if}

  {#if !error || loaded}
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
    <div class="tablebox" onclick={onTableClick}>
      <Table caption={`Scenes from ${name}`} {columns} {rows} rowKey={(s) => `${s.siteId}/${s.id}`} {sort} onsort={setSort} {loading} skeletonRows={10}>
        {#snippet cell(s, col)}
          {#if col.key === 'title'}
            <button type="button" class="open" title={s.title} onclick={() => show(s)}>{s.title || 'Untitled scene'}</button>
          {:else if col.key === 'date'}
            <span class="num dim" title={s.date ?? ''}>{sceneDate(s.date) || 'Unknown'}</span>
          {:else if col.key === 'performers'}
            <span class="clip" title={(s.performers ?? []).join(', ')}>{(s.performers ?? []).join(', ')}</span>
          {:else if col.key === 'duration'}
            {duration(s.duration)}
          {:else}
            {priceOf(s)}
          {/if}
        {/snippet}
        {#snippet empty()}
          {#if nothingStored}
            <EmptyState icon="folder" title="No scenes stored yet">
              Update this studio to fetch its scenes.
              {#snippet action()}<Button variant="primary" disabled={!scrape.canStart} onclick={update}>Update this studio</Button>{/snippet}
            </EmptyState>
          {:else if error}
            <EmptyState icon="warning" title="No scenes to show" />
          {:else if query.trim()}
            <EmptyState icon="search" title="No scenes match your search">
              No title contains “{query.trim()}”. Check the spelling or try a shorter word.
            </EmptyState>
          {:else}
            <EmptyState icon="folder" title="No scenes stored yet">Update this studio to fetch its scenes.</EmptyState>
          {/if}
        {/snippet}
      </Table>
    </div>

    {#if total > 0 && !error}
      <div class="foot">
        <Pagination {page} {pageSize} {total} onpage={(p) => { page = p; void load(); }} />
        <Select
          label="Scenes per page"
          hideLabel
          value={String(pageSize)}
          options={PAGE_SIZES.map((n) => ({ value: String(n), label: `${n} per page` }))}
          onchange={(e) => { pageSize = Number(e.currentTarget.value); restart(); }}
        />
      </div>
    {/if}
  {/if}
</section>

{#if demo && !demo.initial.hideControls}<demo.Controls onchange={() => restart()} />{/if}

<SceneDialog scene={detail} open={detailOpen} onclose={() => (detailOpen = false)} />

<style>
  .screen { display: flex; flex-direction: column; gap: var(--space-4); max-width: 72rem; margin-inline: auto; }
  .back { margin-inline-start: calc(var(--space-3) * -1); }
  .head { display: flex; align-items: flex-end; justify-content: space-between; gap: var(--space-4); flex-wrap: wrap; }
  .title { min-width: 0; flex: 1 1 18rem; display: flex; flex-direction: column; gap: var(--space-1); }
  h1 { font-size: var(--text-xl); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .meta { display: flex; align-items: center; gap: var(--space-3); min-width: 0; color: var(--text-2); font-size: var(--text-sm); }
  .site { flex: none; padding: 0 var(--space-2); border-radius: var(--radius-sm); background: var(--surface-2); }
  .url { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--text-3); }
  .count { color: var(--text-2); font-size: var(--text-sm); }
  .hint { margin-top: calc(var(--space-2) * -1); color: var(--text-2); font-size: var(--text-sm); }
  .toolbar { display: flex; gap: var(--space-3); }
  .search { flex: 1 1 16rem; max-width: 26rem; min-width: 0; }
  .tablebox { min-width: 0; }
  .tablebox :global(tbody tr) { cursor: pointer; }
  .open { display: block; max-width: 30rem; padding: 0; border: 0; background: none; font-weight: 600; text-align: start; cursor: pointer; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .open:hover { color: var(--accent-text); text-decoration: underline; }
  .dim { color: var(--text-2); }
  .clip { display: block; max-width: 11rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--text-2); }
  .foot { display: flex; align-items: center; justify-content: space-between; gap: var(--space-4); flex-wrap: wrap; }
  .foot > :global(.field) { min-width: 9rem; }
</style>

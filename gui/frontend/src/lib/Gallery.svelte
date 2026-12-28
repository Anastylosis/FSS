<script lang="ts">
  import {
    Badge, Banner, Button, Checkbox, ConfirmDialog, Details, Dialog, EmptyState, Icon, IconButton,
    Pagination, ProgressBar, SearchInput, Select, Spinner, StatusPill, Switch, Table, TextInput,
    ThemeSwitch, theme, toasts, type Column, type Sort
  } from './index';

  interface Studio { id: string; name: string; site: string; scenes: number; updated: string; status: 'ok' | 'interrupted' | 'new' }
  const all: Studio[] = [
    { id: '1', name: 'Northlight Studio', site: 'northlight.example', scenes: 1284, updated: '2026-11-28', status: 'ok' },
    { id: '2', name: 'Example Films', site: 'examplefilms.example', scenes: 412, updated: '2026-11-02', status: 'interrupted' },
    { id: '3', name: 'Harbour & Pine', site: 'harbourpine.example', scenes: 96, updated: '2026-12-01', status: 'ok' },
    { id: '4', name: 'Quiet Meadow Pictures', site: 'quietmeadow.example', scenes: 2310, updated: '2026-09-14', status: 'ok' },
    { id: '5', name: 'Paper Lantern Media', site: 'paperlantern.example', scenes: 58, updated: '2026-12-05', status: 'new' },
    { id: '6', name: 'Lowtide Productions with an unusually long name that wraps', site: 'lowtide.example', scenes: 740, updated: '2026-10-20', status: 'ok' }
  ];
  const columns: Column[] = [
    { key: 'name', label: 'Studio', sortable: true, width: '11rem' },
    { key: 'site', label: 'Site', width: '11rem' },
    { key: 'scenes', label: 'Scenes', sortable: true, align: 'end', width: '5rem' },
    { key: 'updated', label: 'Last updated', sortable: true, align: 'end' },
    { key: 'status', label: 'Status', width: '9rem' }
  ];
  const tone = { ok: 'success', interrupted: 'warning', new: 'info' } as const;
  const text = { ok: 'Up to date', interrupted: 'Interrupted', new: 'New' } as const;

  const params = new URLSearchParams(location.search);
  const forced = params.get('theme');
  if (forced === 'light' || forced === 'dark') theme.set(forced);
  let sort = $state<Sort | null>({ key: 'name', dir: 'asc' });
  let selected = $state<string[]>(params.has('selected') ? ['2'] : []);
  let page = $state(3);
  let q = $state('');
  let sel = $state('30');
  let chk = $state(true);
  let sw = $state(true);
  let name = $state('');
  let dialog = $state<'' | 'plain' | 'confirm' | 'delete'>((params.get('open') as '') ?? '');
  let bannerOpen = $state(true);

  const logText = [
    '12:04:11  Fetching page 1 of 14',
    '12:04:13  Found 24 scenes on page 1',
    '12:04:15  Fetching page 2 of 14',
    '12:04:17  Page 3 failed to load (timeout), will retry',
    '12:04:21  Retry succeeded',
    '12:04:23  Found 24 scenes on page 3'
  ].join('\n');

</script>

<div class="gallery">
  <header>
    <div>
      <h1>Component gallery</h1>
      <p class="sub">Every component and state. Dev only.</p>
    </div>
    <ThemeSwitch />
  </header>

  <section>
    <h2>Buttons</h2>
    <div class="row">
      <Button variant="primary">Update studio</Button>
      <Button>Cancel</Button>
      <Button variant="quiet">Details</Button>
      <Button variant="danger">Remove from library</Button>
    </div>
    <div class="row">
      <Button variant="primary" size="sm">Small</Button>
      <Button variant="primary" size="md">Medium</Button>
      <Button variant="primary" size="lg">Large</Button>
      <Button variant="primary">{#snippet icon()}<Icon name="plus" size={18} />{/snippet}Add studio</Button>
    </div>
    <div class="row">
      <Button variant="primary" loading>Updating</Button>
      <Button loading>Checking</Button>
      <Button variant="primary" disabled>Disabled</Button>
      <Button disabled>Disabled</Button>
      <Button variant="quiet" disabled>Disabled</Button>
      <Button variant="danger" disabled>Disabled</Button>
    </div>
    <div class="row">
      <IconButton icon="refresh" label="Refresh" />
      <IconButton icon="trash" label="Remove" />
      <IconButton icon="settings" label="Settings" pressed />
      <IconButton icon="dots" label="More actions" size="sm" />
      <IconButton icon="undo" label="Undo" disabled />
      <Spinner size={22} label="Loading" />
    </div>
  </section>

  <section>
    <h2>Inputs</h2>
    <div class="grid">
      <TextInput label="Studio URL" placeholder="https://" bind:value={name} hint="Paste the address of a studio page." />
      <TextInput label="Studio URL" value="northlight" error="That address is not supported yet." />
      <TextInput label="Disabled" value="Locked value" disabled />
      <Select label="Sort by" bind:value={sel} hint="Sorting runs in fss." options={[{ value: '10', label: 'Name' }, { value: '20', label: 'Scene count' }, { value: '30', label: 'Last updated' }]} />
      <Select label="Disabled select" value="1" disabled options={[{ value: '1', label: 'Unavailable' }]} />
      <SearchInput bind:value={q} placeholder="Search studios" />
    </div>
    <div class="grid">
      <div class="stack">
        <Checkbox bind:checked={chk} hint="Off by default.">Also delete exported JSON and CSV files</Checkbox>
        <Checkbox checked={false}>Unchecked</Checkbox>
        <Checkbox indeterminate checked={false}>Some selected</Checkbox>
        <Checkbox checked disabled>Disabled checked</Checkbox>
      </div>
      <div class="stack">
        <Switch bind:checked={sw} hint="Notifies only. Nothing installs without a click.">Check for updates on startup</Switch>
        <Switch checked={false}>Use a database</Switch>
        <Switch checked disabled>Disabled on</Switch>
      </div>
    </div>
  </section>

  <section>
    <h2>Table</h2>
    <div class="tablebox">
      <Table caption="Studios in the library" {columns} rows={all} rowKey={(r) => r.id} rowLabel={(r) => r.name} selectable bind:selected {sort} onsort={(s) => (sort = s)} maxHeight="22rem">
        {#snippet cell(row, col)}
          {#if col.key === 'name'}<strong>{row.name}</strong>
          {:else if col.key === 'scenes'}{row.scenes.toLocaleString()}
          {:else if col.key === 'status'}<StatusPill tone={tone[row.status]} label={text[row.status]} />
          {:else}{(row as unknown as Record<string, string>)[col.key]}{/if}
        {/snippet}
        {#snippet actions(row)}<Button size="sm" variant="quiet" aria-label="Update {row.name}">Update</Button>{/snippet}
      </Table>
    </div>
    <Pagination {page} pageSize={25} total={1284} onpage={(p) => (page = p)} />
    <div class="grid2">
      <div class="tablebox">
        <Table caption="Loading studios" {columns} rows={[]} rowKey={(r: Studio) => r.id} loading skeletonRows={3} />
      </div>
      <div class="tablebox">
        <Table caption="No studios" {columns} rows={[]} rowKey={(r: Studio) => r.id}>
          {#snippet empty()}
            <EmptyState icon="library" title="No studios yet">
              Paste a studio URL to start your library.
              {#snippet action()}<Button variant="primary">Add a studio</Button>{/snippet}
            </EmptyState>
          {/snippet}
        </Table>
      </div>
    </div>
  </section>

  <section>
    <h2>Feedback</h2>
    <div class="stack">
      <Banner kind="info" title="A new version of fss is available">
        Version 1.9.0 has fixes for three sites.
        {#snippet action()}<Button size="sm">Update fss</Button>{/snippet}
      </Banner>
      <Banner kind="warning" title="This update found 9 scenes but you had 400">
        Nothing was overwritten. The site may have changed.
        {#snippet action()}<Button size="sm">Review</Button>{/snippet}
      </Banner>
      {#if bannerOpen}
        <Banner kind="error" title="3 pages failed to load" ondismiss={() => (bannerOpen = false)}>
          Try again later. Your existing data is untouched.
          {#snippet action()}<Button size="sm" variant="danger">Try again</Button>{/snippet}
        </Banner>
      {:else}
        <Button size="sm" onclick={() => (bannerOpen = true)}>Show dismissed banner</Button>
      {/if}
    </div>
    <div class="grid">
      <ProgressBar label="Updating Northlight Studio" value={62} detail="212 of 340 scenes" />
      <ProgressBar label="Checking the site" detail="Looking for pages" />
      <ProgressBar label="Done" value={100} detail="340 of 340 scenes" />
    </div>
    <div class="row">
      <Badge>Neutral</Badge><Badge tone="accent">12 new</Badge><Badge tone="success">Done</Badge>
      <Badge tone="warning">Stale</Badge><Badge tone="danger">Failed</Badge><Badge tone="info">Beta</Badge>
    </div>
    <div class="row">
      <StatusPill tone="success" label="Up to date" /><StatusPill tone="warning" label="Interrupted" />
      <StatusPill tone="danger" label="Failed" /><StatusPill tone="info" label="Updating" /><StatusPill label="Paused" />
    </div>
    <Details summary="Details" text={logText} />
    <Details summary="Details (open)" text={logText} open />
    <div class="row">
      <Button onclick={() => toasts.push('Removed 2 studios from your library.', { action: { label: 'Undo', run: () => toasts.push('Brought back 2 studios.', { kind: 'success' }) } })}>Toast with Undo</Button>
      <Button onclick={() => toasts.push('Northlight Studio is up to date.', { kind: 'success' })}>Success toast</Button>
      <Button onclick={() => toasts.push('Could not reach the site. Try again later.', { kind: 'error' })}>Error toast</Button>
    </div>
  </section>

  <section>
    <h2>Dialogs</h2>
    <div class="row">
      <Button onclick={() => (dialog = 'plain')}>Plain dialog</Button>
      <Button onclick={() => (dialog = 'confirm')}>Confirm (safe default)</Button>
      <Button variant="danger" onclick={() => (dialog = 'delete')}>Type DELETE to confirm</Button>
    </div>
  </section>
</div>

<Dialog open={dialog === 'plain'} title="Studio details" onclose={() => (dialog = '')}>
  <p>Northlight Studio has 1,284 scenes. Last updated 28 Nov 2026.</p>
  {#snippet footer()}<Button variant="primary" onclick={() => (dialog = '')}>Done</Button>{/snippet}
</Dialog>
<ConfirmDialog open={dialog === 'confirm'} title="Remove 2 studios?" confirmLabel="Remove" danger onconfirm={() => { dialog = ''; toasts.push('Removed 2 studios.', { action: { label: 'Undo', run: () => {} } }); }} oncancel={() => (dialog = '')}>
  <p>This removes 1,696 scenes from your library. You can undo this right afterwards.</p>
  <Checkbox>Also delete exported JSON and CSV files</Checkbox>
</ConfirmDialog>
<ConfirmDialog open={dialog === 'delete'} title="Clear entire library?" confirmLabel="Clear library" danger requireText="DELETE" onconfirm={() => (dialog = '')} oncancel={() => (dialog = '')}>
  <p>This removes all 4,900 scenes from 6 studios. A backup is made first.</p>
</ConfirmDialog>

<style>
  .gallery { max-width: 62rem; display: flex; flex-direction: column; gap: var(--space-7); }
  header { display: flex; justify-content: space-between; align-items: flex-start; gap: var(--space-4); }
  h1 { font-size: var(--text-2xl); font-weight: 700; }
  .sub { color: var(--text-2); }
  section { display: flex; flex-direction: column; gap: var(--space-4); }
  h2 { font-size: var(--text-lg); font-weight: 650; padding-bottom: var(--space-2); border-bottom: 1px solid var(--border); }
  .row { display: flex; flex-wrap: wrap; gap: var(--space-3); align-items: center; }
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(15rem, 1fr)); gap: var(--space-5); align-items: start; }
  .grid2 { display: grid; grid-template-columns: 1fr; gap: var(--space-5); align-items: start; }
  .stack { display: flex; flex-direction: column; gap: var(--space-3); }
  .tablebox { min-width: 0; }
</style>

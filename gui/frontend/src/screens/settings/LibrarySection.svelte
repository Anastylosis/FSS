<script lang="ts">
  import { Banner, Button, Checkbox, ConfirmDialog, Details, TextInput } from '../../lib';
  import { errorDetail, toBridgeError, type BridgeError } from '../../lib/api';
  import type { LibrarySettings, SettingsDriver } from '../../lib/api/settings';
  import { setup } from '../../lib/setup.svelte';
  import ErrorNote from './ErrorNote.svelte';
  import Row from './Row.svelte';
  import Section from './Section.svelte';
  import { databaseText, outDirText } from './format';

  interface Props {
    driver: SettingsDriver;
    lib: LibrarySettings | null;
    loadError: BridgeError | null;
    onchanged: () => void;
    onlib: (l: LibrarySettings) => void;
  }
  let { driver, lib, loadError, onchanged, onlib }: Props = $props();

  let busy = $state('');
  let error = $state<BridgeError | null>(null);
  let delayInput = $state('');
  let confirmOff = $state(false);

  const dbOn = $derived(lib?.database.state === 'default' || lib?.database.state === 'custom');
  const locked = $derived(!lib || lib.unreadable || !lib.exists || !!busy);
  const delayValue = $derived.by(() => {
    const n = Number(delayInput);
    return delayInput.trim() !== '' && Number.isInteger(n) && n >= 0 && n <= 600000 ? n : null;
  });
  const formats = $derived(lib?.output.values ?? []);

  $effect(() => {
    if (lib && !lib.unreadable) delayInput = String(lib.delay.value);
  });

  async function run(name: string, f: () => Promise<unknown>, reload = false) {
    error = null;
    busy = name;
    try {
      const r = await f();
      if (r && typeof r === 'object' && 'step' in r) onlib(r as LibrarySettings);
      if (reload) onchanged();
    } catch (e) {
      error = toBridgeError(e);
      onchanged();
    } finally {
      busy = '';
    }
  }

  function toggleFormat(f: string, on: boolean) {
    const next = ['json', 'csv'].filter((x) => (x === f ? on : formats.includes(x)));
    void run('output', () => driver.setOutput(next));
  }

  function turnOff() {
    confirmOff = false;
    void run('db', () => driver.setDatabaseOff());
  }
</script>

<Section
  id="library"
  title="Library settings"
  intro="These live in fss's own settings file, which the command line uses too. A change here rewrites only that one line of the file, and fss reads the file back to confirm it."
>
  {#if loadError}<ErrorNote error={loadError} title="Could not read the settings" />{/if}
  {#if error}<ErrorNote {error} />{/if}

  {#if lib}
    {#if lib.unreadable}
      <Banner kind="warning" title="fss could not read its settings file">
        Nothing here can be changed until the file is fixed. Open it to check it.
        {#if lib.error}<div class="det"><Details summary="Details" text={errorDetail(lib.error)} /></div>{/if}
      </Banner>
    {:else if !lib.exists}
      <Banner kind="info" title="There is no settings file yet">
        fss is using its built-in defaults, shown below. Create a file to change them.
      </Banner>
    {/if}

    <Row label="Delay between requests">
      {#if lib.unreadable}Could not read{:else}
        <form class="delay" onsubmit={(e) => { e.preventDefault(); if (delayValue !== null) void run('delay', () => driver.setDelay(delayValue)); }}>
          <TextInput label="Delay in milliseconds" hideLabel type="number" min="0" max="600000" inputmode="numeric" bind:value={delayInput} disabled={locked} />
          <span class="unit">ms</span>
          <Button type="submit" loading={busy === 'delay'} disabled={locked || delayValue === null || delayValue === lib.delay.value}>Save</Button>
        </form>
        <span class="hint">{lib.delay.state === 'absent' ? "This is fss's default. " : ''}A longer pause between pages is gentler on sites.</span>
      {/if}
    </Row>

    <Row label="Output files">
      {#if lib.unreadable}Could not read{:else}
        <div class="formats">
          <Checkbox checked={!dbOn || formats.includes('json')} disabled={locked || !dbOn} onchange={(e) => toggleFormat('json', e.currentTarget.checked)}>JSON</Checkbox>
          <Checkbox checked={formats.includes('csv')} disabled={locked} onchange={(e) => toggleFormat('csv', e.currentTarget.checked)}>CSV</Checkbox>
        </div>
        <span class="hint">
          {#if !dbOn}Without a database, every studio is kept as a JSON file.
          {:else if formats.length === 0}Only the database is kept; no files are written.
          {:else}Written next to the database for use in other programs.{/if}
        </span>
      {/if}
    </Row>

    <Row label="Database">
      {databaseText(lib.database)}
      {#if dbOn && lib.databaseFile}<code class="sub">{lib.databaseFile}</code>{/if}
      {#snippet action()}
        {#if !lib.unreadable && lib.exists}
          {#if dbOn}
            <Button disabled={locked} onclick={() => setup.open('import')}>Import studio files…</Button>
            <Button variant="quiet" loading={busy === 'db'} disabled={locked} onclick={() => (confirmOff = true)}>Turn off…</Button>
          {:else}
            <Button disabled={locked} onclick={() => setup.open('choose')}>Turn on…</Button>
          {/if}
        {/if}
      {/snippet}
    </Row>
    <Row label="Output folder">
      {outDirText(lib.outDir)}
      {#snippet action()}
        {#if !lib.unreadable && lib.exists}
          <Button disabled={locked} loading={busy === 'folder'} onclick={() => run('folder', async () => (await setup.chooseExportFolder(), setup.state))}>Choose folder…</Button>
        {/if}
      {/snippet}
    </Row>

    <Row label="Settings file">
      <code>{lib.path}</code>
      {#snippet action()}
        {#if lib.exists}
          <Button loading={busy === 'open'} onclick={() => run('open', () => driver.openConfigFile())}>Open the settings file</Button>
          <Button variant="quiet" loading={busy === 'reveal'} onclick={() => run('reveal', () => driver.revealConfigFile())}>Show in folder</Button>
        {:else}
          <Button loading={busy === 'create'} onclick={() => run('create', () => driver.createConfigFile(), true)}>Create a settings file</Button>
        {/if}
      {/snippet}
    </Row>
  {:else if !loadError}
    <p class="hint">Reading the settings file…</p>
  {/if}
</Section>

<ConfirmDialog
  open={confirmOff}
  title="Keep studios as files instead?"
  confirmLabel="Turn off"
  oncancel={() => (confirmOff = false)}
  onconfirm={turnOff}
>
  <p>Future updates, from this app and from the command line, will be saved as files only, and this app will no longer list your studios.</p>
  <p>The database itself stays where it is, and you can turn it on again at any time.</p>
</ConfirmDialog>

<style>
  code { font-family: var(--font-mono); font-size: var(--text-sm); overflow-wrap: anywhere; }
  .sub { display: block; margin-top: var(--space-1); color: var(--text-2); }
  .hint { font-size: var(--text-sm); color: var(--text-2); text-wrap: pretty; }
  .delay { display: flex; align-items: center; gap: var(--space-2); }
  .delay :global(.field) { width: 8rem; }
  .unit { color: var(--text-2); font-size: var(--text-sm); }
  .formats { display: flex; gap: var(--space-5); flex-wrap: wrap; }
  p { margin: 0; text-wrap: pretty; }
  .det { margin-top: var(--space-2); color: var(--text); }
</style>

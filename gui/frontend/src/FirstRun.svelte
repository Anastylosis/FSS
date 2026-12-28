<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { Banner, Button, Details, Icon, Spinner } from './lib';
  import ExportFolderPrompt from './ExportFolderPrompt.svelte';
  import { FOLDER_TITLE } from './lib/exportFolderModel';
  import { errorDetail, errorText, toBridgeError, type BridgeError } from './lib/api';
  import type { ImportSummary, LibrarySettings } from './lib/api/setup';
  import { router } from './lib/router.svelte';
  import { setup } from './lib/setup.svelte';

  type Phase = 'new' | 'choose' | 'checking' | 'offer' | 'none' | 'importing' | 'imported' | 'unreadable' | 'folder';

  const s = $derived(setup.state);
  let phase = $state<Phase>(initialPhase());
  let busy = $state(false);
  let error = $state<BridgeError | null>(null);
  let preview = $state<ImportSummary | null>(null);
  let result = $state<ImportSummary | null>(null);
  let heading = $state<HTMLElement>();
  let errorBox = $state<HTMLElement>();

  // On a small window the message lands below the buttons; bring it into view.
  $effect(() => {
    if (error && errorBox) errorBox.scrollIntoView({ block: 'nearest' });
  });

  function initialPhase(): Phase {
    switch (setup.gate) {
      case 'new': return 'new';
      case 'unreadable': return 'unreadable';
      case 'import': return 'checking';
      default: return 'choose';
    }
  }

  const n = (x: number) => x.toLocaleString();
  const studios = (x: number) => `${n(x)} ${x === 1 ? 'studio' : 'studios'}`;
  const scenes = (x: number) => `${n(x)} ${x === 1 ? 'scene' : 'scenes'}`;
  const leftOut = (x: number) =>
    x === 1
      ? 'One file was left out because it is not a studio file or could not be read.'
      : `${n(x)} files were left out because they are not studio files or could not be read.`;
  const folder = (l: LibrarySettings | null) => l?.outDir.value ?? '';

  function go(p: Phase) {
    phase = p;
    error = null;
    // Each step replaces the last, so the reader starts at its heading.
    void tick().then(() => heading?.focus());
  }

  async function step(f: () => Promise<void>) {
    error = null;
    busy = true;
    try {
      await f();
    } catch (e) {
      error = toBridgeError(e);
    } finally {
      busy = false;
    }
  }

  function finish() {
    setup.close();
    router.go({ name: 'library' });
  }

  const setUp = () =>
    step(async () => {
      setup.state = await setup.driver.setUpLibrary();
      finish();
    });

  // On success the gate moves to "import", which remounts this screen on the
  // studio-file check instead of dropping straight into the library.
  const useDatabase = () =>
    step(async () => {
      const next = await setup.driver.useDatabase();
      setup.open('import');
      setup.afterChoice = true;
      setup.state = next;
    });

  async function look() {
    if (setup.folderPrompt) {
      go('folder');
      return;
    }
    go('checking');
    try {
      const p = await setup.driver.importPreview();
      preview = p;
      if (p.studios > 0) go('offer');
      else if (setup.afterChoice) finish();
      else go('none');
    } catch (e) {
      go('offer');
      error = toBridgeError(e);
    }
  }

  const notNow = () =>
    step(async () => {
      await setup.driver.setNotNow(true);
      if (setup.state) setup.state = { ...setup.state, notNow: true };
      finish();
    });

  const runImport = () =>
    step(async () => {
      go('importing');
      try {
        result = await setup.driver.importLibrary();
        go('imported');
      } catch (e) {
        go('offer');
        throw e;
      }
    });

  const retry = () =>
    step(async () => {
      await setup.load();
      if (setup.error) throw setup.error;
      phase = initialPhase();
    });

  onMount(() => {
    if (phase === 'checking') void look();
  });
</script>

<div class="first">
  {#if phase === 'new'}
    <span class="mark"><Icon name="library" size={26} /></span>
    <h1 tabindex="-1" bind:this={heading}>Set up your library</h1>
    <p>
      FSS keeps the studios you add, with all their scenes, in a library on this computer. Setting it up
      creates a library file in your user folder, and nothing is sent anywhere.
    </p>
    <div class="actions">
      <Button variant="primary" size="lg" loading={busy} onclick={setUp}>Set up my library</Button>
    </div>
  {:else if phase === 'choose'}
    <span class="mark"><Icon name="library" size={26} /></span>
    <h1 tabindex="-1" bind:this={heading}>Turn on your library?</h1>
    <p>
      FSS lists and searches your studios from a library file. Your fss settings do not use one yet,
      {s?.database.state === 'off' ? 'because they say to keep studios as files only.' : 'so your studios are kept as files.'}
    </p>
    <p>
      Turning it on also changes where updates are saved when you use fss from the command line: into your
      library, with files still written as before. Only that one setting is changed.
    </p>
    <div class="actions">
      <Button variant="primary" size="lg" loading={busy} onclick={useDatabase}>Turn on the library (recommended)</Button>
      <Button variant="quiet" size="lg" disabled={busy} onclick={notNow}>Not now</Button>
    </div>
  {:else if phase === 'checking'}
    <div class="wait" role="status"><Spinner size={24} /><p>Looking for studio files you already have…</p></div>
  {:else if phase === 'offer'}
    <span class="mark"><Icon name="download" size={26} /></span>
    <h1 tabindex="-1" bind:this={heading}>{preview && preview.studios > 0 ? 'Bring in your existing studios?' : 'Your existing studio files'}</h1>
    {#if preview && preview.studios > 0}
      <p>
        FSS found {studios(preview.studios)} with {scenes(preview.scenes)} saved as files in {folder(s)}.
        Importing copies them into your library so they appear here. The files are not changed.
      </p>
      {#if preview.skipped?.length}
        <p class="note">{preview.skipped.length === 1 ? 'One other file in that folder cannot be imported and will be left alone.' : `${n(preview.skipped.length)} other files in that folder cannot be imported and will be left alone.`}</p>
      {/if}
      <div class="actions">
        <Button variant="primary" size="lg" loading={busy} onclick={runImport}>Import {studios(preview.studios)}</Button>
        <Button variant="quiet" size="lg" disabled={busy} onclick={finish}>Skip for now</Button>
      </div>
      <p class="note">You can import them later from Settings.</p>
    {:else}
      <p>The app could not look for studio files you already have. Your library is ready, and you can import them later from Settings.</p>
      <div class="actions">
        <Button variant="primary" size="lg" onclick={finish}>Open the library</Button>
        <Button variant="quiet" size="lg" onclick={() => void look()}>Try again</Button>
      </div>
    {/if}
  {:else if phase === 'none'}
    <span class="mark"><Icon name="folder" size={26} /></span>
    <h1 tabindex="-1" bind:this={heading}>No studio files to import</h1>
    <p>FSS found no studio files in {folder(s)}, so there is nothing to bring in.</p>
    <div class="actions"><Button variant="primary" size="lg" onclick={finish}>Open the library</Button></div>
  {:else if phase === 'importing'}
    <div class="wait" role="status">
      <Spinner size={24} />
      <h1 tabindex="-1" bind:this={heading}>Importing {preview ? studios(preview.studios) : 'your studios'}…</h1>
      <p>A large library can take several minutes. Your files are not changed, and if the app is closed part-way, importing again later is safe.</p>
    </div>
  {:else if phase === 'imported' && result}
    <span class="mark ok"><Icon name="check-circle" size={26} /></span>
    <h1 tabindex="-1" bind:this={heading}>Your studios are in the library</h1>
    <p>Imported {studios(result.studios)} with {scenes(result.scenes)}.</p>
    {#if result.skipped?.length}
      <p class="note">{leftOut(result.skipped.length)}</p>
      <div class="more"><Details summary="Files left out" text={result.skipped.map((f) => `${f.file}\n  ${f.reason}`).join('\n')} /></div>
    {/if}
    <div class="actions"><Button variant="primary" size="lg" onclick={finish}>Open the library</Button></div>
  {:else if phase === 'folder'}
    <span class="mark warn"><Icon name="folder" size={26} /></span>
    <h1 tabindex="-1" bind:this={heading}>{FOLDER_TITLE}</h1>
    <ExportFolderPrompt layout="page" onsaved={() => void look()} />
    <div class="actions"><Button variant="quiet" size="lg" onclick={finish}>Skip for now</Button></div>
  {:else if phase === 'unreadable'}
    <span class="mark warn"><Icon name="warning" size={26} /></span>
    <h1 tabindex="-1" bind:this={heading}>fss could not read its settings file</h1>
    <p>The app has not changed anything in it. Open the file to check it, then try again.</p>
    <div class="actions">
      <Button variant="primary" loading={busy} onclick={retry}>Try again</Button>
      <Button variant="quiet" disabled={busy} onclick={() => step(() => setup.driver.openConfigFile())}>Open the settings file</Button>
    </div>
    {#if s?.error}<div class="more"><Details summary="Details" text={errorDetail(s.error)} /></div>{/if}
  {/if}

  {#if error}
    <div class="err" bind:this={errorBox}>
      <Banner kind="error">{errorText(error)}</Banner>
      <Details summary="Details" text={errorDetail(error)} />
    </div>
  {/if}

  {#if s && (phase === 'new' || phase === 'choose' || phase === 'offer' || phase === 'folder')}
    <details class="adv">
      <summary>Advanced</summary>
      <dl>
        <dt>Settings file</dt><dd><code>{s.path}</code></dd>
        <dt>Library file</dt><dd><code>{s.databaseFile || s.defaultDatabase}</code></dd>
        <dt>Studio files</dt><dd>{#if phase === 'new'}in an <code>export</code> folder next to the library file{:else}<code>{s.outDir.value || '.'}</code>{#if !s.exportFolder.ready} (not a fixed folder yet){/if}{/if}</dd>
        <dt>Same as</dt>
        <dd><code>{phase === 'new' ? 'fss config init --db' : phase === 'choose' ? 'fss config set db default' : `fss import ${s.outDir.value || '.'}`}</code></dd>
      </dl>
    </details>
  {/if}
</div>

<style>
  .first { display: flex; flex-direction: column; align-items: center; text-align: center; gap: var(--space-3); max-width: 36rem; margin-inline: auto; padding-block: clamp(var(--space-2), 4vh, var(--space-6)) var(--space-5); }
  h1 { font-size: var(--text-xl); font-weight: 650; outline: none; text-wrap: balance; }
  p { color: var(--text-2); text-wrap: pretty; max-width: 32rem; }
  .note { font-size: var(--text-sm); }
  .mark { display: grid; place-items: center; width: 3.25rem; height: 3.25rem; border-radius: var(--radius-lg); background: var(--accent-soft); color: var(--accent-text); margin-bottom: var(--space-2); }
  .mark.ok { background: var(--success-soft, var(--accent-soft)); color: var(--success); }
  .mark.warn { background: var(--warning-soft); color: var(--warning); }
  .actions { display: flex; flex-wrap: wrap; justify-content: center; gap: var(--space-3); margin-top: var(--space-3); }
  .wait { display: flex; flex-direction: column; align-items: center; gap: var(--space-3); padding-top: var(--space-6); }
  .wait h1 { font-size: var(--text-lg); }
  .err, .more { width: 100%; text-align: start; display: flex; flex-direction: column; gap: var(--space-2); margin-top: var(--space-3); }
  .adv { width: 100%; margin-top: var(--space-5); text-align: start; font-size: var(--text-sm); color: var(--text-2); }
  .adv summary { cursor: pointer; font-weight: 600; width: max-content; margin-inline: auto; }
  dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: var(--space-1) var(--space-3); margin-top: var(--space-3); }
  dt { font-weight: 600; }
  dd { margin: 0; overflow-wrap: anywhere; }
  code { font-family: var(--font-mono); font-size: var(--text-xs); }
</style>

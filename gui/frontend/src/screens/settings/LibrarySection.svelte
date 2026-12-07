<script lang="ts">
  import { Banner, Button } from '../../lib';
  import { toBridgeError, type BridgeError } from '../../lib/api';
  import type { LibrarySettings, SettingsDriver } from '../../lib/api/settings';
  import ErrorNote from './ErrorNote.svelte';
  import Row from './Row.svelte';
  import Section from './Section.svelte';
  import { databaseText, delayText, outDirText, outputText } from './format';

  interface Props { driver: SettingsDriver; lib: LibrarySettings | null; loadError: BridgeError | null; onchanged: () => void }
  let { driver, lib, loadError, onchanged }: Props = $props();

  let busy = $state('');
  let error = $state<BridgeError | null>(null);

  async function run(name: string, f: () => Promise<unknown>, reload = false) {
    error = null;
    busy = name;
    try {
      await f();
      if (reload) onchanged();
    } catch (e) {
      error = toBridgeError(e);
    } finally {
      busy = '';
    }
  }
</script>

<Section
  id="library"
  title="Library settings"
  intro="These live in fss's own settings file, which the command line uses too. The app shows them but never changes them, so your file stays exactly as you wrote it."
>
  {#if loadError}<ErrorNote error={loadError} title="Could not read the settings" />{/if}
  {#if error}<ErrorNote {error} />{/if}

  {#if lib}
    {#if lib.unreadable}
      <Banner kind="warning" title="The settings file could not be read">
        The values below are hidden rather than guessed. Open the file to check it.
      </Banner>
    {:else if !lib.exists}
      <Banner kind="info" title="There is no settings file yet">
        fss is using its built-in defaults, shown below. You can create a file to change them.
      </Banner>
    {/if}

    <Row label="Delay between requests">{delayText(lib.delay)}</Row>
    <Row label="Output files">{outputText(lib.output)}</Row>
    <Row label="Database">{databaseText(lib.database)}</Row>
    <Row label="Output folder">{outDirText(lib.outDir)}</Row>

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
    <p class="hint">
      To change these values, edit the file and save it. fss reads it again the next time it runs.
      Changing them from this screen is not possible yet.
    </p>
  {:else if !loadError}
    <p class="hint">Reading the settings file…</p>
  {/if}
</Section>

<style>
  code { font-family: var(--font-mono); font-size: var(--text-sm); }
  .hint { font-size: var(--text-sm); color: var(--text-2); text-wrap: pretty; }
</style>

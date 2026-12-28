<script lang="ts">
  import { onMount } from 'svelte';
  import { Spinner } from '../lib';
  import { toBridgeError, type BridgeError, type Settings as GuiSettings, type Status } from '../lib/api';
  import { realDriver, type LibrarySettings, type SettingsDriver } from '../lib/api/settings';
  import { scrape } from '../lib/scrape.svelte';
  import { removal } from '../lib/removal.svelte';
  import { setup } from '../lib/setup.svelte';
  import AboutSection from './settings/AboutSection.svelte';
  import AppearanceSection from './settings/AppearanceSection.svelte';
  import DangerZone from './settings/DangerZone.svelte';
  import ErrorNote from './settings/ErrorNote.svelte';
  import FssSection from './settings/FssSection.svelte';
  import LibrarySection from './settings/LibrarySection.svelte';
  import UpdatesSection from './settings/UpdatesSection.svelte';
  import { isDemo, loadDemo } from '../demo/registry';
  type SettingsDemoModule = typeof import('./settings/settings.demo');

  // Dev-only: ?demo=settings&sstate=available,package,noconfig fakes every state. Dead code in production.
  const params = new URLSearchParams(location.search);
  const showDemo = isDemo('settings');
  const flags = new Set((params.get('sstate') ?? '').split(',').filter(Boolean));
  const demoModule = showDemo ? (loadDemo() as Promise<SettingsDemoModule | null>) : undefined;

  let driver = $state<SettingsDriver>(realDriver);
  let auto = $state<string[]>([]);
  let ready = $state(false);
  let status = $state<Status | null>(null);
  let settings = $state<GuiSettings | null>(null);
  let appVersion = $state('');
  let lib = $state<LibrarySettings | null>(null);
  let libError = $state<BridgeError | null>(null);
  let loadError = $state<BridgeError | null>(null);

  // A remove or undo writes the library too: fss is not swapped or updated under it.
  const scraping = $derived(scrape.active || removal.busy);

  // An fss chosen or updated here may add or drop `forget`.
  $effect(() => {
    if (status) removal.setCapabilities(status.capabilities);
  });

  async function loadLibrary() {
    libError = null;
    try {
      lib = await driver.librarySettings();
    } catch (e) {
      libError = toBridgeError(e);
    }
  }

  onMount(async () => {
    if (demoModule) {
      if (params.has('static')) document.head.append(Object.assign(document.createElement('style'), { textContent: '*{transition:none!important;animation:none!important}' }));
      const m = await demoModule;
      if (m) ({ driver, auto } = m.demoConfig(flags));
    }
    try {
      [status, settings, appVersion] = await Promise.all([driver.startup(), driver.getSettings(), driver.appVersion()]);
    } catch (e) {
      loadError = toBridgeError(e);
    }
    ready = true;
    void loadLibrary();
    const target = params.get('sscroll');
    if (showDemo && target) {
      await new Promise((r) => setTimeout(r, 50));
      document.getElementById(target)?.scrollIntoView({ block: 'start' });
    }
  });
</script>

<div class="page">
  <h1>Settings</h1>

  {#if loadError}
    <ErrorNote error={loadError} title="Could not load the settings" />
  {:else if !ready || !status || !settings}
    <div class="wait"><Spinner size={24} label="Loading settings" /></div>
  {:else}
    <FssSection {driver} {status} {scraping} onstatus={(s) => (status = s)} />
          <UpdatesSection
        {driver}
        {settings}
        {status}
        {appVersion}
        {scraping}
        {auto}
        onsettings={(s) => (settings = s)}
        onstatus={(s) => (status = s)}
      />
    <AppearanceSection />
    <LibrarySection {driver} {lib} loadError={libError} onchanged={loadLibrary} onlib={(l) => { lib = l; setup.state = l; }} />
    <DangerZone hasLibrary={lib?.step === 'ready' && lib.databaseExists} />
    <AboutSection {driver} {appVersion} fssVersion={status.fss?.version ?? ''} />
  {/if}
</div>

<style>
  .page { display: flex; flex-direction: column; gap: var(--space-6); max-width: 52rem; padding-bottom: var(--space-7); }
  h1 { font-size: var(--text-xl); }
  .wait { display: grid; place-items: center; min-height: 40vh; }
</style>

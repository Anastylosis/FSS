<script lang="ts">
  import { onMount } from 'svelte';
  import { Banner, Shell, Spinner, ToastHost, registerShortcuts, toasts, type NavItem } from './lib';
  import { chooseFile, errorText, installedFss, keepBundledFss, openExternal, setFssPath, startup, toBridgeError, type InstalledFss, type Status } from './lib/api';
  import { checkForUpdatesOnStartup, dismissUpdates, realDriver, type UpdateBanner as UpdateBannerData } from './lib/api/settings';
  import { demoName, loadDemo, type DemoEntry } from './demo/registry';
  import UpdateBanner from './UpdateBanner.svelte';
  import InstalledFssBanner from './InstalledFssBanner.svelte';
  import FssSetup from './FssSetup.svelte';
  import FirstRun from './FirstRun.svelte';
  import ExportFolderPrompt from './ExportFolderPrompt.svelte';
  import { LIBRARY_HELD, LIBRARY_HELD_FIX, LIBRARY_HELD_TITLE, UPDATES_HELD } from './lib/exportFolderModel';
  import { setup } from './lib/setup.svelte';
  import { scrape } from './lib/scrape.svelte';
  import { removal } from './lib/removal.svelte';
  import RemovalDialog from './removal/RemovalDialog.svelte';
  import QuitDialog from './QuitDialog.svelte';
  import { quitGuard } from './lib/quit.svelte';
  import { router, navIdOf } from './lib/router.svelte';
  import ScrapeHost from './scrape/ScrapeHost.svelte';
  import ScrapeIndicator from './scrape/ScrapeIndicator.svelte';
  import Library from './screens/Library.svelte';
  import AddStudio from './screens/AddStudio.svelte';
  import Scenes from './screens/Scenes.svelte';
  import Settings from './screens/Settings.svelte';

  const nav: NavItem[] = [
    { id: 'library', label: 'Library', icon: 'library' },
    { id: 'add', label: 'Add studio', icon: 'plus' },
    { id: 'settings', label: 'Settings', icon: 'settings' }
  ];
  const route = $derived(router.route);

  // Dev-only switch: ?gallery. Dead-code-eliminated from production builds.
  const showGallery = import.meta.env.DEV && new URLSearchParams(location.search).has('gallery');
  const galleryModule = showGallery ? import('./lib/Gallery.svelte') : undefined;
  // Dev-only switch: ?demo=<name> (see demo/registry.ts). Same elimination.
  const showDemo = !!demoName;
  let demo = $state<DemoEntry | null>(null);

  let fssStatus = $state<Status | null>(null);
  let busy = $state(false);
  let notice = $state('');
  let updateBanner = $state<UpdateBannerData | null>(null);
  /** A second fss to offer; after the switch, unusedFss is the bundled copy left behind. */
  let installed = $state<InstalledFss | null>(null);
  let unusedFss = $state('');
  let switching = $state(false);

  $effect(() => scrape.setCapabilities(fssStatus?.capabilities));
  $effect(() => removal.setCapabilities(fssStatus?.capabilities));
  $effect(() => {
    scrape.heldBy = gate ? '' : setup.libraryHeld ? LIBRARY_HELD : setup.updatesHeld ? UPDATES_HELD : '';
  });

  const ready = $derived(fssStatus?.state === 'ready' || (!!demo && !demo.status));
  const gate = $derived(ready ? setup.gate : null);
  // Nothing to navigate to until fss works and first run is through; the sidebar keeps its width.
  const shownNav = $derived((ready && !gate) || showGallery ? nav : []);

  // A failed call is shown as the "did not start properly" screen, never a stuck spinner.
  function failed(e: unknown): Status {
    return {
      state: 'fss_failed', os: '', found: false, fssPath: '', source: '', configuredPath: '',
      fss: null, formatSupported: false, minFormatVersion: 0, maxFormatVersion: 0, minFssVersion: '',
      error: toBridgeError(e), needsNewerFss: false, capabilities: { configEdit: false, targetsFrom: false, progress: false, stdinCancel: false, forget: false }
    };
  }

  async function load() {
    busy = true;
    try {
      fssStatus = await startup();
    } catch (e) {
      fssStatus = failed(e);
    } finally {
      busy = false;
    }
  }

  async function choose() {
    notice = '';
    busy = true;
    try {
      const picked = await chooseFile('Choose the fss program');
      if (!picked) return;
      const next = await setFssPath(picked);
      if (next.state === 'ready' || next.state === 'fss_too_old' || next.state === 'fss_too_new') {
        fssStatus = next;
      } else {
        notice = 'That file did not work as fss. Please choose the program named fss (fss.exe on Windows).';
      }
    } catch (e) {
      notice = errorText(toBridgeError(e));
    } finally {
      busy = false;
    }
  }

  async function findAgain() {
    notice = '';
    busy = true;
    try {
      fssStatus = await setFssPath('');
    } catch (e) {
      notice = errorText(toBridgeError(e));
    } finally {
      busy = false;
    }
  }

  // Asked once per start, only when the bundled fss is in use and another one is installed.
  let checkedInstalled = false;
  $effect(() => {
    if (fssStatus?.state !== 'ready' || fssStatus.source !== 'bundled' || checkedInstalled) return;
    checkedInstalled = true;
    void installedFss().then((r) => (installed = r.path ? r : null), () => {});
  });

  async function useInstalled() {
    const i = installed;
    if (!i) return;
    switching = true;
    try {
      if (!demo) {
        const next = await setFssPath(i.path);
        if (next.state !== 'ready') {
          toasts.push('The installed fss did not work, so nothing was changed.', { kind: 'error' });
          return;
        }
        fssStatus = next;
      }
      installed = null;
      unusedFss = i.bundledPath;
    } catch (e) {
      toasts.push(errorText(toBridgeError(e)), { kind: 'error' });
    } finally {
      switching = false;
    }
  }

  async function keepBundled() {
    installed = null;
    if (demo) return;
    try {
      await keepBundledFss();
    } catch {
      // Not saved: the question comes back next start, which is harmless.
    }
  }

  // Step 1 of first run: an fss that is too old can update itself from here.
  let updating = $state(false);
  async function updateFss() {
    notice = '';
    updating = true;
    try {
      const r = await realDriver.updateFss();
      if (r.outcome === 'replaced' || r.status.state === 'ready') fssStatus = r.status;
      else if (r.outcome === 'package') notice = `This copy of fss is managed by another program. Update it there, for example with: ${r.command}`;
      else notice = 'fss is already the newest release, and it is still too old for this app. Please choose a newer fss.';
    } catch (e) {
      notice = errorText(toBridgeError(e));
    } finally {
      updating = false;
    }
  }

  async function retry() {
    notice = '';
    fssStatus = null;
    await load();
  }

  // First run is decided from fss's config each start (G16).
  let setupLoaded = false;
  $effect(() => {
    if (!ready || setupLoaded) return;
    setupLoaded = true;
    void setup.load();
  });

  // D9: once, after the window is up; never blocks and never complains.
  let checkedUpdates = false;
  $effect(() => {
    if (fssStatus?.state !== 'ready' || checkedUpdates) return;
    checkedUpdates = true;
    void checkForUpdatesOnStartup().then((b) => (updateBanner = b));
  });

  async function dismissBanner() {
    const b = updateBanner;
    updateBanner = null;
    if (!b || demo) return;
    try {
      await dismissUpdates(b.app?.latest ?? '', b.fss?.latest ?? '');
    } catch {
      // Not saved: the banner comes back next start, which is harmless.
    }
  }

  function goToUpdates() {
    router.go({ name: 'settings' });
    scrollWhenShown('updates');
  }

  function scrollWhenShown(id: string, until = Date.now() + 3000) {
    const el = document.getElementById(id);
    if (el) el.scrollIntoView({ block: 'start', behavior: 'smooth' });
    else if (Date.now() < until) requestAnimationFrame(() => scrollWhenShown(id, until));
  }

  onMount(() => {
    const off = registerShortcuts();
    if (!showDemo && !showGallery) quitGuard.listen();
    if (showGallery) return off;
    if (showDemo) {
      void loadDemo().then((d) => {
        demo = d;
        // A hash in the URL (a Scenes page, say) wins over the demo's start screen.
        if (d?.route && !location.hash) router.go(d.route);
        updateBanner = d?.updateBanner ?? null;
        installed = d?.installed ?? null;
        fssStatus = d?.status ?? null;
      });
    } else void load();
    return off;
  });
</script>

<Shell nav={shownNav} current={navIdOf(route)} onnavigate={(id) => router.go({ name: id as 'library' | 'add' | 'settings' })}>
  {#if galleryModule}
    {#await galleryModule then m}
      <m.default />
    {/await}
  {:else if !fssStatus && !demo}
    <div class="center"><Spinner size={28} label="Checking for fss" /></div>
  {:else if ready}
    {#if updateBanner && !gate}
      <div class="update">
        <UpdateBanner banner={updateBanner} onnotes={(u) => void openExternal(u)} onupdates={goToUpdates} ondismiss={dismissBanner} />
      </div>
    {/if}
    {#if (installed || unusedFss) && !gate}
      <div class="update">
        <InstalledFssBanner {installed} unused={unusedFss} busy={switching} locked={scrape.active || removal.busy} onuse={useInstalled} onkeep={keepBundled} ondone={() => (unusedFss = '')} />
      </div>
    {/if}
    {#if !setup.state && !setup.error}
      <div class="center"><Spinner size={28} label="Opening your library" /></div>
    {:else if gate}
      {#key gate}<FirstRun />{/key}
    {:else}
      {#if setup.libraryHeld}
        <div class="update">
          <Banner kind="warning" title={LIBRARY_HELD_TITLE}>
            {LIBRARY_HELD} {LIBRARY_HELD_FIX} <code>{setup.state?.path}</code>
          </Banner>
        </div>
      {/if}
      {#if setup.folderPrompt}<div class="update"><ExportFolderPrompt /></div>{/if}
      {#if route.name === 'library'}<Library />{/if}
      {#if route.name === 'add'}<AddStudio />{/if}
      {#if route.name === 'scenes'}<Scenes studio={route.studio} />{/if}
      {#if route.name === 'settings'}{#key fssStatus?.fssPath}<Settings />{/key}{/if}
    {/if}
  {:else if fssStatus}
    <FssSetup status={fssStatus} {busy} {notice} {updating} onchoose={choose} onretry={retry} onauto={findAgain} onupdate={updateFss} />
  {/if}
  {#snippet status()}
    {#if galleryModule}
      <span>Design gallery</span>
    {:else if !fssStatus && !demo}
      <Spinner size={14} /><span>Checking fss…</span>
    {:else if ready}
      <ScrapeIndicator />
      <span class="ver">{showDemo ? 'Demo' : `fss ${fssStatus?.fss?.version}`}</span>
    {:else}
      <span>fss is not ready</span>
    {/if}
  {/snippet}
</Shell>
<ScrapeHost />
<RemovalDialog />
<QuitDialog />
{#if demo?.Overlay}<demo.Overlay />{/if}
<ToastHost />

<style>
  .center { min-height: 60vh; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--space-2); text-align: center; }
  .ver { margin-left: auto; }
  .update { max-width: 72rem; margin: 0 auto var(--space-4); }
</style>

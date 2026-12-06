<script lang="ts">
  import { onMount } from 'svelte';
  import { Shell, Spinner, ToastHost, registerShortcuts, type NavItem } from './lib';
  import { chooseFile, setFssPath, startup, toBridgeError, type Status } from './lib/api';
  import FssSetup from './FssSetup.svelte';

  const nav: NavItem[] = [
    { id: 'library', label: 'Library', icon: 'library' },
    { id: 'add', label: 'Add studio', icon: 'plus' },
    { id: 'settings', label: 'Settings', icon: 'settings' }
  ];
  let current = $state('library');

  // Dev-only switch: ?gallery. Dead-code-eliminated from production builds.
  const showGallery = import.meta.env.DEV && new URLSearchParams(location.search).has('gallery');
  const galleryModule = showGallery ? import('./lib/Gallery.svelte') : undefined;

  let fssStatus = $state<Status | null>(null);
  let busy = $state(false);
  let notice = $state('');

  const ready = $derived(fssStatus?.state === 'ready');
  // Nothing to navigate to until fss works; the sidebar keeps its width either way.
  const shownNav = $derived(ready || showGallery ? nav : []);

  // A failed call is shown as the "did not start properly" screen, never a stuck spinner.
  function failed(e: unknown): Status {
    return {
      state: 'fss_failed', found: false, fssPath: '', source: '', configuredPath: '',
      fss: null, formatSupported: false, minFormatVersion: 0, maxFormatVersion: 0,
      error: toBridgeError(e)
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
      notice = toBridgeError(e).message;
    } finally {
      busy = false;
    }
  }

  async function retry() {
    notice = '';
    fssStatus = null;
    await load();
  }

  onMount(() => {
    const off = registerShortcuts();
    if (!showGallery) void load();
    return off;
  });
</script>

<Shell nav={shownNav} {current} onnavigate={(id) => (current = id)}>
  {#if galleryModule}
    {#await galleryModule then m}
      <m.default />
    {/await}
  {:else if !fssStatus}
    <div class="center"><Spinner size={28} label="Checking for fss" /></div>
  {:else if ready}
    <div class="center wip">
      <h1>FSS</h1>
      <p>This app is under construction.</p>
    </div>
  {:else}
    <FssSetup status={fssStatus} {busy} {notice} onchoose={choose} onretry={retry} />
  {/if}
  {#snippet status()}
    {#if galleryModule}
      <span>Design gallery</span>
    {:else if !fssStatus}
      <Spinner size={14} /><span>Checking fss…</span>
    {:else if ready}
      <span>fss {fssStatus.fss?.version}</span>
    {:else}
      <span>fss is not ready</span>
    {/if}
  {/snippet}
</Shell>
<ToastHost />

<style>
  .center { min-height: 60vh; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--space-2); text-align: center; }
  h1 { font-size: var(--text-xl); }
  p { color: var(--text-2); }
</style>

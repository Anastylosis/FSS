<script lang="ts">
  import { onMount } from 'svelte';
  import { Shell, ToastHost, registerShortcuts, type NavItem } from './lib';

  const nav: NavItem[] = [
    { id: 'library', label: 'Library', icon: 'library' },
    { id: 'add', label: 'Add studio', icon: 'plus' },
    { id: 'settings', label: 'Settings', icon: 'settings' }
  ];
  let current = $state('library');

  // Dev-only switch: ?gallery. Dead-code-eliminated from production builds.
  const showGallery = import.meta.env.DEV && new URLSearchParams(location.search).has('gallery');
  const galleryModule = showGallery ? import('./lib/Gallery.svelte') : undefined;

  onMount(() => registerShortcuts());
</script>

<Shell {nav} {current} onnavigate={(id) => (current = id)}>
  {#if galleryModule}
    {#await galleryModule then m}
      <m.default />
    {/await}
  {:else}
    <div class="wip">
      <h1>FSS</h1>
      <p>This app is under construction.</p>
    </div>
  {/if}
</Shell>
<ToastHost />

<style>
  .wip { min-height: 60vh; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--space-2); text-align: center; }
  h1 { font-size: var(--text-xl); }
  p { color: var(--text-2); }
</style>

<script lang="ts">
  import { Banner, Button } from './lib';
  import type { InstalledFss } from './lib/api';

  interface Props {
    installed: InstalledFss | null;
    /** The app's own copy, once the installed one is in use. */
    unused: string;
    busy: boolean;
    /** fss is working, so it cannot be changed now. */
    locked: boolean;
    onuse: () => void;
    onkeep: () => void;
    ondone: () => void;
  }
  let { installed, unused, busy, locked, onuse, onkeep, ondone }: Props = $props();

  const plain = (v: string) => v.replace(/^v/, '');
</script>

{#if installed}
  <Banner kind="info" title="You have two copies of fss">
    The app uses the one it came with ({plain(installed.bundledVersion)}). fss {plain(installed.version)} is also
    installed on this computer, at <code>{installed.path}</code>. Using that one means only one copy to keep up to date.
    You can change this later in Settings.
    <span class="acts">
      <Button size="sm" loading={busy} disabled={locked} onclick={onuse}>Use the installed fss</Button>
      <Button size="sm" variant="quiet" disabled={busy} onclick={onkeep}>Keep the app's copy</Button>
    </span>
  </Banner>
{:else if unused}
  <Banner kind="info" title="The app now uses the installed fss" ondismiss={ondone}>
    The copy that came with the app is no longer used. You can delete it: <code>{unused}</code>
  </Banner>
{/if}

<style>
  .acts { display: flex; flex-wrap: wrap; gap: var(--space-2); margin-top: var(--space-2); }
  code { font-family: var(--font-mono, ui-monospace, monospace); overflow-wrap: anywhere; }
</style>

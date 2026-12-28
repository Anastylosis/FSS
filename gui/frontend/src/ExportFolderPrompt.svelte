<script lang="ts">
  import { Banner, Button, Details } from './lib';
  import { errorDetail, errorText, toBridgeError, type BridgeError } from './lib/api';
  import { FOLDER_BODY, FOLDER_TITLE, heldWhat } from './lib/exportFolderModel';
  import { setup } from './lib/setup.svelte';

  interface Props {
    /** "banner" sits above a screen; "page" is the first-run step, which has its own heading. */
    layout?: 'banner' | 'page';
    /** Called once a folder is saved. */
    onsaved?: () => void;
  }
  let { layout = 'banner', onsaved }: Props = $props();

  const s = $derived(setup.state);
  const suggested = $derived(s?.exportFolder.suggested ?? '');
  let busy = $state('');
  let error = $state<BridgeError | null>(null);

  async function run(name: string, f: () => Promise<boolean>) {
    error = null;
    busy = name;
    try {
      if (await f()) onsaved?.();
    } catch (e) {
      error = toBridgeError(e);
    } finally {
      busy = '';
    }
  }

  const choose = () => run('choose', () => setup.chooseExportFolder());
  const useSuggested = () => run('suggested', async () => (await setup.saveExportFolder(suggested), true));
</script>

{#snippet text()}
  {FOLDER_BODY}
  {#if s}{heldWhat(s)}{/if}
{/snippet}

{#snippet suggestion()}
  {#if suggested}<p class="sug">Suggested folder: <code>{suggested}</code></p>{/if}
{/snippet}

{#snippet buttons()}
  <span class="acts">
    <Button size={layout === 'page' ? 'lg' : 'sm'} variant={layout === 'page' ? 'primary' : 'secondary'} loading={busy === 'choose'} disabled={!!busy} onclick={choose}>Choose folder…</Button>
    {#if suggested}
      <Button size={layout === 'page' ? 'lg' : 'sm'} variant="quiet" loading={busy === 'suggested'} disabled={!!busy} onclick={useSuggested}>Use the suggested folder</Button>
    {/if}
  </span>
{/snippet}

{#snippet failure()}
  {#if error}
    <div class="err">
      <Banner kind="error">{errorText(error)}</Banner>
      <Details summary="Details" text={errorDetail(error)} />
    </div>
  {/if}
{/snippet}

{#if layout === 'banner'}
  <Banner kind="warning" title={FOLDER_TITLE}>
    {@render text()}
    {@render suggestion()}
    {@render buttons()}
    {@render failure()}
  </Banner>
{:else}
  <p>{@render text()}</p>
  {@render suggestion()}
  {@render buttons()}
  {@render failure()}
{/if}

<style>
  .acts { display: flex; flex-wrap: wrap; justify-content: inherit; gap: var(--space-2); margin-top: var(--space-2); }
  .sug { margin-top: var(--space-2); overflow-wrap: anywhere; }
  code { font-family: var(--font-mono); font-size: var(--text-xs); }
  .err { display: flex; flex-direction: column; gap: var(--space-2); margin-top: var(--space-2); text-align: start; }
</style>

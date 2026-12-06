<script lang="ts">
  import { ConfirmDialog } from '../lib';
  import { scrape } from '../lib/scrape.svelte';
  import { durationWords } from '../lib/scrapeModel';

  const d = $derived(scrape.pendingDecision);
  const zero = $derived(d?.reason === 'zero_scenes');
</script>

{#if d}
  <!-- keyed per studio, so focus starts on "Keep my data" again for each one -->
  {#key d.url}
    <ConfirmDialog
      open
      title={zero ? 'The update found nothing' : 'The update found far fewer scenes'}
      cancelLabel="Keep my data"
      confirmLabel="Replace anyway"
      danger
      oncancel={() => scrape.keepDecision()}
      onconfirm={() => void scrape.replaceDecision()}
    >
      {#if scrape.batchTotal > 1}
        <p class="count">Studio {scrape.decisionIndex} of {scrape.batchTotal}: <strong>{d.name}</strong></p>
      {:else}
        <p class="count"><strong>{d.name}</strong></p>
      {/if}
      {#if zero}
        <p>This update found no scenes but you had {d.stored}. Nothing was overwritten. The site may be down or may have changed.</p>
        <p>Replacing anyway would leave this studio with no saved scenes.</p>
      {:else}
        <p>This update found {d.seen} scenes but you had {d.stored}. Nothing was overwritten. The site may have changed.</p>
        <p>Replacing anyway removes the scenes the update did not find.</p>
      {/if}
      <p>The first check took {durationWords(d.elapsedSeconds)}. Replacing repeats the whole check from the start, so expect about the same wait again.</p>
    </ConfirmDialog>
  {/key}
{/if}

<style>
  p { margin: 0; text-wrap: pretty; }
  .count { color: var(--text); }
</style>

<script lang="ts">
  import { Button, Dialog } from './lib';
  import { quitGuard } from './lib/quit.svelte';
  import { quitParagraphs } from './lib/quitModel';

  const a = $derived(quitGuard.activity);
</script>

<Dialog open={quitGuard.open} title="Quit while work is running?" size="sm" onclose={() => quitGuard.keepWorking()}>
  {#if a}
    {#each quitParagraphs(a) as p (p)}<p>{p}</p>{/each}
  {/if}
  {#snippet footer()}
    <Button data-autofocus onclick={() => quitGuard.keepWorking()}>Keep working</Button>
    {#if a?.scraping}<Button onclick={() => void quitGuard.stopUpdate()}>Stop the update first</Button>{/if}
    <Button variant="danger" onclick={() => void quitGuard.quit()}>Quit anyway</Button>
  {/snippet}
</Dialog>

<style>
  p { margin: 0; text-wrap: pretty; }
</style>

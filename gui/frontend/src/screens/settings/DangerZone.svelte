<script lang="ts">
  import { Button, Icon } from '../../lib';
  import { removal } from '../../lib/removal.svelte';
  import { lastRemovalText, TRASH_DAYS } from '../../lib/removalModel';
  import Row from './Row.svelte';
  import Section from './Section.svelte';

  interface Props { hasLibrary: boolean }
  let { hasLibrary }: Props = $props();

  const last = $derived(removal.last);
  const clearLock = $derived(removal.lockReasonInSettings || (hasLibrary ? '' : 'There is no library to clear yet.'));

  $effect(() => {
    if (removal.supported) void removal.refreshLast();
  });

  function when(iso: string): string {
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? 'earlier' : `on ${d.toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' })} at ${d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })}`;
  }
</script>

<Section id="danger-zone" title="Danger zone" intro="Clearing your library, and undoing the last removal.">
  <Row label="Clear library">
    <p>Removes every studio and all their scenes from your library. A backup is kept for {TRASH_DAYS} days, so you can undo it.</p>
    {#snippet action()}
      <span title={clearLock}>
        <Button variant="danger" disabled={!!clearLock} onclick={() => removal.openAll()}>
          {#snippet icon()}<Icon name="trash" size={18} />{/snippet}
          Clear entire library…
        </Button>
      </span>
    {/snippet}
  </Row>
  {#if clearLock}<p class="hint">{clearLock}</p>{/if}

  {#if removal.supported && (hasLibrary || last?.backup)}
    <Row label="Last removal">
      {#if last?.backup}
        <p>{lastRemovalText(last.backup, last.restorable, when(last.backup.createdAt), last.studios ?? [])}</p>
        {#if last.error}<p class="hint">fss could not check what Undo would bring back.</p>{/if}
      {:else if removal.lastError}
        <p class="hint">Could not check for removed studios.</p>
      {:else if last}
        <p>Nothing was removed in the last {TRASH_DAYS} days.</p>
      {:else}
        <p class="hint">Checking…</p>
      {/if}
      {#snippet action()}
        {#if last?.backup}
          {@const name = last.backup.name}
          <span title={removal.lockReasonInSettings || (last.restorable ? '' : 'Undo has nothing to bring back.')}>
            <Button disabled={!!removal.lockReasonInSettings || (last.restorable === 0 && !last.error)} onclick={() => void removal.undo(name)}>
              {#snippet icon()}<Icon name="undo" size={18} />{/snippet}
              Undo last removal
            </Button>
          </span>
        {/if}
      {/snippet}
    </Row>
  {/if}
</Section>

<style>
  .hint { font-size: var(--text-sm); color: var(--text-2); }
</style>

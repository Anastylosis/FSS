<script lang="ts">
  import { Banner, Button, Details } from '../../lib';
  import { openExternal, type BridgeError } from '../../lib/api';
  import { REPO_URL } from '../../lib/api/settings';

  let { error, what, onretry }: { error: BridgeError; what: string; onretry: () => void } = $props();

  const advice = $derived.by(() => {
    switch (error.kind) {
      case 'not_found': return 'The fss program could not be found. Check where it is set in Settings.';
      case 'process': return 'fss did not give a usable answer. Trying again often helps.';
      case 'timeout': return 'fss took too long to answer. Trying again often helps.';
      case 'busy': return 'fss is busy with another job. Try again in a moment.';
      case 'canceled': return 'The request was cancelled before it finished.';
      case 'command': return 'fss could not read your library. Trying again may help; if not, the details below say why.';
      default: return 'Something went wrong that the app did not expect. Try again. If it keeps happening, report it with the button below and include the details.';
    }
  });
  const raw = $derived([`${error.kind}${error.code ? ` / ${error.code}` : ''}`, error.message, error.detail].filter(Boolean).join('\n'));
</script>

<Banner kind="error" title={`${what} could not be loaded`}>
  {advice}
  <div class="more"><Details summary="Details" text={raw} /></div>
  {#snippet action()}
    <Button size="sm" onclick={onretry}>Try again</Button>
    <Button size="sm" variant="quiet" onclick={() => void openExternal(`${REPO_URL}/issues`)}>Report a problem</Button>
  {/snippet}
</Banner>

<style>
  .more { margin-top: var(--space-2); color: var(--text); }
</style>

<script lang="ts">
  import { Banner, Button, Details } from '../../lib';
  import type { BridgeError } from '../../lib/api';

  let { error, what, onretry }: { error: BridgeError; what: string; onretry: () => void } = $props();

  const advice = $derived.by(() => {
    switch (error.kind) {
      case 'not_found': return 'FSS could not be found. Check where it is set in Settings.';
      case 'process': return 'FSS did not give a usable answer. Trying again often helps.';
      case 'timeout': return 'FSS took too long to answer. Trying again often helps.';
      case 'busy': return 'FSS is busy with another job. Try again in a moment.';
      case 'canceled': return 'The request was cancelled before it finished.';
      case 'command': return 'FSS could not read your library. Trying again may help; if not, the details below say why.';
      default: return 'Something unexpected went wrong inside the app.';
    }
  });
  const raw = $derived([`${error.kind}${error.code ? ` / ${error.code}` : ''}`, error.message, error.detail].filter(Boolean).join('\n'));
</script>

<Banner kind="error" title={`${what} could not be loaded`}>
  {advice}
  <div class="more"><Details summary="Details" text={raw} /></div>
  {#snippet action()}<Button size="sm" onclick={onretry}>Try again</Button>{/snippet}
</Banner>

<style>
  .more { margin-top: var(--space-2); color: var(--text); }
</style>

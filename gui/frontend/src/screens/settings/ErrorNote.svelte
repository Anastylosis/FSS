<script lang="ts">
  import { Banner, Details } from '../../lib';
  import type { BridgeError } from '../../lib/api';
  let { error, title }: { error: BridgeError; title?: string } = $props();
</script>

<Banner kind="error" {title}>
  {error.message}
  {#if error.detail}
    <div class="det"><Details summary="Details" text={error.detail} /></div>
  {/if}
</Banner>

<style>
  .det { margin-top: var(--space-2); color: var(--text); }
</style>

<script lang="ts">
  import { Banner, Details } from '../../lib';
  import { errorDetail, errorText, type BridgeError } from '../../lib/api';
  let { error, title }: { error: BridgeError; title?: string } = $props();
</script>

<Banner kind="error" {title}>
  {errorText(error)}
  <div class="det"><Details summary="Details" text={errorDetail(error)} /></div>
</Banner>

<style>
  .det { margin-top: var(--space-2); color: var(--text); }
</style>

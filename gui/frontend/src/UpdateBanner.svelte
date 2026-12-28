<script lang="ts">
  import { Banner, Button } from './lib';
  import type { UpdateBanner } from './lib/api/settings';

  interface Props {
    banner: UpdateBanner;
    onnotes: (url: string) => void;
    onupdates: () => void;
    ondismiss: () => void;
  }
  let { banner, onnotes, onupdates, ondismiss }: Props = $props();

  const plain = (v: string) => v.replace(/^v/, '');
  const both = $derived(!!banner.app && !!banner.fss);
</script>

<Banner kind="info" title="An update is available" {ondismiss}>
  {#if banner.app}Version {plain(banner.app.latest)} of this app is out.{/if}
  {#if banner.fss}{banner.app ? ' ' : ''}fss {plain(banner.fss.latest)} is out{banner.fss.current ? `, and you have ${plain(banner.fss.current)}` : ''}.{/if}
  Nothing is installed until you choose to.
  <span class="acts">
    <Button size="sm" onclick={onupdates}>Go to updates</Button>
    {#if banner.app?.notesUrl}
      <Button size="sm" variant="quiet" onclick={() => onnotes(banner.app?.notesUrl ?? '')}>{both ? 'App release notes' : 'Release notes'}</Button>
    {/if}
    {#if banner.fss?.notesUrl}
      <Button size="sm" variant="quiet" onclick={() => onnotes(banner.fss?.notesUrl ?? '')}>{both ? 'fss release notes' : 'Release notes'}</Button>
    {/if}
  </span>
</Banner>

<style>
  .acts { display: flex; flex-wrap: wrap; gap: var(--space-2); margin-top: var(--space-2); }
</style>

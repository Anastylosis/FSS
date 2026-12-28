<script lang="ts">
  import { Button } from '../../lib';
  import { APP_RELEASES_URL, REPO_URL, type SettingsDriver } from '../../lib/api/settings';
  import Row from './Row.svelte';
  import Section from './Section.svelte';

  let { driver, appVersion, fssVersion }: { driver: SettingsDriver; appVersion: string; fssVersion: string } = $props();
</script>

<Section title="About">
  <Row label="This app"><span class="num">{appVersion}</span></Row>
  <Row label="fss"><span class="num">{fssVersion || 'Not available'}</span></Row>
  <p class="text">
    This app is a friendly front end for fss, a command-line program that collects studio catalogues and keeps
    them on your computer. Everything it shows comes from fss.
  </p>
  <div class="links">
    <Button variant="quiet" onclick={() => driver.openExternal(REPO_URL)}>Source code</Button>
    <Button variant="quiet" onclick={() => driver.openExternal(APP_RELEASES_URL)}>Releases</Button>
  </div>
</Section>

<style>
  .num { font-variant-numeric: tabular-nums; }
  .text { font-size: var(--text-sm); color: var(--text-2); max-width: 36rem; text-wrap: pretty; }
  .links { display: flex; gap: var(--space-2); flex-wrap: wrap; margin-inline-start: calc(var(--space-3) * -1); }
</style>

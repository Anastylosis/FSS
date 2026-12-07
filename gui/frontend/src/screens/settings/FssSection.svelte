<script lang="ts">
  import { Badge, Banner, Button, Details } from '../../lib';
  import { toBridgeError, type BridgeError, type Status } from '../../lib/api';
  import type { SettingsDriver } from '../../lib/api/settings';
  import ErrorNote from './ErrorNote.svelte';
  import Row from './Row.svelte';
  import Section from './Section.svelte';
  import { compatText, sourceLabel } from './format';

  interface Props { driver: SettingsDriver; status: Status; scraping: boolean; onstatus: (s: Status) => void }
  let { driver, status, scraping, onstatus }: Props = $props();

  let busy = $state(false);
  let error = $state<BridgeError | null>(null);
  let notice = $state('');

  const fss = $derived(status.fss);
  const details = $derived(
    fss
      ? [
          `Version: ${fss.version}`,
          `Build: ${fss.commit}`,
          `Built on: ${fss.date}`,
          fss.channel ? `Installed as: ${fss.channel}` : '',
          `System: ${fss.os} ${fss.arch}`,
          `Compatibility level: ${fss.formatVersion} (this app understands ${status.minFormatVersion} to ${status.maxFormatVersion})`
        ].filter(Boolean).join('\n')
      : ''
  );

  async function apply(path: string) {
    error = null;
    notice = '';
    busy = true;
    try {
      const next = await driver.setFssPath(path);
      const usable = next.state === 'ready' || next.state === 'fss_too_old' || next.state === 'fss_too_new';
      if (usable || path === '') onstatus(next);
      else notice = 'That file did not work as fss, so nothing was changed. Choose the program named fss (fss.exe on Windows).';
    } catch (e) {
      error = toBridgeError(e);
    } finally {
      busy = false;
    }
  }

  async function choose() {
    error = null;
    try {
      const picked = await driver.chooseFile('Choose the fss program');
      if (picked) await apply(picked);
    } catch (e) {
      error = toBridgeError(e);
    }
  }
</script>

<Section title="The fss program" intro="This app does its work by running a program called fss.">
  {#if error}<ErrorNote {error} title="Could not change the program" />{/if}
  {#if notice}<Banner kind="warning">{notice}</Banner>{/if}

  <Row label="Location">
    {#if status.found}
      <code>{status.fssPath}</code>
      <div class="sub"><Badge tone="neutral">{sourceLabel(status.source)}</Badge></div>
    {:else}
      fss was not found.
    {/if}
  </Row>
  <Row label="Version">
    {#if fss}
      <span class="num">{fss.version}</span>
      <Badge tone={status.formatSupported ? 'success' : 'warning'}>{compatText(status)}</Badge>
    {:else}
      Not available
    {/if}
    {#snippet action()}
      {#if details}<div class="det"><Details summary="Version details" text={details} /></div>{/if}
    {/snippet}
  </Row>
  <Row label="Change it">
    <span class="hint">Use another copy of fss, or let the app find one by itself.</span>
    {#snippet action()}
      <Button loading={busy} disabled={scraping} onclick={choose}>Choose a different fss…</Button>
      <Button variant="quiet" disabled={busy || scraping || !status.configuredPath} onclick={() => apply('')}>Use automatic detection</Button>
    {/snippet}
  </Row>
  {#if scraping}<p class="hint">Wait for the running scrape to finish before changing the program.</p>{/if}
</Section>

<style>
  code { font-family: var(--font-mono, ui-monospace, monospace); font-size: var(--text-sm); }
  .sub { margin-top: var(--space-1); }
  .hint { font-size: var(--text-sm); color: var(--text-2); }
  .det { width: min(28rem, 100%); }
  .num { font-variant-numeric: tabular-nums; margin-inline-end: var(--space-2); }
</style>

<script lang="ts">
  import { onMount } from 'svelte';
  import { Badge, Banner, Button, Details, Switch } from '../../lib';
  import { toBridgeError, type BridgeError, type Settings, type Status } from '../../lib/api';
  import { APP_RELEASES_URL, type FssUpdateResult, type SettingsDriver, type UpdateCheck } from '../../lib/api/settings';
  import ErrorNote from './ErrorNote.svelte';
  import Row from './Row.svelte';
  import Section from './Section.svelte';
  import { methodLabel } from './format';

  interface Props {
    driver: SettingsDriver;
    settings: Settings;
    status: Status;
    appVersion: string;
    scraping: boolean;
    auto?: string[];
    onsettings: (s: Settings) => void;
    onstatus: (s: Status) => void;
  }
  let { driver, settings, status, appVersion, scraping, auto = [], onsettings, onstatus }: Props = $props();

  let checking = $state(false);
  let check = $state<UpdateCheck | null>(null);
  let updating = $state(false);
  let result = $state<FssUpdateResult | null>(null);
  let error = $state<BridgeError | null>(null);
  let toggleError = $state<BridgeError | null>(null);
  let copied = $state(false);

  const fssNow = $derived(status.fss?.version ?? '');
  const fssNotes = $derived(check?.fss.notesUrl ?? '');

  async function toggle(on: boolean) {
    toggleError = null;
    try {
      onsettings(await driver.setCheckForUpdates(on));
    } catch (e) {
      toggleError = toBridgeError(e);
    }
  }

  async function checkNow() {
    error = null;
    result = null;
    checking = true;
    try {
      check = await driver.checkForUpdates();
    } catch (e) {
      error = toBridgeError(e);
    } finally {
      checking = false;
    }
  }

  async function updateFss() {
    error = null;
    result = null;
    copied = false;
    updating = true;
    try {
      result = await driver.updateFss();
      if (result.outcome === 'replaced') {
        onstatus(result.status);
        if (check) check = { ...check, fss: { ...check.fss, current: result.after, available: false } };
      }
    } catch (e) {
      error = toBridgeError(e);
    } finally {
      updating = false;
    }
  }

  async function copy(text: string) {
    copied = await driver.copyText(text);
    if (copied) setTimeout(() => (copied = false), 2500);
  }

  onMount(async () => {
    if (auto.includes('check')) await checkNow();
    if (auto.includes('update')) await updateFss();
  });
</script>

<Section id="updates" title="Updates" intro="The app only looks for updates. Nothing is installed unless you click.">
  <Switch checked={settings.checkForUpdates} onchange={(e) => toggle(e.currentTarget.checked)}>
    Check for updates when the app starts
  </Switch>
  {#if toggleError}<ErrorNote error={toggleError} title="Could not save the setting" />{/if}

  <Row label="fss">
    <span class="num">{check?.fss.current || fssNow || 'Unknown'}</span>
    {#if check && !check.fss.error}
      {#if check.fss.available}
        <Badge tone="accent">{check.fss.latest} is available</Badge>
      {:else}
        <Badge tone="success">Up to date</Badge>
      {/if}
    {/if}
    {#snippet action()}
      {#if check?.fss.error}
        <Banner kind="warning">
          {check.fss.error}
          {#if check.fss.detail}<div class="det"><Details summary="Details" text={check.fss.detail} /></div>{/if}
        </Banner>
      {/if}
      <div class="btns">
        <Button
          variant={check?.fss.available ? 'primary' : 'secondary'}
          loading={updating}
          disabled={scraping || checking}
          onclick={updateFss}
        >Update fss</Button>
        {#if fssNotes}<Button variant="quiet" onclick={() => driver.openExternal(fssNotes)}>Release notes</Button>{/if}
      </div>
      {#if scraping}<p class="hint">fss cannot be updated while a scrape is running.</p>{/if}
    {/snippet}
  </Row>

  {#if updating}
    <Banner kind="info">Updating fss. This can take a minute.</Banner>
  {/if}
  {#if error}<ErrorNote {error} title="fss was not updated" />{/if}
  {#if result?.outcome === 'replaced'}
    <Banner kind="info" title="fss was updated">
      fss is now {result.after}{result.before ? `, up from ${result.before}` : ''}.
    </Banner>
  {:else if result?.outcome === 'current'}
    <Banner kind="info" title="fss is already up to date">You have the newest version, {result.after || fssNow}.</Banner>
  {:else if result?.outcome === 'package'}
    <Banner kind="info" title="fss needs to be updated another way">
      This copy of fss belongs to {methodLabel(result.method)}, so the app leaves it alone. To update it, run the
      command below in a terminal. The app never runs it for you.
      <div class="cmd">
        <code>{result.command}</code>
        <Button size="sm" onclick={() => copy(result?.command ?? '')}>{copied ? 'Copied' : 'Copy'}</Button>
      </div>
    </Banner>
  {/if}
  {#if result?.output}
    <div class="out"><Details summary="What fss said" text={result.output} /></div>
  {/if}

  <Row label="This app">
    <span class="num">{check?.app.current || appVersion}</span>
    {#if check && !check.app.error && check.app.latest}
      {#if check.app.available}
        <Badge tone="accent">{check.app.latest} is available</Badge>
      {:else if appVersion !== 'dev'}
        <Badge tone="success">Up to date</Badge>
      {/if}
    {/if}
    {#snippet action()}
      {#if check?.app.error}
        <Banner kind="warning">
          {check.app.error}
          {#if check.app.detail}<div class="det"><Details summary="Details" text={check.app.detail} /></div>{/if}
        </Banner>
      {/if}
      <div class="btns">
        <Button variant={check?.app.available ? 'primary' : 'secondary'} onclick={() => driver.openExternal(APP_RELEASES_URL)}>Update the app</Button>
        {#if check?.app.available && check.app.notesUrl}
          <Button variant="quiet" onclick={() => driver.openExternal(check?.app.notesUrl ?? '')}>Release notes</Button>
        {/if}
      </div>
      <p class="hint">Opens the download page in your browser.</p>
    {/snippet}
  </Row>

  <div class="check">
    <Button variant="secondary" loading={checking} disabled={updating} onclick={checkNow}>Check now</Button>
    <span class="hint">Asks GitHub for the newest versions.</span>
  </div>
</Section>

<style>
  .num { font-variant-numeric: tabular-nums; margin-inline-end: var(--space-2); }
  .hint { font-size: var(--text-sm); color: var(--text-2); }
  .btns { display: flex; flex-wrap: wrap; gap: var(--space-2); }
  .det { margin-top: var(--space-2); color: var(--text); }
  .cmd { display: flex; align-items: center; gap: var(--space-3); flex-wrap: wrap; margin-top: var(--space-3); padding: var(--space-2) var(--space-3); background: var(--surface-1); color: var(--text); border: 1px solid var(--border); border-radius: var(--radius-md); }
  .cmd code { flex: 1 1 14rem; min-width: 0; overflow-wrap: anywhere; user-select: all; font-family: var(--font-mono); font-size: var(--text-sm); }
  .out { max-width: 100%; }
  .check { display: flex; align-items: center; gap: var(--space-3); flex-wrap: wrap; }
</style>

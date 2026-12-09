<script lang="ts">
  import { Badge, Button, Dialog, Icon, toasts } from '../../lib';
  import { openExternal, type Scene } from '../../lib/api';
  import { isWebUrl } from '../../lib/links';
  import { duration, exactTime, money, sceneDate } from '../library/format';

  let { scene, open, onclose }: { scene: Scene | null; open: boolean; onclose: () => void } = $props();

  const history = $derived(scene?.priceHistory ?? []);

  async function visit(e: MouseEvent, url: string) {
    e.preventDefault();
    try {
      await openExternal(url);
    } catch {
      toasts.push('The link could not be opened in your browser.', { kind: 'error' });
    }
  }

  function priceNote(p: { isFree: boolean; isOnSale: boolean; discountPercent?: number }): string {
    if (p.isFree) return 'Free';
    if (p.isOnSale) return p.discountPercent ? `On sale, ${p.discountPercent}% off` : 'On sale';
    return '';
  }
</script>

<Dialog {open} title={scene?.title || 'Untitled scene'} {onclose} size="lg">
  {#if scene}
    <dl class="facts">
      {#if scene.date}<div><dt>Released</dt><dd>{sceneDate(scene.date)}</dd></div>{/if}
      {#if scene.duration}<div><dt>Length</dt><dd class="num">{duration(scene.duration)}</dd></div>{/if}
      {#if scene.performers?.length}<div><dt>Performers</dt><dd>{scene.performers.join(', ')}</dd></div>{/if}
      {#if scene.director}<div><dt>Director</dt><dd>{scene.director}</dd></div>{/if}
      {#if scene.series}<div><dt>Series</dt><dd>{scene.series}{scene.seriesPart ? `, part ${scene.seriesPart}` : ''}</dd></div>{/if}
      {#if scene.firstSeenAt}<div><dt>First seen here</dt><dd>{exactTime(scene.firstSeenAt)}</dd></div>{/if}
    </dl>

    {#if scene.categories?.length}
      <div class="group">
        <h3>Categories</h3>
        <ul class="chips">{#each scene.categories as c (c)}<li><Badge tone="accent">{c}</Badge></li>{/each}</ul>
      </div>
    {/if}
    {#if scene.tags?.length}
      <div class="group">
        <h3>Tags</h3>
        <ul class="chips">{#each scene.tags as t (t)}<li><Badge>{t}</Badge></li>{/each}</ul>
      </div>
    {/if}
    {#if scene.description}
      <div class="group">
        <h3>Description</h3>
        <p class="desc">{scene.description}</p>
      </div>
    {/if}

    {#if history.length}
      <div class="group">
        <h3>Price history</h3>
        <div class="pricebox">
          <table>
            <caption class="sr-only">Prices over time</caption>
            <thead><tr><th scope="col">Date</th><th scope="col" class="end">Regular</th><th scope="col" class="end">Sale</th><th scope="col">Note</th></tr></thead>
            <tbody>
              {#each history as p (p.date)}
                <tr>
                  <td class="num">{sceneDate(p.date)}</td>
                  <td class="end num">{money(p.regular, p.currency)}</td>
                  <td class="end num">{p.discounted ? money(p.discounted, p.currency) : ''}</td>
                  <td>{priceNote(p)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    {/if}

    <div class="group">
      <h3>Web page</h3>
      {#if isWebUrl(scene.url)}
        <a class="link" href={scene.url} onclick={(e) => visit(e, scene.url)} title={scene.url}><Icon name="link" size={16} /><span>{scene.url}</span></a>
      {:else if scene.url}
        <p class="plain">{scene.url}</p>
      {:else}
        <p class="plain">This scene has no page address.</p>
      {/if}
    </div>
  {/if}
  {#snippet footer()}<Button onclick={onclose}>Close</Button>{/snippet}
</Dialog>

<style>
  .facts { display: grid; grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr)); gap: var(--space-3) var(--space-5); margin: 0 0 var(--space-4); }
  .facts div { min-width: 0; }
  dt { font-size: var(--text-xs); color: var(--text-3); }
  dd { margin: 0; overflow-wrap: anywhere; }
  .group { margin-top: var(--space-4); }
  h3 { font-size: var(--text-sm); color: var(--text-2); font-weight: 650; margin-bottom: var(--space-2); }
  .chips { display: flex; flex-wrap: wrap; gap: var(--space-2); list-style: none; margin: 0; padding: 0; }
  .desc { white-space: pre-wrap; overflow-wrap: anywhere; text-wrap: pretty; max-width: 65ch; }
  .plain { overflow-wrap: anywhere; color: var(--text-2); }
  .link { display: inline-flex; align-items: center; gap: var(--space-2); max-width: 100%; color: var(--accent-text); }
  .link span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .pricebox { overflow-x: auto; border: 1px solid var(--border); border-radius: var(--radius-md); }
  table { width: 100%; border-collapse: collapse; font-size: var(--text-sm); }
  th, td { padding: var(--space-2) var(--space-3); text-align: start; border-bottom: 1px solid var(--border); white-space: nowrap; }
  th { background: var(--surface-2); color: var(--text-2); font-weight: 600; }
  tbody tr:last-child td { border-bottom: 0; }
  .end { text-align: end; }
</style>

<script lang="ts" module>
  import type { IconName } from '../icons/Icon.svelte';
  export interface NavItem { id: string; label: string; icon: IconName }
</script>

<script lang="ts">
  import type { Snippet } from 'svelte';
  import Icon from '../icons/Icon.svelte';
  import ThemeSwitch from './ThemeSwitch.svelte';

  interface Props {
    nav: NavItem[];
    current: string;
    onnavigate: (id: string) => void;
    children: Snippet;
    /** Global progress / status strip, pinned to the bottom so it never shifts content. */
    status?: Snippet;
  }
  let { nav, current, onnavigate, children, status }: Props = $props();
</script>

<div class="shell">
  <a class="skip" href="#main">Skip to content</a>
  <aside>
    <div class="brand"><span class="logo" aria-hidden="true"></span><span class="name">FSS</span></div>
    <nav aria-label="Main">
      <ul>
        {#each nav as item (item.id)}
          <li>
            <button type="button" class="link" aria-current={item.id === current ? 'page' : undefined} title={item.label} onclick={() => onnavigate(item.id)}>
              <Icon name={item.icon} size={20} />
              <span class="label">{item.label}</span>
            </button>
          </li>
        {/each}
      </ul>
    </nav>
    <div class="foot"><ThemeSwitch /></div>
  </aside>
  <main id="main" tabindex="-1">{@render children()}</main>
  {#if status}<div class="status" role="status" aria-label="Activity">{@render status()}</div>{/if}
</div>

<style>
  .shell {
    display: grid;
    grid-template-columns: var(--sidebar-width) minmax(0, 1fr);
    grid-template-rows: minmax(0, 1fr) auto;
    height: 100vh;
    height: 100dvh;
  }
  .skip { position: absolute; left: -999px; top: var(--space-2); z-index: 100; padding: var(--space-2) var(--space-3); background: var(--surface-1); border-radius: var(--radius-md); }
  .skip:focus { left: var(--space-2); }

  aside { grid-row: 1 / 2; display: flex; flex-direction: column; padding: var(--space-5) var(--space-3) var(--space-4); background: var(--surface-1); border-right: 1px solid var(--border); min-height: 0; }
  .brand { display: flex; align-items: center; gap: var(--space-3); padding: 0 var(--space-3) var(--space-5); }
  .logo { width: 1.25rem; height: 1.25rem; border-radius: 4px 4px 4px 0; background: var(--accent); flex: none; }
  .name { font-size: var(--text-md); font-weight: 750; letter-spacing: 0.04em; }
  ul { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-1); }
  .link {
    position: relative; width: 100%;
    display: flex; align-items: center; gap: var(--space-3);
    min-height: var(--control-md); padding: 0 var(--space-3);
    border: 0; border-radius: var(--radius-md); background: transparent; color: var(--text-2);
    font-weight: 550; text-align: start; cursor: pointer;
    transition: background-color var(--dur-fast), color var(--dur-fast);
  }
  .link:hover { background: var(--surface-2); color: var(--text); }
  .link[aria-current='page'] { background: var(--accent-soft); color: var(--accent-text); }
  /* the "bookmark" tab marks where you are */
  .link[aria-current='page']::before { content: ''; position: absolute; left: calc(var(--space-3) * -1); top: 22%; bottom: 22%; width: 3px; border-radius: 0 3px 3px 0; background: var(--accent); }
  .label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .foot { margin-top: auto; padding: var(--space-3) var(--space-3) 0; display: flex; }

  main { grid-row: 1 / 2; grid-column: 2; overflow: auto; padding: var(--space-6) var(--space-6) var(--space-7); min-width: 0; }
  main:focus { outline: none; }
  .status { grid-column: 1 / -1; grid-row: 2; min-height: 2.25rem; display: flex; align-items: center; gap: var(--space-4); padding: 0 var(--space-5); background: var(--surface-1); border-top: 1px solid var(--border); font-size: var(--text-sm); color: var(--text-2); }

  @media (max-width: 900px) {
    .shell { grid-template-columns: var(--sidebar-rail) minmax(0, 1fr); }
    .label, .name { display: none; }
    aside { padding-inline: var(--space-2); align-items: stretch; }
    .brand { justify-content: center; padding-inline: 0; }
    .link { justify-content: center; padding: 0; }
    .link[aria-current='page']::before { left: calc(var(--space-2) * -1); }
    .foot { padding-inline: 0; justify-content: center; }
    .foot :global(.seg) { flex-direction: column; }
    main { padding: var(--space-5) var(--space-5) var(--space-6); }
  }
</style>

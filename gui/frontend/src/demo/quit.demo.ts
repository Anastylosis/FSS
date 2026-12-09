// ?demo=quit: the quit guard, as if the window was asked to close (marker: FSS_QUIT_DEMO_MARKER_5d21).
// run=scrape|removal|undo|import|fss|all  (default scrape). "Quit anyway" only shows a toast.
import { quitGuard } from '../lib/quit.svelte';
import { toasts } from '../lib/toasts.svelte';
import { useLibrarySource } from '../lib/api/library';
import { demoSource } from '../screens/library/demo';

export const DEMO_MARKER = 'FSS_QUIT_DEMO_MARKER_5d21';

export const route = { name: 'library' } as const;

export function setup() {
  useLibrarySource(demoSource);
  quitGuard.useConfirm(async () => {
    toasts.push('The window would close now.');
  });
  const run = new URLSearchParams(location.search).get('run') ?? 'scrape';
  const all = run === 'all';
  setTimeout(() => quitGuard.request({
    scraping: all || run === 'scrape',
    removing: all || run === 'removal',
    undoing: all || run === 'undo',
    importing: all || run === 'import',
    updatingFss: all || run === 'fss'
  }), 600);
}

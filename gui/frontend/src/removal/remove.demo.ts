// ?demo=remove: the Library with remove, undo and their outcomes (params: rm, see demo/removal.ts;
// rmopen=selected|all|undo opens a dialog; run=running starts a fake update to show the lockout).
// The Danger zone is in ?demo=settings&sscroll=danger-zone, with the same rm values.
import { useLibrarySource, type LibrarySource } from '../lib/api/library';
import { removal } from '../lib/removal.svelte';
import { removed } from '../demo/removal';
import { demoSource } from '../screens/library/demo';

export { default as Overlay } from '../demo/DemoBar.svelte';

export const route = { name: 'library' } as const;

const source: LibrarySource = {
  async listStudios(q) {
    const r = await demoSource.listStudios(q);
    const studios = (r.studios ?? []).filter((s) => !removed.has(s.url));
    const hidden = (r.studios ?? []).length - studios.length;
    return { ...r, studios, count: studios.length, total: r.total == null ? r.total : r.total - hidden };
  },
  scenes: demoSource.scenes
};

export function setup() {
  useLibrarySource(source);
  const open = new URLSearchParams(location.search).get('rmopen');
  if (!open) return;
  setTimeout(async () => {
    if (open === 'all') return removal.openAll();
    if (open === 'undo') return removal.undo('20261201T091500Z');
    const r = await source.listStudios({ DB: '', Filter: '', Sort: 'added', Asc: false, Limit: 3, Offset: 0 });
    removal.openSelected((r.studios ?? []).map((s) => ({ url: s.url, name: s.name })));
  }, 800);
}

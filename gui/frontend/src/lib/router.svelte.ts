// Hash router, no dependency. To add a screen: add a Route variant and a case in
// parse/format here, a file in src/screens/, and one line in App.svelte.
export type Route =
  | { name: 'library' }
  | { name: 'add' }
  | { name: 'scenes'; studio: string }
  | { name: 'settings' };

export function parseRoute(hash: string): Route {
  const parts = hash.replace(/^#\/?/, '').split('/').filter(Boolean);
  switch (parts[0]) {
    case 'add': return { name: 'add' };
    case 'settings': return { name: 'settings' };
    case 'scenes': {
      // The studio is its URL, so it can hold slashes once decoded.
      try {
        const studio = decodeURIComponent(parts[1] ?? '');
        if (studio) return { name: 'scenes', studio };
      } catch {
        // a malformed escape falls through to the default
      }
      return { name: 'library' };
    }
    default: return { name: 'library' };
  }
}

export function formatRoute(r: Route): string {
  return r.name === 'scenes' ? `#/scenes/${encodeURIComponent(r.studio)}` : `#/${r.name}`;
}

/** The sidebar item a route belongs to. */
export function navIdOf(r: Route): string {
  return r.name === 'scenes' ? 'library' : r.name;
}

class Router {
  route = $state<Route>(typeof location === 'undefined' ? { name: 'library' } : parseRoute(location.hash));

  constructor() {
    if (typeof window !== 'undefined') {
      window.addEventListener('hashchange', () => (this.route = parseRoute(location.hash)));
    }
  }

  go(r: Route) {
    const next = formatRoute(r);
    if (location.hash === next) this.route = r;
    else location.hash = next;
  }
}

export const router = new Router();

// ?demo=library: a 1,284-studio fake library (params: lib, slow, q, confirm, open, controls, bar, badlink).
import { useLibrarySource } from '../../lib/api/library';
import { demoSource } from './demo';

export { Controls, demoState, initial, DEMO_MARKER } from './demo';

export const route = { name: 'library' } as const;

export function setup() {
  useLibrarySource(demoSource);
}

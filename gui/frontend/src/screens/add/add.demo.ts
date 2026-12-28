// ?demo=add: a fake checker with an examples bar (params: u, slow).
import { useChecker } from './checker';
import { demoChecker } from './demo.svelte';

export { default as Inline } from './AddDemo.svelte';
export { ADD_DEMO_MARKER } from './demo.svelte';

export const route = { name: 'add' } as const;

export function setup() {
  useChecker(demoChecker);
}

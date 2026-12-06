// Dev-only fake backend for ?demo=scrape. Loaded through a DEV-gated dynamic import,
// so none of it reaches the production bundle (marker: FSS_DEMO_MARKER_9c41).
import type { ScrapeEvent, ScrapeFinished, ScrapeHandlers } from '../lib/api';
import type { ScrapeDriver } from '../lib/scrape.svelte';

export const DEMO_MARKER = 'FSS_DEMO_MARKER_9c41';

export type Scenario = 'running' | 'stopping' | 'stop-confirm' | 'summary' | 'collapse' | 'refusal' | 'stopped' | 'success';

type Step = { at: number; event?: Record<string, unknown>; finish?: Record<string, unknown> };

const zero = { transport: 0, parse: 0, absent: 0, unknown: 0 };
const cov = (stored: number, seen: number, fresh: number) => ({ stored, seen, dropped: stored - seen, fresh });

function target(url: string, status: string, o: Record<string, unknown> = {}, error: Record<string, unknown> | null = null) {
  return {
    type: 'target', formatVersion: 1, ok: !error && status !== 'refused',
    error,
    target: {
      url, siteId: new URL(url).hostname.split('.')[0], mode: 'incremental', status, scenesSaved: 0,
      stoppedEarly: false, failures: zero, written: [], elapsedSeconds: 12.4, complete: true, ...o
    }
  };
}

const summary = (s: Record<string, unknown>, error: Record<string, unknown> | null = null) => ({
  type: 'summary', formatVersion: 1, ok: !error, error, summary: { targets: 0, saved: 0, failed: 0, refused: 0, skipped: 0, interrupted: false, ...s }
});

const fin = (o: Record<string, unknown> = {}) => ({
  exitCode: 0, outcome: 'success', stopped: false, killed: false, stderr: '', stderrTruncated: false, ...o
});

export const DEMO_URLS = {
  a: 'https://northlight.example/studio/1',
  b: 'https://velvetroom.example/',
  c: 'https://harborfilms.example/tour',
  d: 'https://quietpines.example/',
  e: 'https://brokenlamp.example/',
  f: 'https://sunday.example/models'
};
const u = DEMO_URLS;

export function targetsFor(s: Scenario): string[] {
  switch (s) {
    case 'summary': return [u.a, u.b, u.c, u.d, 'https://not-a-studio.example/x', u.f];
    case 'collapse': return [u.a, u.b, u.c];
    case 'refusal': return [u.d];
    case 'success': return [u.a, u.f];
    default: return [u.a, u.b, u.c];
  }
}

export function modeFor(s: Scenario): 'incremental' | 'full' {
  return s === 'collapse' || s === 'refusal' ? 'full' : 'incremental';
}

function script(s: Scenario, targets: string[], forced: boolean): Step[] {
  const T = (i: number) => targets[i];
  const step = (n: number) => 250 * n;
  const full = (over: Record<string, unknown>) => ({ mode: 'full', ...over });
  switch (s) {
    case 'running':
    case 'stop-confirm':
    case 'stopping':
    case 'stopped':
      return [{ at: step(1), event: target(T(0), 'saved', { scenesSaved: 412, coverage: cov(410, 380, 392) }) }];
    case 'success':
      return [
        { at: step(1), event: target(T(0), 'saved', { scenesSaved: 412, coverage: cov(410, 400, 412) }) },
        { at: step(2), event: target(T(1), 'saved', { scenesSaved: 58, coverage: cov(55, 55, 58) }) },
        { at: step(3), event: summary({ targets: 2, saved: 2 }) },
        { at: step(3), finish: fin() }
      ];
    case 'summary':
      return [
        { at: step(1), event: target(T(0), 'saved', { scenesSaved: 412, coverage: cov(410, 400, 412) }) },
        { at: step(2), event: target(T(1), 'partial', { scenesSaved: 120, complete: false, coverage: cov(118, 100, 102), failures: { ...zero, transport: 3, absent: 2 } }) },
        { at: step(3), event: target(T(2), 'failed', { failures: { ...zero, parse: 1 } }, { code: 'parse', message: 'parse https://harborfilms.example/tour?page=3: unexpected element <div class="card-v2">' }) },
        { at: step(4), event: target(T(3), 'failed', {}, { code: 'error', message: 'panic: runtime error: index out of range [3] with length 3' }) },
        { at: step(5), event: target(T(4), 'failed', {}, { code: 'unsupported_url', message: 'no scraper registered for URL: https://not-a-studio.example/x' }) },
        { at: step(6), event: target(T(5), 'saved', { scenesSaved: 31, coverage: cov(30, 30, 31), failures: { ...zero, absent: 1 } }) },
        { at: step(7), event: summary({ targets: 6, saved: 3, failed: 3 }, { code: 'parse', message: 'parse error' }) },
        { at: step(7), finish: fin({ exitCode: 1, outcome: 'failure', stderr: 'error scraping https://harborfilms.example/tour: parse error\n[warn] sunday: 1 optional listing returned 404', error: { code: 'parse', message: 'parse error' } }) }
      ];
    case 'collapse':
      if (forced) {
        return [
          { at: step(2), event: target(T(0), 'saved', full({ scenesSaved: 9, coverage: cov(400, 9, 9), elapsedSeconds: 190 })) },
          { at: step(3), event: summary({ targets: 1, saved: 1 }) },
          { at: step(3), finish: fin() }
        ];
      }
      return [
        { at: step(1), event: target(T(0), 'saved', full({ scenesSaved: 412, coverage: cov(410, 405, 412), elapsedSeconds: 75 })) },
        { at: step(2), event: target(T(1), 'refused', full({ scenesSaved: 0, coverage: cov(400, 9, 9), elapsedSeconds: 241, refusalReason: 'coverage_collapse' }), { code: 'refused', message: 'save declined: coverage collapsed', reason: 'coverage_collapse' }) },
        { at: step(3), event: target(T(2), 'refused', full({ scenesSaved: 0, coverage: cov(1250, 40, 40), elapsedSeconds: 1325, refusalReason: 'coverage_collapse' }), { code: 'refused', message: 'save declined: coverage collapsed', reason: 'coverage_collapse' }) },
        { at: step(4), event: summary({ targets: 3, saved: 1, refused: 2 }, { code: 'refused', message: 'refused', reason: 'coverage_collapse' }) },
        { at: step(4), finish: fin({ exitCode: 2, outcome: 'refused', error: { code: 'refused', message: 'refused', reason: 'coverage_collapse' } }) }
      ];
    case 'refusal':
      if (forced) {
        return [
          { at: step(2), event: target(T(0), 'saved', full({ scenesSaved: 0, coverage: cov(410, 0, 0) })) },
          { at: step(3), event: summary({ targets: 1, saved: 1 }) },
          { at: step(3), finish: fin() }
        ];
      }
      return [
        { at: step(1), event: target(T(0), 'refused', full({ scenesSaved: 0, coverage: cov(410, 0, 0), elapsedSeconds: 38, refusalReason: 'zero_scenes' }), { code: 'refused', message: 'refused destructive save: 0 scenes scraped, 410 stored', reason: 'zero_scenes' }) },
        { at: step(2), event: summary({ targets: 1, refused: 1 }, { code: 'refused', message: 'refused', reason: 'zero_scenes' }) },
        { at: step(2), finish: fin({ exitCode: 2, outcome: 'refused', error: { code: 'refused', message: 'refused', reason: 'zero_scenes' } }) }
      ];
  }
}

export class DemoDriver implements ScrapeDriver {
  scenario: Scenario = 'running';
  #timers: ReturnType<typeof setTimeout>[] = [];
  #handlers?: ScrapeHandlers;
  #seq = 0;
  #runId = '';
  #targets: string[] = [];

  async start(o: { targets: string[]; flags: string[] }): Promise<string> {
    this.#runId = `${DEMO_MARKER}-${Date.now()}`;
    this.#seq = 0;
    this.#targets = o.targets;
    const forced = o.flags.includes('--force');
    // Handlers arrive after start() resolves, so the script starts a tick later.
    this.#timers.push(setTimeout(() => this.#play(script(this.scenario, o.targets, forced)), 0));
    return this.#runId;
  }

  async stop(): Promise<void> {
    this.#clear();
    this.#timers.push(setTimeout(() => {
      if (this.scenario === 'stopping') return;
      this.#emitFinish(fin({ exitCode: -1, outcome: 'killed', stopped: true, killed: true, error: null }));
    }, 1200));
  }

  watch(_id: string, h: ScrapeHandlers): () => void {
    this.#handlers = h;
    return () => { this.#handlers = undefined; };
  }

  #clear() {
    for (const t of this.#timers) clearTimeout(t);
    this.#timers = [];
  }

  #play(steps: Step[]) {
    for (const s of steps) {
      this.#timers.push(setTimeout(() => (s.finish ? this.#emitFinish(s.finish) : this.#emit(s.event!)), s.at));
    }
  }

  #emit(event: Record<string, unknown>) {
    const e = { runId: this.#runId, seq: ++this.#seq, event } as unknown as ScrapeEvent;
    this.#handlers?.onEvent(e);
  }

  #emitFinish(result: Record<string, unknown>) {
    const f = { runId: this.#runId, seq: ++this.#seq, result, error: null } as unknown as ScrapeFinished;
    this.#handlers?.onFinished(f);
  }

  get targets() { return this.#targets; }
}

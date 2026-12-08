// Pure model of a scrape run: fss lines in, UI states out. No imports on purpose,
// so it compiles standalone for `npm test`; the bridge types satisfy these shapes.

export type TargetState = 'queued' | 'running' | 'done' | 'failed' | 'refused' | 'skipped' | 'interrupted';
export type FailureKind = 'transport' | 'parse' | 'absent' | 'unknown' | 'unsupported' | 'config';
export type RefusalReason = 'zero_scenes' | 'coverage_collapse';
export type ScrapeMode = 'incremental' | 'full' | 'refresh';

export interface LineError { code?: string; message?: string; reason?: string; httpStatus?: number }
export interface Coverage { stored: number; seen: number; dropped: number; fresh: number }
export interface Failures { transport: number; parse: number; absent: number; unknown: number }

export interface TargetData {
  url: string;
  siteId?: string;
  creator?: string;
  mode?: string;
  status: string;
  scenesSaved?: number;
  coverage?: Coverage | null;
  complete?: boolean | null;
  stoppedEarly?: boolean;
  failures?: Failures | null;
  elapsedSeconds?: number;
  refusalReason?: string;
}

export interface SummaryData {
  targets: number; saved: number; failed: number; refused: number; skipped: number; interrupted: boolean;
}

/** `start` line (scrape --progress); index is 1-based. */
export interface StartData {
  url: string; siteId?: string; creator?: string; mode?: string; index?: number; count?: number;
}

/** `progress` line; the one with `final` closes the target and may carry no scenes. */
export interface ProgressData { url?: string; scenes: number; total?: number; final?: boolean }

export interface RunWarning { url?: string; level?: string; code?: string; message: string }

/** The bridge's Event shape (also what `fromLine` produces). */
export interface ModelEvent {
  type: string;
  ok?: boolean;
  error?: LineError | null;
  target?: TargetData | null;
  summary?: SummaryData | null;
  start?: StartData | null;
  total?: { url?: string; total: number } | null;
  progress?: ProgressData | null;
  warning?: RunWarning | null;
  decodeError?: string;
}

/** Adapts a raw fss line (`{type, ok, result, error}`) to the bridge's event shape. */
export function fromLine(line: string | Record<string, unknown>): ModelEvent {
  let o: Record<string, unknown>;
  try {
    o = typeof line === 'string' ? JSON.parse(line) : line;
  } catch {
    return { type: 'unknown', decodeError: 'not JSON' };
  }
  const type = typeof o?.type === 'string' ? o.type : 'unknown';
  const ev: ModelEvent = { type, ok: o.ok === true, error: (o.error as LineError | null) ?? null };
  const r = o.result as never;
  if (type === 'target') ev.target = r;
  else if (type === 'summary') ev.summary = r;
  else if (type === 'start') ev.start = r;
  else if (type === 'total') ev.total = r;
  else if (type === 'progress') ev.progress = r;
  else if (type === 'warning') ev.warning = r;
  return ev;
}

export interface TargetOutcome {
  state: TargetState;
  /** Saved, but fetch errors cost scenes. */
  incomplete: boolean;
  refusal?: RefusalReason | 'other';
  failure?: FailureKind;
}

const SEVERITY: FailureKind[] = ['parse', 'transport', 'unknown', 'absent'];

function worstFailure(f?: Failures | null): FailureKind | undefined {
  if (!f) return undefined;
  return SEVERITY.find((k) => (f[k as keyof Failures] ?? 0) > 0);
}

export function failureFromCode(code: string | undefined, f?: Failures | null): FailureKind {
  switch (code) {
    case 'transport': return 'transport';
    case 'parse': return 'parse';
    case 'unsupported_url': return 'unsupported';
    case 'invalid_args':
    case 'config': return 'config';
    default: return worstFailure(f) ?? 'unknown';
  }
}

/** The one place fss statuses and error codes become UI states. */
export function mapTarget(t: TargetData, err?: LineError | null): TargetOutcome {
  switch (t.status) {
    case 'saved': return { state: 'done', incomplete: false };
    case 'partial': return { state: 'done', incomplete: true };
    case 'refused': {
      const r = t.refusalReason ?? err?.reason;
      return { state: 'refused', incomplete: false, refusal: r === 'zero_scenes' || r === 'coverage_collapse' ? r : 'other' };
    }
    case 'failed': return { state: 'failed', incomplete: false, failure: failureFromCode(err?.code, t.failures) };
    case 'interrupted': return { state: 'interrupted', incomplete: false };
    case 'skipped': return { state: 'skipped', incomplete: false };
    default: return { state: 'failed', incomplete: false, failure: 'unknown' };
  }
}

export function normalizeUrl(url: string): string {
  let u = url.trim();
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(u)) u = 'https://' + u;
  try {
    const p = new URL(u);
    return `${p.protocol}//${p.host}${p.pathname.replace(/\/+$/, '')}${p.search}`.toLowerCase();
  } catch {
    return u.toLowerCase();
  }
}

/** A readable name from a URL when nothing better is known. */
export function studioName(url: string): string {
  try {
    const p = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(url) ? url : 'https://' + url);
    const host = p.host.replace(/^www\./, '');
    const path = p.pathname.replace(/\/+$/, '');
    return path ? host + path : host;
  } catch {
    return url;
  }
}

export interface TargetRow {
  url: string;
  key: string;
  name: string;
  state: TargetState;
  mode: string;
  siteId: string;
  scenesSaved: number;
  coverage: Coverage | null;
  complete: boolean | null;
  incomplete: boolean;
  refusal?: RefusalReason | 'other';
  failure?: FailureKind;
  failures: Failures;
  elapsedSeconds: number;
  /** Scenes announced / collected so far, from progress lines. */
  total?: number;
  scenes?: number;
  /** fss sent the last progress line of this target. */
  final?: boolean;
  /** fss's own wording; Details and "copy details" only, never the main UI. */
  rawMessage: string;
  code: string;
  /** True when a line from fss ended this row (as opposed to the run ending it). */
  reported: boolean;
}

export interface RunModel {
  mode: ScrapeMode;
  targets: TargetRow[];
  warnings: RunWarning[];
  summary: SummaryData | null;
  sawProgress: boolean;
  /** Targets fss says it will run; fewer than listed when it merges duplicates. */
  count?: number;
  /** Set when the run as a whole failed (no target line explains it). */
  fatal: { failure: FailureKind; message: string; code: string } | null;
  stopped: boolean;
  finished: boolean;
}

export interface TargetInput { url: string; name?: string }

const ZERO: Failures = { transport: 0, parse: 0, absent: 0, unknown: 0 };

function row(url: string, name?: string): TargetRow {
  return {
    url, key: normalizeUrl(url), name: name || studioName(url), state: 'queued', mode: '', siteId: '',
    scenesSaved: 0, coverage: null, complete: null, incomplete: false, failures: { ...ZERO },
    elapsedSeconds: 0, rawMessage: '', code: '', reported: false
  };
}

export function newRun(targets: TargetInput[], mode: ScrapeMode = 'incremental'): RunModel {
  const run: RunModel = {
    mode, targets: targets.map((t) => row(t.url, t.name)), warnings: [], summary: null,
    sawProgress: false, fatal: null, stopped: false, finished: false
  };
  advance(run);
  return run;
}

const OPEN: TargetState[] = ['queued', 'running'];
const isOpen = (r: TargetRow) => OPEN.includes(r.state);

/** fss runs targets in order and is silent while one runs, so the first open one is the current one. */
function advance(run: RunModel) {
  if (run.targets.some((r) => r.state === 'running')) return;
  const next = run.targets.find((r) => r.state === 'queued');
  if (next) next.state = 'running';
}

/** Matches by normalised URL among unfinished rows, then by position. An unmatched line adds a row. */
export function matchTarget(run: RunModel, url: string | undefined): TargetRow | undefined {
  if (!url) return run.targets.find((r) => r.state === 'running') ?? run.targets.find(isOpen);
  const key = normalizeUrl(url);
  return run.targets.find((r) => isOpen(r) && r.key === key) ?? run.targets.find(isOpen);
}

export function currentTarget(run: RunModel): TargetRow | undefined {
  return run.targets.find((r) => r.state === 'running');
}

export function applyEvent(run: RunModel, ev: ModelEvent): void {
  switch (ev.type) {
    case 'target': {
      const t = ev.target;
      if (!t) return;
      let r = matchTarget(run, t.url);
      if (!r) {
        r = row(t.url);
        run.targets.push(r);
      }
      const o = mapTarget(t, ev.error);
      r.state = o.state;
      r.incomplete = o.incomplete;
      r.refusal = o.refusal;
      r.failure = o.failure;
      r.mode = t.mode ?? '';
      r.siteId = t.siteId ?? '';
      if (t.creator && r.name === studioName(r.url)) r.name = t.creator;
      r.scenesSaved = t.scenesSaved ?? 0;
      r.coverage = t.coverage ?? null;
      r.complete = t.complete ?? null;
      r.failures = { ...ZERO, ...(t.failures ?? {}) };
      r.elapsedSeconds = t.elapsedSeconds ?? 0;
      r.rawMessage = ev.error?.message ?? '';
      r.code = ev.error?.code ?? '';
      r.reported = true;
      advance(run);
      return;
    }
    case 'summary':
      if (ev.summary) run.summary = ev.summary;
      return;
    case 'start': {
      const s = ev.start;
      if (!s) return;
      run.sawProgress = true;
      if (s.count && s.count > 0) run.count = s.count;
      let r = s.index && s.index > 0 ? run.targets[s.index - 1] : undefined;
      if (!(r && isOpen(r) && (!s.url || r.key === normalizeUrl(s.url)))) r = matchTarget(run, s.url);
      if (!r) return;
      if (r.state === 'queued') {
        for (const o of run.targets) if (o.state === 'running') o.state = 'queued';
        r.state = 'running';
      }
      if (s.siteId) r.siteId = s.siteId;
      if (s.mode) r.mode = s.mode;
      if (s.creator && r.name === studioName(r.url)) r.name = s.creator;
      return;
    }
    case 'total':
    case 'progress': {
      const p = ev.type === 'total' ? ev.total : ev.progress;
      if (!p) return;
      const r = matchTarget(run, p.url);
      if (!r) return;
      run.sawProgress = true;
      if (ev.type === 'total') {
        r.total = (p as { total: number }).total;
        return;
      }
      const g = p as ProgressData;
      r.scenes = g.scenes;
      if (g.total) r.total = g.total;
      if (g.final) r.final = true;
      return;
    }
    case 'warning':
      if (ev.warning?.message) run.warnings.push(ev.warning);
      return;
  }
}

export interface Finish {
  stopped?: boolean;
  killed?: boolean;
  outcome?: string;
  summary?: SummaryData | null;
  error?: LineError | null;
  /** The bridge error, when the process itself failed. */
  bridgeMessage?: string;
}

/** Ends whatever is still open. A kill leaves no line for the running target: nothing of it was saved. */
export function finalize(run: RunModel, fin: Finish): void {
  if (fin.summary) run.summary = fin.summary;
  run.stopped = !!(fin.stopped || fin.killed);
  const interrupted = run.stopped || fin.outcome === 'interrupted' || run.summary?.interrupted === true;
  const open = run.targets.filter(isOpen);
  if (open.length) {
    if (interrupted) {
      for (const r of open) r.state = r.state === 'running' ? 'interrupted' : 'skipped';
    } else {
      const failure = failureFromCode(fin.error?.code);
      for (const r of open) {
        r.state = 'failed';
        r.failure = failure;
        r.rawMessage = fin.error?.message ?? fin.bridgeMessage ?? '';
        r.code = fin.error?.code ?? '';
      }
      if (!run.targets.some((r) => r.reported)) {
        run.fatal = { failure, message: fin.error?.message ?? fin.bridgeMessage ?? '', code: fin.error?.code ?? '' };
      }
    }
  }
  run.finished = true;
}

export interface Counts {
  /** Scenes collected that were not stored before. */
  added: number;
  /** Stored scenes seen again. fss does not say which of them changed. */
  rechecked: number;
  /** Scenes dropped or soft-deleted: only a complete, saved full/refresh run does that. */
  removed: number;
  /** Scenes in the store for the studios that finished. */
  total: number;
}

export function countsOf(run: RunModel | null): Counts {
  const c: Counts = { added: 0, rechecked: 0, removed: 0, total: 0 };
  if (!run) return c;
  for (const r of run.targets) {
    const saved = r.state === 'done' || (r.state === 'interrupted' && r.reported);
    if (!saved || !r.coverage) continue;
    c.added += Math.max(0, r.coverage.fresh - r.coverage.seen);
    c.rechecked += r.coverage.seen;
    if (r.state === 'done' && !r.incomplete && r.complete !== false && (r.mode === 'full' || r.mode === 'refresh')) {
      c.removed += r.coverage.dropped;
    }
    c.total += r.scenesSaved;
  }
  return c;
}

export function finishedCount(run: RunModel): number {
  return run.targets.filter((r) => !isOpen(r)).length;
}

/** 0-1 when progress lines have been seen, otherwise undefined (indeterminate). */
export function fractionOf(run: RunModel): number | undefined {
  const n = run.count ?? run.targets.length;
  if (!run.sawProgress || n === 0) return undefined;
  const cur = currentTarget(run);
  const within = cur?.total && cur.total > 0 ? Math.min(1, (cur.scenes ?? 0) / cur.total) : 0;
  return Math.min(1, (finishedCount(run) + within) / n);
}

/** What the current studio has collected so far, or '' before fss says anything. */
export function collectedText(r: TargetRow | undefined): string {
  if (!r || !r.scenes) return '';
  const word = (n: number) => (n === 1 ? '1 scene' : `${n} scenes`);
  return r.total && r.total >= r.scenes ? `${r.scenes} of ${word(r.total)} found` : `${word(r.scenes)} found so far`;
}

/** An interrupted studio that fss reports it saved scenes for. */
const keptSome = (r: TargetRow) => r.state === 'interrupted' && r.reported && (r.coverage?.fresh ?? 0) > 0;

/** The banner after a stop. It says what fss reported saved, so it is true for any fss. */
export function stoppedText(run: RunModel): string {
  const done = run.targets.filter((t) => t.state === 'done').length;
  const kept = run.targets.find(keptSome);
  const parts = ['Stopped.'];
  if (done > 0) parts.push(`${done} of ${run.targets.length} studios finished and are saved.`);
  if (kept) parts.push(`${kept.name} kept what was found so far.`);
  if (done === 0 && !kept) parts.push('Nothing from this run was saved.');
  return parts.join(' ');
}

export interface ErrorGroup {
  kind: FailureKind | 'refused' | 'interrupted';
  title: string;
  hint: string;
  studios: string[];
  /** Fetch errors counted by fss; 0 when the whole target failed. */
  pages: number;
  /** fss's wording and identifiers, for "copy details" only. */
  details: string;
  copyable: boolean;
}

const TEXT: Record<ErrorGroup['kind'], { title: string; hint: string; copyable?: boolean }> = {
  transport: { title: 'Some pages could not be loaded', hint: 'Try again later.' },
  parse: { title: 'The site seems to have changed', hint: 'Please report it.', copyable: true },
  unknown: { title: 'Something went wrong', hint: 'Try again. If it keeps happening, please report it.', copyable: true },
  absent: { title: 'Some optional pages were not on the site', hint: 'Nothing was lost.' },
  unsupported: { title: 'This address is not supported', hint: 'Check the address, or look at the list of supported sites.' },
  config: { title: 'The update could not start', hint: 'Check Settings, then try again.', copyable: true },
  refused: { title: 'Nothing was overwritten', hint: 'The site returned far less than you had saved, so your saved copy was kept.' },
  interrupted: { title: 'Stopped before it finished', hint: 'Studios that finished are saved. The one in progress was not.' }
};

const KEPT_HINT = 'Studios that finished are saved. The one in progress kept what it had found.';

const ORDER: ErrorGroup['kind'][] = ['parse', 'transport', 'unknown', 'unsupported', 'config', 'refused', 'interrupted', 'absent'];

export function groupErrors(run: RunModel | null): ErrorGroup[] {
  if (!run) return [];
  const by = new Map<ErrorGroup['kind'], ErrorGroup>();
  const add = (kind: ErrorGroup['kind'], r: TargetRow | null, pages: number, detail: string) => {
    let g = by.get(kind);
    if (!g) {
      const t = TEXT[kind];
      const hint = kind === 'interrupted' && run.targets.some(keptSome) ? KEPT_HINT : t.hint;
      g = { kind, title: t.title, hint, studios: [], pages: 0, details: '', copyable: !!t.copyable };
      by.set(kind, g);
    }
    if (r && !g.studios.includes(r.name)) g.studios.push(r.name);
    g.pages += pages;
    if (detail) g.details += (g.details ? '\n' : '') + detail;
  };
  const describe = (r: TargetRow, extra = '') =>
    [r.url, r.siteId && `site=${r.siteId}`, r.code && `code=${r.code}`, r.rawMessage && `message=${r.rawMessage}`, extra]
      .filter(Boolean).join(' | ');

  if (run.fatal) add(run.fatal.failure, null, 0, [run.fatal.code && `code=${run.fatal.code}`, run.fatal.message].filter(Boolean).join(' | '));
  for (const r of run.targets) {
    if (r.state === 'failed' && r.failure && !(run.fatal && !r.reported)) add(r.failure, r, 0, describe(r));
    else if (r.state === 'refused') add('refused', r, 0, describe(r, `reason=${r.refusal}`));
    else if (r.state === 'interrupted') add('interrupted', r, 0, '');
    if (r.state === 'done' || r.state === 'failed' || r.state === 'interrupted') {
      for (const k of ['parse', 'transport', 'unknown', 'absent'] as const) {
        const n = r.failures[k];
        if (n > 0) add(k, r, n, r.state === 'done' ? describe(r, `${k} errors=${n}`) : '');
      }
    }
  }
  return ORDER.filter((k) => by.has(k)).map((k) => by.get(k)!);
}

export interface Decision {
  url: string;
  name: string;
  reason: RefusalReason;
  mode: 'full' | 'refresh';
  stored: number;
  /** Stored scenes the update found again. */
  seen: number;
  elapsedSeconds: number;
}

/** Refusals the user may override, each only by an explicit click on a dialog. */
export function decisionsOf(run: RunModel | null): Decision[] {
  if (!run) return [];
  const out: Decision[] = [];
  for (const r of run.targets) {
    if (r.state !== 'refused' || (r.refusal !== 'coverage_collapse' && r.refusal !== 'zero_scenes')) continue;
    if (r.mode !== 'full' && r.mode !== 'refresh') continue;
    out.push({
      url: r.url, name: r.name, reason: r.refusal, mode: r.mode,
      stored: r.coverage?.stored ?? 0, seen: r.coverage?.seen ?? 0, elapsedSeconds: r.elapsedSeconds
    });
  }
  return out;
}

export interface RunOptions {
  mode?: ScrapeMode;
  force?: boolean;
}

/** The only place `--full`, `--refresh` and `--force` are spelled. */
export function flagsFor(o: RunOptions): string[] {
  const f: string[] = [];
  if (o.mode === 'full') f.push('--full');
  else if (o.mode === 'refresh') f.push('--refresh');
  if (o.force) f.push('--force');
  return f;
}

export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const ss = String(s % 60).padStart(2, '0');
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${ss}` : `${m}:${ss}`;
}

/** A duration in words, for "the first run took about 4 minutes". */
export function durationWords(seconds: number): string {
  const s = Math.round(seconds);
  if (s < 60) return s <= 1 ? 'a few seconds' : `${s} seconds`;
  const m = Math.round(s / 60);
  if (m < 60) return m === 1 ? 'about a minute' : `about ${m} minutes`;
  const h = Math.floor(m / 60);
  const rest = m % 60;
  const hw = h === 1 ? 'an hour' : `${h} hours`;
  return rest < 5 ? `about ${hw}` : `about ${hw} and ${rest} minutes`;
}

/** One compact line per event for the Details log. */
export function logLine(ev: ModelEvent): string {
  const t = ev.target;
  switch (ev.type) {
    case 'target':
      if (!t) return 'target (unreadable)';
      return [
        `target ${t.status}`, t.url, t.siteId && `site=${t.siteId}`, t.mode && `mode=${t.mode}`,
        `saved=${t.scenesSaved ?? 0}`,
        t.coverage && `stored=${t.coverage.stored} seen=${t.coverage.seen} dropped=${t.coverage.dropped} fresh=${t.coverage.fresh}`,
        t.refusalReason && `refusal=${t.refusalReason}`,
        t.failures && Object.entries(t.failures).some(([, n]) => n > 0) &&
          `failures=${Object.entries(t.failures).filter(([, n]) => n > 0).map(([k, n]) => `${k}:${n}`).join(',')}`,
        ev.error && `error=${ev.error.code ?? ''} ${ev.error.message ?? ''}`.trim(),
        `${(t.elapsedSeconds ?? 0).toFixed(1)}s`
      ].filter(Boolean).join(' ');
    case 'summary':
      return ev.summary
        ? `summary targets=${ev.summary.targets} saved=${ev.summary.saved} failed=${ev.summary.failed} refused=${ev.summary.refused} skipped=${ev.summary.skipped} interrupted=${ev.summary.interrupted}` +
          (ev.error ? ` error=${ev.error.code ?? ''} ${ev.error.message ?? ''}`.trimEnd() : '')
        : 'summary (unreadable)';
    case 'start':
      return ['start', ev.start?.url, ev.start?.index && `(${ev.start.index} of ${ev.start.count ?? '?'})`].filter(Boolean).join(' ');
    case 'total': return `total ${ev.total?.total ?? ''} ${ev.total?.url ?? ''}`.trim();
    case 'progress':
      return `progress ${ev.progress?.scenes ?? ''}${ev.progress?.total ? `/${ev.progress.total}` : ''}${ev.progress?.final ? ' final' : ''} ${ev.progress?.url ?? ''}`.trim();
    case 'warning': return `warning${ev.warning?.code ? ` [${ev.warning.code}]` : ''} ${ev.warning?.message ?? ''}`;
    default: return `${ev.type}${ev.decodeError ? ` (${ev.decodeError})` : ''}`;
  }
}

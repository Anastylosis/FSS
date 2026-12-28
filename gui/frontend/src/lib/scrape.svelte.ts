// The one app-wide scrape store. Screens call start()/canStart; the panel, the status
// strip and the dialogs read it. One run at a time, because pacing is per scrape.
import { errorText, startScrape, stopScrape, watchScrape, toBridgeError, type BridgeError, type ScrapeEvent, type ScrapeFinished, type ScrapeHandlers } from './api';
import { toasts } from './toasts.svelte';
import {
  applyEvent, countsOf, currentTarget, decisionsOf, finalize, finishedCount, flagsFor, fractionOf,
  groupErrors, logLine, newRun, type Decision, type ModelEvent, type RunModel, type ScrapeMode, type TargetInput
} from './scrapeModel';

export type Phase = 'idle' | 'starting' | 'running' | 'stopping' | 'finished';

export interface StartRequest {
  targets: (string | TargetInput)[];
  mode?: ScrapeMode;
  /** Overrides fss's refusals. Only the decision dialog's explicit click passes this. */
  force?: boolean;
  /** What the panel calls the run, e.g. "Update all" or a studio name. */
  label?: string;
}

/** The seam between the store and the backend; the dev demo swaps it. */
export interface ScrapeDriver {
  start(o: { targets: string[]; flags: string[] }): Promise<string>;
  stop(): Promise<void>;
  watch(runId: string, h: ScrapeHandlers): () => void;
}

const realDriver: ScrapeDriver = { start: (o) => startScrape(o), stop: () => stopScrape(), watch: watchScrape };

const MAX_LOG = 500;
const MAX_STDERR_LINES = 200;

const busyError = (message = 'Another update is already running.'): BridgeError => ({ kind: 'busy', code: 'busy', message, detail: '' });

class ScrapeStore {
  phase = $state<Phase>('idle');
  run = $state<RunModel | null>(null);
  label = $state('');
  log = $state<string[]>([]);
  panelOpen = $state(false);
  confirmingStop = $state(false);
  startError = $state<BridgeError | null>(null);
  /** The pending "keep or replace" questions; they outlive the run that raised them. */
  decisions = $state<Decision[]>([]);
  batchTotal = $state(0);
  batchResolved = $state(0);
  /** This fss ends a stopped run by itself and saves what the current studio found. */
  stopSaves = $state(false);
  /** Set while something else that writes the library runs; says why no run can start. */
  blockedBy = $state('');
  /** Set while exported files have no fixed folder; says why no run can start. */
  heldBy = $state('');

  #driver: ScrapeDriver = realDriver;
  #stdinCancel = false;
  #startedAt = $state(0);
  #endedAt = $state(0);
  #now = $state(Date.now());
  #timer: ReturnType<typeof setInterval> | undefined;
  #unwatch: (() => void) | undefined;
  #token = 0;

  get active() { return this.phase === 'starting' || this.phase === 'running' || this.phase === 'stopping'; }
  get stopping() { return this.phase === 'stopping'; }
  get why() { return this.blockedBy || this.heldBy; }
  get canStart() { return !this.active && !this.why; }
  /** Why canStart is false, in plain words. */
  get busyHint() { return this.why || 'Another update is running. You can start this one when it finishes.'; }
  get targets() { return this.run?.targets ?? []; }
  get current() { return this.run ? currentTarget(this.run) : undefined; }
  get counts() { return countsOf(this.run); }
  get warnings() { return this.run?.warnings ?? []; }
  get doneCount() { return this.run ? finishedCount(this.run) : 0; }
  get fraction() { return this.run ? fractionOf(this.run) : undefined; }
  get errors() { return groupErrors(this.run); }
  get result() { return this.phase === 'finished' ? this.run : null; }
  get elapsedSeconds() {
    if (!this.#startedAt) return 0;
    return Math.max(0, ((this.phase === 'finished' ? this.#endedAt : this.#now) - this.#startedAt) / 1000);
  }
  /** The decision to ask about now: never while a run is going, one at a time. */
  get pendingDecision(): Decision | undefined { return this.active ? undefined : this.decisions[0]; }
  get decisionIndex() { return this.batchResolved + 1; }

  openPanel() { this.panelOpen = true; }
  closePanel() { this.panelOpen = false; }

  /** Called with fss's capabilities whenever the startup status changes. */
  setCapabilities(caps: { stdinCancel?: boolean } | null | undefined) {
    this.#stdinCancel = !!caps?.stdinCancel;
  }

  /** Dev demo only. */
  useDriver(d: ScrapeDriver | null) { this.#driver = d ?? realDriver; }

  async start(req: StartRequest): Promise<void> {
    if (!this.canStart) throw busyError(this.why || undefined);
    const inputs = req.targets.map((t) => (typeof t === 'string' ? { url: t } : t));
    if (inputs.length === 0) return;
    // Taken before the first await, so a double click cannot start two runs.
    this.phase = 'starting';
    this.startError = null;
    const mode = req.mode ?? 'incremental';
    this.stopSaves = this.#stdinCancel;
    this.#reset(newRun(inputs, mode), req.label ?? '');
    this.panelOpen = true;
    const token = ++this.#token;
    try {
      const id = await this.#driver.start({ targets: inputs.map((t) => t.url), flags: flagsFor({ mode, force: req.force }) });
      if (token !== this.#token) return;
      this.phase = 'running';
      this.#unwatch = this.#driver.watch(id, {
        onEvent: (e: ScrapeEvent) => this.#onEvent(token, e.event as unknown as ModelEvent),
        onFinished: (f: ScrapeFinished) => this.#onFinished(token, f)
      });
    } catch (e) {
      if (token !== this.#token) return;
      this.#stopTimer();
      const err = toBridgeError(e);
      this.run = null;
      this.phase = 'idle';
      this.panelOpen = false;
      this.startError = err;
      throw err;
    }
  }

  async stop(): Promise<void> {
    if (this.phase !== 'running') return;
    this.confirmingStop = false;
    this.phase = 'stopping';
    try {
      await this.#driver.stop();
    } catch (e) {
      if (this.phase === 'stopping') this.phase = 'running';
      toasts.push(errorText(toBridgeError(e)), { kind: 'error' });
    }
  }

  /** "Keep my data": nothing is written, nothing is re-run. */
  keepDecision() {
    if (!this.decisions.length) return;
    this.decisions.shift();
    this.#resolved();
  }

  /** "Replace anyway": the only path that passes force, and it needs this click. */
  async replaceDecision(): Promise<void> {
    const d = this.decisions[0];
    if (!d || !this.canStart) return;
    this.decisions.shift();
    this.batchResolved++;
    try {
      await this.start({ targets: [{ url: d.url, name: d.name }], mode: d.mode, force: true, label: d.name });
    } catch (e) {
      this.decisions.unshift(d);
      this.batchResolved--;
      toasts.push(errorText(toBridgeError(e)), { kind: 'error' });
    }
    if (!this.decisions.length) this.#resolved(false);
  }

  #resolved(count = true) {
    if (count) this.batchResolved++;
    if (!this.decisions.length) {
      this.batchTotal = 0;
      this.batchResolved = 0;
    }
  }

  #reset(run: RunModel, label: string) {
    this.#unwatch?.();
    this.#unwatch = undefined;
    this.run = run;
    this.label = label;
    this.log = [];
    this.#startedAt = Date.now();
    this.#now = this.#startedAt;
    this.#endedAt = 0;
    this.#stopTimer();
    this.#timer = setInterval(() => (this.#now = Date.now()), 1000);
  }

  #stopTimer() {
    clearInterval(this.#timer);
    this.#timer = undefined;
  }

  #pushLog(lines: string[]) {
    this.log.push(...lines);
    if (this.log.length > MAX_LOG) this.log.splice(0, this.log.length - MAX_LOG);
  }

  #onEvent(token: number, ev: ModelEvent) {
    if (token !== this.#token || !this.run) return;
    applyEvent(this.run, ev);
    this.#pushLog([logLine(ev)]);
  }

  #onFinished(token: number, f: ScrapeFinished) {
    if (token !== this.#token || !this.run) return;
    const r = f.result;
    finalize(this.run, {
      stopped: r?.stopped, killed: r?.killed, outcome: r?.outcome, summary: r?.summary ?? null,
      error: r?.error ?? null, bridgeMessage: f.error?.message
    });
    const tail = (r?.stderr ?? '').split('\n').filter((l) => l.trim()).slice(-MAX_STDERR_LINES).map((l) => `stderr ${l}`);
    const note = r?.killed ? ['fss did not stop in time and was ended'] : [];
    this.#pushLog([...note, ...tail]);
    this.#endedAt = Date.now();
    this.#stopTimer();
    this.#unwatch?.();
    this.#unwatch = undefined;
    this.phase = 'finished';
    this.confirmingStop = false;

    const found = decisionsOf(this.run);
    if (found.length) {
      this.decisions.push(...found);
      this.batchTotal += found.length;
    }
    if (!this.panelOpen) {
      toasts.push(this.errors.length ? 'The update finished, with some problems.' : 'The update finished.', {
        kind: this.errors.length ? 'info' : 'success',
        action: { label: 'View', run: () => this.openPanel() }
      });
    }
  }
}

export const scrape = new ScrapeStore();

// The app-wide store for removing studios, clearing the library and undoing either. One
// dialog (RemovalDialog) shows every step; Library shows the Undo notice, Settings the newest backup.
import { errorDetail, lastRemoval, removePreview, removeStudios, toBridgeError, undoRemove, type BridgeError, type LastRemoval, type RemoveOutcome, type RemoveRequest } from './api';
import { scrape } from './scrape.svelte';
import {
  canConfirm, confirmationOf, failureOf, removalResultOf, removeLock, undoOffer, undoResultOf, SCRAPE_BLOCKED,
  type Message, type Outcome
} from './removalModel';

/** The seam between the store and the backend; the dev demos swap it. */
export interface RemovalDriver {
  preview(r: RemoveRequest): Promise<RemoveOutcome>;
  remove(r: RemoveRequest): Promise<RemoveOutcome>;
  undo(trashName: string): Promise<RemoveOutcome>;
  lastRemoval(): Promise<LastRemoval>;
}

const realDriver: RemovalDriver = { preview: removePreview, remove: removeStudios, undo: undoRemove, lastRemoval };

export type Phase = 'closed' | 'checking' | 'confirm' | 'removing' | 'removed' | 'undoing' | 'undone';

const asOutcome = (o: RemoveOutcome) => o as unknown as Outcome;

class RemovalStore {
  phase = $state<Phase>('closed');
  all = $state(false);
  files = $state(false);
  typed = $state('');
  /** A new dry run for the exported-files choice; the last one stays on screen meanwhile. */
  rechecking = $state(false);
  preview = $state<RemoveOutcome | null>(null);
  outcome = $state<RemoveOutcome | null>(null);
  undone = $state<RemoveOutcome | null>(null);
  failure = $state<Message | null>(null);
  failureDetail = $state('');
  /** The removal the Undo notice offers to undo, by the trash folder fss named for it. */
  notice = $state<{ trashName: string; headline: string; offer: string } | null>(null);
  /** The newest backup of this library, as fss lists it. */
  last = $state<LastRemoval | null>(null);
  lastError = $state<BridgeError | null>(null);
  /** Bumped after every remove or undo; Library and Scenes reload on it. */
  revision = $state(0);

  #driver: RemovalDriver = realDriver;
  #demo = false;
  #fake = false;
  #capable = $state(false);
  #urls: string[] = [];
  #names = new Map<string, string>();
  #confirmed = $state<string[]>([]);
  #token = 0;

  get supported() { return this.#demo || this.#capable; }
  get busy() { return this.phase === 'removing' || this.phase === 'undoing'; }
  get open() { return this.phase !== 'closed'; }
  /** Why nothing can be removed right now; '' when it can. */
  get lockReason() { return removeLock({ supported: this.supported, scrapeActive: scrape.active, removalBusy: this.busy }); }
  /** The same reason worded for the Settings screen, which is where "Update fss" lives. */
  get lockReasonInSettings() { return removeLock({ supported: this.supported, scrapeActive: scrape.active, removalBusy: this.busy }, true); }
  get confirmation() { return this.preview && !this.failure ? confirmationOf(asOutcome(this.preview), this.all) : null; }
  get canConfirm() {
    const blocked = this.phase !== 'confirm' || this.rechecking || scrape.active || !this.supported;
    return canConfirm({ confirmation: this.confirmation, typed: this.typed, busy: blocked });
  }
  get result() { return this.outcome ? removalResultOf(this.#confirmed, asOutcome(this.outcome), this.all) : null; }
  get undoResult() { return this.undone ? undoResultOf(asOutcome(this.undone)) : null; }
  /** The name Library showed for a studio fss lists by URL only. */
  nameOf(url: string) { return this.#names.get(url) ?? ''; }

  /** Called with fss's capabilities whenever the startup status changes. */
  setCapabilities(caps: { forget?: boolean } | null | undefined) {
    if (this.#fake) return;
    this.#capable = !!caps?.forget;
  }

  /** Dev demo only; supported false plays an fss without `forget`. */
  useDriver(d: RemovalDriver | null, supported = true) {
    this.#driver = d ?? realDriver;
    this.#fake = !!d;
    this.#demo = !!d && supported;
  }

  /** Opens the confirmation for these studios and runs the dry run for it. */
  openSelected(picked: { url: string; name?: string }[]) {
    if (this.lockReason || !picked.length || this.open) return;
    this.#names = new Map(picked.filter((p) => p.name).map((p) => [p.url, p.name!]));
    this.#urls = picked.map((p) => p.url);
    this.all = false;
    this.#start();
  }

  openAll() {
    if (this.lockReason || this.open) return;
    this.#names = new Map();
    this.#urls = [];
    this.all = true;
    this.#start();
  }

  setFiles(on: boolean) {
    if (this.phase !== 'confirm') return;
    this.files = on;
    void this.#check(true);
  }

  #start() {
    this.files = false;
    this.typed = '';
    this.outcome = null;
    this.undone = null;
    void this.#check();
  }

  #request(): RemoveRequest {
    return { urls: this.all ? [] : this.#urls, all: this.all, files: this.files };
  }

  #fail(m: Message | null, e: BridgeError | null) {
    this.failure = m;
    this.failureDetail = e ? errorDetail(e) : '';
  }

  async #check(recheck = false) {
    const token = ++this.#token;
    if (recheck) this.rechecking = true;
    else {
      this.phase = 'checking';
      this.preview = null;
    }
    this.#fail(null, null);
    try {
      const o = await this.#driver.preview(this.#request());
      if (token !== this.#token) return;
      this.preview = o;
      this.#fail(failureOf('preview', asOutcome(o), null), o.error);
    } catch (e) {
      if (token !== this.#token) return;
      const err = toBridgeError(e);
      this.preview = null;
      this.#fail(failureOf('preview', null, err), err);
    }
    this.rechecking = false;
    this.phase = 'confirm';
  }

  /** Removes exactly what the dry run listed: the same URLs, or the whole library after DELETE. */
  async confirm() {
    const c = this.confirmation;
    if (!this.canConfirm || !c) return;
    this.#confirmed = c.targets;
    this.phase = 'removing';
    scrape.blockedBy = SCRAPE_BLOCKED;
    try {
      const o = await this.#driver.remove({ urls: this.all ? [] : c.targets, all: this.all, files: this.files });
      this.outcome = o;
      this.#fail(failureOf('remove', asOutcome(o), null), o.error);
      const r = this.result;
      if (o.trashName && r) {
        this.notice = { trashName: o.trashName, headline: r.headline, offer: undoOffer({ all: this.all, removed: r.removed, exportsRemoved: r.exportsRemoved }) };
      }
    } catch (e) {
      const err = toBridgeError(e);
      this.outcome = null;
      this.#fail(failureOf('remove', null, err), err);
    } finally {
      this.phase = 'removed';
      scrape.blockedBy = '';
      this.revision++;
      void this.refreshLast();
    }
  }

  /** Restores the named trash folder; the name always comes from fss, never "the newest". */
  async undo(trashName: string) {
    if (!trashName || this.busy || scrape.active || !this.supported) return;
    ++this.#token;
    this.outcome = null;
    this.undone = null;
    this.#fail(null, null);
    this.phase = 'undoing';
    scrape.blockedBy = SCRAPE_BLOCKED;
    try {
      const o = await this.#driver.undo(trashName);
      this.undone = o;
      this.#fail(failureOf('undo', asOutcome(o), null, trashName), o.error);
    } catch (e) {
      const err = toBridgeError(e);
      this.#fail(failureOf('undo', null, err, trashName), err);
    } finally {
      if (this.notice?.trashName === trashName) this.notice = null;
      this.phase = 'undone';
      scrape.blockedBy = '';
      this.revision++;
      void this.refreshLast();
    }
  }

  close() {
    if (this.busy) return;
    ++this.#token;
    this.rechecking = false;
    this.phase = 'closed';
    this.preview = null;
    this.typed = '';
    this.#fail(null, null);
  }

  dismissNotice() {
    this.notice = null;
  }

  async refreshLast() {
    if (!this.supported) {
      this.last = null;
      return;
    }
    try {
      this.last = await this.#driver.lastRemoval();
      this.lastError = null;
    } catch (e) {
      this.lastError = toBridgeError(e);
    }
  }
}

export const removal = new RemovalStore();

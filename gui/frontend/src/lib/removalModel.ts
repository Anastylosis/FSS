// Removing studios and undoing it: the pure part, with no runtime imports so `npm test`
// loads it in Node. Decisions use fss's status, error code and reason only, never its prose.

export interface ErrorShape { kind: string; code: string; message: string; detail: string }

export interface FStudio {
  url: string; name?: string; input?: string; status: string; scenes: number;
  exports?: string[] | null; error?: string;
}
export interface FDatabase {
  bytes: number; freeBytes: number | null; copy?: string; reclaimed?: boolean; bytesAfter?: number; reclaimError?: string;
}
export interface FRestored { url: string; name?: string; status: string; scenes: number; reason?: string; error?: string; warning?: string }
export interface FTrash { name: string; createdAt: string; all: boolean; studios: number; scenes: number; complete: boolean }
export interface FResult {
  mode: string;
  applied: boolean;
  store?: { kind: string; path: string };
  all?: boolean;
  studios: FStudio[] | null;
  totals: { studios: number; scenes: number; exports: number; notFound: number };
  trash?: string;
  swept?: string[] | null;
  database?: FDatabase | null;
  restore?: { available: FTrash[] | null; chosen?: string; studios: FRestored[] | null } | null;
}
/** The bridge's RemoveOutcome. */
export interface Outcome { result: FResult; trashName: string; code: string; reason: string; error: ErrorShape | null }

export type Tone = 'success' | 'warning' | 'danger' | 'neutral' | 'info';
/** `note` is the app's own sentence; `detail` is fss's text, shown only under Details. */
export interface Row { url: string; name: string; scenes: number; label: string; tone: Tone; note: string; detail?: string }
export interface Message { title: string; text: string }

export const DELETE_WORD = 'DELETE';
export const TRASH_DAYS = 30;

/** Shown in the dialog while "Also delete exported files" is ticked. */
export const FILES_WARNING = `Undo does not bring exported files back. They are moved into the removal backup folder and kept there for ${TRASH_DAYS} days.`;
/** Added wherever Undo is offered after exported files were deleted. */
export const EXPORTS_NOT_RESTORED = `Exported files are not brought back by Undo. They are kept in the backup folder for ${TRASH_DAYS} days.`;

/** What Undo offers after a removal; says so when exported files went too. */
export function undoOffer(o: { all: boolean; removed: number; exportsRemoved: number }): string {
  const what = o.all ? 'your library' : o.removed === 1 ? 'the studio' : 'the studios';
  const base = `Changed your mind? Undo brings back ${what} for the next ${TRASH_DAYS} days.`;
  return o.exportsRemoved > 0 ? `${base} ${EXPORTS_NOT_RESTORED}` : base;
}

/** One plain line about backups fss deleted for being old; '' when none were. */
export function sweptLine(swept: string[] | null | undefined): string {
  const n = swept?.length ?? 0;
  return n ? `${plural(n, 'removal backup', 'removal backups')} older than ${TRASH_DAYS} days ${n === 1 ? 'was' : 'were'} deleted to free space.` : '';
}

export const plural = (n: number, one: string, many: string) => `${n.toLocaleString('en-US')} ${n === 1 ? one : many}`;
export const studios = (n: number) => plural(n, 'studio', 'studios');
export const scenes = (n: number) => plural(n, 'scene', 'scenes');

export function formatBytes(n: number): string {
  if (n < 1000) return `${n} bytes`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1000;
  let i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return `${v >= 100 ? Math.round(v) : v.toFixed(1)} ${units[i]}`;
}

/** Why removing is not possible right now, in plain words; '' when it is. */
export function removeLock(s: { supported: boolean; scrapeActive: boolean; removalBusy: boolean }, inSettings = false): string {
  if (!s.supported) return inSettings ? 'This version of fss cannot remove studios.' : 'This version of fss cannot remove studios. Update fss in Settings to use this.';
  if (s.scrapeActive) return 'An update is running. You can remove studios when it has finished.';
  if (s.removalBusy) return 'Studios are being removed or brought back. Wait for that to finish.';
  return '';
}

/** Why a scrape cannot start while a removal or undo runs. */
export const SCRAPE_BLOCKED = 'Studios are being removed or brought back. Updates can start when that has finished.';

export const deleteTyped = (typed: string) => typed.trim() === DELETE_WORD;

/** A studio holding only an unfinished-download marker: forgetting it just clears the marker. */
const isMark = (status: string) => status === 'would_clear_mark' || status === 'mark_cleared';

const label = (s: { name?: string; url: string }) => s.name?.trim() || s.url;

export interface Confirmation {
  all: boolean;
  /** What fss would remove, as its dry run reported it. */
  rows: Row[];
  /** The studios the apply call names: those the dry run would remove or whose marker it would clear. */
  targets: string[];
  /** Studios that will be removed; markers are counted apart. */
  studios: number;
  /** Studios that hold only a leftover marker, which is cleared. */
  marks: number;
  scenes: number;
  exports: number;
  notFound: number;
  /** The copy --all keeps of the database. */
  copyBytes: number | null;
  freeBytes: number | null;
  /** Nothing the dry run listed needs removing or clearing: there is nothing to confirm. */
  nothing: boolean;
}

const MARK_NOTE = 'Nothing is stored for it. An unfinished-download marker will be cleared.';

export function confirmationOf(o: Outcome, all: boolean): Confirmation {
  const list = o.result.studios ?? [];
  const rows: Row[] = list.map((s) => s.status === 'not_found'
    ? { url: s.url, name: label({ name: s.name, url: s.input || s.url }), scenes: 0, label: 'Not in your library', tone: 'neutral', note: '' }
    : s.status === 'would_clear_mark'
      ? { url: s.url, name: label({ name: s.name, url: s.input || s.url }), scenes: 0, label: 'Leftover marker', tone: 'neutral', note: MARK_NOTE }
      : { url: s.url, name: label(s), scenes: s.scenes, label: scenes(s.scenes), tone: 'neutral', note: '' });
  const removes = list.filter((s) => s.status === 'would_remove').map((s) => s.url);
  const marks = list.filter((s) => s.status === 'would_clear_mark').map((s) => s.url);
  // A marker-only studio must be named too, or a call that lists URLs would leave its marker behind.
  const targets = [...removes, ...marks];
  const db = o.result.database;
  return {
    all, rows, targets,
    studios: removes.length,
    marks: marks.length,
    scenes: o.result.totals?.scenes ?? 0,
    exports: o.result.totals?.exports ?? 0,
    notFound: list.filter((s) => s.status === 'not_found').length,
    copyBytes: db ? db.bytes : null,
    freeBytes: db ? db.freeBytes : null,
    nothing: targets.length === 0
  };
}

/** The headline of the confirmation dialog. */
export function confirmText(c: Confirmation): string {
  if (c.nothing) return c.all ? 'Your library is already empty. There is nothing to remove.' : 'None of these studios are in your library any more. There is nothing to remove.';
  if (c.studios === 0) return `No studio is removed. ${plural(c.marks, 'leftover marker', 'leftover markers')} will be cleared.`;
  const what = `${studios(c.studios)} and ${scenes(c.scenes)}`;
  if (c.marks) return `${c.all ? `This removes every studio in your library: ${what}.` : `This removes ${what} from your library.`} ${plural(c.marks, 'leftover marker', 'leftover markers')} will be cleared too.`;
  return c.all ? `This removes every studio in your library: ${what}.` : `This removes ${what} from your library.`;
}

/** The remove button is enabled only for a fresh dry run with something in it, and for the whole
 *  library only once DELETE is typed. */
export function canConfirm(s: { confirmation: Confirmation | null; typed: string; busy: boolean }): boolean {
  const c = s.confirmation;
  if (!c || c.nothing || s.busy) return false;
  return !c.all || deleteTyped(s.typed);
}

export interface RemovalResult {
  rows: Row[];
  removed: number;
  notFound: number;
  failed: number;
  /** Leftover markers cleared; not studios, so never part of `removed`. */
  cleared: number;
  /** Removed although not in what was confirmed (the library changed in between). */
  extra: number;
  trashName: string;
  headline: string;
  tone: Tone;
  notes: string[];
  /** Exported files fss moved into the backup folder. */
  exportsRemoved: number;
  /** fss's own text for the Details area. */
  details: string;
}

/** Per-studio outcome of an apply, against what the user confirmed. */
export function removalResultOf(confirmed: string[], o: Outcome, all: boolean): RemovalResult {
  const list = o.result.studios ?? [];
  const seen = new Set(list.map((s) => s.url));
  const rows: Row[] = list.map((s) => {
    const base = { url: s.url, name: label({ name: s.name, url: s.input || s.url }), scenes: s.scenes };
    switch (s.status) {
      case 'removed': return { ...base, label: 'Removed', tone: 'success', note: '' };
      case 'not_found': return { ...base, label: 'Not in your library', tone: 'neutral', note: '' };
      case 'mark_cleared': return { ...base, label: 'Marker cleared', tone: 'neutral', note: 'Nothing was stored for it. Its unfinished-download marker was cleared.' };
      case 'partly_removed': return { ...base, label: 'Not fully removed', tone: 'danger', note: 'Part of this studio could not be removed. A backup was made first, so Undo removal can bring it back.', detail: s.error };
      default: return { ...base, label: 'Not removed', tone: 'warning', note: 'Still in your library.' };
    }
  });
  if (all) {
    for (const url of confirmed) {
      if (!seen.has(url)) rows.push({ url, name: url, scenes: 0, label: 'Not in your library', tone: 'neutral', note: '' });
    }
  }
  const confirmedSet = new Set(confirmed);
  const removed = list.filter((s) => s.status === 'removed').length;
  const notFound = rows.filter((r) => r.label === 'Not in your library').length;
  const cleared = list.filter((s) => s.status === 'mark_cleared').length;
  const failed = list.filter((s) => s.status !== 'removed' && s.status !== 'not_found' && !isMark(s.status)).length;
  const extra = list.filter((s) => s.status === 'removed' && !confirmedSet.has(s.url)).length;

  let headline = removed ? `Removed ${studios(removed)} from your library.` : cleared ? `No studio was removed. ${plural(cleared, 'leftover marker was', 'leftover markers were')} cleared.` : 'Nothing was removed.';
  if (all && removed && !failed) headline = 'Your library was cleared.';
  const notes: string[] = [];
  if (notFound) notes.push(`${plural(notFound, 'studio was', 'studios were')} no longer in your library.`);
  if (removed && cleared) notes.push(`${plural(cleared, 'leftover marker was', 'leftover markers were')} cleared too.`);
  if (failed) notes.push(`${plural(failed, 'studio', 'studios')} could not be removed.`);
  if (extra) notes.push(`${plural(extra, 'studio', 'studios')} added after you confirmed ${extra === 1 ? 'was' : 'were'} removed too.`);
  const db = o.result.database;
  if (db?.reclaimError) notes.push('The library file could not be made smaller. Everything else worked.');
  const details = sweptLine(o.result.swept);
  return {
    rows, removed, notFound, failed, cleared, extra, trashName: o.trashName, headline, notes, details,
    exportsRemoved: o.result.applied ? o.result.totals?.exports ?? 0 : 0,
    tone: failed || o.error ? 'warning' : removed || cleared ? 'success' : 'neutral'
  };
}

export interface UndoResult { rows: Row[]; restored: number; skipped: number; failed: number; headline: string; notes: string[]; tone: Tone }

export function undoResultOf(o: Outcome): UndoResult {
  const list = o.result.restore?.studios ?? [];
  const rows: Row[] = list.map((s) => {
    const base = { url: s.url, name: label(s), scenes: s.scenes };
    switch (s.status) {
      case 'restored': return { ...base, label: 'Brought back', tone: 'success', note: '', detail: s.warning };
      // fss gives no reason code, only prose with commands and paths: it goes under Details.
      case 'skipped': return { ...base, label: 'Left as it is', tone: 'neutral', note: 'Not brought back. It may already be in your library, or it may have changed since it was removed.', detail: s.reason };
      case 'failed': return { ...base, label: 'Could not be brought back', tone: 'danger', note: 'Nothing of it was added to your library.', detail: s.error };
      default: return { ...base, label: 'Not brought back', tone: 'warning', note: '' };
    }
  });
  const restored = list.filter((s) => s.status === 'restored').length;
  const skipped = list.filter((s) => s.status === 'skipped').length;
  const failed = list.length - restored - skipped;
  let headline = 'Nothing was brought back.';
  if (restored && restored === list.length) headline = `Brought back ${studios(restored)}.`;
  else if (restored) headline = `Brought back ${restored.toLocaleString('en-US')} of ${studios(list.length)}.`;
  const notes: string[] = [];
  if (skipped) notes.push(`${plural(skipped, 'studio was', 'studios were')} left as ${skipped === 1 ? 'it is' : 'they are'}. Details are under ${skipped === 1 ? 'it' : 'each one'}.`);
  if (failed) notes.push(`${plural(failed, 'studio', 'studios')} could not be brought back.`);
  return { rows, restored, skipped, failed, headline, notes, tone: failed || o.error || (skipped && restored) ? 'warning' : restored ? 'success' : 'neutral' };
}

export type Step = 'preview' | 'remove' | 'undo';

/** What happened and what the user can do, for a failure fss reported or one with no answer at all.
 *  null when the outcome itself says everything (some studios not found, say). */
export function failureOf(step: Step, o: Outcome | null, err: ErrorShape | null, trashName = ''): Message | null {
  const code = o?.code ?? '';
  const reason = o?.reason ?? '';
  const trash = !!o?.trashName;
  if (o && !o.error) return null;
  if (!o && err) {
    if (err.kind === 'busy' || err.code === 'too_many_studios' || err.code === 'not_set_up') return { title: 'Not now', text: err.message };
    if (step === 'preview') return { title: 'Could not check your library', text: 'fss did not answer as expected. Nothing was changed. Please try again.' };
    if (step === 'undo') return { title: 'Bringing studios back did not finish', text: 'Check your library, then try Undo removal again. Studios that are back already are left as they are.' };
    return {
      title: 'The removal did not finish',
      text: 'The app could not tell how far it got. Check your library. Anything that was removed can be brought back with Undo last removal, in Settings under Danger zone.'
    };
  }
  if (!o) return null;
  if (code === 'refused') {
    switch (reason) {
      case 'insufficient_space': {
        const db = o.result.database;
        const need = db ? ` It needs about ${formatBytes(db.bytes)}${db.freeBytes != null ? `, and ${formatBytes(db.freeBytes)} is free` : ''}.` : '';
        return { title: 'Not enough disk space', text: `There is not enough free disk space for the backup copy of your library, so nothing was removed.${need} Free up some space and try again.` };
      }
      case 'not_confirmed':
        return { title: 'Nothing was removed', text: 'fss asked for a confirmation it did not get. Please try again.' };
      case 'other_store':
        return { title: 'This removal belongs to another library', text: 'It was made while fss used a different library, so it cannot be brought back here. Nothing was changed.' };
    }
    return { title: 'Nothing was changed', text: 'fss stopped before changing anything.' };
  }
  if (code === 'interrupted') {
    return step === 'undo'
      ? { title: 'Bringing studios back was stopped', text: 'Studios already back stay in your library. Try Undo removal again for the rest.' }
      : { title: 'The removal was stopped', text: 'Each studio is either removed or still in your library. Removed studios can be brought back with Undo removal.' };
  }
  if (code === 'invalid_args') {
    if (step === 'undo') {
      const gone = !(o.result.restore?.available ?? []).some((t) => t.name === trashName);
      return gone
        ? { title: 'This can no longer be undone', text: `The backup of these studios is gone. fss deletes backups after ${TRASH_DAYS} days.` }
        : { title: 'This could not be undone', text: 'fss could not use the backup of these studios. Nothing was changed.' };
    }
    // None of the studios named is there, or the library is empty: the confirmation says so.
    if ((o.result.studios ?? []).length && (o.result.totals?.studios ?? 0) === 0) return null;
    if (o.result.all && o.result.store?.kind && !(o.result.studios ?? []).length) return null;
  }
  if (step === 'remove' && trash) return { title: 'Something went wrong', text: 'Not every studio could be removed. Those that were can be brought back with Undo removal.' };
  if (step === 'undo') return { title: 'Something went wrong', text: 'Not every studio could be brought back. Studios that are back stay in your library.' };
  return { title: 'Something went wrong', text: step === 'preview' ? 'fss could not check your library. Nothing was changed.' : 'Nothing was removed.' };
}

/** The Danger zone's line about the newest backup. `list` is what fss reported a restore would do. */
export function lastRemovalText(t: FTrash, restorable: number, when: string, list: FRestored[] = []): string {
  const what = t.all ? `the whole library (${studios(t.studios)}, ${scenes(t.scenes)})` : `${studios(t.studios)} (${scenes(t.scenes)})`;
  const base = `Removed ${when}: ${what}.`;
  if (restorable === 0) {
    const skipped = list.filter((s) => s.status === 'skipped').length;
    return skipped
      ? `${base} Undo has nothing to bring back: fss skipped ${plural(skipped, 'studio', 'studios')}, which may already be in your library.`
      : `${base} Undo has nothing to bring back.`;
  }
  if (restorable < t.studios) return `${base} ${studios(restorable)} can be brought back.`;
  return base;
}

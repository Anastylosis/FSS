// The export-folder prompt: when it shows, what it holds back, and its words. No runtime
// imports, so `npm test` loads it in Node.

export interface FolderState {
  exists: boolean;
  unreadable: boolean;
  exportFolder: { ready: boolean; value: string; suggested: string; updatesHeld: boolean };
}

export const FOLDER_TITLE = 'Exported files need a folder';
export const UPDATES_HELD = 'Updates are paused until you choose a folder for exported files.';
export const FILES_HELD = 'Choose a folder for exported files first. Until then they cannot be deleted from here.';

/** A relative or missing export folder follows wherever the app was started from. */
export function folderNeeded(s: FolderState | null | undefined): boolean {
  return !!s && s.exists && !s.unreadable && !s.exportFolder.ready;
}

export function updatesHeld(s: FolderState | null | undefined): boolean {
  return folderNeeded(s) && !!s?.exportFolder.updatesHeld;
}

/** What waits for the folder, in one plain sentence. */
export function heldWhat(s: FolderState): string {
  return s.exportFolder.updatesHeld
    ? 'Updates, importing studio files and deleting exported files are paused until you choose one.'
    : 'Importing studio files and deleting exported files are paused until you choose one.';
}

export const FOLDER_BODY = 'FSS saves studio files, JSON or CSV, in a folder on this computer. Yours is not set to a fixed place yet.';

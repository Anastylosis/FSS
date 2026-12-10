// Whether the app opens on first run, derived from fss's config on every start. The only
// thing remembered by the app itself is the "Not now" answer.
import { toBridgeError, type BridgeError } from './api';
import { folderNeeded, libraryHeld, updatesHeld } from './exportFolderModel';
import { realSetupDriver, type LibrarySettings, type SetupDriver } from './api/setup';

/** What first run shows; null lets the normal screens through. */
export type Gate = 'new' | 'choose' | 'unreadable' | 'import' | null;

class SetupStore {
  state = $state<LibrarySettings | null>(null);
  loading = $state(false);
  error = $state<BridgeError | null>(null);
  /** Opened on purpose from the Library or Settings, past a "Not now". */
  asked = $state<'choose' | 'import' | null>(null);
  /** The import check follows "Use a database": finding nothing then needs no message. */
  afterChoice = false;
  driver: SetupDriver = realSetupDriver;

  get gate(): Gate {
    const s = this.state;
    if (this.asked === 'import' && s?.step === 'ready') return 'import';
    if (!s) return null;
    if (s.step === 'new') return 'new';
    if (s.step === 'unreadable') return 'unreadable';
    if (s.step === 'choose' && (!s.notNow || this.asked === 'choose')) return 'choose';
    return null;
  }

  /** The library cannot be listed until a database is configured. */
  get notSetUp() {
    return this.state?.step === 'choose';
  }

  /** Exported files have no fixed folder yet: updates, import and deleting files wait. */
  get folderPrompt() { return folderNeeded(this.state); }
  get updatesHeld() { return updatesHeld(this.state); }
  /** db in the settings file is a relative path: everything that uses the library waits. */
  get libraryHeld() { return libraryHeld(this.state); }

  /** The folder picker, then `fss config set out_dir`. Returns false when cancelled. */
  async chooseExportFolder(title = 'Choose a folder for exported files'): Promise<boolean> {
    const dir = await this.driver.chooseFolder(title);
    if (!dir) return false;
    await this.saveExportFolder(dir);
    return true;
  }

  async saveExportFolder(dir: string): Promise<void> {
    this.state = await this.driver.setExportFolder(dir);
  }

  useDriver(d: SetupDriver | null) {
    this.driver = d ?? realSetupDriver;
  }

  async load(): Promise<void> {
    this.loading = true;
    try {
      this.state = await this.driver.libraryState();
      this.error = null;
    } catch (e) {
      // Not knowing must not lock the app: the screens report their own errors.
      this.error = toBridgeError(e);
    } finally {
      this.loading = false;
    }
  }

  open(what: 'choose' | 'import') {
    this.asked = what;
  }

  close() {
    this.asked = null;
    this.afterChoice = false;
  }
}

export const setup = new SetupStore();

// The quit guard: the window asked to close while something runs. The backend keeps the
// window open and sends this request; the dialog asks, and only "Quit anyway" closes it.
import { confirmQuit, onCloseRequested } from './api';
import type { Activity } from './quitModel';
import { scrape } from './scrape.svelte';

class QuitGuard {
  activity = $state<Activity | null>(null);
  #confirm: () => Promise<void> = confirmQuit;
  #listening = false;

  get open() { return this.activity !== null; }

  listen() {
    if (this.#listening) return;
    this.#listening = true;
    onCloseRequested((a) => this.request(a));
  }

  request(a: Activity) {
    this.activity = a;
  }

  keepWorking() {
    this.activity = null;
  }

  /** Stops the update of studios and stays open, so the user can quit when it has ended. */
  async stopUpdate() {
    this.activity = null;
    await scrape.stop();
  }

  async quit() {
    await this.#confirm();
    this.activity = null;
  }

  /** Dev demo only: the window does not really close. */
  useConfirm(f: (() => Promise<void>) | null) {
    this.#confirm = f ?? confirmQuit;
  }
}

export const quitGuard = new QuitGuard();

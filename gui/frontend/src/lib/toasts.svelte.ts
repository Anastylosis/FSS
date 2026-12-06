export type ToastKind = 'info' | 'success' | 'error';

export interface ToastItem {
  id: number;
  message: string;
  kind: ToastKind;
  action?: { label: string; run: () => void };
  timeout: number;
}

let next = 1;

class Toasts {
  items = $state<ToastItem[]>([]);

  /** Toasts with an action stay longer so Undo is reachable. */
  push(message: string, opts: { kind?: ToastKind; action?: ToastItem['action']; timeout?: number } = {}): number {
    const id = next++;
    const timeout = opts.timeout ?? (opts.action ? 10000 : 5000);
    this.items.push({ id, message, kind: opts.kind ?? 'info', action: opts.action, timeout });
    return id;
  }

  dismiss(id: number) {
    this.items = this.items.filter((t) => t.id !== id);
  }
}

export const toasts = new Toasts();

// Error helpers with no runtime imports, so `npm test` can load them in Node.

/** Mirrors internal/bridge/errors.go. */
export interface BridgeErrorShape {
  kind: string;
  code: string;
  message: string;
  detail: string;
}

function isShape(x: unknown): x is BridgeErrorShape {
  return !!x && typeof x === 'object' && !(x instanceof Error) &&
    typeof (x as BridgeErrorShape).kind === 'string' && typeof (x as BridgeErrorShape).message === 'string';
}

function fill(x: BridgeErrorShape): BridgeErrorShape {
  return { kind: x.kind, code: x.code ?? '', message: x.message, detail: x.detail ?? '' };
}

/** Normalises any rejection to the bridge's error shape; an already normalised one comes back unchanged. */
export function toBridgeError(e: unknown): BridgeErrorShape {
  if (isShape(e)) return fill(e);
  const cause = (e as { cause?: unknown } | null)?.cause;
  if (isShape(cause)) return fill(cause);
  const message = e instanceof Error ? e.message : typeof e === 'string' ? e : '';
  return { kind: 'internal', code: '', message: 'Something went wrong inside the app.', detail: message };
}

// fss's own codes (docs/json-output.md): their messages are command-line prose.
const FSS_CODES: Record<string, string> = {
  config: 'fss could not read its settings file. Open it from Settings to check it.',
  transport: 'The site could not be reached. Check your internet connection and try again.',
  parse: 'The site answered in a way fss did not understand. It may have changed.',
  unsupported_url: 'This address is not supported.',
  refused: 'fss stopped before changing anything.',
  interrupted: 'This was stopped before it finished.',
  stash_unreachable: 'Stash could not be reached.',
  invalid_args: 'fss could not do that.',
  error: 'fss could not do that.'
};

/** Words for people; the raw text goes in a Details panel (errorDetail). */
export function errorText(e: BridgeErrorShape): string {
  if (e.kind === 'command' && (e.code in FSS_CODES || e.code === '')) return FSS_CODES[e.code] ?? FSS_CODES.error;
  return e.message || 'Something went wrong inside the app.';
}

/** Everything known about the error, for a Details panel. */
export function errorDetail(e: BridgeErrorShape): string {
  return [`${e.kind}${e.code ? ` / ${e.code}` : ''}`, e.message, e.detail].filter(Boolean).join('\n');
}

/** No database is configured, so there is no library to read yet. */
export const isNotSetUp = (e: BridgeErrorShape) => e.kind === 'command' && e.code === 'not_set_up';

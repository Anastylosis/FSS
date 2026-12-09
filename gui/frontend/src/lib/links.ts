// The one check for an address that came from a site or from fss's output. Pure, so
// `npm test` loads it in Node.

/** The address to open, or null: only http and https, a parseable address with a host,
 *  and no spaces or control characters. */
export function webUrl(raw: string | null | undefined): string | null {
  if (!raw || !/^https?:\/\/[^/?#\\]/i.test(raw) || /[\s\u0000-\u001f\u007f]/.test(raw)) return null;
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return null;
  }
  if ((u.protocol !== 'http:' && u.protocol !== 'https:') || !u.hostname) return null;
  return u.href;
}

export const isWebUrl = (raw: string | null | undefined): boolean => webUrl(raw) !== null;

// Every time and date the app shows, formatted in English like the rest of the text,
// whatever language the computer is set to. No runtime imports, so `npm test` loads it.

export const TIME_LOCALE = 'en';

const rtf = new Intl.RelativeTimeFormat(TIME_LOCALE, { numeric: 'auto' });
const DAY = 86_400_000;

export function relativeTime(iso: string, now = Date.now()): string {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return '';
  const diff = t - now;
  const abs = Math.abs(diff);
  if (abs < 60_000) return 'just now';
  if (abs < 3_600_000) return rtf.format(Math.round(diff / 60_000), 'minute');
  if (abs < DAY) return rtf.format(Math.round(diff / 3_600_000), 'hour');
  if (abs < 30 * DAY) return rtf.format(Math.round(diff / DAY), 'day');
  if (abs < 365 * DAY) return rtf.format(Math.round(diff / (30 * DAY)), 'month');
  return rtf.format(Math.round(diff / (365 * DAY)), 'year');
}

/** "Dec 6, 2026, 10:15 AM" in the computer's time zone. */
export function exactTime(iso: string): string {
  const t = Date.parse(iso);
  return Number.isNaN(t) ? '' : new Date(t).toLocaleString(TIME_LOCALE, { dateStyle: 'medium', timeStyle: 'short' });
}

/** Scene dates are calendar days stored at midnight UTC, so they are shown in UTC. */
export function sceneDate(iso?: string | null): string {
  if (!iso) return '';
  const t = Date.parse(iso);
  return Number.isNaN(t) ? '' : new Date(t).toLocaleDateString(TIME_LOCALE, { dateStyle: 'medium', timeZone: 'UTC' });
}

/** "December 6, 2026" in the computer's time zone; '' when the text is not a time. */
export function longDate(iso: string): string {
  const t = Date.parse(iso);
  return Number.isNaN(t) ? '' : new Date(t).toLocaleDateString(TIME_LOCALE, { day: 'numeric', month: 'long', year: 'numeric' });
}

/** "on December 6, 2026 at 10:15 AM"; "earlier" when the text is not a time. */
export function onDateAt(iso: string): string {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return 'earlier';
  const d = new Date(t);
  return `on ${longDate(iso)} at ${d.toLocaleTimeString(TIME_LOCALE, { hour: 'numeric', minute: '2-digit' })}`;
}

/** A calendar day written "2026-11-20" as "November 20, 2026"; anything else unchanged. */
export function calendarDay(d: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(d);
  if (!m) return d;
  return new Date(Date.UTC(+m[1], +m[2] - 1, +m[3])).toLocaleDateString(TIME_LOCALE, { day: 'numeric', month: 'long', year: 'numeric', timeZone: 'UTC' });
}

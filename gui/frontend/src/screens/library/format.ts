export { exactTime, relativeTime, sceneDate } from '../../lib/timeFormat';

export function duration(seconds?: number): string {
  if (!seconds || seconds <= 0) return '';
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = seconds % 60;
  const two = (n: number) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${two(m)}:${two(s)}` : `${m}:${two(s)}`;
}

export function money(amount: number | undefined, currency?: string): string {
  if (amount === undefined) return '';
  try {
    if (currency && /^[A-Za-z]{3}$/.test(currency)) {
      return new Intl.NumberFormat(undefined, { style: 'currency', currency: currency.toUpperCase() }).format(amount);
    }
  } catch {
    // not a currency code the runtime knows
  }
  const n = new Intl.NumberFormat(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(amount);
  return currency ? `${n} ${currency}` : n;
}

export function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

export function studioTitle(s: { name?: string; url: string }): string {
  return s.name?.trim() || hostOf(s.url);
}

import { getLanguage, intlLocale } from "./i18n";

// 24-hour clocks in both languages; en-US would render AM/PM.
const timeLocale = () => (getLanguage() === "cs" ? "cs-CZ" : "en-GB");

const nf = () => new Intl.NumberFormat(intlLocale());

/** The viewer's preferred IANA zone from /v1/me/preferences; undefined = browser zone. */
let displayTimeZone: string | undefined;
export function setDisplayTimeZone(tz: string): void {
  displayTimeZone = tz === "" ? undefined : tz;
}

export const formatNumber = (n: number) => nf().format(n);

/** Facet counts are exact up to 10,000 and "10,000+" past that; the API caps counts at 10001. */
export const formatFacetCount = (n: number) => (n > 10000 ? "10,000+" : nf().format(n));

/** 0.0112 -> "1.1", 0.0002 -> "0.02": enough digits to show a non-zero rate. */
export function formatPercent(fraction: number): string {
  const p = fraction * 100;
  if (p === 0) return "0";
  if (p >= 10) return p.toFixed(1).replace(/\.0$/, "");
  if (p >= 0.1) return p.toFixed(1);
  return p.toFixed(2);
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

/** "just now", "40 s ago", "2 h ago", "in 3 d", "Nov 28" for anything more than a week away. */
export function formatRelative(iso: string, now = Date.now()): string {
  const s = Math.round((now - new Date(iso).getTime()) / 1000);
  const a = Math.abs(s);
  if (a < 10) return getLanguage() === "cs" ? "právě teď" : "just now";
  if (a >= 7 * 86400) return new Date(iso).toLocaleDateString(intlLocale(), { month: "short", day: "numeric", timeZone: displayTimeZone });
  const v = a < 60 ? `${a} s` : a < 3600 ? `${Math.floor(a / 60)} min` : a < 86400 ? `${Math.floor(a / 3600)} h` : `${Math.floor(a / 86400)} d`;
  if (getLanguage() === "cs") return s > 0 ? `za ${v}` : `před ${v}`;
  return s > 0 ? `${v} ago` : `in ${v}`;
}

/** Seconds until `iso` as "4d 21h", "3h 12m" or "9m". Negative durations read as "now". */
export function formatCountdown(iso: string, now = Date.now()): string {
  const s = Math.max(0, Math.floor((new Date(iso).getTime() - now) / 1000));
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

export const formatTime = (iso: string) =>
  new Date(iso).toLocaleTimeString(timeLocale(), { hour: "2-digit", minute: "2-digit", second: "2-digit", timeZone: displayTimeZone });

export const formatHour = (iso: string) =>
  new Date(iso).toLocaleTimeString(timeLocale(), { hour: "2-digit", minute: "2-digit", timeZone: displayTimeZone });

export const formatDateTime = (iso: string) =>
  new Date(iso).toLocaleString(timeLocale(), { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", second: "2-digit", timeZone: displayTimeZone });

/** "30 days" while the body is stored, "Removed" after the sweeper nulls it. */
export function formatRetention(days: number | null | undefined, present: boolean | undefined): string {
  const cs = getLanguage() === "cs";
  if (present === false) return cs ? "Odstraněno" : "Removed";
  if (days == null) return "—";
  if (cs) return days === 1 ? "1 den" : `${days} ${days >= 2 && days <= 4 ? "dny" : "dní"}`;
  return `${days} ${days === 1 ? "day" : "days"}`;
}

/** "Billing <billing@acme.test>" -> "billing@acme.test" */
export function addressOf(s: string): string {
  const m = /<([^>]+)>/.exec(s);
  return (m?.[1] ?? s).trim();
}

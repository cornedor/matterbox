// Dates, sizes and names as text. Times are milliseconds since 1970, or an ISO string from Go.
const TIME = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
const DM = new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short' });
const DMY = new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
const DAY = new Intl.DateTimeFormat(undefined, { weekday: 'long', day: 'numeric', month: 'long' });
const DAYY = new Intl.DateTimeFormat(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
const FULL = new Intl.DateTimeFormat(undefined, { dateStyle: 'full', timeStyle: 'medium' });

export const date = t => (!t || String(t).startsWith('0001-') ? null : new Date(t));
export const time = t => (date(t) ? TIME.format(date(t)) : '');
export const full = t => (date(t) ? FULL.format(date(t)) : '');
const isThisYear = d => d.getFullYear() === new Date().getFullYear();
export const dayKey = t => { const d = new Date(t); return d.getFullYear() * 10000 + d.getMonth() * 100 + d.getDate(); };
export function dayName(t) {
  const d = new Date(t), y = new Date();
  if (dayKey(d) === dayKey(y)) return 'Today';
  y.setDate(y.getDate() - 1);
  if (dayKey(d) === dayKey(y)) return 'Yesterday';
  return (isThisYear(d) ? DAY : DAYY).format(d);
}
// shortTime is 14:05 today, else the day.
export function shortTime(t) {
  const d = date(t);
  if (!d) return '';
  return dayKey(d) === dayKey(Date.now()) ? TIME.format(d) : (isThisYear(d) ? DM : DMY).format(d);
}
export const dateTime = t => { const d = date(t); return d ? shortTime(d) + (dayKey(d) === dayKey(Date.now()) ? '' : ' ' + TIME.format(d)) : ''; };
export function ago(t) {
  const d = date(t);
  if (!d) return '';
  const s = Math.max(0, Math.round((Date.now() - d) / 1000));
  if (s < 45) return 'just now';
  if (s < 3600) return Math.round(s / 60) + 'm ago';
  if (s < 86400) return Math.round(s / 3600) + 'h ago';
  if (s < 7 * 86400) return Math.round(s / 86400) + 'd ago';
  return (isThisYear(d) ? DM : DMY).format(d);
}
export function duration(sec) {
  const s = Math.round(sec), min = Math.floor(s / 60), hr = Math.floor(min / 60);
  if (hr) return hr + 'h ' + (min % 60) + 'm';
  return min ? min + 'm ' + (s % 60) + 's' : s + 's';
}
export function bytes(n) {
  const units = ['B', 'kB', 'MB', 'GB'];
  let i = 0;
  while (n >= 1000 && i < units.length - 1) { n /= 1000; i++; }
  return (i && n < 10 ? n.toFixed(1) : Math.round(n)) + ' ' + units[i];
}
export const initials = n => (n || '?').replace(/[^\p{L}\p{N} ._-]/gu, '').split(/[\s._-]+/).filter(Boolean).slice(0, 2).map(w => w[0]).join('').toUpperCase() || '?';
// Stable hue from a string, for avatars.
export function hue(s) { let v = 0; for (let i = 0; i < s.length; i++) v = (v * 31 + s.charCodeAt(i)) % 360; return v; }
export const plural = (n, w) => n + ' ' + (n === 1 ? w : w.endsWith('ply') ? w.slice(0, -1) + 'ies' : w + 's');

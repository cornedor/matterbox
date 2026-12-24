// Sizes the UI is laid out in. Everything in CSS is rem (html font-size = --fs), so JS that needs
// pixels (virtual lists, roadmap geometry) asks here and re-lays-out on onChange().
// remPx()        the root font size in px
// beforeChange(fn)  runs before such a change, to measure what must stay in place
// onChange(fn)   density, font size, font or line-height changed; returns an unsubscribe
const root = document.documentElement;
const subs = new Set(), before = new Set();
export const remPx = () => parseFloat(getComputedStyle(root).fontSize) || 14;
export const beforeChange = fn => { before.add(fn); return () => before.delete(fn); };
export function changing() { for (const fn of [...before]) fn(); }
export const onChange = fn => { subs.add(fn); return () => subs.delete(fn); };
export function changed(kind) { for (const fn of [...subs]) { try { fn(kind); } catch (e) { console.error('metrics', e); } } }
// The phone breakpoint swaps the density's size (css/mobile.css).
try { matchMedia('(max-width: 700px)').addEventListener('change', () => changed('breakpoint')); } catch (e) { /* ignore */ }

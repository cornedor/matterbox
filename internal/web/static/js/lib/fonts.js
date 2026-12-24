// Fonts: a UI face and a monospace face, applied as --font-ui / --font-mono on <html> (css/base.css uses only those).
// Prefs (app.prefs, mirrored in localStorage as mb:p:<name>; boot.js applies the resolved result before first paint):
//   font.ui / font.mono            preset id ('system', 'inter', …), or 'custom'
//   font.ui.custom / font.mono.custom   any CSS font-family list for 'custom', e.g. 'Berkeley Mono', "Iosevka"
//   font.ligatures                 'on' (default) | 'off'   (font-variant-ligatures in code)
//   font.lh                        line height multiplier, '' = 1.45
import { T } from './i18n.js';
import { changing } from './metrics.js';
export const SYS_UI = 'system-ui, -apple-system, "Segoe UI", Roboto, sans-serif';
export const SYS_MONO = 'ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace';
const p = (id, name, note = '') => ({ id, name, note, stack: '"' + name + '", ' });
export const uiPresets = [
  { id: 'system', name: T('System UI'), stack: '' },
  p('inter', 'Inter', T('neutral, tall x-height')), p('plex-sans', 'IBM Plex Sans'), p('atkinson', 'Atkinson Hyperlegible Next', T('built for legibility')),
  p('source-sans', 'Source Sans 3'), p('lexend', 'Lexend', T('easier reading')),
];
export const monoPresets = [
  { id: 'system', name: T('System mono'), stack: '' },
  p('jetbrains', 'JetBrains Mono', T('ligatures')), p('fira', 'Fira Code', T('ligatures')), p('cascadia', 'Cascadia Code', T('ligatures')),
  p('plex-mono', 'IBM Plex Mono'), p('source-code', 'Source Code Pro'),
];
const ROLES = { ui: { presets: uiPresets, sys: SYS_UI }, mono: { presets: monoPresets, sys: SYS_MONO } };
const root = document.documentElement;
let prefs = null; // app.prefs once attached
const listeners = new Set();

const ls = {
  get: k => { try { return localStorage.getItem('mb:p:' + k) || ''; } catch (e) { return ''; } },
  set: (k, v) => { try { v ? localStorage.setItem('mb:p:' + k, v) : localStorage.removeItem('mb:p:' + k); } catch (e) { /* ignore */ } },
};
const get = k => ls.get(k);
function set(k, v) { ls.set(k, v); if (prefs) prefs.set(k, v); }

// A user-typed family list goes into a CSS variable only if it cannot break out of the declaration.
export const validFamily = s => !!s && s.length <= 200 && !/[;{}<>\\@]|url\(|\/\*|expression/i.test(s);

export function stack(role) {
  const r = ROLES[role], id = get('font.' + role) || 'system';
  if (id === 'custom') { const c = get('font.' + role + '.custom').trim(); return validFamily(c) ? c + ', ' + r.sys : r.sys; }
  const pr = r.presets.find(x => x.id === id);
  return pr && pr.stack ? pr.stack + r.sys : r.sys;
}
export const uiStack = () => stack('ui');
export const monoStack = () => stack('mono');
export const ligatures = () => get('font.ligatures') !== 'off';
export const lineHeight = () => Number(get('font.lh')) || 0;

// The stack of a preset for previews: "Inter", system-ui…
export const presetStack = (role, pr) => (pr.stack ? pr.stack + ROLES[role].sys : ROLES[role].sys);

export function apply() {
  changing();
  const s = root.style, ui = uiStack(), mono = monoStack(), lig = ligatures(), lh = lineHeight();
  s.setProperty('--font-ui', ui); s.setProperty('--font-mono', mono);
  s.setProperty('--lig', lig ? 'normal' : 'none');
  if (lh) s.setProperty('--lh', String(lh)); else s.removeProperty('--lh');
  try { localStorage.setItem('mb:fontcss', JSON.stringify({ ui, mono, lig: lig ? '' : 'none', lh: lh || '' })); } catch (e) { /* ignore */ }
  for (const fn of listeners) { try { fn(); } catch (e) { console.error('fonts', e); } }
}
export const on = fn => { listeners.add(fn); return () => listeners.delete(fn); };
export function setChoice(role, id) { set('font.' + role, id === 'system' ? '' : id); apply(); }
export function setCustom(role, fam) { set('font.' + role + '.custom', fam.trim()); apply(); }
export function setLigatures(on) { set('font.ligatures', on ? '' : 'off'); apply(); }
export function setLineHeight(v) { set('font.lh', v ? String(v) : ''); apply(); }
export const choice = role => get('font.' + role) || 'system';
export const custom = role => get('font.' + role + '.custom');
export function reset() { for (const k of ['font.ui', 'font.mono', 'font.ui.custom', 'font.mono.custom', 'font.ligatures', 'font.lh']) set(k, ''); apply(); }

// Is the first family of a CSS list usable? A bundled face or an installed font,
// told apart from the fallback by measuring text (document.fonts.check answers true for unknown names).
export function available(list) {
  const first = (list || '').split(',')[0].trim().replace(/^["']|["']$/g, '');
  if (!first) return null;
  if (/^(serif|sans-serif|monospace|cursive|fantasy|system-ui|ui-[\w-]+)$/i.test(first)) return true;
  for (const f of document.fonts) if (f.family.replace(/^["']|["']$/g, '') === first) return true;
  const c = document.createElement('canvas').getContext('2d');
  if (!c) return null;
  const txt = 'mmmmmmmmmmlliWi10@#', q = '"' + first.replace(/"/g, '') + '"';
  return ['monospace', 'serif', 'sans-serif'].some(b => { c.font = '40px ' + b; const w0 = c.measureText(txt).width; c.font = '40px ' + q + ', ' + b; return c.measureText(txt).width !== w0; });
}

// Another browser / the server store may hold newer values: adopt them (app.prefs.data after load).
export function attach(pf) {
  prefs = pf;
  let changed = false;
  for (const k of ['font.ui', 'font.mono', 'font.ui.custom', 'font.mono.custom', 'font.ligatures', 'font.lh']) {
    const v = pf.data && k in pf.data ? String(pf.data[k]) : null;
    if (v !== null && v !== get(k)) { ls.set(k, v); changed = true; }
  }
  if (changed) apply();
}

export const fonts = { uiPresets, monoPresets, stack, uiStack, monoStack, ligatures, lineHeight, apply, on, setChoice, setCustom, setLigatures, setLineHeight, choice, custom, reset, available, validFamily, attach, presetStack };
apply();
export default fonts;

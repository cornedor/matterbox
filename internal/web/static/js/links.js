// Link previews: the card under a message for a link in it, and per site whether it shows. The server leaves out links
// that have a chip already.
import { h, safe } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { changing, changed } from './lib/metrics.js';
import { prefs } from './store.js';
import { app } from './ctx.js';
import { copyText } from './content.js';

export const MODES = { off: 'off', compact: 'compact', image: 'with image' };
const SITE = 'preview.site.', BUILT_IN = { 'github.com': 'compact', 'youtube.com': 'image' }, SAME = { 'youtu.be': 'youtube.com', 'youtube-nocookie.com': 'youtube.com' };
const uncovered = new Set(); // the links whose picture was asked for, when pictures wait for a click

// siteOf is the site a rule is for: the host of an address, or a host as somebody types it.
export function siteOf(url) {
  let host = '';
  try { host = new URL(/^https?:\/\//i.test(url) ? url : 'https://' + url).hostname; } catch (e) { return ''; }
  host = host.replace(/^(www|m|mobile)\.(?=.*\.)/, '');
  return SAME[host] || host;
}
export const defaultMode = () => prefs.get('preview.default', 'compact');
// modeOf takes the rule of the site, else that of the domain it is under, else the default.
export function modeOf(site) {
  for (let host = site; host.includes('.'); host = host.slice(host.indexOf('.') + 1)) {
    const mode = prefs.get(SITE + host) || BUILT_IN[host];
    if (mode) return mode;
  }
  return defaultMode();
}
// sites are those with a rule of their own.
export const sites = () => [...new Set([...Object.keys(BUILT_IN), ...Object.keys(prefs.data).filter(k => k.startsWith(SITE)).map(k => k.slice(SITE.length))])].sort();
// setMode stores a rule; without a mode the site gets what it had out of the box.
export function setMode(site, mode) { apply(() => prefs.set(SITE + site, mode)); }
export const isBuiltIn = site => site in BUILT_IN && !prefs.get(SITE + site);
export function apply(change) { changing(); change(); changed('previews'); }

function menu(e, v, site) {
  e.preventDefault();
  e.stopPropagation();
  const now = modeOf(site), pick = mode => () => {
    const before = prefs.get(SITE + site);
    setMode(site, mode);
    app.ui.toast(site + ': ' + (mode === 'off' ? 'no previews' : 'previews ' + MODES[mode]), { action: { label: 'Undo', run: () => setMode(site, before) } });
  };
  ctxMenu([
    ...Object.entries({ image: 'Preview with image', compact: 'Compact preview', off: 'No previews' }).map(([mode, name]) => ({ label: name + ' for ' + site, current: mode === now, run: pick(mode) })), '-',
    { label: 'Open in a new tab', run: () => app.openURL(v.url) }, { label: 'Copy link', run: () => copyText(v.url, 'Link copied') },
    { label: 'All sites…', run: () => app.go('/settings/links') },
  ], e.clientX, e.clientY);
}

// linkCard is the card of a link, null when its site shows none.
export function linkCard(v) {
  const site = siteOf(v.url), mode = modeOf(site), link = { href: v.url, target: '_blank', rel: 'noopener noreferrer' };
  if (mode === 'off') return null;
  const card = h('div.linkcard', { oncontextmenu: e => menu(e, v, site) },
    h('a.linkcard-main', link, v.site && h('span.linkcard-site', v.site), v.title && h('b', v.title), v.text && h('span.linkcard-text', v.text)));
  if (mode !== 'image' || !safe(v.image)) return card;
  const picture = () => {
    const a = h('a.linkcard-pic', { ...link, tabindex: -1 });
    a.append(h('img', { src: v.image, alt: '', loading: 'lazy', referrerPolicy: 'no-referrer', onerror: () => a.remove() }));
    return a;
  };
  if (prefs.get('preview.images') !== 'click' || uncovered.has(v.url)) { card.append(picture()); return card; }
  const button = h('button.btn.linkcard-show', { type: 'button', tabindex: -1, onclick: () => { uncovered.add(v.url); button.replaceWith(picture()); } }, icon('image'), 'Show image');
  card.append(button);
  return card;
}

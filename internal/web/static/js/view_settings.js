// Settings: a page per subject, with a filter over all of them. What belongs to the web app is kept on the server for every
// browser; the rest is config.yaml, which the terminal reads too. j/k move, h/l or enter change, del resets.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys } from './lib/keys.js';
import { lookPreview } from './look_preview.js';
import bus from './lib/bus.js';
import { app, outsideSide } from './ctx.js';
import { config } from './settings/config.js';
import { keepFocus, settingRows } from './settings/rows.js';
import { appPages } from './settings/app_pages.js';
import { configPages } from './settings/config_pages.js';
import { keyRows } from './settings/keys_page.js';
import { connectionItems, mountConnections } from './settings/connections.js';
import { mountRules } from './settings/rules.js';
import { PAGES } from './settings/pages.js';
import { PHONE } from './stage.js';

const MOUNT = { connections: mountConnections, rules: mountRules }; // the pages that draw themselves
const urlOf = id => '/settings/' + id;

export function mountSettings({ page: id, item }, host, bar) {
  const isHome = !PAGES.some(p => p.id === id), page = PAGES.find(p => p.id === id) || PAGES[0];
  const k = keys.scope('settings', { when: outsideSide }), box = h('div.st', { tabindex: -1 });
  const preview = page.live ? lookPreview() : { show() {}, dispose() {} };
  let sel = 0, rows = [], filter = '', part = null, isGone = false;
  const search = h('input.input.st-filter', { type: 'search', placeholder: 'Find a setting', 'aria-label': 'Find a setting', oninput: () => { filter = search.value.trim().toLowerCase(); sel = 0; draw(); } });
  bar.replaceChildren(PHONE.matches && !isHome ? h('button.btn.ghost.sq', { type: 'button', 'aria-label': 'All settings', onclick: () => app.go('/settings') }, icon('arrow-left')) : '', h('div.vb-title', PHONE.matches && !isHome ? page.name : 'Settings'), h('span.spacer'), search);
  const menu = h('nav.st-menu', { 'aria-label': 'Settings' }, [...new Set(PAGES.map(p => p.group))].map(g => h('div', h('h3.st-h', g), PAGES.filter(p => p.group === g).map(p =>
    h('a' + (p === page ? '.on' : ''), { href: urlOf(p.id), 'aria-current': p === page ? 'page' : null, onclick: e => { if (e.ctrlKey || e.metaKey || e.shiftKey) return; e.preventDefault(); app.go(urlOf(p.id)); } }, icon(p.icon), p.name, icon('chevron-right'))))));
  const el = h('div.st-frame' + (isHome ? '.home' : ''), menu, box);
  host.replaceChildren(el);

  // ---- the rows of every page
  const make = settingRows(redraw);
  const web = appPages({ draw, box, preview }), conf = configPages({ redraw, make });
  const actions = keyRows({ redraw, make });
  const listOf = {
    look: web.look, theme: web.theme, fonts: web.fonts, links: web.links, window: web.window, sidebar: conf.sidebar, ai: conf.ai, phone: conf.phone, terminal: conf.terminal, about: conf.about, reading: conf.reading,
    keys: () => [web.singleKeys('Everywhere'), ...actions()],
  };

  const select = i => { if (sel !== i) { sel = i; mark(false); } };
  function rowOf(o, i) {
    const reset = o.isChanged && o.isChanged() && h('button.btn.ghost.sq.st-reset', { type: 'button', tabindex: -1, title: 'Back to the default', 'aria-label': 'Back to the default', onclick: o.reset }, icon('undo-2'));
    return h('div.st-row' + (o.wide ? '.wide' : '') + (i === sel ? '.sel' : ''), { onclick: () => select(i), onfocusin: () => select(i) }, h('div.st-name', o.name, reset, o.desc && h('div.st-desc', o.desc)), o.render());
  }
  function sections(list, from = 0) {
    const nodes = [];
    let section = null, card = null;
    list.forEach((o, n) => {
      if (o.section !== section) { section = o.section; card = h('section.st-sec'); nodes.push(h('h3.st-h', section), card); }
      const r = { o, el: rowOf(o, from + n) };
      rows.push(r);
      card.append(r.el);
    });
    return nodes;
  }
  // The preview stays in the page through a draw: taking it out would lose the place it was scrolled to.
  const live = h('div.st-live', preview.el || ''), body = h('div.st-page');
  // A draw waits for the pointer to come up: a field that is left saves and draws, and the button under the pointer
  // has to be there for its click.
  let isDown = false, waiting = [];
  el.addEventListener('pointerdown', e => { isDown = e.target.tagName !== 'SELECT'; }); // its list takes the pointer away
  const up = () => setTimeout(() => { isDown = false; const all = waiting; waiting = []; for (const fn of all) fn(); });
  for (const ev of ['pointerup', 'pointercancel']) window.addEventListener(ev, up);
  function draw() {
    if (isDown) { waiting.push(draw); return; }
    keepFocus(box, paint);
  }
  function paint() {
    if (isGone) return;
    const top = host.scrollTop;
    rows = [];
    if (filter) { found(); host.scrollTop = 0; return; }
    if (MOUNT[page.id]) { if (!part) { box.replaceChildren(body); part = MOUNT[page.id](body, item); } else if (!body.isConnected) box.replaceChildren(body); return; }
    const nodes = sections(listOf[page.id]()), head = [h('h2.st-title', page.name), page.note && h('p.st-note', page.note)].filter(Boolean);
    if (page.live) {
      while (preview.el.nextSibling) preview.el.nextSibling.remove();
      live.append(...nodes);
      if (!live.isConnected) box.replaceChildren(...head, live);
    } else box.replaceChildren(...head, ...nodes);
    host.scrollTop = top;
  }
  // found is what the filter gives, from all pages at once.
  function found() {
    const has = (...texts) => filter.split(/\s+/).every(w => texts.join(' ').toLowerCase().includes(w)), nodes = [];
    const first = [], jump = (name, desc, url) => h('a.st-jump', { href: url, onclick: e => { e.preventDefault(); app.go(url); } }, h('b', name), desc && h('span', desc), icon('chevron-right'));
    for (const p of PAGES) {
      if (p.isConfig && !config.view) continue;
      const list = MOUNT[p.id] ? [] : listOf[p.id]().filter(o => has(p.name, o.name, o.desc || '', o.section, o.words || ''));
      const jumps = p.id === 'connections' ? connectionItems().filter(c => has(p.name, c.name, c.desc)) : MOUNT[p.id] && has(p.name, p.words) ? [{ name: p.name, url: urlOf(p.id) }] : [];
      if (!list.length && !jumps.length) continue;
      const from = rows.length, card = h('section.st-sec', jumps.map(j => jump(j.name, j.desc, j.url)));
      list.forEach((o, n) => { const r = { o, el: rowOf(o, from + n) }; rows.push(r); card.append(r.el); });
      (jumps.length ? first : nodes).push(h('h3.st-h', h('a', { href: urlOf(p.id), onclick: e => { e.preventDefault(); app.go(urlOf(p.id)); } }, icon(p.icon), p.name)), card);
    }
    el.classList.remove('home');
    box.replaceChildren(...(first.length + nodes.length ? [...first, ...nodes] : [h('div.empty', 'No setting matches')]));
  }
  // redraw draws one row again, and keeps the focus in it.
  function redraw(path) {
    if (isDown) { waiting.push(() => redraw(path)); return; }
    const i = rows.findIndex(r => r.o.path === path), old = rows[i];
    if (!old || isGone) { draw(); return; }
    old.o = listOf[PAGES.find(p => !MOUNT[p.id] && listOf[p.id]().some(o => o.path === path)).id]().find(o => o.path === path);
    const next = rowOf(old.o, i), had = old.el.contains(document.activeElement);
    if (had) keepFocus(old.el.parentNode, () => old.el.replaceWith(next)); else old.el.replaceWith(next);
    old.el = next;
  }

  function mark(scroll) { rows.forEach((r, i) => r.el.classList.toggle('sel', i === sel)); if (scroll && rows[sel]) rows[sel].el.scrollIntoView({ block: 'nearest' }); }
  const move = d => { sel = Math.max(0, Math.min(rows.length - 1, sel + d)); mark(true); }, change = d => { const r = rows[sel]; if (r && r.o.change) r.o.change(d); };
  const turn = d => app.go(urlOf(PAGES[(PAGES.indexOf(page) + d + PAGES.length) % PAGES.length].id));
  const g = { group: 'Settings' };
  if (!MOUNT[page.id]) {
    k.act('down', () => move(1), g).act('up', () => move(-1), g).act('right', () => change(1), { ...g, desc: 'next value', bar: 'change' }).act('left', () => change(-1), { ...g, desc: 'previous value', bar: 'change' }).bind(['Enter', 'Space'], () => change(1), 'change', { ...g, hidden: true });
    k.bind(['Delete', 'Backspace'], () => { const r = rows[sel]; if (r && r.o.reset) r.o.reset(); }, 'back to the default', { ...g, bar: 'reset' });
  } else {
    const step = d => { const all = [...body.querySelectorAll('[data-nav]')], at = all.indexOf(document.activeElement); if (all.length) all[Math.max(0, Math.min(all.length - 1, at + d))].focus(); };
    k.act('down', () => step(1), g).act('up', () => step(-1), g);
  }
  k.bind('[', () => turn(-1), 'previous page', { ...g, bar: 'page' }).bind(']', () => turn(1), 'next page', { ...g, bar: 'page' }).act('search_here', () => search.focus(), { ...g, desc: 'find a setting' });
  k.bind('Escape', () => {
    if (filter && document.activeElement === search) { search.value = filter = ''; el.classList.toggle('home', isHome); draw(); }
    if (el.contains(document.activeElement) || bar.contains(document.activeElement)) box.focus();
  }, '', { input: true, hidden: true });

  // Something else changed the settings: the terminal's file, or another window.
  const stop = bus.on('config', async () => {
    const before = JSON.stringify(config.view);
    try { await config.load(); } catch (e) { return; }
    if (before !== JSON.stringify(config.view) && !part && !(box.contains(document.activeElement) && document.activeElement.matches('input, textarea, select'))) draw();
  });
  if (!page.isConfig || config.view) draw(); else box.replaceChildren(h('div.empty', 'Loading…'));
  config.load().then(() => { if (page.isConfig) draw(); }, e => {
    if (page.isConfig && !isGone) box.replaceChildren(h('div.empty', h('h2', 'config.yaml could not be read'), h('p', e.message), h('button.btn', { type: 'button', onclick: () => app.go(location.pathname, { isFresh: true }) }, 'Try again')));
  });
  return { title: page.name + ' · Settings', focus: () => box.focus(), dispose: () => { isGone = true; stop(); for (const ev of ['pointerup', 'pointercancel']) window.removeEventListener(ev, up); k.dispose(); preview.dispose(); if (part) part.dispose(); } };
}

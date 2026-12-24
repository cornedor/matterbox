// The file viewer: images, video, text and tables, and 3D models that turn with the mouse, over the page.
import { h, clear } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys } from './lib/keys.js';
import { bytes } from './lib/fmt.js';
import api from './lib/api.js';
import { content } from './content.js';

export const FILE_ICONS = { image: 'image', video: 'film', audio: 'music', pdf: 'file-text', text: 'file-text', model: 'box', file: 'file' };
const VIEWED = new Set(['image', 'video', 'audio', 'text', 'model']);
const MAX_TEXT = 1000000, MAX_ROWS = 2000, ZOOMS = [1, 1.5, 2, 3, 4, 6];
// Mattermost's file, or one with its own url.
const url = f => f.url || '/api/files/' + f.id;

export function openFile(f, all = [f]) {
  if (!VIEWED.has(f.kind)) { window.open(url(f), '_blank', 'noopener'); return; }
  const list = all.filter(x => VIEWED.has(x.kind));
  let at = Math.max(0, list.findIndex(x => x.id === f.id)), stop = null;
  const stage = h('div.lb-stage'), bar = h('header.lb-bar');
  const returnTo = document.activeElement;
  const root = h('div.lightbox', { role: 'dialog', 'aria-modal': 'true', 'aria-label': 'File', tabindex: -1, onmousedown: e => { if (e.target === stage) close(); } }, bar, stage);
  document.body.append(root);
  const k = keys.scope('lightbox', { modal: true, layer: 3 });
  const go = d => { if (list.length > 1) { at = (at + d + list.length) % list.length; draw(); } };
  k.bind(['Escape', 'q', 'Space'], () => close(), 'close').bind(['ArrowRight', 'l', 'n'], () => go(1), 'next file').bind(['ArrowLeft', 'h', 'p'], () => go(-1), 'previous file');
  k.bind(['s'], () => bar.querySelector('a[download]').click(), 'download');
  function close() {
    k.dispose();
    if (stop) stop();
    root.remove();
    if (returnTo && returnTo.isConnected) returnTo.focus();
  }
  function draw() {
    const x = list[at];
    if (stop) stop();
    stop = null;
    bar.replaceChildren(h('div.lb-row', icon(FILE_ICONS[x.kind]), h('b', x.name), x.size != null && h('span.dim', bytes(x.size) + (x.width ? ' · ' + x.width + '×' + x.height : '')), h('span.spacer'),
      list.length > 1 && h('span.dim', at + 1 + ' / ' + list.length),
      list.length > 1 && h('button.btn.ghost.sq', { title: 'Previous', onclick: () => go(-1) }, icon('chevron-left')),
      list.length > 1 && h('button.btn.ghost.sq', { title: 'Next', onclick: () => go(1) }, icon('chevron-right')),
      h('a.btn.ghost.sq', { href: url(x), target: '_blank', rel: 'noopener', title: 'Open the original' }, icon('external-link')),
      h('a.btn.ghost.sq', { href: url(x) + '?download=1', download: x.name, title: 'Download' }, icon('download')),
      h('button.btn.ghost.sq', { title: 'Close', onclick: close }, icon('x'))));
    clear(stage);
    stop = show(x, stage) || null;
  }
  draw();
  root.focus();
}

function show(f, stage) {
  if (f.kind === 'image') return image(f, stage);
  if (f.kind === 'video') { stage.append(h('video', { src: url(f), controls: true, autoplay: true })); return null; }
  if (f.kind === 'audio') { stage.append(h('audio', { src: url(f), controls: true, autoplay: true })); return null; }
  if (f.kind === 'model') return model(f, stage);
  text(f, stage).catch(e => stage.replaceChildren(h('div.empty', e.message)));
  return null;
}

// image: a click or the wheel zooms where the pointer is, dragging moves it.
function image(f, stage) {
  const img = h('img', { src: url(f), alt: f.name, draggable: false });
  let zoom = 0, x = 0, y = 0, moved = false;
  const paint = () => { img.style.transform = `translate(${x}px, ${y}px) scale(${ZOOMS[zoom]})`; stage.classList.toggle('zoomed', zoom > 0); };
  const zoomTo = (z, e) => {
    const next = Math.max(0, Math.min(ZOOMS.length - 1, z)), r = stage.getBoundingClientRect(), ratio = ZOOMS[next] / ZOOMS[zoom];
    const px = e.clientX - r.left - r.width / 2, py = e.clientY - r.top - r.height / 2;
    x = next ? px - (px - x) * ratio : 0;
    y = next ? py - (py - y) * ratio : 0;
    zoom = next;
    paint();
  };
  stage.onwheel = e => { e.preventDefault(); zoomTo(zoom + (e.deltaY < 0 ? 1 : -1), e); };
  img.onpointerdown = e => {
    if (e.button) return;
    e.preventDefault();
    moved = false;
    img.setPointerCapture(e.pointerId);
    const sx = e.clientX - x, sy = e.clientY - y;
    img.onpointermove = m => { if (!zoom) return; moved = moved || Math.hypot(m.clientX - e.clientX, m.clientY - e.clientY) > 4; x = m.clientX - sx; y = m.clientY - sy; paint(); };
  };
  img.onpointerup = e => { img.onpointermove = null; if (!moved) zoomTo(zoom ? 0 : 2, e); };
  stage.append(img);
  return () => { stage.onwheel = null; stage.classList.remove('zoomed'); };
}

// model: the server draws the STL; one frame is asked for at a time, the newest pose wins.
function model(f, stage) {
  const pose = { yaw: 0.6, pitch: 0.4, zoom: 1 }, img = h('img.lb-model', { alt: f.name, draggable: false });
  const hint = h('div.lb-hint', 'Drag to turn · scroll to zoom');
  const color = getComputedStyle(document.documentElement).getPropertyValue('--accent').trim();
  let busy = false, wanted = true, gone = false;
  async function draw() {
    if (busy || gone) { wanted = true; return; }
    busy = true;
    wanted = false;
    const q = new URLSearchParams({ yaw: pose.yaw.toFixed(3), pitch: pose.pitch.toFixed(3), zoom: pose.zoom.toFixed(2) });
    if (/^#[0-9a-f]{6}$/i.test(color)) q.set('color', color.slice(1));
    const next = new Image();
    next.src = url(f) + '/model?' + q;
    try { await next.decode(); img.src = next.src; } catch (e) { hint.textContent = 'This model could not be drawn'; }
    busy = false;
    if (wanted) draw();
  }
  stage.append(img, hint);
  img.onpointerdown = e => {
    e.preventDefault();
    img.setPointerCapture(e.pointerId);
    let px = e.clientX, py = e.clientY;
    img.onpointermove = m => {
      pose.yaw += (m.clientX - px) * 0.01;
      pose.pitch = Math.max(-1.5, Math.min(1.5, pose.pitch + (m.clientY - py) * 0.01));
      px = m.clientX; py = m.clientY;
      draw();
    };
  };
  img.onpointerup = () => { img.onpointermove = null; };
  stage.onwheel = e => { e.preventDefault(); pose.zoom = Math.max(0.4, Math.min(6, pose.zoom * (e.deltaY < 0 ? 1.12 : 0.89))); draw(); };
  draw();
  return () => { gone = true; stage.onwheel = null; };
}

async function text(f, stage) {
  stage.append(h('div.empty', 'Loading…'));
  if (f.size > MAX_TEXT) { stage.replaceChildren(h('div.empty', 'This file is too large to show here (' + bytes(f.size) + ').')); return; }
  const res = await fetch(url(f));
  if (!res.ok) throw new Error('The file could not be loaded');
  const t = await res.text();
  if (/\.(csv|tsv)$/i.test(f.name)) { stage.replaceChildren(h('div.lb-doc', table(t, /\.tsv$/i.test(f.name) ? '\t' : ''))); return; }
  const lang = /\.md$/i.test(f.name) ? '' : (f.name.split('.').pop() || 'text');
  const fence = '`'.repeat(Math.max(3, ...[...t.matchAll(/`+/g)].map(m => m[0].length + 1)));
  const { html } = await api.post('/preview', { text: lang ? fence + lang + '\n' + t + '\n' + fence : t });
  stage.replaceChildren(content(html, 'div.lb-doc.md'));
}
// csvRows splits CSV text: quotes hold separators, newlines and doubled quotes.
export function csvRows(t, sep) {
  const head = t.split('\n', 1)[0], by = sep || [',', ';', '\t'].sort((a, b) => head.split(b).length - head.split(a).length)[0];
  const rows = [[]];
  let cell = '', quoted = false;
  for (let i = 0; i < t.length; i++) {
    const c = t[i];
    if (quoted) {
      if (c === '"' && t[i + 1] === '"') { cell += '"'; i++; } else if (c === '"') quoted = false; else cell += c;
    } else if (c === '"') quoted = true;
    else if (c === by) { rows[rows.length - 1].push(cell); cell = ''; }
    else if (c === '\n') { rows[rows.length - 1].push(cell); cell = ''; rows.push([]); }
    else if (c !== '\r') cell += c;
  }
  if (cell || rows[rows.length - 1].length) rows[rows.length - 1].push(cell); else rows.pop();
  return rows;
}
function table(t, sep) {
  const [head = [], ...rows] = csvRows(t, sep);
  return h('table.grid', h('thead', h('tr', head.map(c => h('th', c)))), h('tbody', rows.slice(0, MAX_ROWS).map(r => h('tr', r.map(c => h('td', c))))));
}

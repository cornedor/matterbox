// The file viewer: images, video, PDF, text and tables, and 3D models that turn with the mouse. It opens over the page, or
// as a panel of the stage.
import { h, clear } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys } from './lib/keys.js';
import { bytes } from './lib/fmt.js';
import { ctxMenu } from './lib/ctxmenu.js';
import api from './lib/api.js';
import { prefs } from './store.js';
import { app } from './ctx.js';
import { content, copyText } from './content.js';
import { permalink } from './channels.js';
import { filePanel, split } from './stage.js';

export const FILE_ICONS = { image: 'image', video: 'film', audio: 'music', pdf: 'file-text', text: 'file-text', model: 'box', file: 'file' };
const VIEWED = new Set(['image', 'video', 'audio', 'pdf', 'text', 'model']);
const MAX_TEXT = 1000000, MAX_ROWS = 2000, ZOOMS = [1, 1.5, 2, 3, 4, 6];
const SPEEDS = [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2, 3], JUMP = 5, FRAME = 1 / 30;
// Mattermost's file, or one with its own url.
// An SVG was text once, and a browser may have kept it as that for a year.
export const isVector = f => /\.svg$/i.test(f.name) || /svg/.test(f.mime);
const url = f => f.url || '/api/files/' + f.id + (isVector(f) ? '?image=1' : '');
const sourceURL = f => f.url || '/api/files/' + f.id + (isVector(f) ? '?source=1' : '');
const downloadURL = f => { const u = url(f); return u + (u.includes('?') ? '&' : '?') + 'download=1'; };
// A phone shows a PDF better in a tab of its own; some browsers have no viewer at all.
const hasPDF = () => navigator.pdfViewerEnabled !== false && !matchMedia('(pointer: coarse)').matches;
export const canView = f => VIEWED.has(f.kind) && (f.kind !== 'pdf' || hasPDF());

export const clock = s => { const t = Math.floor(s), hh = Math.floor(t / 3600), mm = Math.floor(t / 60) % 60, ss = String(t % 60).padStart(2, '0'); return hh ? hh + ':' + String(mm).padStart(2, '0') + ':' + ss : mm + ':' + ss; };
// momentURL is the message's own link with a time behind it, which other clients leave alone.
const momentURL = (f, channel, all, time) => permalink({ id: f.post_id, channel_id: channel }) + '#t=' + Math.floor(time) + (all.filter(x => x.kind === 'video').length > 1 ? '&file=' + f.id : '');
// openMoment opens the video a link's #t= is for.
export function openMoment(post, hash) {
  const q = new URLSearchParams(hash.replace(/^#/, '')), files = post.files || [], f = files.find(x => x.id === q.get('file')) || files.find(x => x.kind === 'video');
  if (q.has('t') && f) openFile(f, files, { channel: post.channel_id, time: Number(q.get('t')) || 0 });
}

// openFile shows a file over the page. opts: channel (where it was sent), time and isPaused (for a video that played
// already), from (its element in the message, which goes on from where the viewer stopped).
export function openFile(f, all = [f], { channel = '', time = 0, isPaused = false, from = null } = {}) {
  if (!canView(f)) { window.open(url(f), '_blank', 'noopener'); return; }
  if (app.stage && app.stage.has('file:' + f.id)) { app.stage.reveal('file:' + f.id); app.stage.pane('file:' + f.id).view.seek(time); return; }
  const list = all.filter(canView);
  let at = Math.max(0, list.findIndex(x => x.id === f.id)), now = null;
  const stage = h('div.lb-stage'), bar = h('header.lb-bar');
  const returnTo = document.activeElement;
  const root = h('div.lightbox', { role: 'dialog', 'aria-modal': 'true', 'aria-label': 'File', tabindex: -1, onmousedown: e => { if (e.target === stage) close(); } }, bar, stage);
  document.body.append(root);
  const k = keys.scope('lightbox', { modal: true, layer: 3 }), group = 'File';
  const go = d => { if (list.length > 1) { at = (at + d + list.length) % list.length; time = 0; isPaused = false; draw(); } };
  k.bind(['Escape', 'q'], () => close(), 'close', { group });
  bindVideo(k, () => now && now.video, { group });
  k.bind('Space', () => close(), 'close', { group, hidden: true });
  k.bind(['n', 'l', 'ArrowRight'], () => go(1), 'next file', { group }).bind(['p', 'h', 'ArrowLeft'], () => go(-1), 'previous file', { group });
  k.bind('s', () => bar.querySelector('a[download]').click(), 'download', { group });
  if (channel) k.bind('P', () => pin(), 'keep as a panel', { group });
  function close() {
    k.dispose();
    const v = now && now.video;
    if (v && from && from.isConnected && list[at].id === f.id) { from.currentTime = v.el.currentTime; from.playbackRate = v.el.playbackRate; if (!v.el.paused && !v.isFloating()) from.play().catch(() => {}); }
    now.dispose();
    root.remove();
    if (returnTo && returnTo.isConnected) returnTo.focus();
  }
  function pin() {
    const x = list[at], v = now.video, extra = v ? { time: v.el.currentTime, isPaused: v.el.paused } : {};
    from = null;
    close();
    split(filePanel(x, channel), { extra }).catch(app.ui.errToast);
  }
  function draw() {
    const x = list[at];
    if (now) now.dispose();
    clear(stage);
    now = show(x, stage, { channel, all, time, isPaused });
    bar.replaceChildren(h('div.lb-row', icon(FILE_ICONS[x.kind]), h('b', x.name), h('span.dim', about(x)), h('span.spacer'),
      list.length > 1 && h('span.dim', at + 1 + ' / ' + list.length),
      list.length > 1 && h('button.btn.ghost.sq', { type: 'button', title: 'Previous', onclick: () => go(-1) }, icon('chevron-left')),
      list.length > 1 && h('button.btn.ghost.sq', { type: 'button', title: 'Next', onclick: () => go(1) }, icon('chevron-right')),
      now.tools, fileLinks(x),
      channel && h('button.btn.ghost.sq', { type: 'button', title: 'Keep as a panel beside the conversation', onclick: pin }, icon('pin')),
      h('button.btn.ghost.sq', { type: 'button', title: 'Close', onclick: close }, icon('x'))));
  }
  draw();
  root.focus();
}
const about = f => f.size == null ? '' : bytes(f.size) + (f.width ? ' · ' + f.width + '×' + f.height : '');
const fileLinks = f => [
  h('a.btn.ghost.sq', { href: url(f), target: '_blank', rel: 'noopener', title: 'Open the original' }, icon('external-link')),
  h('a.btn.ghost.sq', { href: downloadURL(f), download: f.name, title: 'Download' }, icon('download')),
];

// filePane is a file as a panel of the stage.
export function filePane({ file, scope, hasFocus, time, isPaused = !time }) {
  const stage = h('div.lb-stage'), el = h('div.file-pane', { tabindex: -1 }, stage), now = show(file, stage, { channel: file.channel, all: [file], time, isPaused });
  bindVideo(scope, () => now.video, { group: 'File', when: hasFocus });
  return {
    title: [file.name, h('span.dim', ' ' + about(file))], actions: [...now.tools, ...fileLinks(file)], el, focus: () => el.focus(), dispose: now.dispose,
    seek(t) { if (now.video && t) { now.video.el.currentTime = t; now.video.el.play().catch(() => {}); } },
  };
}

// fileMenu is the right-click menu of a file in a message.
export function fileMenu(e, f, all, channel) {
  e.preventDefault();
  e.stopPropagation();
  ctxMenu([
    { label: 'Open', run: () => openFile(f, all, { channel }) },
    ...(canView(f) && channel ? [{ label: 'Open in split', run: () => split(filePanel(f, channel)).catch(app.ui.errToast) }] : []),
    { label: 'Open the original', run: () => window.open(url(f), '_blank', 'noopener') },
    { label: 'Download', run: () => h('a', { href: downloadURL(f), download: f.name }).click() },
  ], e.clientX, e.clientY);
}

// show fills a box with a file and answers {dispose, tools: buttons for its bar, video}.
function show(f, stage, opts) {
  const plain = stop => ({ tools: [], video: null, dispose: stop || (() => {}) });
  if (f.kind === 'video') return video(f, stage, opts);
  if (f.kind === 'image') return isVector(f) ? vector(f, stage) : plain(image(f, stage));
  if (f.kind === 'model') return plain(model(f, stage));
  if (f.kind === 'audio') stage.append(h('audio', { src: url(f), controls: true, autoplay: !opts.isPaused }));
  else if (f.kind === 'pdf') stage.append(h('iframe.lb-pdf', { src: url(f) + '#navpanes=0', title: f.name }));
  else {
    let isGone = false; // the next file is in this box by then
    const put = el => { if (!isGone) stage.replaceChildren(el); };
    text(f, put).catch(e => put(h('div.empty', e.message)));
    return plain(() => { isGone = true; });
  }
  return plain();
}

// ---- video
export const speed = () => Number(prefs.get('video.speed')) || 1;
function video(f, stage, { channel, all, time = 0, isPaused }) {
  const el = h('video', { src: url(f), controls: true, preload: 'metadata', playsInline: true });
  el.defaultPlaybackRate = el.playbackRate = speed();
  el.addEventListener('loadedmetadata', () => { el.style.aspectRatio = el.videoWidth + '/' + el.videoHeight; if (time) el.currentTime = time; }, { once: true });
  stage.append(el);
  if (!isPaused) el.play().catch(() => {}); // the browser may want a click first
  const rate = h('button.btn.ghost.vid-speed', { type: 'button', title: 'Playback speed', onclick: e => {
    const r = e.currentTarget.getBoundingClientRect();
    ctxMenu(SPEEDS.map(x => ({ label: x + '×', current: x === el.playbackRate, run: () => { el.defaultPlaybackRate = el.playbackRate = x; prefs.set('video.speed', x === 1 ? '' : x); } })), r.left, r.bottom + 4);
  } });
  const copy = h('button.btn.ghost.vid-link', { type: 'button', title: 'Copy a link to this moment (c)', onclick: () => copyMoment() }, icon('link'), h('span'));
  const pip = document.pictureInPictureEnabled && h('button.btn.ghost.sq', { type: 'button', title: 'Picture in picture', onclick: () => (isFloating() ? document.exitPictureInPicture() : el.requestPictureInPicture()).catch(app.ui.errToast) }, icon('picture-in-picture-2'));
  const paint = () => { rate.textContent = el.playbackRate + '×'; copy.lastChild.textContent = clock(el.currentTime); };
  for (const ev of ['timeupdate', 'seeked', 'ratechange']) el.addEventListener(ev, paint);
  paint();
  const isFloating = () => document.pictureInPictureElement === el;
  const copyMoment = () => copyText(momentURL(f, channel, all, el.currentTime), 'Link to ' + clock(el.currentTime) + ' copied');
  const canCopy = !!(f.post_id && channel);
  return {
    tools: [rate, pip, canCopy && copy].filter(Boolean),
    video: { el, isFloating, copyMoment: canCopy ? copyMoment : null },
    dispose() {
      // A video in its own window plays on when its place in the page goes.
      if (isFloating() && document.body.moveBefore) {
        const keep = h('div', { hidden: true });
        document.body.append(keep);
        keep.moveBefore(el, null);
        el.addEventListener('leavepictureinpicture', () => { el.pause(); keep.remove(); }, { once: true });
        return;
      }
      el.pause();
      el.removeAttribute('src');
      el.load();
    },
  };
}
// bindVideo gives a scope the keys of the video that current() answers.
function bindVideo(k, current, { group, when = () => true }) {
  const on = { group, when: () => when() && !!current() }, seek = d => { const { el } = current(); el.currentTime = Math.max(0, Math.min(el.duration || Infinity, el.currentTime + d)); };
  k.bind('Space', () => { const { el } = current(); if (el.paused) el.play().catch(() => {}); else el.pause(); }, 'play or pause', { ...on, bar: 'play' });
  k.bind('ArrowRight', () => seek(JUMP), JUMP + ' seconds on', on).bind('ArrowLeft', () => seek(-JUMP), JUMP + ' seconds back', on);
  k.bind('.', () => { current().el.pause(); seek(FRAME); }, 'one frame on', on).bind(',', () => { current().el.pause(); seek(-FRAME); }, 'one frame back', on);
  k.bind('c', () => current().copyMoment(), 'copy a link to this moment', { ...on, bar: 'copy link', when: () => on.when() && !!current().copyMoment });
}

// vector is an SVG: the picture, or its source.
function vector(f, stage) {
  let isSource = false, stop = image(f, stage), turn = 0;
  const button = h('button.btn.ghost.sq', { type: 'button', title: 'Show the source', 'aria-pressed': 'false', onclick: () => {
    const mine = ++turn;
    isSource = !isSource;
    button.setAttribute('aria-pressed', String(isSource));
    stop();
    stop = () => {};
    clear(stage);
    const put = el => { if (mine === turn) stage.replaceChildren(el); };
    if (isSource) text(f, put).catch(e => put(h('div.empty', e.message))); else stop = image(f, stage);
  } }, icon('code'));
  return { tools: [button], video: null, dispose: () => { turn++; stop(); } };
}

// image: a click or the wheel zooms where the pointer is, dragging moves it.
function image(f, stage) {
  const img = h('img' + (isVector(f) ? '.vector' : ''), { src: url(f), alt: f.name, draggable: false, onerror: () => img.replaceWith(h('div.empty', icon('image'), h('p', isVector(f) ? 'This drawing is too heavy to show here, or damaged.' : 'This browser can’t show this picture.'), h('a.btn', { href: downloadURL(f), download: f.name }, icon('download'), 'Download'))) });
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

async function text(f, put) {
  put(h('div.empty', 'Loading…'));
  if (f.size > MAX_TEXT) { put(h('div.empty', 'This file is too large to show here (' + bytes(f.size) + ').')); return; }
  const res = await fetch(sourceURL(f));
  if (!res.ok) throw new Error('The file could not be loaded');
  const t = await res.text();
  if (/\.(csv|tsv)$/i.test(f.name)) { put(h('div.lb-doc', table(t, /\.tsv$/i.test(f.name) ? '\t' : ''))); return; }
  const lang = /\.md$/i.test(f.name) ? '' : (f.name.split('.').pop() || 'text');
  const fence = '`'.repeat(Math.max(3, ...[...t.matchAll(/`+/g)].map(m => m[0].length + 1)));
  const { html } = await api.post('/preview', { text: lang ? fence + lang + '\n' + t + '\n' + fence : t });
  put(content(html, lang ? 'div.lb-doc.lb-code' : 'div.lb-doc.md'));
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

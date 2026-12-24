// Dragging a conversation or a panel: from the sidebar or by its header, onto a side of a panel, a layout or a conversation.
import { h, $ } from './lib/dom.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { channelTitle, channelURL } from './channels.js';
import { layouts, keyOf, isConversation, conversation } from './layouts.js';
import { conversationID, layoutToast, stageName, stageURL } from './stage.js';

const FAR = 8; // pixels before a press is a drag
// The browser's own drag of a link or a selection would end ours.
const NATIVE = ['dragstart', 'selectstart'], refuse = e => e.preventDefault();

export const isDragging = () => document.body.classList.contains('dragging');

// startDrag follows a press that may become a drag. what: {panel, from: the stage it is in or null, label}.
export function startDrag(e, what) {
  if (e.button || e.pointerType === 'touch') return;
  const x0 = e.clientX, y0 = e.clientY;
  let ghost = null, preview = null, target = null;
  const move = m => {
    if (!ghost) {
      if (Math.hypot(m.clientX - x0, m.clientY - y0) < FAR) return;
      ghost = h('div.drag-ghost', what.label);
      preview = h('div.drag-to', { hidden: true }, h('span'));
      document.body.append(preview, ghost);
      document.body.classList.add('dragging');
      window.getSelection().removeAllRanges();
    }
    m.preventDefault();
    ghost.style.transform = `translate(${m.clientX + 12}px, ${m.clientY + 10}px)`;
    target = targetAt(m.clientX, m.clientY, what);
    document.body.classList.toggle('no-drop', !target || !target.run);
    preview.hidden = !target || !target.rect;
    if (!preview.hidden) {
      Object.assign(preview.style, { left: target.rect.left + 'px', top: target.rect.top + 'px', width: target.rect.width + 'px', height: target.rect.height + 'px' });
      preview.firstChild.textContent = target.text;
      preview.classList.toggle('row', !!target.isRow);
    }
  };
  const stop = () => {
    for (const ev of NATIVE) window.removeEventListener(ev, refuse, true);
    window.removeEventListener('pointermove', move);
    window.removeEventListener('pointerup', up);
    window.removeEventListener('pointercancel', stop);
    window.removeEventListener('keydown', key, true);
    if (ghost) { ghost.remove(); preview.remove(); }
    document.body.classList.remove('dragging', 'no-drop');
  };
  // The click that ends a drag opens nothing.
  const eatClick = () => {
    const eat = c => { c.preventDefault(); c.stopPropagation(); };
    window.addEventListener('click', eat, { capture: true, once: true });
    setTimeout(() => window.removeEventListener('click', eat, true), 0);
  };
  const up = () => {
    const was = !!ghost, to = target;
    stop();
    if (!was) return;
    eatClick();
    if (to && to.run) Promise.resolve().then(to.run).catch(app.ui.errToast);
  };
  const key = k => { if (k.key === 'Escape' && ghost) { k.preventDefault(); k.stopPropagation(); stop(); window.addEventListener('pointerup', eatClick, { once: true }); } };
  for (const ev of NATIVE) window.addEventListener(ev, refuse, true);
  window.addEventListener('pointermove', move);
  window.addEventListener('pointerup', up);
  window.addEventListener('pointercancel', stop);
  window.addEventListener('keydown', key, true);
}

function targetAt(x, y, { panel, from }) {
  const under = document.elementFromPoint(x, y);
  if (!under) return null;
  const row = under.closest('a.side-layout, a.side-row[data-id]');
  if (row) return onRow(row, panel, from);
  if (!under.closest('#main')) return null;
  if (app.stage) {
    const to = app.stage.dropAt(x, y, keyOf(panel));
    return to && { ...to, run: async () => app.stage.dropHere(await ready(panel), from, to.place) };
  }
  return isConversation(panel) ? { rect: $('#main').getBoundingClientRect(), text: 'Open', run: async () => app.go(channelURL((await ready(panel)).id)) } : null;
}
const ready = async p => (isConversation(p) ? conversation(await conversationID(p.id)) : p);

function onRow(row, panel, from) {
  const rect = row.getBoundingClientRect(), layout = row.dataset.layout && layouts.get(row.dataset.layout);
  if (layout) {
    if (from && from.id === layout.id) return null;
    return { rect, isRow: true, text: 'Add to ' + stageName(layout), run: async () => send(await ready(panel), from, layout) };
  }
  const id = row.dataset.id, c = store.channel(id);
  if (isConversation(panel) || !c || c.type === 'localdm' || (from && from.conversation === id)) return { rect, isRow: true, text: 'Not here' };
  return { rect, isRow: true, text: 'Hang under ' + channelTitle(c), run: () => send(panel, from, layouts.desk(id)) };
}
// send moves a panel to a stage that need not be on screen; the page stays on what it shows.
function send(panel, from, to) {
  const isOpen = from && app.stage && app.stage.id === from.id, left = layouts.send(from, panel, to);
  if (isOpen) { if (left) app.stage.show(left); else app.go(stageURL(to)); }
  layoutToast('Added to ' + stageName(to));
}

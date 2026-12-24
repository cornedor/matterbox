// Forms: the ones integrations ask for (Mattermost's interactive dialogs), and matterbox's own for a channel, a custom
// status and picking people.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keyHint } from './lib/keys.js';
import api from './lib/api.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { content } from './content.js';
import { channelURL, emoji, personAvatar } from './channels.js';
import { glyphOf, pickEmoji } from './emojis.js';

// form shows fields in a modal and runs submit with their values; an error keeps it open.
function form({ title, intro, fields, ok, submit, onCancel }) {
  const err = h('div.form-err', { role: 'alert', hidden: true }), button = h('button.btn.primary', { type: 'submit' }, ok, keyHint('mod+Enter'));
  let isDone = false;
  const run = async e => {
    if (e) e.preventDefault();
    if (!el.reportValidity() || button.disabled) return;
    button.disabled = true;
    err.hidden = true;
    for (const f of fields) if (f.setError) f.setError('');
    try {
      await submit(Object.fromEntries(fields.map(f => [f.name, f.value()])));
      isDone = true;
      m.close();
    } catch (x) {
      for (const f of fields) if (x.errors && x.errors[f.name] && f.setError) f.setError(x.errors[f.name]);
      err.textContent = x.message;
      err.hidden = !x.message;
    }
    button.disabled = false;
  };
  const el = h('form.form', { onsubmit: run }, intro, fields.map(f => f.el), err, h('div.row.end', h('button.btn', { type: 'button', onclick: () => m.close() }, 'Cancel', keyHint('Escape')), button));
  const m = app.ui.modal(el, { title, onClose: () => { if (!isDone && onCancel) onCancel(); } });
  m.scope.bind('mod+Enter', () => run(), '', { input: true, hidden: true });
  return m;
}
function field(name, label, control, { help, value = () => control.value, optional } = {}) {
  const err = h('span.field-err', { hidden: true });
  return { name, value, control, setError: t => { err.textContent = t; err.hidden = !t; },
    el: h('label.field', h('span.field-label', label, optional && h('span.faint', ' optional')), control, help && h('span.field-help', help), err) };
}
const text = (o = {}) => h('input.input', { type: 'text', autocomplete: 'off', ...o });

// ---- a channel
export function channelForm({ team, channel }) {
  const c = channel || {}, t = store.tabs.find(x => x.id === (team || c.team_id));
  const known = { display_name: c.display_name || c.label || '', name: c.name || '', purpose: c.purpose || '', header: c.header_text || '', private: c.type === 'P' };
  const name = text({ value: known.display_name, required: true, maxLength: 64, autofocus: true }), url = text({ value: known.name, maxLength: 64, pattern: '[a-z0-9]([a-z0-9_\\-]*[a-z0-9])?', title: 'Lower case letters, digits, - and _' });
  let isTyped = !!channel;
  name.oninput = () => { if (!isTyped) url.value = name.value.toLowerCase().normalize('NFD').replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, ''); };
  url.oninput = () => { isTyped = true; };
  const isPrivate = h('input', { type: 'checkbox', checked: known.private, disabled: c.default });
  form({
    title: channel ? 'Edit ' + c.label : 'Create a channel' + (t ? ' in ' + t.name : ''), ok: channel ? 'Save' : 'Create',
    fields: [
      field('display_name', 'Name', name), field('name', 'In links', url, { help: 'What it is called after ~ and in addresses' }),
      field('purpose', 'Purpose', text({ value: known.purpose, maxLength: 250 }), { optional: true }),
      field('header', 'Header', h('textarea.input', { rows: 2, value: known.header, maxLength: 1024 }), { optional: true, help: 'Shown at the top; markdown works' }),
      { name: 'private', value: () => isPrivate.checked, el: h('label.check-line', isPrivate, icon('lock'), h('span', 'Private: only people who are added can see it')) },
    ],
    submit: async v => {
      if (channel) {
        const changed = Object.fromEntries(Object.entries(v).filter(([k, x]) => x !== known[k]));
        if (Object.keys(changed).length) await api.patch('/channels/' + c.id, changed);
        return;
      }
      const { id } = await api.post('/channels', { ...v, team_id: team });
      if (!store.channel(id)) store.adopt(await api.get('/session'));
      app.go(channelURL(id));
    },
  });
}

// ---- people
export function pickPeople({ title }) {
  const byName = new Map(Object.values(store.people).filter(p => p.id !== store.me && !p.inactive).map(p => [p.username, p]));
  return app.ui.pick({
    title, multi: true, enterPicks: true, items: [...byName.keys()].sort(), label: n => { const p = byName.get(n); return n + (p && p.name ? ' ' + p.name : ''); }, placeholder: 'Type a name',
    render: n => { const p = byName.get(n); return h('span.pick-person', personAvatar(p, 22), h('b', '@' + n), h('span.dim', (p && p.name) || '')); },
    search: async q => { for (const p of await api.get('/users?q=' + encodeURIComponent(q))) byName.set(p.username, p); return [...byName.keys()].filter(n => n !== store.self().username).sort(); },
  });
}

// ---- the custom status
const LASTS = [['Until I clear it', 0], ['30 minutes', 30], ['1 hour', 60], ['4 hours', 240], ['Today', -1], ['1 week', 10080]];
const PRESETS = [['calendar', 'In a meeting', 60], ['hamburger', 'Out for lunch', 30], ['face_with_thermometer', 'Out sick', -1], ['house', 'Working from home', -1], ['palm_tree', 'On holiday', 10080]];
const minutesToday = () => { const d = new Date(), end = new Date(d); end.setHours(24, 0, 0, 0); return Math.ceil((end - d) / 60000); };
export function statusForm() {
  const c = store.self().custom || {};
  let name = c.emoji || 'speech_balloon';
  const face = h('button.btn.sq.status-face', { type: 'button', title: 'Pick an emoji', onclick: async () => { const n = await pickEmoji(face); if (n) setFace(n); } });
  const setFace = async n => { name = n; face.replaceChildren(emoji(n, await glyphOf(n).catch(() => ''))); };
  const what = text({ value: c.text || '', maxLength: 100, placeholder: 'What are you up to?', autofocus: true });
  const lasts = h('select.input', LASTS.map(([label, v]) => h('option', { value: v }, label)));
  const presets = h('div.status-presets', PRESETS.map(([e, label, minutes]) => h('button.btn', { type: 'button', onclick: () => { setFace(e); what.value = label; lasts.value = String(minutes); } }, label)));
  setFace(name);
  form({
    title: 'Your status', ok: 'Set',
    fields: [{ name: 'text', value: () => what.value.trim(), el: h('div.status-line', face, what) }, { name: 'presets', value: () => '', el: presets }, field('minutes', 'Clear after', lasts, { value: () => Number(lasts.value) })],
    submit: v => api.put('/custom-status', { emoji: name, text: v.text, minutes: v.minutes < 0 ? minutesToday() : v.minutes }),
  });
}

// ---- interactive dialogs
function control(e) {
  const base = { required: !e.optional, placeholder: e.placeholder || '' };
  if (e.type === 'textarea') return h('textarea.input', { ...base, rows: 4, value: e.default || '', minLength: e.min_length || 0, ...(e.max_length ? { maxLength: e.max_length } : {}) });
  if (e.type === 'bool') return h('input', { type: 'checkbox', checked: e.default === 'true' });
  if (e.type === 'radio') return h('div.radios', { role: 'radiogroup' }, (e.options || []).map(o => h('label.check-line', h('input', { type: 'radio', name: e.name, value: o.value, checked: o.value === e.default, required: !e.optional }), o.text)));
  if (e.type === 'select') return h('select.input', { required: !e.optional }, h('option', { value: '' }, e.placeholder || 'Pick one…'), sourceOptions(e).map(o => h('option', { value: o.value, selected: o.value === e.default }, o.text)));
  return text({ ...base, type: ['email', 'number', 'password', 'tel', 'url'].includes(e.subtype) ? e.subtype : 'text', value: e.default || '', ...(e.max_length ? { maxLength: e.max_length } : {}), minLength: e.min_length || 0 });
}
function sourceOptions(e) {
  if (e.source === 'users') return Object.values(store.people).map(p => ({ value: p.id, text: '@' + p.username })).sort((a, b) => a.text.localeCompare(b.text));
  if (e.source === 'channels') return Object.values(store.channels).filter(c => c.team_id).map(c => ({ value: c.id, text: '#' + c.label })).sort((a, b) => a.text.localeCompare(b.text));
  return e.options || [];
}
function valueOf(e, el) {
  if (e.type === 'bool') return el.checked;
  if (e.type === 'radio') { const on = el.querySelector(':checked'); return on ? on.value : ''; }
  return e.subtype === 'number' && el.value !== '' ? Number(el.value) : el.value;
}
// Mattermost sends an app's dialog to every window of a person; only the one that just asked shows it.
const ASKED_MS = 10000;
let askedAt = 0;
export function expectDialog() { askedAt = Date.now(); }

export function interactiveDialog(d) {
  if (Date.now() - askedAt > ASKED_MS) return;
  const channel_id = app.channel, base = { url: d.url, callback_id: d.callback_id, state: d.state, channel_id };
  form({
    title: d.title, ok: d.submit || 'Submit', intro: d.intro && content(d.intro),
    fields: (d.elements || []).map(e => { const el = control(e); return field(e.name, e.label, el, { help: e.help, optional: e.optional, value: () => valueOf(e, el) }); }),
    submit: async submission => {
      expectDialog();
      const r = await api.post('/dialog', { ...base, submission });
      if (r && (r.error || (r.errors && Object.keys(r.errors).length))) throw Object.assign(new Error(r.error || ''), { errors: r.errors });
    },
    onCancel: () => { if (d.notify_on_cancel) api.post('/dialog', { ...base, submission: {}, cancelled: true }).catch(app.ui.errToast); },
  });
}

// The message field of a channel or thread: drafts, completion, formatting and text effects, spelling, files, editing.
import { h, debounce, onLeave as onPageLeave } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd, isMod } from './lib/keys.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { bytes } from './lib/fmt.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store, prefs } from './store.js';
import { app } from './ctx.js';
import { attach as completion } from './complete.js';
import { content } from './content.js';
import { pickEmoji } from './emojis.js';
import { expectDialog } from './dialogs.js';
import { FILE_ICONS } from './preview.js';
import { snippet } from './message.js';
import { slash } from './commands.js';

// Pastes the server improves: a table drawn in a terminal becomes a markdown one, a Giphy link its GIF.
const IMPROVED = /[─━═]{2}|[│┃║]|\+-{2,}|^\s*https?:\/\/[\w.]*giphy\.com\/\S+\s*$/;
const DRAFT_MS = 700, TYPING_MS = 4000, GRAMMAR_MS = 900, MAX_FILES = 10;
const COARSE = matchMedia('(pointer: coarse)');

const FORMATS = [
  { icon: 'bold', title: 'Bold', key: 'b', wrap: '**' }, { icon: 'italic', title: 'Italic', key: 'i', wrap: '*' }, { icon: 'strikethrough', title: 'Strikethrough', wrap: '~~' },
  { icon: 'heading', title: 'Heading', line: '### ' }, { icon: 'link', title: 'Link', link: true }, { icon: 'code', title: 'Code', key: 'e', wrap: '`' }, { icon: 'square-code', title: 'Code block', block: '```' },
  { icon: 'quote', title: 'Quote', line: '> ' }, { icon: 'list', title: 'List', line: '- ' }, { icon: 'list-ordered', title: 'Numbered list', line: '1. ' },
];

const percent = f => Math.round(f.progress * 100) + '%';
// Where the browser sizes a field by its text itself (css/chat.css), measuring it on every key is lost time.
const SIZES_ITSELF = CSS.supports('field-sizing', 'content');

export class Composer {
  constructor({ channel, root = '', placeholder, onPending, onSent, onLeave }) {
    Object.assign(this, { channel, root, onPending, onSent, onLeave, files: [], editing: null, parent: null, busy: false, matches: [], typedAt: 0, isGone: false, off: [] });
    this.field = h('textarea.cm-in', { rows: 1, placeholder, 'aria-label': placeholder, spellcheck: !store.settings.grammar, enterkeyhint: 'enter',
      oninput: () => this.changed(), onkeydown: e => this.onKey(e), onpaste: e => this.onPaste(e), onscroll: () => { this.back.scrollTop = this.field.scrollTop; }, onclick: () => this.showMatch() });
    this.back = h('div.cm-back', { 'aria-hidden': 'true' });
    this.banner = h('div.cm-banner', { hidden: true });
    this.chips = h('div.cm-files', { hidden: true });
    this.view = h('div.cm-preview.md', { hidden: true });
    this.hint = h('div.cm-hint', { hidden: true });
    this.sendButton = h('button.btn.primary.cm-send', { type: 'button', title: 'Send (' + kbd(keys.first('send')) + ')', 'aria-label': 'Send', onclick: () => this.send() }, icon('send'));
    this.picker = h('input', { type: 'file', multiple: true, hidden: true, onchange: () => { this.addFiles([...this.picker.files]); this.picker.value = ''; this.focus(); } });
    this.el = h('div.cm', this.banner, h('div.cm-box', h('div.cm-text', this.back, this.field), this.view, this.chips, this.toolbar()), this.hint);
    this.popup = completion({ field: this.field, host: this.el, channel: () => this.channel, insert: (from, to, row) => this.insertRow(from, to, row), send: () => this.send() });
    this.saveDraft = debounce(() => this.putDraft(), DRAFT_MS);
    this.check = debounce(() => this.grammar(), GRAMMAR_MS);
    this.field.value = this.sentDraft = store.draft(channel, root);
    this.off.push(bus.on('draft', d => { if (d.fresh && d.channel_id === channel && (d.root_id || '') === root && this.isUntouched && !(document.hasFocus() && document.activeElement === this.field)) { this.sentDraft = d.message; this.setText(d.message); } }));
    this.off.push(onPageLeave(() => this.putDraft()));
    this.off.push(bus.on('prefs', p => { if (p.key === 'format.bar') this.el.classList.toggle('no-format', p.value === 'hide'); }));
    this.el.classList.toggle('no-format', prefs.get('format.bar') === 'hide');
    requestAnimationFrame(() => this.grow());
    for (const f of store.takeFiles(channel, root)) { f.field = this; this.files.push(f); }
    this.paintFiles();
  }
  dispose() {
    this.isGone = true;
    this.popup.close();
    if (this.editing) this.cancel();
    this.putDraft();
    store.keepFiles(this.channel, this.root, this.files);
    for (const off of this.off) off();
  }
  toolbar() {
    const button = (name, title, run) => h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title, 'aria-label': title, onmousedown: e => e.preventDefault(), onclick: run }, icon(name));
    return h('div.cm-bar',
      button('paperclip', 'Attach files', () => this.picker.click()), this.picker,
      h('span.cm-formats', FORMATS.map(f => button(f.icon, f.title + (f.key ? ' (' + kbd('mod+' + f.key) + ')' : ''), () => this.format(f))),
        button('wand-sparkles', 'Text effects', e => this.effects(e.currentTarget))),
      button('smile', 'Emoji', e => this.emoji(e.currentTarget)), h('span.spacer'),
      button('eye', 'Preview', () => this.togglePreview()), this.sendButton);
  }

  // ---- text
  get text() { return this.field.value; }
  setText(t) { this.field.value = t; this.matches = []; this.paintMatches(); this.grow(); this.refresh(); }
  focus() { this.field.focus(); }
  grow() {
    if (SIZES_ITSELF) return;
    this.field.style.height = 'auto';
    this.field.style.height = this.field.scrollHeight + 'px';
  }
  // insert types text over a range, so the field's own undo keeps it.
  insert(from, to, text, caret = text.length, length = 0) {
    this.field.focus();
    this.field.setSelectionRange(from, to);
    const done = text ? document.execCommand('insertText', false, text) : document.execCommand('delete');
    if (!done) { this.field.setRangeText(text, from, to, 'end'); this.changed(); }
    this.field.setSelectionRange(from + caret, from + caret + length);
  }
  insertRow(from, to, r) { this.insert(from, to, r.text, r.text.length - (r.back || 0)); }
  insertAtCaret(text) { this.insert(this.field.selectionStart, this.field.selectionEnd, text); }
  changed() {
    this.matches = [];
    this.paintMatches();
    this.grow(); // after the text behind the field, which shares its height
    this.refresh();
    this.hint.hidden = true;
    if (!this.editing) { store.setDraft(this.channel, this.root, this.text); this.saveDraft(); }
    if (store.settings.grammar) this.check();
    const now = Date.now();
    if (!this.text.trim() || this.text.startsWith('/') || now - this.typedAt < TYPING_MS) return;
    this.typedAt = now;
    api.post('/typing', { channel_id: this.channel, root_id: this.root }).catch(() => {});
  }
  refresh() { this.sendButton.disabled = this.busy || (!this.text.trim() && !this.files.some(f => f.view)) || this.files.some(f => !f.view && !f.error); }
  // isUntouched: nothing was typed here since the draft was read or saved, so one from another client may replace it.
  get isUntouched() { return !this.editing && this.sentDraft === this.text; }
  putDraft() {
    if (this.editing || this.isUntouched) return;
    this.sentDraft = this.text;
    store.setDraft(this.channel, this.root, this.text);
    api.put('/drafts', { channel_id: this.channel, root_id: this.root, message: this.text }, { keepalive: true }).catch(e => { this.sentDraft = null; console.warn('save the draft', e); });
  }

  // ---- keys
  onKey(e) {
    if (e.isComposing) return;
    const f = this.field, run = fn => { e.preventDefault(); fn(); };
    if (keys.is('newline', e)) { if (e.altKey) run(() => this.insertAtCaret('\n')); return; }
    if ((keys.is('send', e) && !COARSE.matches) || (e.key === 'Enter' && isMod(e))) { run(() => this.send()); return; }
    if (keys.is('leave_input', e)) { run(() => (this.editing || this.parent ? this.cancel() : this.onLeave && this.onLeave())); return; }
    if (keys.is('clear_input', e)) { run(() => { this.insert(0, f.value.length, ''); this.cancel(); }); return; }
    if (e.key === 'ArrowUp' && !f.value && !this.editing && app.editLast(this)) { e.preventDefault(); return; }
    const format = isMod(e) && !e.shiftKey && !e.altKey && FORMATS.find(x => x.key === e.key);
    if (format) { run(() => this.format(format)); return; }
  }

  // ---- formatting
  format(f) {
    const { selectionStart: a, selectionEnd: b, value } = this.field, picked = value.slice(a, b);
    if (f.wrap) {
      const w = f.wrap, isOn = value.slice(a - w.length, a) === w && value.slice(b, b + w.length) === w;
      if (isOn) this.insert(a - w.length, b + w.length, picked, 0, picked.length); else this.insert(a, b, w + picked + w, w.length, picked.length);
      return;
    }
    if (f.link) {
      const isURL = /^https?:\/\/\S+$/.test(picked);
      if (isURL) this.insert(a, b, '[](' + picked + ')', 1); else this.insert(a, b, '[' + picked + '](https://)', picked ? picked.length + 3 : 1, picked ? 8 : 0);
      return;
    }
    if (f.block) { this.insert(a, b, (a && value[a - 1] !== '\n' ? '\n' : '') + '```\n' + picked + '\n```', (a && value[a - 1] !== '\n' ? 1 : 0) + 4, picked.length); return; }
    const from = value.lastIndexOf('\n', a - 1) + 1, lines = value.slice(from, b).split('\n'), isOn = lines.every(l => l.startsWith(f.line));
    const next = lines.map((l, i) => (isOn ? l.slice(f.line.length) : (f.line === '1. ' ? i + 1 + '. ' : f.line) + l)).join('\n');
    this.insert(from, b, next);
  }
  effects(at) {
    const r = at.getBoundingClientRect();
    ctxMenu(store.effects.map(e => ({ label: e.name, hint: e.desc, run: () => this.effect(e.name) })), r.left, r.top - 8);
  }
  effect(name) {
    const { selectionStart: a, selectionEnd: b, value } = this.field, open = '\\' + name + '{';
    this.insert(a, b, open + value.slice(a, b) + '}', open.length, b - a);
  }
  async emoji(at) {
    const { selectionStart: a, selectionEnd: b } = this.field, name = await pickEmoji(at);
    if (name) this.insert(a, b, ':' + name + ': ');
  }
  showField() { this.view.hidden = true; this.field.parentNode.hidden = false; }
  async togglePreview() {
    if (!this.view.hidden) { this.showField(); this.focus(); return; }
    try {
      const { html } = await api.post('/preview', { text: this.text });
      this.view.replaceChildren(html ? content(html) : h('span.dim', 'Nothing to preview'));
      this.view.hidden = false;
      this.field.parentNode.hidden = true;
    } catch (e) { app.ui.errToast(e); }
  }

  // ---- spelling and grammar: the matches are drawn under the text, a click on one offers its fixes
  async grammar() {
    const text = this.text;
    if (!text.trim() || text.startsWith('/')) return;
    try {
      const found = await api.post('/grammar', { text });
      if (this.text !== text) return;
      this.matches = found || [];
      this.paintMatches();
    } catch (e) { console.warn('grammar', e); }
  }
  paintMatches() {
    const t = this.text, out = [];
    let at = 0;
    for (const m of this.matches) {
      if (m.offset < at) continue;
      out.push(t.slice(at, m.offset), h('mark.' + (m.kind === 'misspelling' ? 'spell' : 'gram'), t.slice(m.offset, m.offset + m.length)));
      at = m.offset + m.length;
    }
    out.push(t.slice(at) + '\n');
    this.back.replaceChildren(...out);
  }
  showMatch() {
    const at = this.field.selectionStart, m = this.matches.find(x => at >= x.offset && at <= x.offset + x.length);
    this.hint.hidden = !m;
    if (!m) return;
    this.hint.replaceChildren(h('span', m.message), ...(m.replacements || []).slice(0, 5).map(r => h('button.btn', { type: 'button', onmousedown: e => e.preventDefault(), onclick: () => { this.hint.hidden = true; this.insert(m.offset, m.offset + m.length, r); } }, r)));
  }

  // ---- files
  async onPaste(e) {
    const files = [...e.clipboardData.files];
    if (files.length) { e.preventDefault(); this.addFiles(files); return; }
    const t = e.clipboardData.getData('text/plain');
    // A link pasted over a word links the word.
    const { selectionStart: a, selectionEnd: b, value } = this.field;
    if (a !== b && /^https?:\/\/\S+$/.test(t.trim())) { e.preventDefault(); this.insert(a, b, '[' + value.slice(a, b) + '](' + t.trim() + ')'); return; }
    if (!IMPROVED.test(t)) return;
    e.preventDefault();
    const r = await api.post('/paste', { text: t }).catch(() => ({ text: t }));
    // The page may have moved on meanwhile; typing now would go to the field that has the focus.
    if (this.isGone) this.putBack({ text: r.text, files: [], parent: null }, true); else this.insertAtCaret(r.text);
  }
  addFiles(list) {
    const room = MAX_FILES - this.files.length;
    if (list.length > room) app.ui.toast('At most ' + MAX_FILES + ' files go with one message', { kind: 'err' });
    for (const file of list.slice(0, room)) this.upload({ file, name: file.name || 'pasted.png', progress: 0 });
  }
  async upload(f) {
    f.field = this; // the one showing it, which may be another by the time it is up
    if (!this.files.includes(f)) this.files.push(f);
    Object.assign(f, { error: '', progress: 0 });
    this.paintFiles();
    try {
      f.view = await api.upload('/channels/' + encodeURIComponent(this.channel) + '/files?name=' + encodeURIComponent(f.name), f.file, p => { f.progress = p; if (f.said) f.said.textContent = percent(f); }); // the rest of the row stays: a button made again can't be clicked
    } catch (e) { f.error = e.message; }
    f.field.paintFiles();
  }
  paintFiles() {
    this.chips.hidden = !this.files.length;
    this.chips.replaceChildren(...this.files.map(f => h('div.cm-file' + (f.error ? '.err' : ''), { title: f.error || f.name },
      f.file && f.file.type.startsWith('image/') ? h('img', { src: f.url || (f.url = URL.createObjectURL(f.file)), alt: '' }) : icon(FILE_ICONS[f.view ? f.view.kind : 'file'] || 'file'),
      h('span.file-name', f.name), f.said = h('span.dim', f.error || (f.view ? bytes(f.view.size) : percent(f))),
      f.error && f.file && h('button.btn.ghost.sq', { type: 'button', title: 'Try again', 'aria-label': 'Try again', onclick: () => { this.upload(f); this.focus(); } }, icon('refresh-cw')),
      h('button.btn.ghost.sq', { type: 'button', title: 'Remove', onclick: () => this.dropFile(f) }, icon('x')))));
    this.refresh();
  }
  dropFile(f) {
    if (f.url) URL.revokeObjectURL(f.url);
    this.files = this.files.filter(x => x !== f);
    this.paintFiles();
    this.focus();
  }

  // lock closes the field for good, and says why.
  lock(why) {
    if (this.editing) this.cancel();
    this.field.disabled = this.sendButton.disabled = this.busy = true;
    this.field.placeholder = why;
  }

  // ---- answering and editing
  replyTo(p) {
    this.showField();
    if (this.editing) this.cancel();
    this.showParent(p);
    this.focus();
  }
  showParent(p) {
    this.parent = p;
    this.setBanner(['reply', 'Replying to ', h('b', '@' + p.user), h('span.cm-quote', snippet(p))]);
  }
  edit(p) {
    this.showField();
    if (!this.editing) this.kept = this.text;
    this.editing = p;
    this.setText(p.source || p.text);
    this.setBanner(['pencil', 'Editing your message']);
    this.focus();
    this.field.setSelectionRange(this.text.length, this.text.length);
  }
  setBanner(parts) {
    this.banner.hidden = !parts;
    if (!parts) return;
    const [name, ...rest] = parts;
    this.banner.replaceChildren(icon(name), h('span.cm-banner-text', rest), h('button.btn.ghost.sq', { type: 'button', title: 'Cancel (esc)', onclick: () => this.cancel() }, icon('x')));
  }
  cancel() {
    if (this.editing) { this.editing = null; this.setText(this.kept || ''); }
    this.parent = null;
    this.setBanner(null);
  }

  // ---- sending
  async send() {
    if (this.sendButton.disabled) return;
    const text = this.text.replace(/\s+$/, '');
    if (this.files.some(f => f.error)) { app.ui.toast('A file could not be uploaded: try it again, or remove it', { kind: 'err' }); return; }
    if (!this.view.hidden) { this.showField(); this.focus(); }
    if (this.editing) { await this.saveEdit(text); return; }
    const ids = this.files.filter(f => f.view).map(f => f.view.id), body = { message: text, root_id: this.root, parent_id: this.parent && this.parent.id !== this.root ? this.parent.id : '', file_ids: ids };
    if (text.startsWith('/') && !ids.length) { await this.command(text, body); return; }
    const kept = { text: body.message, files: this.files, parent: this.parent };
    this.reset();
    await this.post(body, kept);
  }
  reset() {
    this.files = [];
    this.paintFiles();
    this.cancel();
    this.setText('');
    store.setDraft(this.channel, this.root, '');
    this.putDraft();
  }
  // post shows the message at once and swaps in the server's copy. A failed one goes back in the field.
  async post(body, kept) {
    const pending = this.onPending(body);
    try {
      const p = await api.post('/channels/' + encodeURIComponent(this.channel) + '/posts', body);
      this.onSent(pending, p);
      for (const f of kept.files) if (f.url) URL.revokeObjectURL(f.url);
    } catch (e) {
      this.onSent(pending, null);
      this.putBack(kept);
      app.ui.toast('Not sent: ' + e.message, { kind: 'err' });
    }
  }
  // putBack returns an unsent message to the field, above what was typed since, or below it.
  putBack({ text, files, parent }, isBelow = false) {
    if (this.isGone) {
      const open = [app.composer, app.panel.kind === 'thread' && app.panel.view.composer, app.cardComposer && app.cardComposer(this.channel)].find(c => c && c.channel === this.channel && c.root === this.root);
      if (open) { open.putBack({ text, files: files.map(f => Object.assign(f, { field: open })), parent }, isBelow); return; }
    }
    const before = this.isGone ? store.draft(this.channel, this.root) : this.editing ? this.kept : this.text, all = (isBelow ? [before, text] : [text, before]).filter(Boolean).join('\n');
    if (this.isGone) store.keepFiles(this.channel, this.root, files); else this.files = [...files, ...this.files];
    this.paintFiles();
    if (this.editing) { this.kept = all; return; }
    this.setText(all);
    if (parent && !this.parent) this.showParent(parent);
    this.putDraft();
  }
  async command(text, body) {
    this.busy = true;
    this.refresh();
    try {
      if (await slash(text, this)) return;
    } catch (e) { app.ui.errToast(e); return; } finally { this.busy = false; this.refresh(); }
    // The field is free for the next message; a command that failed comes back.
    const kept = { text, files: [], parent: this.parent };
    this.reset();
    try {
      expectDialog();
      this.isRunning = true;
      const r = await api.post('/channels/' + encodeURIComponent(this.channel) + '/command', body);
      if (r.post) this.onSent(null, r.post);
      if (r.text) app.answer(this, r.text);
      if (r.goto) app.openURL(r.goto);
    } catch (e) { this.putBack(kept); app.ui.errToast(e); } finally { this.isRunning = false; }
  }
  async saveEdit(text) {
    const p = this.editing;
    if (!text && !(p.files || []).length) { app.ui.toast('An empty message can’t be saved; delete it instead', { kind: 'err' }); return; }
    this.cancel();
    try { app.updatePost(await api.put('/posts/' + p.id, { message: text })); } catch (e) {
      app.ui.toast('Not saved: ' + e.message, { kind: 'err' });
      if (this.isGone || this.editing) { this.putBack({ text, files: [], parent: null }); return; }
      this.edit(p);
      this.setText(text);
    }
  }
}

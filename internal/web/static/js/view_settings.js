// Settings of the web app: themes and fonts, notifications, the keys. j/k move, h/l or enter change, del resets.
// They are kept on the server for every browser; the rest of matterbox is set in config.yaml, shared with the terminal.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd, isMod } from './lib/keys.js';
import theme from './lib/theme.js';
import fonts from './lib/fonts.js';
import { look, LOOKS, SETTINGS } from './lib/look.js';
import { lookPreview } from './look_preview.js';
import * as notifier from './lib/notify.js';
import { store, prefs } from './store.js';
import { app, outsideSide } from './ctx.js';
import { MODES, apply, defaultMode, isBuiltIn, modeOf, setMode, siteOf, sites } from './links.js';

const FS_MIN = 11, FS_MAX = 20, LINE_HEIGHTS = [0, 1.3, 1.45, 1.6, 1.8];
const SAMPLE = { ui: 'The quick brown fox jumps over the lazy dog 0123456789', mono: 'const ok = a !== b && c >= 0 ? x => y : null; // -> <= == =>' };
// Actions the browser does itself, or that have no counterpart here.
const NOT_HERE = new Set('confirm_yes confirm_no paste attachment_remove load_team undo redo select_left select_right select_up select_down copy_selection cut_selection apply_open cancel_edit quit'.split(' '));
const cycle = (list, cur, d) => list[(Math.max(0, list.indexOf(cur)) + d + list.length) % list.length];

export function mountSettings(_, host, bar) {
  const k = keys.scope('settings', { when: outsideSide }), box = h('div.page.st', { tabindex: -1 });
  const preview = lookPreview();
  let sel = 0, rows = [], filter = '';
  const search = h('input.input.st-filter', { type: 'search', placeholder: 'Filter settings', 'aria-label': 'Filter settings', oninput: () => { filter = search.value.trim().toLowerCase(); sel = 0; draw(); } });
  bar.replaceChildren(h('div.vb-title', 'Settings'), h('span.spacer'), search);
  host.replaceChildren(box);

  // ---- kinds of rows
  const choice = (name, desc, section, list, get, set, label = x => x) => ({
    name, desc, section, change: d => { set(cycle(list, get(), d)); draw(); },
    render: () => h('div.seg', { role: 'radiogroup', 'aria-label': name }, list.map(v => h('button' + (v === get() ? '.on' : ''), { type: 'button', tabindex: -1, role: 'radio', 'aria-checked': String(v === get()), onclick: () => { set(v); draw(); } }, label(v)))),
  });
  const onOff = (name, desc, section, get, set) => ({
    name, desc, section, change: () => { Promise.resolve(set(!get())).then(draw); },
    render: () => h('button.st-switch' + (get() ? '.on' : ''), { type: 'button', role: 'switch', tabindex: -1, 'aria-checked': String(get()), 'aria-label': name, onclick: () => Promise.resolve(set(!get())).then(draw) }, h('i')),
  });
  const shown = (key, name, desc, section) => onOff(name, desc, section, () => prefs.get(key, 'show') !== 'hide', on => prefs.set(key, on ? '' : 'hide'));
  const info = (name, value, section) => ({ name, section, render: () => h('span.st-val', value) });

  // ---- looks
  function looks() {
    const cur = look.current;
    return h('div.lk-cards', LOOKS.map(l => h('button.lk-card.' + l.id + (cur.id === l.id ? '.on' : ''), { type: 'button', tabindex: -1, 'aria-pressed': String(cur.id === l.id), onclick: () => useLook(l.id) },
      h('span.lk-mini', { 'aria-hidden': 'true' }, h('i'), h('i.me'), h('i')), h('b', l.name + (cur.id === l.id && cur.isChanged ? ', changed' : '')), h('span', l.desc))));
  }
  let closeToast = null;
  function useLook(id) {
    const before = look.state();
    look.apply(id);
    draw();
    if (closeToast) closeToast();
    closeToast = app.ui.toast('Look: ' + LOOKS.find(l => l.id === id).name, { action: { label: 'Undo', run: () => { look.restore(before); draw(); } } });
  }
  const lookRow = (key, section) => {
    const s = SETTINGS[key], ids = s.options.map(([id]) => id);
    return { ...choice(s.name, s.desc, section, ids, () => look.get(key), v => { look.set(key, v); if (key === 'threads') preview.show('Thread'); else if (key === 'replies') preview.show('Channel'); }, v => s.options.find(([id]) => id === v)[1]), reset: () => { look.set(key, s.standard); draw(); } };
  };

  // ---- appearance
  function themes() {
    const groups = new Map();
    for (const p of theme.presets) groups.set(p.group, [...(groups.get(p.group) || []), p]);
    return h('div.st-themes', [...groups].map(([g, list]) => h('div.st-tg', h('span.st-tg-name', g), h('div.st-swatches', list.map(swatch)))));
  }
  const dot = c => h('b', { style: { background: c } }), line = (c, w) => h('b.ln', { style: { background: c, width: w + '%' } });
  function swatch(p) {
    const t = theme.tokens(p.id);
    return h('button.st-sw' + (theme.current === p.id ? '.on' : ''), { type: 'button', tabindex: -1, title: p.name, onclick: () => { theme.set(p.id); draw(); } },
      h('span.st-sw-box', { style: { background: t.bg, borderColor: t.border, color: t.fg } }, h('i.side', { style: { background: t['bg-2'], borderColor: t.border } }, dot(t.accent), dot(t['bg-4']), dot(t['bg-4'])),
        h('i.talk', line(t.fg, 70), line(t['fg-3'], 90), h('i.row', dot(t.ok), dot(t.warn), dot(t.err), dot(t.accent)))),
      h('span.st-sw-name', p.name));
  }
  const accent = {
    name: 'Accent', desc: 'Highlights, focus, the main buttons', section: 'Appearance', change: d => { theme.setAccent(cycle(['', ...theme.accents], theme.accent, d)); draw(); }, reset: () => { theme.setAccent(''); draw(); },
    render: () => h('span.st-swatches', h('button.st-dot.none' + (theme.accent ? '' : '.on'), { type: 'button', tabindex: -1, title: 'The theme’s own', onclick: () => { theme.setAccent(''); draw(); } }, icon('ban')),
      theme.accents.map(c => h('button.st-dot' + (theme.accent === c ? '.on' : ''), { type: 'button', tabindex: -1, title: c, style: { background: c }, onclick: () => { theme.setAccent(c); draw(); } })),
      h('input.st-color', { type: 'color', title: 'Your own colour', tabindex: -1, value: /^#[0-9a-f]{6}$/i.test(theme.accent) ? theme.accent : theme.accents[0], oninput: e => theme.setAccent(e.target.value), onchange: draw })),
  };
  const size = d => { const cur = theme.fontSize || Math.round(theme.effectiveFontSize); theme.setFontSize(Math.min(FS_MAX, Math.max(FS_MIN, cur + d))); draw(); };
  const fontSize = {
    name: 'Font size', desc: 'Scales all text and spacing', section: 'Appearance', change: size, reset: () => { theme.setFontSize(0); draw(); },
    render: () => h('span.st-val', h('button.btn.sq', { type: 'button', tabindex: -1, title: 'Smaller', onclick: () => size(-1) }, icon('minus')), h('span.st-num.mono', Math.round(theme.effectiveFontSize) + 'px'),
      h('button.btn.sq', { type: 'button', tabindex: -1, title: 'Larger', onclick: () => size(1) }, icon('plus')), h('button.btn.ghost' + (theme.fontSize ? '' : '.on'), { type: 'button', tabindex: -1, title: 'Follow the density', onclick: () => { theme.setFontSize(0); draw(); } }, 'auto')),
  };
  const custom = { name: 'Your own colours', desc: 'CSS variables over the theme, as JSON: {"--bg": "#101010", "--radius": "2px"}', section: 'Appearance', wide: true, render: customEditor, change: () => box.querySelector('.st-json').focus() };
  function customEditor() {
    const cur = theme.custom, err = h('div.st-err');
    const field = h('textarea.input.st-json', { rows: 4, spellcheck: false, 'aria-label': 'Your own colours', placeholder: '{\n  "--bg": "#101010"\n}', value: Object.keys(cur).length ? JSON.stringify(cur, null, 2) : '', onkeydown: e => { if (e.key === 'Enter' && isMod(e)) { e.preventDefault(); apply(); } } });
    const apply = () => {
      try {
        const v = field.value.trim() ? JSON.parse(field.value) : {};
        if (!v || typeof v !== 'object' || Array.isArray(v)) throw new Error('Write an object: {"--name": "value"}');
        theme.setCustom(v);
        err.textContent = '';
        app.ui.toast('Colours applied', { kind: 'ok' });
      } catch (e) { err.textContent = e.message; }
    };
    return h('div.st-edit', field, err, h('div.row', h('button.btn', { type: 'button', tabindex: -1, onclick: apply }, 'Apply'), h('button.btn.ghost', { type: 'button', tabindex: -1, onclick: () => { field.value = ''; apply(); } }, 'Reset')));
  }

  // ---- fonts
  function fontRow(role, name, desc) {
    const presets = role === 'ui' ? fonts.uiPresets : fonts.monoPresets, ids = () => [...presets.map(p => p.id), ...(fonts.custom(role) ? ['custom'] : [])];
    const pick = id => { fonts.setChoice(role, id); draw(); };
    return {
      name, desc, section: 'Fonts', wide: true, change: d => pick(cycle(ids(), fonts.choice(role), d)), reset: () => { fonts.setCustom(role, ''); pick('system'); },
      render() {
        const hint = h('span.st-fhint'), sample = h('div.st-fsample' + (role === 'mono' ? '.mono' : ''), { style: { fontFamily: fonts.stack(role) } }, SAMPLE[role]);
        const say = v => { const ok = !v || fonts.validFamily(v), there = v && ok ? fonts.available(v) : null; hint.textContent = !ok ? 'That is not a font name' : there === false ? 'Not found on this computer; the fallback shows' : there ? 'Found' : ''; hint.className = 'st-fhint' + (there ? ' ok' : ' warn'); return ok; };
        const own = h('input.input', { type: 'text', tabindex: -1, spellcheck: false, autocomplete: 'off', value: fonts.custom(role), placeholder: 'Or any installed font, e.g. ' + (role === 'ui' ? 'Helvetica Neue' : 'Berkeley Mono'), 'aria-label': name + ', any installed font',
          oninput: () => { const v = own.value.trim(); if (!say(v)) return; fonts.setCustom(role, v); fonts.setChoice(role, v ? 'custom' : 'system'); sample.style.fontFamily = fonts.stack(role); } });
        say(fonts.custom(role));
        return h('div.st-fonts', h('div.st-fgrid', { role: 'radiogroup', 'aria-label': name }, presets.map(p => h('button.st-fbtn' + (fonts.choice(role) === p.id ? '.on' : ''), { type: 'button', tabindex: -1, role: 'radio', 'aria-checked': String(fonts.choice(role) === p.id), style: { fontFamily: fonts.presetStack(role, p) }, onclick: () => pick(p.id) }, p.name, p.note && h('small', p.note)))),
          h('div.row', own, hint), sample);
      },
    };
  }

  // ---- link previews
  const siteRow = site => ({
    ...choice(site, isBuiltIn(site) ? 'As it comes' : 'Your choice. del goes back to the default', 'Link previews', Object.keys(MODES), () => modeOf(site), v => setMode(site, v), v => MODES[v]), reset: () => { setMode(site, ''); draw(); },
  });
  const addSite = {
    name: 'Another site', desc: 'Also with a right-click on a preview', section: 'Link previews', change: () => box.querySelector('.st-site').focus(),
    render: () => h('input.input.st-site', { type: 'text', tabindex: -1, spellcheck: false, autocomplete: 'off', placeholder: 'example.com', 'aria-label': 'Another site', onkeydown: e => {
      if (e.key !== 'Enter') return;
      const site = siteOf(e.target.value.trim());
      if (!site.includes('.')) { app.ui.toast('Write a site like example.com', { kind: 'err' }); return; }
      setMode(site, defaultMode());
      draw();
    } }),
  };
  const linkRows = () => [
    choice('Link previews', 'The card under a message for a link in it. A link that has a ticket or merge request chip gets none', 'Link previews', Object.keys(MODES), defaultMode, v => apply(() => prefs.set('preview.default', v === 'compact' ? '' : v)), v => MODES[v]),
    choice('Images in previews', 'They come from the site itself, which then sees that you looked', 'Link previews', ['', 'click'], () => prefs.get('preview.images'), v => apply(() => prefs.set('preview.images', v)), v => (v ? 'after a click' : 'at once')),
    ...sites().map(siteRow), addSite,
  ];

  // ---- keys
  const keyRows = () => keys.actions().filter(a => !NOT_HERE.has(a.id)).map(a => ({ name: a.desc, desc: a.id, section: 'Keys', render: () => h('span.st-val', a.changed && h('span.chip', 'yours'), a.specs.length ? a.specs.slice(0, 4).map(s => h('kbd', kbd(s))) : h('span.faint', 'none')) }));

  const has = store.settings;
  const options = () => [
    { name: 'Look', desc: 'Sets everything under Messages at once, and the density, corners, frame and formatting buttons', section: 'Look', wide: true, render: looks, change: d => useLook(cycle(LOOKS.map(l => l.id), look.current.id, d)), reset: () => useLook(LOOKS[0].id) },
    ...['layout', 'replies', 'threads', 'names', 'own', 'pictures', 'times', 'width', 'thumbs'].map(k => lookRow(k, 'Messages')),
    ...linkRows(),
    { name: 'Theme', desc: 'Every colour comes from it', section: 'Appearance', wide: true, render: themes, change: d => { theme.set(cycle(theme.presets.map(p => p.id), theme.current, d)); draw(); }, reset: () => { theme.set('auto'); draw(); } },
    accent, choice('Density', 'Room between rows and panels', 'Appearance', ['compact', 'normal', 'roomy'], () => theme.density, v => theme.setDensity(v)), fontSize,
    choice('Motion', 'Animations, text effects included', 'Appearance', ['auto', 'reduce'], () => theme.motion, v => theme.setMotion(v), v => (v === 'auto' ? 'as the system' : 'reduced')), lookRow('corners', 'Appearance'), lookRow('frame', 'Appearance'), custom,
    fontRow('ui', 'Interface font', 'Bundled fonts load when first used'), fontRow('mono', 'Code font', 'Code blocks, keys, diffs'),
    onOff('Ligatures', '-> => != as one sign, in fonts that have them', 'Fonts', () => fonts.ligatures(), on => fonts.setLigatures(on)),
    choice('Line height', 'Room between lines of text', 'Fonts', LINE_HEIGHTS, () => fonts.lineHeight(), v => fonts.setLineHeight(v), v => v || 'default'),
    onOff('Unread channels only', 'Leave channels without news out of the sidebar', 'Window', () => prefs.get('side.unread') === 'on', on => prefs.set('side.unread', on ? 'on' : '')),
    shown('format.bar', 'Formatting buttons', 'Bold, lists, code and text effects under the message field', 'Window'), shown('keybar', 'Key bar', 'The main keys at the bottom; a click presses one', 'Window'), shown('btnkeys', 'Keys on buttons', 'A button with a shortcut shows it', 'Window'),
    onOff('Browser notifications', notifier.permission() === 'denied' ? 'This browser blocks them for matterbox' : 'For mentions and direct messages, while this window is in the background', 'Notifications', notifier.enabled, async on => { if (on && !await notifier.setEnabled(true)) app.ui.toast('The browser did not allow notifications', { kind: 'err' }); if (!on) await notifier.setEnabled(false); }),
    onOff('Single keys', 'Keys without ctrl or alt, like j or r. Turn off when you use speech input', 'Keys', () => prefs.get('charkeys') !== 'off', on => { prefs.set('charkeys', on ? '' : 'off'); keys.setSingle(on); }),
    ...keyRows(),
    info('Version', store.version || 'dev', 'About'), info('Mattermost', store.serverURL || (store.demo ? 'the demo company' : '–'), 'About'), info('Signed in as', '@' + store.self().username, 'About'),
    info('Set up in config.yaml', [['message cache', has.cache], ['summaries', has.summary], ['AI search', has.ask], ['search by meaning', has.semantic], ['grammar', has.grammar], ['Jira', has.jira], ...has.forges.map(f => [f, true])].filter(([, on]) => on).map(([n]) => n).join(', ') || 'nothing yet', 'About'),
  ];
  const LIVE = ['Look', 'Messages', 'Appearance', 'Fonts']; // the sections the preview stands over
  const NOTES = { Keys: 'Matterbox’s own keys, the same as in the terminal. Change them under keybindings in config.yaml.' };

  // The preview stays in the page through a draw: taking it out would lose the place it was scrolled to.
  const live = h('div.st-live', preview.el);
  function draw() {
    const top = host.scrollTop, nodes = [], list = options().filter(o => !filter || (o.name + ' ' + (o.desc || '') + ' ' + o.section).toLowerCase().includes(filter));
    while (preview.el.nextSibling) preview.el.nextSibling.remove();
    let section = '', card = null;
    rows = list.map((o, i) => {
      const el = h('div.st-row' + (o.wide ? '.wide' : '') + (i === sel ? '.sel' : ''), { onclick: () => { if (sel !== i) { sel = i; mark(false); } } }, h('div.st-name', o.name, o.desc && h('div.st-desc', o.desc)), o.render());
      if (o.section !== section) { section = o.section; card = h('section.st-sec'); const part = [h('h3.st-h', section), NOTES[section] ? h('p.st-note', NOTES[section]) : '', card]; if (LIVE.includes(section)) { if (!nodes.includes(live)) nodes.push(live); live.append(...part); } else nodes.push(...part); }
      card.append(el);
      return { o, el };
    });
    const rest = nodes.filter(n => n !== live);
    for (const el of [...box.childNodes]) if (el !== live || rest.length === nodes.length) el.remove();
    if (rest.length < nodes.length && !live.isConnected) box.append(live);
    box.append(...(nodes.length ? rest : [h('div.empty', 'No setting matches')]));
    host.scrollTop = top;
  }
  function mark(scroll) { rows.forEach((r, i) => r.el.classList.toggle('sel', i === sel)); if (scroll && rows[sel]) rows[sel].el.scrollIntoView({ block: 'nearest' }); }
  const move = d => { sel = Math.max(0, Math.min(rows.length - 1, sel + d)); mark(true); }, change = d => { const r = rows[sel]; if (r && r.o.change) r.o.change(d); };
  const g = { group: 'Settings' };
  k.act('down', () => move(1), g).act('up', () => move(-1), g).act('right', () => change(1), { ...g, desc: 'next value', bar: 'change' }).act('left', () => change(-1), { ...g, desc: 'previous value', bar: 'change' }).bind(['Enter', 'Space'], () => change(1), 'change', { ...g, hidden: true });
  k.bind(['Delete', 'Backspace'], () => { const r = rows[sel]; if (r && r.o.reset) r.o.reset(); }, 'back to the default', { ...g, bar: 'reset' }).act('search_here', () => search.focus(), { ...g, desc: 'filter' });
  k.bind('Escape', () => { if (document.activeElement && document.activeElement !== box && box.parentNode.parentNode.contains(document.activeElement)) box.focus(); }, '', { input: true, hidden: true });
  draw();
  return { title: 'Settings', focus: () => box.focus(), dispose: () => { k.dispose(); preview.dispose(); } };
}

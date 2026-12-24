// The moving examples of the welcome tour (tour.js). They are drawn with made-up messages, so they look the same on an empty
// account. A scene is {el, film, rest, paint(frame)}: the film is a list of frames, `d` is how long one stays in ms, and
// `rest` is the frame that stands for the whole when nothing may move. A scene gets the player {isMoving, stop(), play()}.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { avatar } from './lib/badge.js';
import { hue } from './lib/fmt.js';
import theme from './lib/theme.js';
import { look, LOOKS } from './lib/look.js';
import { prefs } from './store.js';

// isUsable: a key that is set, and that the settings did not turn off with the single keys.
export const isUsable = spec => !!spec && !(spec.length === 1 && prefs.get('charkeys') === 'off');

const face = (name, size = 20) => avatar(name, '', size);
const cut = (...kids) => h('span.t-cut', ...kids);
const hidden = { 'aria-hidden': 'true' };
// type makes the frames of somebody typing a word.
const type = (word, before, rest) => [...word].map((c, i) => ({ d: 85, q: before + word.slice(0, i + 1), ...rest }));
export const logo = () => h('svg.t-logo', { viewBox: '0 0 16 16', ...hidden }, h('rect', { width: 16, height: 16, rx: 4 }), h('path', { d: 'M4 11.5v-7l4 4 4-4v7' }));
const pointer = () => h('svg.t-pointer', { viewBox: '0 0 24 24' }, h('path', { d: 'M5 3l14 8.5-6.2 1.4L9.6 19z' }));
function place(el, [x, y]) { el.style.left = x + '%'; el.style.top = y + '%'; }

const welcome = () => ({ el: h('div.t-fit.t-welcome', hidden, logo()) });

function feed() {
  const card = (where, name, text, isMine) => h('div.t-card' + (isMine ? '.mine' : ''), h('div.t-where', icon(where === name ? 'at-sign' : 'hash'), cut(where), h('span.t-badge', '1')), h('div.t-said', face(name), h('b', name), cut(text)));
  const cards = [card('Harbor / Berth planner', 'mira', [h('span.t-at', '@you'), ' the tide feed is back.'], true), card('mira', 'mira', 'Do you have time for a review today?', true), card('Harbor / Builds', 'jonas', 'The pipeline is slow today.')];
  const count = h('span.dim'), spec = keys.first('mark_read'), key = h('kbd', isUsable(spec) && kbd(spec)), done = h('div.t-done', icon('check-check'), h('b', 'You are all caught up'));
  return {
    el: h('div.t-fit', hidden, h('div.t-top', icon('inbox'), h('b', 'Feed'), count, h('span.spacer'), isUsable(spec) && [key, h('span.dim', 'mark read')]), cards, done),
    film: [{ d: 1500, read: 0 }, { d: 260, read: 0, isPressed: true }, { d: 1200, read: 1 }, { d: 260, read: 1, isPressed: true }, { d: 1000, read: 2 }, { d: 260, read: 2, isPressed: true }, { d: 2800, read: 3 }],
    rest: 0,
    paint({ read, isPressed = false }) {
      cards.forEach((c, i) => { c.classList.toggle('gone', i < read); c.classList.toggle('sel', i === read); });
      key.classList.toggle('pressed', isPressed);
      done.classList.toggle('on', read === cards.length);
      count.textContent = read < cards.length ? cards.length - read + ' unread' : '';
    },
  };
}

function search() {
  const typed = h('span'), from = h('code', 'from:');
  const hit = (name, where, before, after) => h('div.t-hit', face(name, 28), h('div', h('div', h('b', name), h('small', where)), h('div.t-cut', before, h('mark', 'certificate'), after)));
  const hits = [hit('mira', 'Harbor / Incidents', 'They changed the ', '.'), hit('jonas', 'Harbor / Builds', 'main: read the ', ' again'), hit('mira', 'Harbor / Berth planner', 'The new ', ' is on staging.')];
  const found = [], ofMira = [true, false, true], all = [true, true, true];
  const film = [{ d: 700, q: '', shows: found }, ...type('certificate', '', { shows: found }), { d: 1900, q: 'certificate', shows: all }, ...type(' from:mira', 'certificate', { shows: all }), { d: 3000, q: 'certificate from:mira', shows: ofMira }];
  return {
    el: h('div.t-fit', hidden, h('div.t-field', icon('search'), h('span', typed, h('i.t-caret'))), h('div.t-words', from, ['in:', 'before:', 'after:', '"exact words"', '-word'].map(w => h('code', w))), hits),
    film, rest: film.length - 1,
    paint({ q, shows }) {
      typed.textContent = q;
      from.classList.toggle('on', q.includes(' f'));
      hits.forEach((el, i) => el.classList.toggle('gone', !shows[i]));
    },
  };
}

// caps are the keys of a spec, one by one: "ctrl+p" → ctrl, p.
const caps = spec => spec.replace(/\+(?=.)/g, ' ').split(' ').filter(Boolean);

function goto() {
  // a row: what it is (an icon, or a person), its name with the letters that match between | |, and what stands behind it
  const row = (mark, name, sub) => ({ mark, name, sub });
  const places = [row('hash', 'planner', 'Harbor'), row('@mira', 'mira', 'Messages'), row('hash', 'Incidents', 'Harbor'), row('hash', 'Town Square', 'Harbor')];
  const commands = [row('', 'Feed: every unread message', 'Go to'), row('', 'Mark everything as read', 'Channel'), row('', 'Theme…', 'View'), row('', 'New layout…', 'Panels')];
  const themed = [row('', '|The|me…', 'View'), row('', 'Next |the|me', 'View'), row('', 'Settings: |the|mes, fonts, notifications', 'Go to')];
  const tide = [row('search', 'All results for “tide”', ''), row('@mira', 'the |tide| feed is back', 'Berth planner'), row('@aiko', '|Tide| feed stopped at 08:12', 'Incidents')];
  const names = ['Go to', 'Commands', 'Search'], mode = h('span.t-mode'), typed = h('span'), tabs = names.map(n => h('span', n)), list = h('div.t-rows');
  const press = [...caps(keys.first('switcher')).map(c => h('kbd.t-cap', c)), h('span.t-cap.t-tap', icon('search'))], start = h('div.t-caps', press);
  const box = h('div.t-box', h('div.t-ask', mode, h('span', typed, h('i.t-caret'))), h('div.t-modes', tabs), list);
  const draw = ({ mark, name, sub }, i) => {
    const [before, match, after] = name.includes('|') ? name.split('|') : [name];
    return h('div.t-row' + (i ? '' : '.sel'), mark && (mark[0] === '@' ? face(mark.slice(1)) : icon(mark)), cut(before, match && h('b', match), after), h('small', sub));
  };
  let shown = null;
  return {
    el: h('div.t-fit', hidden, start, box),
    film: [{ d: 900, isClosed: true }, { d: 320, isClosed: true, isPressed: true }, { d: 1000, at: 0, q: '', rows: places }, { d: 130, at: 0, q: 'm', rows: places }, { d: 1700, at: 0, q: 'mi', rows: [row('@mira', '|mi|ra', 'Messages')] }, { d: 400, at: 0, q: '', rows: places },
      { d: 1000, at: 1, q: '', rows: commands }, ...type('the', '', { at: 1, rows: themed }), { d: 1700, at: 1, q: 'the', rows: themed },
      { d: 400, at: 2, q: '', rows: [] }, ...type('tide', '', { at: 2, rows: [] }), { d: 2300, at: 2, q: 'tide', rows: tide }],
    rest: 5,
    paint({ isClosed = false, isPressed = false, at = 0, q = '', rows = places }) {
      start.classList.toggle('off', !isClosed);
      box.classList.toggle('off', isClosed);
      for (const p of press) p.classList.toggle('pressed', isPressed);
      mode.textContent = names[at];
      typed.textContent = q;
      tabs.forEach((t, i) => t.classList.toggle('on', i === at));
      if (rows !== shown) list.replaceChildren(...rows.map(draw));
      shown = rows;
    },
  };
}

function tickets() {
  const status = cls => h('span.t-state' + cls), said = status(''), stated = status(''), cursor = pointer();
  const about = text => cut(text), issue = 'The tide feed stops when its certificate changes', change = 'Reconnect the tide feed when its certificate changes';
  const known = [said, about(issue), about(change)]; // what matterbox fills in once it has asked Jira and GitLab
  const jira = h('div.t-chip', icon('ticket'), said, h('code', 'HARB-128'), known[1]), merge = h('div.t-chip', icon('git-pull-request'), h('code', 'planner!42'), known[2]);
  const facts = rows => h('div.t-facts', rows.flatMap(([name, ...value]) => [h('span', name), h('span', value)]));
  const pane = (sign, name, title, ...kids) => h('div', h('div.t-head', icon(sign), name), h('div.t-body', h('b', title), kids));
  const approvals = h('span'), approve = h('span.btn', icon('check'), 'Approve'), land = h('span.btn', icon('git-merge'), 'Merge');
  const panes = {
    jira: pane('ticket', 'HARB-128', issue, facts([['Status', stated], ['Priority', 'High'], ['Assignee', face('mira'), 'mira'], ['Points', '5']])),
    change: pane('git-pull-request', 'planner!42', change, h('div.t-acts', approve, land), facts([['Approvals', approvals], ['Pipeline', h('span.t-ok', icon('circle-check'), 'passed')]])),
  };
  const side = h('div.t-aside', h('div.t-wide', panes.jira, panes.change));
  return {
    el: h('div.t-app.t-refs', hidden, h('div.t-talk', h('div.t-msg', face('mira', 28), h('div', h('b', 'mira'), h('div', 'The tide feed is fixed. Can somebody have a look?'), jira, merge))), side, cursor),
    // kind: what the side panel holds; at: the pointer, in % of the stage
    film: [{ d: 700 }, { d: 1300, isKnown: true, at: [70, 80] }, { d: 700, isKnown: true, at: [22, 53] }, { d: 1500, isKnown: true, kind: 'jira', at: [22, 53] }, { d: 800, isKnown: true, kind: 'jira', at: [70, 45], isPicking: true }, { d: 1800, isKnown: true, kind: 'jira', at: [70, 45], isDone: true },
      { d: 750, isKnown: true, kind: 'jira', at: [22, 66], isDone: true }, { d: 1500, isKnown: true, kind: 'change', at: [22, 66], isDone: true }, { d: 750, isKnown: true, kind: 'change', at: [59, 42], isDone: true, isApproving: true }, { d: 2800, isKnown: true, kind: 'change', isDone: true, isApproved: true }],
    rest: 3,
    paint(f, isMoving) {
      for (const el of known) el.hidden = !f.isKnown;
      for (const el of [said, stated]) { el.textContent = f.isDone ? 'Done' : 'In review'; el.classList.toggle('done', !!f.isDone); }
      jira.classList.toggle('on', f.kind === 'jira');
      merge.classList.toggle('on', f.kind === 'change');
      side.classList.toggle('open', !!f.kind);
      if (f.kind) for (const k in panes) panes[k].hidden = k !== f.kind; // it keeps what it held while it slides shut
      stated.classList.toggle('hot', !!f.isPicking);
      approve.classList.toggle('hot', !!f.isApproving);
      land.classList.toggle('primary', !!f.isApproved);
      approvals.textContent = f.isApproved ? 'Approved by you' : '1 more needed';
      cursor.classList.toggle('on', isMoving && !!f.at);
      if (f.at) place(cursor, f.at);
    },
  };
}

const THEMES = [['dark', 'Dark'], ['light', 'Light'], ['tokyonight', 'Tokyo Night'], ['catppuccin', 'Catppuccin'], ['nord', 'Nord'], ['rosepine-dawn', 'Rosé Pine'], ['solarized-light', 'Solarized'], ['emico', 'Emico']];
// wear dresses an element in a theme's colours; nothing takes them off again.
function wear(el, tokens) {
  el.style.colorScheme = tokens ? tokens.scheme : '';
  for (const k of theme.tokenNames) if (tokens) el.style.setProperty('--' + k, tokens[k]); else el.style.removeProperty('--' + k);
}

// The theme and the look are the real ones: a click changes all of matterbox. Until then only the example changes.
function appearance(player) {
  const colours = new Map(THEMES.map(([id]) => [id, theme.tokens(id)]));
  const msg = (name, at, text, isMine) => h('div.t-post' + (isMine ? '.me' : ''), { style: { '--hue': hue(name) } }, face(name, 30), h('div.t-text', h('div.t-by', h('b', name), h('small', at)), h('div.t-words-of', text)));
  const talk = h('div.t-looks', hidden, msg('mira', '16:28', 'The new berth planner is on staging.'), msg('jonas', '16:34', 'Looks good on my screen.'), msg('you', '16:40', 'Nice! Then we can ship it tomorrow.', true));
  const swatches = THEMES.map(([id, name]) => {
    const box = h('span.t-mini', hidden, h('i', h('b'), h('b'), h('b')), h('i', h('b'), h('b')));
    wear(box, colours.get(id));
    return h('button.t-theme', { type: 'button', onclick: () => { player.stop(); theme.set(id); show(''); } }, box, cut(name));
  });
  const lookButtons = LOOKS.map(l => h('button', { type: 'button', title: l.desc, onclick: () => useLook(l) }, l.name));
  const undo = h('button.btn.ghost', { type: 'button', hidden: true, title: 'Back to your own mix' }, 'Undo');
  const el = h('div.t-app.t-appearance', talk, h('div.t-themes', { role: 'group', 'aria-label': 'Theme' }, swatches));
  // show puts a theme on the example; '' is the one matterbox has.
  function show(id) {
    wear(el, colours.get(id));
    swatches.forEach((b, i) => { const own = THEMES[i][0], isOn = own === theme.current; b.classList.toggle('on', isOn); b.classList.toggle('shown', own === id); b.setAttribute('aria-pressed', String(isOn)); });
  }
  function useLook(l) {
    const before = look.state(), wasOwn = look.current.isChanged;
    look.apply(l.id);
    paintLook();
    if (!wasOwn) return;
    undo.hidden = false;
    undo.onclick = () => { look.restore(before); paintLook(); undo.hidden = true; lookButtons[0].focus(); };
  }
  function paintLook() {
    talk.dataset.example = look.current.id;
    LOOKS.forEach((l, i) => { const isOn = l.id === look.current.id; lookButtons[i].classList.toggle('on', isOn); lookButtons[i].setAttribute('aria-pressed', String(isOn)); });
  }
  paintLook();
  return {
    el, extra: h('span', h('div.seg', { role: 'group', 'aria-label': 'Look' }, lookButtons), undo),
    film: ['dark', 'tokyonight', 'rosepine-dawn', 'catppuccin', 'solarized-light', 'nord'].map(id => ({ d: 1600, theme: id })),
    rest: -1, // the theme in use
    paint: f => show(f ? f.theme : ''),
  };
}

const NARROWEST = 25, NUDGE = 4;
function panels(player) {
  const row = (sign, name) => h('div.t-chan', icon(sign), cut(name)), dragged = row('hash', 'Design review'), own = row('hash', 'planner');
  const layout = h('div.t-layout', h('small', 'Layouts'), row('columns-2', '#planner + #Design review'));
  const line = (name, text) => h('div', face(name), h('p', h('b', name), text));
  const pane = (sign, name, ...kids) => h('div.t-pane', hidden, h('div.t-head', icon(sign), cut(name)), h('div.t-lines', kids));
  const first = pane('hash', 'planner', line('mira', 'Planned for this sprint: HARB-128 and HARB-131.'), line('daan', 'Let’s ship on Thursday, then we have a day left.'));
  const second = pane('hash', 'Design review', line('sofia', 'Colours for the ship card?'), line('jonas', 'The first one.'));
  const third = pane('ticket', 'HARB-128', h('p', 'The tide feed stops when its certificate changes'), h('span.t-state', 'In review'));
  const divider = h('div.t-divider', { role: 'separator', tabIndex: 0, 'aria-label': 'Resize the panels', 'aria-orientation': 'vertical', 'aria-valuemin': NARROWEST, 'aria-valuemax': 100 - NARROWEST });
  const target = h('div.t-target', hidden), field = h('div.t-field-of', first, second, third, divider, target), side = h('div.t-list', hidden, layout, row('hash', 'Builds'), dragged, row('hash', 'Incidents'), own);
  const ghost = h('div.t-ghost', hidden, '#Design review'), cursor = pointer();
  let ratio = 50, isResting = false;
  // size gives the first panel its part of the width, in %; 100 is all of it.
  function size(r) {
    ratio = r;
    field.style.setProperty('--first', r + '%');
    field.classList.toggle('split', r < 100);
    divider.hidden = r === 100;
    divider.setAttribute('aria-valuenow', String(Math.round(r)));
  }
  const resize = r => size(Math.min(100 - NARROWEST, Math.max(NARROWEST, r)));
  const hold = () => { isResting = false; player.stop(); };
  divider.onfocus = hold; // or it would go away under the focus
  divider.onpointerdown = e => {
    e.preventDefault();
    hold();
    divider.setPointerCapture(e.pointerId);
    field.classList.add('held');
    const box = field.getBoundingClientRect();
    divider.onpointermove = m => resize((m.clientX - box.left) / box.width * 100);
    divider.onpointerup = divider.onpointercancel = () => { divider.onpointermove = null; field.classList.remove('held'); };
  };
  divider.onkeydown = e => {
    const by = { ArrowLeft: -NUDGE, ArrowRight: NUDGE }[e.key];
    if (!by) return;
    e.preventDefault();
    hold();
    resize(ratio + by);
  };
  // Pointing at the panels holds them still, or the line would move away from the hand.
  field.onpointerenter = () => { if (ratio < 100 && player.isMoving) { player.stop(); isResting = true; } };
  field.onpointerleave = () => { if (isResting) player.play(); isResting = false; };
  return {
    el: h('div.t-app', side, field, ghost, cursor),
    // first: how much the first panel has; at: the pointer, in % of the stage, or on the divider
    film: [{ d: 1000, first: 100, at: [60, 70] }, { d: 750, first: 100, at: [14, 20] }, { d: 250, first: 100, at: [14, 20], isLifted: true }, { d: 1100, first: 100, at: [77, 45], isLifted: true, isOver: true }, { d: 1300, first: 50, at: [77, 45] },
      { d: 650, first: 50, isResizing: true }, { d: 850, first: 66, isResizing: true }, { d: 950, first: 38, isResizing: true }, { d: 2800, first: 50, hasTicket: true }],
    rest: 8,
    paint(f, isMoving) {
      const isSplit = f.first < 100, sideShare = side.offsetWidth / (side.offsetWidth + field.offsetWidth || 1) * 100;
      const at = f.at || [sideShare + (100 - sideShare) * f.first / 100 - .6, 55];
      size(f.first);
      field.classList.toggle('three', !!f.hasTicket);
      layout.classList.toggle('on', isSplit);
      own.classList.toggle('on', !isSplit);
      dragged.classList.toggle('lift', !!f.isLifted);
      divider.classList.toggle('hot', !!f.isResizing);
      target.classList.toggle('on', !!f.isOver);
      ghost.classList.toggle('on', !!f.isLifted);
      for (const el of [ghost, cursor]) el.classList.toggle('carries', !!f.isOver);
      cursor.classList.toggle('on', isMoving && !f.hasTicket);
      place(cursor, at);
      place(ghost, [at[0] + 2, at[1] + 5]);
    },
  };
}

export const SCENES = { welcome, feed, search, goto, tickets, look: appearance, panels };

// The welcome tour: a small window with a step per feature, each with a moving example (tour_scenes.js). It opens by itself
// the first time. A step somebody has not seen yet, because it came with an update, is announced by a small notice that opens
// the window on just that step. To announce a new feature, add its step to STEPS and its scene to SCENES.
import { h, $ } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import theme from './lib/theme.js';
import { store, prefs } from './store.js';
import { app } from './ctx.js';
import { PHONE } from './stage.js';
import { SCENES, isUsable, logo } from './tour_scenes.js';

const SEEN = 'tour.seen'; // the preference that holds the ids of the steps somebody has seen
const CALM = matchMedia('(prefers-reduced-motion: reduce)');

// hint is a key with what it does; nothing for a key that is not set, or that the settings turned off.
function hint(label, ...specs) {
  return specs.every(isUsable) && h('span.tour-key', specs.map(s => h('kbd', kbd(s))), ' ' + label);
}
const act = (label, ...ids) => hint(label, ...ids.map(keys.first));
const hasTickets = () => store.settings.jira || (store.settings.forges || []).length > 0;

// news is the line in the notice, tryIt what its last button does.
const WELCOME = { id: 'welcome', title: 'Welcome to matterbox', text: 'A quick look at what helps you get through your messages. Skip what you know already: the tour stays in the command list.' };
const STEPS = [
  { id: 'feed', name: 'Feed', icon: 'inbox', news: 'Every unread message on one page', title: 'Start with the feed', tryIt: () => app.go('/feed'),
    text: 'Everything unread, from every channel and conversation, on one page. Read it from top to bottom and mark each one off as you go.',
    hints: () => [act('move', 'down', 'up'), act('mark read', 'mark_read'), act('mark all read', 'feed_mark_all_read')] },
  { id: 'search', name: 'Search', icon: 'search', news: 'Find any message, also offline', title: 'Find any message', tryIt: () => app.palette('search'), when: () => store.settings.cache,
    text: 'Search goes through every message matterbox has seen, also when you are offline. Add a word like from: to narrow it down.',
    hints: () => [act('search everything', 'search_all'), act('search this channel', 'search_here')] },
  { id: 'goto', name: 'Go to', icon: 'keyboard', news: 'Channels, people and commands in one box', title: 'Go anywhere from one box', tryIt: () => app.palette('goto'),
    text: 'Type a few letters of a channel or a person. Start with > for a command, or with / to search messages.',
    hints: () => [act('open the box', 'switcher'), hint('next mode', 'Tab')] },
  { id: 'tickets', name: 'Tickets', icon: 'ticket', news: 'Jira and GitLab, right in the chat', title: 'Tickets and merge requests, right here',
    text: 'A Jira key or a GitLab or GitHub link gets a live status. Click it to read, comment, change the status or approve, without leaving the chat.',
    hints: leave => [act('open', 'open_reference'), act('status', 'jira_status'), act('approve', 'ref_approve'), !hasTickets() && h('a', { href: '/settings/connections', onclick: e => { if (e.ctrlKey || e.metaKey) return; e.preventDefault(); leave('/settings/connections'); } }, 'Set it up')] },
  { id: 'look', name: 'Look', icon: 'sparkles', news: 'Themes and looks to pick from', title: 'Make it yours', tryIt: () => app.go('/settings/theme'),
    text: () => 'Pick a theme and a look; matterbox changes with you. All ' + theme.presets.length + ' themes, the fonts and the spacing are in the settings.',
    hints: () => [hint('settings', 'mod+,')] },
  // On a phone the panels are tabs and there is nothing to drag.
  { id: 'panels', name: 'Panels', icon: 'columns-2', news: 'Channels and files, side by side', title: 'Put things side by side', tryIt: () => app.commands.run(app.stage ? 'panel.right' : 'layout.new'), when: () => !PHONE.matches,
    text: 'Drag a channel next to the one you are in, or open a thread, ticket or file in a split. Drag the line between them to resize.',
    hints: () => [hint('split', 'alt+\\'), hint('zoom', 'alt+z'), hint('close', 'alt+x')] },
];

// The keys of the steps that open something work from the window too: they close it and do what they always do.
const LIVE = [[() => keys.first('switcher'), () => app.palette('goto')], [() => keys.first('search_all'), () => app.palette('search'), () => store.settings.cache], [() => 'mod+,', () => app.go('/settings')]];

const offered = () => STEPS.filter(s => !s.when || s.when());
const seen = () => prefs.get(SEEN).split(',').filter(Boolean);
const remember = steps => prefs.set(SEEN, [...new Set([...seen(), ...steps.map(s => s.id)])].join(','));

// playerOf runs a scene's film. onChange tells that it stopped or went on.
function playerOf(makeScene, onChange) {
  let timer = 0, at = 0;
  const player = {
    isMoving: false,
    play() { player.isMoving = true; onChange(); show(); },
    stop() { clearTimeout(timer); if (!player.isMoving) return; player.isMoving = false; onChange(); paint(); },
    // rest shows the one frame that stands for the whole film.
    rest() { at = scene.rest; player.stop(); if (scene.film) paint(); },
  };
  const scene = player.scene = makeScene(player);
  const paint = () => scene.paint(scene.film[at], player.isMoving);
  function show() {
    clearTimeout(timer);
    at = Math.max(at, 0);
    paint();
    timer = setTimeout(() => { at = (at + 1) % scene.film.length; show(); }, scene.film[at].d);
  }
  return player;
}

// openTour shows steps in the window: the whole tour, or with isNews only what is new.
export function openTour({ steps = [WELCOME, ...offered()], isNews = false, onClose = () => {} } = {}) {
  dropNotice();
  const label = isNews ? 'New in matterbox' : 'Welcome to matterbox', isCalm = () => CALM.matches || theme.motion === 'reduce';
  let at = 0, player = null, whenClosed = null;
  const button = (cls, text, onclick, more) => h('button.btn.' + cls, { type: 'button', onclick, ...more }, text);
  const tabs = steps.map((s, i) => s.name && steps.length > 1 && h('button.tour-tab', { type: 'button', onclick: () => go(i) }, s.name));
  const pause = button('tour-pause', '', () => (player.isMoving ? player.stop() : player.play()));
  const stage = h('div.tour-stage'), title = h('h2'), text = h('p'), hints = h('div.tour-hints');
  const back = button('ghost', 'Back', () => go(at - 1)), next = button('primary', '', forward, { autofocus: true });
  const skip = button('ghost', isNews ? 'Not now' : 'Skip the tour', () => m.close());
  const m = app.ui.modal(h('div.tour-in',
    h('header.tour-head', logo(), isNews && h('b', label), tabs, button('ghost.sq.tour-x', icon('x'), () => m.close(), { 'aria-label': 'Close' })),
    stage, h('div.tour-body', { 'aria-live': 'polite' }, title, text, hints),
    h('footer.tour-foot', skip, h('span.spacer'), back, next)), { className: 'tour', onClose: closed });
  m.el.setAttribute('aria-label', label);

  function paintPause() {
    const name = player.isMoving ? 'Pause' : 'Play';
    pause.replaceChildren(icon(player.isMoving ? 'pause' : 'play'));
    pause.title = name;
    pause.setAttribute('aria-label', name);
  }
  function go(to) {
    at = to;
    const s = steps[at], isLast = at === steps.length - 1;
    if (player) player.stop();
    player = playerOf(SCENES[s.id], () => paintPause());
    const { scene } = player;
    stage.replaceChildren(scene.el, scene.film ? pause : '');
    if (scene.film && !isCalm()) player.play(); else { player.rest(); paintPause(); }
    title.textContent = s.title;
    text.textContent = typeof s.text === 'function' ? s.text() : s.text;
    hints.replaceChildren(...[scene.extra, ...(s.hints ? s.hints(to => { m.close(); app.go(to); }) : [])].filter(Boolean));
    tabs.forEach((t, i) => { if (!t) return; t.classList.toggle('on', i === at); if (i === at) t.setAttribute('aria-current', 'step'); else t.removeAttribute('aria-current'); });
    if (at === 0 && document.activeElement === back) next.focus(); // it goes away under the focus
    back.hidden = at === 0;
    skip.hidden = isLast && !isNews;
    next.textContent = isLast ? (isNews && s.tryIt ? 'Try it' : isNews ? 'Got it' : 'Open the feed') : at === 0 && s === WELCOME ? 'Show me around' : 'Next';
  }
  for (const [spec, run, when] of LIVE) if (isUsable(spec()) && (!when || when())) m.scope.bind(spec(), () => leave(run), '', { input: true, hidden: true });
  function leave(then) { whenClosed = then; m.close(); }
  function forward() {
    if (at < steps.length - 1) { go(at + 1); return; }
    leave(isNews ? steps[at].tryIt : () => app.go('/feed'));
  }
  function closed() {
    if (player) player.stop();
    remember(isNews ? steps : STEPS); // the whole tour: what this device or a setting left out is no news later
    onClose();
    if (whenClosed) whenClosed();
  }
  go(0);
}

// ---- the notice after an update: it takes no focus and covers nothing you need
let notice = null;
function dropNotice() { if (notice) notice.remove(); notice = null; }
function announce(steps) {
  const [first, ...rest] = steps;
  const picture = first.id === 'panels' ? h('span.tour-panes', h('i', h('b'), h('b')), h('i', h('b'), h('b'))) : h('span.tour-sign', icon(first.icon));
  picture.setAttribute('aria-hidden', 'true');
  notice = h('aside.tour-notice', { 'aria-label': 'New in matterbox' },
    h('button.tour-open', { type: 'button', onclick: () => openTour({ steps, isNews: true, onClose: tellWhere }) }, picture,
      h('span.tour-what', h('b', 'New: ' + first.name.toLowerCase() + (rest.length ? ' and ' + rest.length + ' more' : '')), h('span.dim', first.news), h('span.tour-show', 'Show me'))),
    h('button.btn.ghost.sq', { type: 'button', 'aria-label': 'Dismiss', title: 'Dismiss', onclick: () => { remember(steps); dropNotice(); tellWhere(); } }, icon('x')));
  $('#main').append(notice);
}
function tellWhere() {
  const key = keys.first('command_picker');
  app.ui.toast('The tour stays in the command list as “Welcome tour”' + (key && !PHONE.matches ? ' (' + kbd(key) + ')' : ''), { ms: 6000 });
}

// greet opens the tour for somebody new, or tells what came since.
export function greet() {
  const had = seen(), isNew = !had.length, unseen = offered().filter(s => !had.includes(s.id));
  if (isNew) openTour({ onClose: tellWhere });
  else if (unseen.length) announce(unseen);
}

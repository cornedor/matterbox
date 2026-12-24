// The keys, changed by pressing them. They are matterbox's own, so a change is there in the terminal too.
import { h } from '../lib/dom.js';
import { icon } from '../lib/icons.js';
import { keys, kbd, fromConfig, toConfig, keyOf } from '../lib/keys.js';
import { app } from '../ctx.js';
import { config } from './config.js';
import { put } from './rows.js';

// Actions the browser does itself, or that have no counterpart here.
const ELSEWHERE = new Set('confirm_yes confirm_no paste attachment_remove load_team undo redo select_left select_right select_up select_down copy_selection cut_selection apply_open cancel_edit quit'.split(' '));
const GROUPS = [
  ['Move', 'focus_next focus_prev up down left right top bottom page_up page_down input_up input_down'],
  ['Go to', 'team_prev team_next channel_prev channel_next goto_team goto_dm goto_feed switcher command_picker move_team_left move_team_right search_here search_all next_match prev_match filter clear_filter open_channel channel_info mark_read'],
  ['Messages', 'open_thread reply_in_thread goto_parent edit_post delete_post react collapse_message close_thread prev_own_message copy_markdown copy_code_block edit_history open_attachment download_attachment open_reference preview_image'],
  ['Feed', 'feed_mark_all_read feed_toggle_muted feed_reply refresh'], ['Writing', 'compose send newline leave_input clear_input'],
  ['Tickets and merge requests', 'jira_status jira_priority jira_points jira_assignee jira_comment jira_reply ref_approve ref_merge ref_jobs ref_diff'],
];
const groupOf = id => (ELSEWHERE.has(id) ? 'Only in the terminal' : (GROUPS.find(([, ids]) => ids.split(' ').includes(id)) || ['Other'])[0]);
const ORDER = [...GROUPS.map(([g]) => g), 'Other', 'Only in the terminal'];
// Chords a browser takes before the page sees them.
const TAKEN = /^(ctrl|meta)\+(shift\+)?[wtnWTN]$/;

// press asks for a key: the next one pressed is it. Null when it was given up.
function press(name) {
  return new Promise(resolve => {
    let got = '';
    const shown = h('kbd.st-press', '…'), note = h('p.dim', 'Press the key, with ctrl, alt or shift if you want.');
    const ok = h('button.btn.primary', { type: 'button', disabled: true, onclick: () => m.close(got) }, 'Use it');
    const m = app.ui.modal(h('div.st-pressing', { tabindex: -1, autofocus: true }, shown, note, h('div.row.end', h('button.btn', { type: 'button', onclick: () => m.close() }, 'Cancel'), ok)), { title: 'A key for “' + name + '”', onClose: v => { window.removeEventListener('keydown', take, true); resolve(v || null); } });
    // Before the page's own keys, which listen on the document.
    function take(e) {
      const k = keyOf(e);
      if (!k || k === 'Tab' || k === 'shift+Tab') return;
      if (got && (k === 'Enter' || k === 'Space') && e.target.closest('button')) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      if (got && k === 'Enter') { m.close(got); return; }
      if (k === 'Escape' && !got) { m.close(); return; }
      got = k;
      shown.textContent = kbd(k);
      ok.disabled = false;
      note.textContent = TAKEN.test(k) ? 'Most browsers keep this one for themselves, so it only works in the terminal.' : 'Press another to change it, or enter to use it.';
    }
    window.addEventListener('keydown', take, true);
    m.el.querySelector('.st-pressing').focus();
  });
}

export function keyRows({ redraw, make }) {
  const own = () => ({ ...(config.get('keybindings.bindings') || {}) });
  async function set(a, specs) {
    const all = own();
    if (specs === null) delete all[a.id]; else all[a.id] = specs;
    // The server tells about a key that another action has already.
    if (await put({ 'keybindings.bindings': all })) redraw('key.' + a.id);
  }
  const action = a => {
    const now = () => keys.actions().find(x => x.id === a.id) || a;
    const add = async () => { const k = await press(a.desc); if (k) set(a, [...new Set([...now().keys, toConfig(k)])]); };
    return {
      path: 'key.' + a.id, name: a.desc, desc: a.id.replaceAll('_', ' ') === a.desc ? '' : a.id.replaceAll('_', ' '), words: a.id + ' ' + a.keys.join(' '), section: groupOf(a.id), isChanged: () => now().changed, reset: () => set(a, null), change: add,
      render() {
        const list = now().keys;
        return h('span.st-val.st-keys', list.map(k => h('span.st-key', h('kbd', kbd(fromConfig(k))), h('button', { type: 'button', tabindex: -1, title: 'Remove', 'aria-label': 'Remove ' + k, onclick: () => set(a, list.filter(x => x !== k)) }, icon('x')))),
          !list.length && h('span.faint', 'none'), h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title: 'Add a key', 'aria-label': 'Add a key for ' + a.desc, onclick: add }, icon('plus')));
      },
    };
  };
  return () => [
    make.select('keybindings.nav_modifier', 'Arrows between channels and teams', 'Hold this with an arrow', 'Everywhere', [['ctrl', 'ctrl'], ['alt', 'alt'], ['shift', 'shift'], ['super', '⌘ or the Windows key'], ['none', 'no arrows']]),
    make.choice('keybindings.vim_nav', 'ctrl+h, j, k and l do the same', '', 'Everywhere', [['global', 'always'], ['reading', 'not while writing'], ['off', 'never']]),
    ...keys.actions().map(action).sort((a, b) => ORDER.indexOf(a.section) - ORDER.indexOf(b.section)),
  ];
}

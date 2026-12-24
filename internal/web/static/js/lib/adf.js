// Jira's documents (ADF) as Jira shows them, drawn by github.com/cornedor/adf (served under /adf/, with ProseMirror, so
// it is loaded for the first one only).
import { h } from './dom.js';
import { avatar } from './badge.js';
import api from './api.js';
import { app } from '../ctx.js';
import { lookup, statusTone } from '../refchip.js';
import { copyText, permalinkOf } from '../content.js';
import { openPostID } from '../channels.js';

let loading = null;
const load = () => (loading ||= Promise.all([import('/adf/js/rte.js'), import('/adf/js/host.js')]).then(([{ rte }, { configure }]) => {
  configure({
    avatar,
    highlight: (Lang, Code) => api.post('/highlight', { Lang, Code }),
    issueCard: key => lookup({ kind: 'jira', key }).then(d => ({ Summary: d.summary, Status: d.status, Done: statusTone(d.status) === 'done', InProgress: statusTone(d.status) === 'busy', Assignee: d.assignee_id ? d.assignee : '' }), () => null),
  });
  return rte;
}, e => { loading = null; throw e; }));

// jiraDocs draws the documents of one panel: draw(doc, issue) is a box that shows doc once the renderer is there, clear()
// ends what was drawn. An issue named in a text opens in the panel, a post of this server in the page.
export function jiraDocs() {
  let views = [], round = 0;
  const onKey = key => app.panel.open('jira', { key }, { stack: app.panel.hasFocus() });
  function draw(doc, { site, projects = [] }) {
    const el = h('div.adf-doc.chroma'), mine = round, known = new Set(projects.map(p => p.trim().toUpperCase()));
    el.addEventListener('click', e => {
      const id = permalinkOf(e);
      if (id) { e.preventDefault(); e.stopPropagation(); openPostID(id).catch(app.ui.errToast); }
    }, true);
    load().then(rte => {
      if (mine !== round) return;
      const view = rte({ doc, site, readOnly: true, onKey, isKey: k => known.has(k.split('-')[0].toUpperCase()), onCopy: text => copyText(text, 'Code copied') });
      views.push(view);
      el.replaceChildren(view.el);
    }).catch(e => el.replaceChildren(h('div.empty', 'Cannot show this text: ' + e.message + '. ', h('button.btn', { type: 'button', onclick: () => location.reload() }, 'Reload the page'))));
    return el;
  }
  return { draw, clear: () => { round++; views.forEach(v => v.destroy()); views = []; } };
}

// Subsequence fuzzy match. Returns null (no match) or {score, idx:[matched positions]}; higher score is better.
export function fuzzy(q, s) {
  if (!q) return { score: 0, idx: [] };
  q = q.toLowerCase(); const l = s.toLowerCase();
  // Typed as it stands there beats the same letters spread out; at the start of a word it is best.
  const isStart = i => i === 0 || /[\s\-_/.:]/.test(l[i - 1]);
  let at = l.indexOf(q);
  for (let i = at; i >= 0; i = l.indexOf(q, i + 1)) if (isStart(i)) { at = i; break; }
  if (at >= 0) return { score: 1 + q.length * 5 + (isStart(at) ? 4 : 0) - l.length * 0.01, idx: Array.from({ length: q.length }, (_, i) => at + i) };
  let qi = 0, score = 0, last = -2; const idx = [];
  for (let i = 0; i < l.length && qi < q.length; i++) {
    if (l[i] !== q[qi]) continue;
    idx.push(i);
    score += 1 + (i === last + 1 ? 3 : 0) + (isStart(i) ? 4 : 0);
    last = i; qi++;
  }
  if (qi < q.length) return null;
  return { score: score - l.length * 0.01, idx };
}
// fuzzyConversation finds a conversation by its label, the name of the person in it, or the name in its address. idx are
// positions in the label.
export function fuzzyConversation(q, c, person) {
  const m = fuzzy(q, c.label), others = [person && person.name, c.team_id && c.name].filter(Boolean).map(s => fuzzy(q, s)).filter(Boolean);
  const best = Math.max(...others.map(o => o.score)) - 1;
  return m && m.score >= best ? m : others.length ? { score: best, idx: m ? m.idx : [] } : null;
}
export function rank(items, q, text = x => x) {
  if (!q) return items.slice();
  const out = [];
  for (const it of items) { const m = fuzzy(q, text(it)); if (m) out.push([m.score, it]); }
  return out.sort((a, b) => b[0] - a[0]).map(x => x[1]);
}

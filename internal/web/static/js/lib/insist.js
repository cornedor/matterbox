// insist tries again until it works: what failed because the connection was away for a moment. An answer that says no (4xx)
// is one. onFail hears of the first failure only. isOver stops it: the page moved on.
const FIRST_MS = 2000, MOST_MS = 30000;
export async function insist(fn, isOver, onFail = () => {}) {
  for (let ms = FIRST_MS, isFirst = true; ; ms = Math.min(ms * 2, MOST_MS), isFirst = false) {
    try { return await fn(); } catch (e) {
      if (e.status >= 400 && e.status < 500) throw e;
      if (isFirst) onFail(e);
    }
    await new Promise(r => setTimeout(r, ms));
    if (isOver()) return undefined;
  }
}

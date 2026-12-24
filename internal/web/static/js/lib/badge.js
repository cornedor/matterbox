// A person's picture: the image over coloured initials, which stay when there is none.
import { h } from './dom.js';
import { initials, hue } from './fmt.js';

export function avatar(name, url, size = 20) {
  const rem = v => Math.round(v / 14 * 1000) / 1000 + 'rem';
  return h('span.avatar', { style: { width: rem(size), height: rem(size), fontSize: rem(Math.round(size * 0.42)), background: `hsl(${hue(name || '?')} 45% 42%)` } }, initials(name),
    url && h('img', { src: url, alt: '', loading: 'lazy', onerror: e => e.target.remove(),
      onload: e => Object.assign(e.target.parentNode.style, { background: 'none', color: 'transparent' }) }));
}

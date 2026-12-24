// Desktop notifications, and the count in the tab's title and icon.
import { h } from './dom.js';
import { local } from './local.js';

const KEY = 'mb:notify', TITLE = 'matterbox';
const supported = 'Notification' in window;
export const permission = () => (supported ? Notification.permission : 'denied');
export const enabled = () => supported && permission() === 'granted' && local.get(KEY) === 'on';
export async function setEnabled(on) {
  if (on && permission() === 'default') await Notification.requestPermission();
  local.set(KEY, on && permission() === 'granted' ? 'on' : 'off');
  return enabled();
}
export function notify(title, body, { tag, icon, onclick } = {}) {
  if (!enabled()) return false;
  const n = new Notification(title, { body, tag, icon: icon || '/icon-192.png' });
  n.onclick = () => { window.focus(); n.close(); if (onclick) onclick(); };
  return true;
}

let page = '', count = 0, isDotted = null;
export function setTitle(t) { page = t; paint(); }
export function setCount(mentions, unread) { count = mentions; dot(mentions > 0 || unread > 0); paint(); }
function paint() { document.title = (count ? '(' + count + ') ' : '') + (page ? page + ' · ' : '') + TITLE; }
function dot(on) {
  if (on === isDotted) return;
  isDotted = on;
  const link = document.querySelector('link[rel=icon]');
  link.replaceWith(h('link', { rel: 'icon', type: 'image/svg+xml', href: on ? '/icon-unread.svg' : '/icon.svg' }));
}
